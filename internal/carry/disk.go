package carry

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

// Writable lets the caller write to the disk that holds all versions. Hale keeps
// it read-only; as ostree and bootc do, this changes it for nobody else: the
// calling goroutine keeps a view of the file systems of its own for good.
func Writable(root string) error {
	dir := filepath.Join(root, "sysroot")
	readOnly := func() (bool, error) {
		var s unix.Statfs_t
		err := unix.Statfs(dir, &s)
		return s.Flags&unix.ST_RDONLY != 0, err
	}
	locked, err := readOnly()
	if err != nil || !locked {
		return err
	}
	runtime.LockOSThread()
	if err := unix.Unshare(unix.CLONE_NEWNS); err != nil {
		return fmt.Errorf("a view of its own: %w", err)
	}
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_SLAVE, ""); err != nil {
		return fmt.Errorf("a view of its own: %w", err)
	}
	// Only this one flag: the others stay as whoever mounted the disk wanted them.
	if err := unix.MountSetattr(-1, dir, 0, &unix.MountAttr{Attr_clr: unix.MOUNT_ATTR_RDONLY}); err != nil {
		return fmt.Errorf("make %s writable: %w", dir, err)
	}
	if locked, err = readOnly(); err == nil && locked {
		err = errors.New("the disk with the versions of the system is read-only")
	}
	return err
}
