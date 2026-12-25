package host

import "golang.org/x/sys/unix"

// SmallFilesOnly reports whether files on dir's file system stay below 4 GiB,
// as on FAT32. False when the file system cannot be read.
func SmallFilesOnly(dir string) bool {
	var st unix.Statfs_t
	return unix.Statfs(dir, &st) == nil && unix.ByteSliceToString(st.Fstypename[:]) == "msdos"
}
