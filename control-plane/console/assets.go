// Package console exposes the production SPA assets for the HTTP server.
package console

import (
	"embed"
	"io/fs"
)

// embedded contains the React Router SPA production output. Run npm run build in console first.
//
//go:embed dist/client
var embedded embed.FS

// Files is the embedded production asset tree, rooted at dist/client.
var Files fs.FS = embedded

// FileSystem returns the browser-visible asset tree, rooted at dist/client.
func FileSystem() (fs.FS, error) {
	return fs.Sub(Files, "dist/client")
}
