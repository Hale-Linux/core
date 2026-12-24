package computer

import (
	"bufio"
	"errors"
	"os"
	"sync/atomic"
	"syscall"
	"time"
)

// handed is the number of the descriptor systemd gives to a program that gets one.
const handed = "3"

// ownedByInit is the label of files that systemd may read and write.
const ownedByInit = "system_u:object_r:init_var_run_t:s0\x00"

// pipe is where a program tells how far it is. It has a name, so that systemd can
// open it: a program such as bootc only gets the rights it needs when systemd
// starts it itself, and systemd-run hands over nothing but input and output.
type pipe struct {
	file  *os.File
	heard atomic.Bool
	ended chan struct{}
}

// listen makes the pipe and calls line for everything that is written to it. It
// never stops reading before close: a program that finds the pipe full waits.
func listen(name string, line func(string)) (*pipe, error) {
	_ = os.Remove(name) // a crash may have left one behind
	if err := syscall.Mkfifo(name, 0o600); err != nil {
		return nil, err
	}
	// Without this label SELinux does not let systemd open it. Where there is no
	// SELinux there is nothing to set.
	_ = syscall.Setxattr(name, "security.selinux", []byte(ownedByInit), 0)
	// Open for both sides it is there at once and does not end before it is closed.
	f, err := os.OpenFile(name, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.Join(err, os.Remove(name))
	}
	p := &pipe{file: f, ended: make(chan struct{})}
	go p.read(line)
	return p, nil
}

func (p *pipe) read(line func(string)) {
	defer close(p.ended)
	r := bufio.NewReaderSize(p.file, 64<<10)
	long := false
	for {
		part, err := r.ReadSlice('\n')
		if len(part) > 0 {
			p.heard.Store(true)
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			long = true
		case err != nil:
			return
		case long: // the end of a line that nobody can want
			long = false
		default:
			line(string(part))
		}
	}
}

// close reads what is left, takes the pipe away and reports whether there was
// anything at all.
func (p *pipe) close() bool {
	_ = p.file.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	<-p.ended
	_, _ = p.file.Close(), os.Remove(p.file.Name())
	return p.heard.Load()
}
