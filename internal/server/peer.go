// Package server is how others reach haled: a socket for requests, a socket for
// the approval screen, and an object on the system bus.
package server

import (
	"errors"
	"net"
	"syscall"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/origin"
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

// errAround is for a command that the assistant, or another one that it runs, has
// started. What those want goes through the tools of Memo, where the person sees it.
var errAround = errors.New("a command of the assistant cannot ask the system itself; use the tools of Memo")

// callerOf names a caller. Only the uid gives a right to anything, and a command of
// the assistant gets none. The name of the
// program is for the eyes of the person, who sees what is asked for as well.
func callerOf(uid uint32, pid int32) engine.Caller {
	if uid == 0 {
		return engine.Caller{Actor: api.ActorSystem, Asker: api.Asker{Who: "Hale", Known: true}}
	}
	a := origin.Here.Asker(uid, pid)
	by := engine.Caller{UID: uid, Actor: api.ActorUser, Direct: a.Direct, Around: a.Around, Asker: api.Asker{Who: a.Name.In(text.EnvLang()), Known: a.Known, Path: a.Path}}
	if a.Memo { // and every app that it has opened
		by.Actor = api.ActorMemo
	}
	return by
}
