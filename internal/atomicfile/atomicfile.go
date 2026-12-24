// Package atomicfile replaces files so that a power cut leaves either the old or
// the new content, never half of it.
package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// next is where the new content is written first. The name is always the same:
// what a power cut leaves there is replaced by the next write and goes with
// Remove. Only one process at a time may write a file.
func next(name string) string {
	return filepath.Join(filepath.Dir(name), "."+filepath.Base(name)+".new")
}

// Write puts data into name with the given permissions.
func Write(name string, data []byte, perm os.FileMode) (err error) {
	tmp := next(name)
	if err := os.Remove(tmp); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Chmod(perm); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, name); err != nil {
		return err
	}
	return SyncDir(filepath.Dir(name))
}

// SyncDir makes sure that names created or removed in a folder stay that way.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Remove deletes a file for good, with what an interrupted write left of it. A
// file that is not there is fine.
func Remove(name string) error {
	var failed error
	for _, n := range []string{next(name), name} {
		if err := os.Remove(n); err != nil && !os.IsNotExist(err) {
			failed = errors.Join(failed, err)
		}
	}
	return errors.Join(failed, SyncDir(filepath.Dir(name)))
}
