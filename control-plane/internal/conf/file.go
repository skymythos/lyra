package conf

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

const DefaultFilePath = "/etc/lyra/control-plane.yaml"

func LoadFile(path string) (*Bootstrap, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("config path is required")
	}
	cfg, err := loadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

func loadFile(path string) (*Bootstrap, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("cannot read a regular configuration file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("cannot read configuration file")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := decoder.Decode(&doc); err != nil {
		return nil, errors.New("invalid YAML document")
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("expected a single YAML document")
	}

	cfg := fileDefaults()
	if len(doc.Content) != 1 {
		return nil, errors.New("expected a single YAML document")
	}
	root := doc.Content[0]
	if err := validateYAML(root, reflect.TypeFor[Bootstrap](), "$"); err != nil {
		return nil, err
	}
	if err := root.Decode(&cfg); err != nil {
		return nil, errors.New("cannot decode YAML fields")
	}
	if cfg.Version != 1 {
		return nil, errors.New("version: expected 1")
	}
	dir := filepath.Dir(path)
	if err := cfg.validateFields(dir); err != nil {
		return nil, err
	}
	if err := cfg.loadSecrets(dir); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func validateYAML(node *yaml.Node, typ reflect.Type, path string) error {
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() == reflect.Struct {
		if node.Kind != yaml.MappingNode || node.Tag != "!!map" {
			return fmt.Errorf("%s (line %d): expected mapping", path, node.Line)
		}
		fields := make(map[string]reflect.Type, typ.NumField())
		for field := range typ.Fields() {
			name := field.Tag.Get("yaml")
			if name == "-" {
				continue
			}
			if name == "" {
				name = strings.ToLower(field.Name)
			}
			fields[name] = field.Type
		}
		seen := make(map[string]bool, len(node.Content)/2)
		for i := 0; i < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			fieldType, known := fields[key.Value]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || !known {
				return fmt.Errorf("%s (line %d): unknown field", path, key.Line)
			}
			childPath := strings.TrimPrefix(path+"."+key.Value, "$.")
			if seen[key.Value] {
				return fmt.Errorf("%s (line %d): duplicate field", childPath, key.Line)
			}
			seen[key.Value] = true
			if err := validateYAML(value, fieldType, childPath); err != nil {
				return err
			}
		}
		return nil
	}

	expected := map[reflect.Kind]string{reflect.String: "!!str", reflect.Int: "!!int", reflect.Bool: "!!bool"}[typ.Kind()]
	if node.Kind != yaml.ScalarNode || node.Tag != expected {
		return fmt.Errorf("%s (line %d): expected %s", path, node.Line, typ.Kind())
	}
	if strings.Contains(node.Value, "${") {
		return fmt.Errorf("%s (line %d): environment placeholders are unsupported", path, node.Line)
	}
	var decoded any
	if err := node.Decode(&decoded); err != nil {
		return fmt.Errorf("%s (line %d): invalid %s", path, node.Line, typ.Kind())
	}
	if typ.Kind() == reflect.Int {
		if _, ok := decoded.(int); !ok {
			return fmt.Errorf("%s (line %d): integer is out of range", path, node.Line)
		}
	}
	return nil
}

func fileDefaults() Bootstrap {
	var cfg Bootstrap
	cfg.Normalize()
	*cfg.Server.PublicHTTP = HTTP{
		Addr:               "0.0.0.0:18888",
		Timeout:            "0s",
		CORSAllowedOrigins: "http://localhost:3000,http://127.0.0.1:3000,http://localhost:5173,http://127.0.0.1:5173",
		TrustedProxyCIDRs:  "127.0.0.1/32,::1/128",
	}
	*cfg.Server.InternalHTTP = HTTP{Addr: "127.0.0.1:18889", Timeout: "30s", TrustedProxyCIDRs: "127.0.0.1/32,::1/128"}
	*cfg.Log = Log{Filename: "gateway-control-plane.log", Level: "info", MaxSizeMB: 100, MaxBackups: 14, MaxAgeDays: 14, Compress: true, Stdout: true}
	cfg.Auth.JWTExpireMinutes, cfg.Auth.RefreshExpireDays = 30, 7
	cfg.Data.Redis.Addr = "127.0.0.1:6379"
	*cfg.Data.GatewayInternal = GatewayInternal{
		BaseURL: "http://127.0.0.1:8080", ResponseHeaderTimeout: "60s",
		StreamFirstEventTimeout: "60s", StreamIdleTimeout: "10m", MaxStreamDuration: "15m",
	}
	cfg.Data.SupplyDecisionProjectionEnabled = true
	cfg.Data.Prometheus.TimeoutMS, cfg.Data.Prometheus.TrendTimeoutMS = 3000, 15000
	return cfg
}
