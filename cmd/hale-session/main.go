// hale-session runs once per logged-in person and is the only thing the desktop
// talks to.
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/session"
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
	bus := session.NewBus(conn, lang, log)
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGTERM, syscall.SIGINT)

	if demo == "" {
		return fmt.Errorf("only --demo works so far")
	}
	script, err := session.LoadScript(demo)
	if err != nil {
		return err
	}
	d := session.NewDemo(script, lang, speed, at, bus)
	if err := bus.Serve(d); err != nil {
		return err
	}
	d.Run()
	select {
	case <-quit:
	case <-conn.Context().Done():
		return fmt.Errorf("the session bus went away")
	}
	return nil
}
