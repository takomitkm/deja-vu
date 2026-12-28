//go:build !windows

package sources

// readOfficeAceInstallDirRegistry is a no-op off Windows: the portable
// install location is a registry value only the Windows app writes, so there
// is nothing to discover and the roots keep their home- and env-derived
// answers. Tests replace officeAceInstallDir to exercise the discovery path
// on any OS.
func readOfficeAceInstallDirRegistry() string { return "" }
