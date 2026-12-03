//go:build embedweb

package webassets

import "embed"

//go:embed dist/index.html dist/sw.js dist/provena-logo.png dist/assets dist/pdf-resources
var bundled embed.FS

func init() {
	assetsRoot = bundled
}
