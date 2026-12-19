// Package catalogd bundles the embedded dashboard files and OpenAPI
// specification with the catalogd binary.
package catalogd

import (
	"embed"
	"io/fs"
)

// OpenAPI is the OpenAPI 3.1 specification served at /openapi.yaml.
//
//go:embed docs/openapi.yaml
var OpenAPI []byte

//go:embed web/static
var webRoot embed.FS

// WebFS returns the embedded dashboard static files rooted at the web/static
// directory. It returns nil if the files are missing.
func WebFS() fs.FS {
	sub, err := fs.Sub(webRoot, "web/static")
	if err != nil {
		return nil
	}
	return sub
}
