package carry

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// Only this program may write to the disk that is read-only for everybody else,
// and only the one flag changes for it. That takes a small world of its own, where
// a person without rights is root; some computers do not allow that.
func TestWritable(t *testing.T) {
	const world = "HALE_TEST_WORLD"
	if dir := os.Getenv(world); dir != "" {
		writeInWorld(t, dir)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWritable$")
	cmd.Env = append(os.Environ(), world+"="+t.TempDir())
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{HostID: os.Getuid(), Size: 1}}, GidMappings: []syscall.SysProcIDMap{{HostID: os.Getgid(), Size: 1}}}
	var said strings.Builder
	cmd.Stdout, cmd.Stderr = &said, &said
	if err := cmd.Start(); err != nil {
		t.Skip("no world of its own here: ", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Errorf("%v\n%s", err, said.String())
	}
}

func writeInWorld(t *testing.T, dir string) {
	disk := filepath.Join(dir, "sysroot")
	if err := os.Mkdir(disk, 0o755); err != nil {
		t.Fatal(err)
	}
	const others = unix.MS_NODEV | unix.MS_NOATIME
	if err := unix.Mount("none", disk, "tmpfs", others, ""); err != nil {
		t.Skip("no disk of its own here: ", err)
	}
	if err := unix.Mount("", disk, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|others, ""); err != nil {
		t.Fatal(err)
	}
	write := func() error { return os.WriteFile(filepath.Join(disk, "x"), nil, 0o644) }
	if write() == nil {
		t.Fatal("the disk is not read-only")
	}
	ended := make(chan struct{})
	go func() { // Writable keeps the thread that it changes
		defer close(ended)
		if err := Writable(dir); err != nil {
			t.Error(err)
			return
		}
		if err := write(); err != nil {
			t.Error(err)
		}
		var s unix.Statfs_t
		if err := unix.Statfs(disk, &s); err != nil || s.Flags&unix.ST_NODEV == 0 || s.Flags&unix.ST_NOATIME == 0 {
			t.Errorf("other flags changed, too: %#x, %v", s.Flags, err)
		}
	}()
	<-ended
	if write() == nil {
		t.Error("now everybody may write")
	}
}
