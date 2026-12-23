package computer

import "syscall"

const (
	btrfsMagic = 0x9123683e
	btrfsRoot  = 256 // every subvolume begins with this number
)

// Subvolume reports whether a folder is a Btrfs subvolume, which can be kept as
// a whole in a moment.
func Subvolume(path string) bool {
	var st syscall.Stat_t
	var fs syscall.Statfs_t
	return syscall.Lstat(path, &st) == nil && st.Ino == btrfsRoot && st.Mode&syscall.S_IFMT == syscall.S_IFDIR &&
		syscall.Statfs(path, &fs) == nil && uint32(fs.Type) == btrfsMagic
}
