// hale-session runs once per logged-in person and is the only thing the desktop
// talks to.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/notify"
	"github.com/Hale-Linux/core/internal/session"
	systembus "github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/text"
)

func main() {
	demo := flag.String("demo", "", "play the scenario in this file instead of using the assistant")
	lang := flag.String("lang", text.EnvLang(), "language of the sentences: tr or en")
	speed := flag.Float64("speed", 1, "with --demo: how fast time passes")
	at := flag.String("at", "", "with --demo: jump to this mark of the scenario and stay there")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: dropTime}))
	if err := run(log, *demo, *lang, *speed, *at); err != nil {
		fmt.Fprintln(os.Stderr, "hale-session:", err)
		os.Exit(1)
	}
}

// dropTime leaves the time to the system log, which writes its own.
func dropTime(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		return slog.Attr{}
	}
	return a
}

func run(log *slog.Logger, demo, lang string, speed float64, at string) error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return fmt.Errorf("connect to the session bus: %w", err)
	}
	defer conn.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	bus := session.NewBus(conn, lang, log)
	if demo != "" {
		script, err := session.LoadScript(demo)
		if err != nil {
			return err
		}
		d := session.NewDemo(script, lang, speed, at, bus)
		if err := bus.Serve(d); err != nil {
			return err
		}
		d.Run()
		return wait(ctx, conn)
	}

	// This service waits all day: small matters, not fast.
	runtime.GOMAXPROCS(2)
	debug.SetGCPercent(50)
	syscall.Umask(0o077)
	system, err := dbus.ConnectSystemBus()
	if err != nil {
		return fmt.Errorf("connect to the system bus: %w", err)
	}
	defer system.Close()
	parts, err := here(conn, system, lang, log)
	if err != nil {
		return err
	}
	defer parts.Diary.Close()
	parts.Out = bus
	l := session.NewLive(ctx, parts)
	if err := bus.Serve(l); err != nil {
		return err
	}
	ended := make(chan struct{})
	go func() {
		l.Run()
		close(ended)
	}()
	err = wait(ctx, conn, system)
	stop()
	<-ended
	return err
}

// wait returns when the service is told to end, or with an error when it lost a bus.
func wait(ctx context.Context, buses ...*dbus.Conn) error {
	lost := make(chan struct{}, len(buses))
	for _, b := range buses {
		context.AfterFunc(b.Context(), func() { lost <- struct{}{} })
	}
	select {
	case <-ctx.Done():
		return nil
	case <-lost:
		return errors.New("a message bus went away")
	}
}

// booted is when the computer started, by the clock of now: it can be set right after
// the start.
func booted() time.Time {
	var now syscall.Sysinfo_t
	if err := syscall.Sysinfo(&now); err != nil {
		return time.Time{}
	}
	return time.Now().Add(-time.Duration(now.Uptime) * time.Second)
}

// here finds everything the service works with in this session.
func here(bus, system *dbus.Conn, lang string, log *slog.Logger) (p session.Parts, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return p, err
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(dir) {
		return p, errors.New("XDG_RUNTIME_DIR is not set, so this is not a session")
	}
	names, err := session.ReadNames("/usr/share/hale/session.json")
	if err != nil {
		log.Error("the looks for night and day are not known", "error", err)
	}
	state := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(state) {
		state = filepath.Join(home, ".local", "state")
	}
	state = filepath.Join(state, "hale")
	config := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(home, ".config")
	}
	const enough = 512 << 10 // of requests in one file, three are kept
	diary, err := journal.Open(filepath.Join(state, "requests"), enough)
	if err != nil {
		// A full disk is no reason to be without the assistant.
		log.Error("requests are only remembered until the end of this session", "error", err)
		if diary, err = journal.Open(filepath.Join(dir, "hale", "requests"), enough); err != nil {
			return p, err
		}
	}
	if _, err := diary.Settle(); err != nil {
		log.Error("requests that were cut short stay open in the flow", "error", err)
	}
	return session.Parts{
		Lang: lang, UID: uint32(os.Getuid()), Log: log, Now: time.Now, Pace: session.Normal,
		Place:   session.Here(bus, dir, home, state),
		System:  systembus.New(system),
		Diary:   diary,
		Looks:   &session.Looks{Files: session.Settings(home, os.Getenv), Names: names, Run: session.Outside, Now: time.Now},
		State:   state,
		Booted:  booted,
		Copies:  filepath.Join(dir, "hale", "pictures"),
		Design:  filepath.Join(config, "hale", "look.json"),
		Notices: notify.New(bus, notify.Sender{Name: "Memo", Entry: "com.memo.memo_flutter"}),
		Center:  session.Center,
		Restart: func(ctx context.Context) error { return session.Restart(ctx, bus) },
	}, nil
}
