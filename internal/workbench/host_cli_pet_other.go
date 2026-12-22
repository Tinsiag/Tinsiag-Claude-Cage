//go:build !windows

package workbench

// showCLIPet does nothing: only the Windows application has a desktop pet.
func showCLIPet(string) func() { return func() {} }
