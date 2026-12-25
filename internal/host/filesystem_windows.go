package host

import (
	"strings"

	"golang.org/x/sys/windows"
)

// SmallFilesOnly reports whether files on dir's file system stay below 4 GiB,
// as on FAT32. False when the file system cannot be read.
func SmallFilesOnly(dir string) bool {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return false
	}
	var root [32768]uint16
	if windows.GetVolumePathName(path, &root[0], uint32(len(root))) != nil {
		return false
	}
	var name [windows.MAX_PATH + 1]uint16
	if windows.GetVolumeInformation(&root[0], nil, 0, nil, nil, nil, &name[0], uint32(len(name))) != nil {
		return false
	}
	return strings.HasPrefix(windows.UTF16ToString(name[:]), "FAT")
}
