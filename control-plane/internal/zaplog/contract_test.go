package zaplog

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func productionScanSkipsDir(name string) bool {
	switch name {
	case ".git", ".handoff", ".worktree", ".worktrees", "worktrees", "artifacts", "vendor", "node_modules":
		return true
	default:
		return false
	}
}

func TestProductionScanSkipsRepositoryLocalAssets(t *testing.T) {
	for _, name := range []string{".git", ".handoff", ".worktree", ".worktrees", "worktrees", "artifacts", "vendor", "node_modules"} {
		if !productionScanSkipsDir(name) {
			t.Fatalf("repository-local directory %q must be excluded from production source scanning", name)
		}
	}
	for _, name := range []string{"cmd", "internal", "pkg"} {
		if productionScanSkipsDir(name) {
			t.Fatalf("production source directory %q must remain in scan scope", name)
		}
	}
}

func TestProductionGoCodeHasNoPlainTextLogBypasses(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	var violations []string

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if productionScanSkipsDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		fileSet := token.NewFileSet()
		file, err := parser.ParseFile(fileSet, path, nil, 0)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if importPath == "go.uber.org/automaxprocs" {
				violations = append(violations, relative+": blank automaxprocs import logs before zap initialization")
			}
			if importPath == "log" && relative != filepath.Join("internal", "zaplog", "logger.go") && relative != filepath.Join("internal", "log", "log.go") {
				violations = append(violations, relative+": standard log package bypasses zap adapter")
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch value := node.(type) {
			case *ast.CallExpr:
				switch fun := value.Fun.(type) {
				case *ast.Ident:
					if fun.Name == "print" || fun.Name == "println" || fun.Name == "panic" {
						violations = append(violations, relative+":"+fileSet.Position(fun.Pos()).String()+": "+fun.Name+" bypasses zap JSON")
					}
				case *ast.SelectorExpr:
					pkg, ok := fun.X.(*ast.Ident)
					if ok && pkg.Name == "fmt" && (fun.Sel.Name == "Print" || fun.Sel.Name == "Printf" || fun.Sel.Name == "Println") {
						violations = append(violations, relative+":"+fileSet.Position(fun.Pos()).String()+": fmt."+fun.Sel.Name+" bypasses zap JSON")
					}
					if !ok || pkg.Name != "fmt" {
						switch fun.Sel.Name {
						case "Debugf", "Infof", "Warnf", "Errorf", "Fatalf":
							violations = append(violations, relative+":"+fileSet.Position(fun.Pos()).String()+": "+fun.Sel.Name+" violates structured logging")
						}
					}
				}
			case *ast.SelectorExpr:
				pkg, ok := value.X.(*ast.Ident)
				if ok && pkg.Name == "os" && (value.Sel.Name == "Stdout" || value.Sel.Name == "Stderr") &&
					relative != filepath.Join("internal", "zaplog", "logger.go") {
					violations = append(violations, relative+":"+fileSet.Position(value.Pos()).String()+": direct "+pkg.Name+"."+value.Sel.Name+" bypasses zap")
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("scan production Go files: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("plain-text logging bypasses found:\n%s", strings.Join(violations, "\n"))
	}
}
