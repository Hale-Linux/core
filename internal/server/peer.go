// Package server is how others reach haled: a socket for requests, a socket for
// the approval screen, and an object on the system bus.
package server

import (
	"errors"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"syscall"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/text"
)

// peer returns who is at the other end of a socket, as the kernel knows it.
func peer(c net.Conn) (*syscall.Ucred, error) {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return nil, errors.New("not a local socket")
	}
	raw, err := u.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}
	return cred, credErr
}

// callerOf names a caller. Only the uid decides about anything. The name of the
// program is for the eyes of the person, who sees what is asked for as well.
func callerOf(uid uint32, pid int32) engine.Caller {
	by := engine.Caller{UID: uid, Actor: api.ActorUser}
	exe, _ := os.Readlink("/proc/" + strconv.Itoa(int(pid)) + "/exe")
	exe = strings.TrimSuffix(exe, " (deleted)")
	switch {
	case uid == 0:
		by.Actor, by.Who = api.ActorSystem, "Hale"
	case strings.HasPrefix(exe, "/usr/lib/memo/"):
		by.Actor, by.Who = api.ActorMemo, "Memo"
	case exe == "/usr/bin/hale":
		by.Who, by.Direct = "Terminal (hale)", true
	case exe == "/usr/libexec/hale/hale-session":
		by.Who, by.Direct = "Hale", true
	case exe == "":
		by.Who = "?"
	default:
		by.Who = text.Clean(path.Base(exe), 40)
	}
	return by
}
