//go:build !windows && !linux && !darwin

package host

// SmallFilesOnly is not known on other systems.
func SmallFilesOnly(string) bool { return false }
