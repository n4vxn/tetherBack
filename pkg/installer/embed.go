package installer

import _ "embed"

//go:embed assets/com.n4vxn.tetherback_1.0_iphoneos-arm.deb
var embeddedDeb []byte

// EmbeddedDeb returns the packaged device .deb shipped inside the host binary.
func EmbeddedDeb() ([]byte, string) {
	return embeddedDeb, "com.n4vxn.tetherback_1.0_iphoneos-arm.deb"
}
