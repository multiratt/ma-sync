package version

// AppVersion is the unified release version shared across all handheld OS packages.
// Override at build time via:
//
//	-ldflags "-X ma-rocknix/internal/version.AppVersion=0.6.0"
var AppVersion = "0.6.0"
