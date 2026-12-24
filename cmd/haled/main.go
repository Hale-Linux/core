// Command haled carries out typed actions on this computer, asks the person
// where that is needed, writes down what happened and can take it back.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/carry"
	"github.com/Hale-Linux/core/internal/computer"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/restore"
	"github.com/Hale-Linux/core/internal/sd"
	"github.com/Hale-Linux/core/internal/server"
	"github.com/Hale-Linux/core/internal/version"
)

const (
	shippedPolicy = "usr/share/hale/policy.json"
	localPolicy   = "etc/hale/policy.json"
	stateDir      = "var/lib/hale"
	journalLimit  = 2 << 20
	approveUnit   = "hale-approve.service"
)

func main() {
	idle := flag.Duration("idle", 3*time.Minute, "leave after this long without anything to do; 0 stays")
	root := flag.String("root", "/", "where the file system begins, for tests")
	show := flag.Bool("version", false, "print the version")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: withoutTime}))
	var err error
	switch {
	case *show:
		fmt.Println("haled", version.Version)
	case flag.Arg(0) == "restore":
		err = restoreHome(log)
	case flag.Arg(0) == "carry" && flag.NArg() <= 2:
		err = carryOver(log, *root, flag.Arg(1))
	case flag.NArg() > 0:
		err = fmt.Errorf("unknown argument %q", flag.Arg(0))
	default:
		err = serve(log, *root, *idle)
	}
	if err != nil {
		log.Error("haled ends", "error", err)
		os.Exit(1)
	}
}

// withoutTime leaves the time to the system log.
func withoutTime(groups []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey && len(groups) == 0 {
		return slog.Attr{}
	}
	return a
}

func serve(log *slog.Logger, root string, idle time.Duration) error {
	// This service waits for days and works for seconds: small matters, not fast.
	runtime.GOMAXPROCS(2)
	debug.SetGCPercent(50)
	syscall.Umask(0o077)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	sockets, err := sd.Listeners()
	if err != nil {
		return err
	}
	rules, problem, err := policy.Load(filepath.Join(root, shippedPolicy), filepath.Join(root, localPolicy))
	if err != nil {
		return err
	}
	if problem != nil {
		log.Error("the local policy is not used and the assistant is locked", "error", problem)
	}
	book, err := journal.Open(filepath.Join(root, stateDir), journalLimit)
	if err != nil {
		return err
	}
	defer book.Close()
	if n, err := book.Settle(); err != nil {
		return err
	} else if n > 0 {
		log.Warn("some actions did not come to their end last time", "count", n)
	}
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return err
	}
	defer conn.Close()

	people := &computer.People{Passwd: "/etc/passwd", Group: "/etc/group"}
	units := &computer.Units{Conn: conn}
	world := &action.World{
		Policy: rules, Units: units, Firewall: &computer.Firewall{Conn: conn}, Power: &computer.Power{Conn: conn}, People: people,
		Programs: &computer.Programs{People: people, Runner: "/usr/bin/systemd-run", Control: "/usr/bin/systemctl", Bind: "haled.service", Pipes: filepath.Join(root, stateDir)},
		Root:     root, Now: time.Now, NewID: id.New, Settle: 2 * time.Second, Subvolume: computer.Subvolume,
	}
	front := server.New(log, version.Version)
	front.Engine = engine.New(world, book, &computer.Seats{Conn: conn, People: people}, front, log)
	front.Start = func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return units.Change(ctx, "start", approveUnit)
	}

	failed := make(chan error, 3)
	served := false
	for name, l := range sockets {
		served = true
		switch name {
		case "requests":
			go func() { failed <- front.ServeRequests(l) }()
		case "screens":
			go func() { failed <- front.ServeScreens(l, 0) }()
		default:
			return fmt.Errorf("systemd handed over an unknown socket %q", name)
		}
	}
	if !served {
		log.Warn("systemd handed over no sockets, only the bus is served")
	}
	if err := front.ServeBus(conn); err != nil {
		return err
	}
	watchLogins(ctx, conn, front.Engine)
	if err := sd.Notify("READY=1\nSTATUS=" + string(rules.Mode())); err != nil {
		log.Warn("cannot tell systemd that all is well", "error", err)
	}

	quiet := time.NewTicker(10 * time.Second)
	defer quiet.Stop()
	slim := false
	for {
		select {
		case <-quiet.C:
			if !front.Idle(10 * time.Second) {
				slim = false
				continue
			}
			if !slim { // give back what the last requests needed
				debug.FreeOSMemory()
				slim = true
			}
			if idle == 0 || !front.Idle(idle) {
				continue
			}
			log.Info("nothing to do, until next time")
		case <-ctx.Done():
		case err := <-failed:
			if err != nil && !errors.Is(err, net.ErrClosed) {
				return errors.Join(err, leave(front))
			}
			continue
		case <-conn.Context().Done():
			return errors.Join(errors.New("the connection to the system bus was lost"), leave(front))
		}
		// Give the name back first: whoever calls from now on starts a new one.
		_, _ = conn.ReleaseName(api.SystemName)
		return leave(front)
	}
}

func leave(front *server.Server) error {
	err := sd.Notify("STOPPING=1")
	front.Engine.Close()
	return err
}

// watchLogins withdraws the questions of people whose session ends.
func watchLogins(ctx context.Context, conn *dbus.Conn, e *engine.Engine) {
	signals := make(chan *dbus.Signal, 16)
	conn.Signal(signals)
	_ = conn.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.login1.Manager"), dbus.WithMatchMember("SessionRemoved"))
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case s, ok := <-signals:
				if !ok {
					return
				}
				if s.Name == "org.freedesktop.login1.Manager.SessionRemoved" {
					look, cancel := context.WithTimeout(ctx, 10*time.Second)
					e.Leave(look)
					cancel()
				}
			}
		}
	}()
}

// carryOver takes people and settings into another version of the system, or into
// all others when none is named.
func carryOver(log *slog.Logger, root, name string) error {
	syscall.Umask(0o077)
	if err := carry.Writable(root); err != nil {
		return err
	}
	if name != "" {
		return carry.To(root, name)
	}
	n, err := carry.Everywhere(root)
	if err == nil {
		log.Info("people and settings are the same in every version of the system", "others", n)
	}
	return err
}

// restoreHome brings a home folder back while the computer starts.
func restoreHome(log *slog.Logger) error {
	programs := &computer.Programs{People: &computer.People{}}
	btrfs := func(ctx context.Context, args ...string) error {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		_, err := programs.Run(ctx, action.Program{Look: true, Args: append([]string{"/usr/bin/btrfs"}, args...)})
		return err
	}
	order, err := restore.Read(restore.File)
	if err == nil {
		log.Info("bringing a home folder back", "home", order.Home, "from", order.From)
	}
	return restore.Run(context.Background(), restore.File, restore.Steps{
		Snapshot: func(ctx context.Context, from, to string) error {
			return btrfs(ctx, "subvolume", "snapshot", from, to)
		},
		Freeze: func(ctx context.Context, dir string) error {
			return btrfs(ctx, "property", "set", "-t", "subvol", dir, "ro", "true")
		},
		Tell: func(o restore.Order, why error) error {
			book, err := journal.Open("/"+stateDir, journalLimit)
			if err != nil {
				return err
			}
			return errors.Join(restore.Write(book, o, why), book.Close())
		},
	})
}
