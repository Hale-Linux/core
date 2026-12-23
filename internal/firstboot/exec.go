package firstboot

import (
	"bytes"
	"context"
	"log/slog"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	btrfsMagic = 0x9123683e
	keepOutput = 64 << 10
)

// Here returns the setup of this computer.
func Here(log *slog.Logger) *Setup {
	s := &Setup{Root: "/", Log: log, Sync: unix.Sync,
		Rename: func(name string) error { return unix.Sethostname([]byte(name)) },
		Btrfs: func(dir string) bool {
			var fs unix.Statfs_t
			return unix.Statfs(dir, &fs) == nil && uint32(fs.Type) == btrfsMagic
		}}
	s.Run = s.exec
	return s
}

// exec runs a program as root or as the person, without a shell and with an
// environment of its own.
func (s *Setup) exec(ctx context.Context, c Command) (string, error) {
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Dir, cmd.Env = "/", []string{"PATH=/usr/bin", "LANG=C.UTF-8"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if a := c.As; a != nil {
		cmd.Dir = a.Home
		cmd.Env = append([]string{"PATH=/usr/bin", "HOME=" + a.Home, "USER=" + a.Name, "LOGNAME=" + a.Name, "SHELL=" + a.Shell},
			environment(s.plan.Language, s.plan.Locale)...)
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: a.UID, Gid: a.GID, Groups: s.groups(a)}
	}
	if c.Input != "" {
		cmd.Stdin = strings.NewReader(c.Input)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if n := out.Len(); n > keepOutput {
		out.Next(n - keepOutput)
	}
	return out.String(), err
}

// groups returns every group the person is in, for programs that run as them.
func (s *Setup) groups(a *Account) []uint32 {
	list := []uint32{a.GID}
	_ = s.fields("etc/group", func(f []string) {
		if len(f) < 4 || !slices.Contains(strings.Split(f[3], ","), a.Name) {
			return
		}
		if gid, err := strconv.ParseUint(f[2], 10, 32); err == nil && !slices.Contains(list, uint32(gid)) {
			list = append(list, uint32(gid))
		}
	})
	return list
}
