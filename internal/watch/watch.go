// Package watch tells when files change, without looking at them again and again.
package watch

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Names of files that appear, are replaced, are written or disappear. Reading a
// file does not count.
const changes = unix.IN_CLOSE_WRITE | unix.IN_MOVED_TO | unix.IN_MOVED_FROM | unix.IN_DELETE | unix.IN_CREATE | unix.IN_ONLYDIR

// File calls changed whenever something may have happened to the file at path,
// until ctx ends, and once at the beginning. Neither the file nor its folders
// have to exist. It returns when ctx ends or watching is not possible.
func File(ctx context.Context, path string, changed func()) error {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return os.NewSyscallError("inotify", err)
	}
	f := os.NewFile(uintptr(fd), "inotify") // waits without a thread of its own
	stop := context.AfterFunc(ctx, func() { f.Close() })
	defer func() {
		if stop() {
			f.Close()
		}
	}()
	buf := make([]byte, 4096)
	for {
		dir, name, id, err := nearest(fd, path)
		if err != nil {
			return errors.Join(ctx.Err(), err)
		}
		changed()
		for again := false; !again; {
			n, err := f.Read(buf)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return err
			}
			mine := false
			mine, again = look(buf[:n], int32(id), name, dir == filepath.Dir(path))
			if mine && !again {
				changed()
			}
		}
		// A folder on the way came or went: begin again from the top.
		_, _ = unix.InotifyRmWatch(fd, uint32(id))
	}
}

// nearest watches the folder of path, or the closest one that exists. name is
// what matters in it.
func nearest(fd int, path string) (dir, name string, id int, err error) {
	name, dir = filepath.Base(path), filepath.Dir(path)
	for {
		id, err = unix.InotifyAddWatch(fd, dir, changes|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF)
		if err == nil {
			// It may have been made in the meantime.
			next := filepath.Join(dir, name)
			if next != path {
				if info, statErr := os.Stat(next); statErr == nil && info.IsDir() {
					name, dir = filepath.Base(path), filepath.Dir(path)
					continue
				}
			}
			return dir, name, id, nil
		}
		if !errors.Is(err, unix.ENOENT) && !errors.Is(err, unix.ENOTDIR) || dir == "/" || dir == "." {
			return dir, name, 0, os.NewSyscallError("watch "+dir, err)
		}
		name, dir = filepath.Base(dir), filepath.Dir(dir)
	}
}

// look reads events. mine: something happened to the name. again: another folder
// has to be watched from now on.
func look(raw []byte, id int32, name string, direct bool) (mine, again bool) {
	for len(raw) >= unix.SizeofInotifyEvent {
		var e unix.InotifyEvent
		e.Wd = int32(binary.NativeEndian.Uint32(raw[unsafe.Offsetof(e.Wd):]))
		e.Mask = binary.NativeEndian.Uint32(raw[unsafe.Offsetof(e.Mask):])
		size := int(binary.NativeEndian.Uint32(raw[unsafe.Offsetof(e.Len):]))
		raw = raw[unix.SizeofInotifyEvent:]
		if size > len(raw) {
			return mine, again
		}
		called := string(bytes.TrimRight(raw[:size], "\x00"))
		raw = raw[size:]
		switch {
		case e.Mask&unix.IN_Q_OVERFLOW != 0:
			mine = true
		case e.Wd != id:
		case e.Mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF|unix.IN_IGNORED) != 0:
			mine, again = true, true
		case called == name:
			mine, again = true, again || !direct
		}
	}
	return mine, again
}
