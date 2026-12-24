// Command hale shows what Hale does and has done on this computer, asks the
// assistant and takes things back.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"

	"github.com/Hale-Linux/core/internal/cli"
	"github.com/Hale-Linux/core/internal/moment"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/text"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	release, err := os.ReadFile("/etc/os-release")
	if err != nil {
		release = nil
	}
	app := cli.App{Out: os.Stdout, Err: os.Stderr, In: os.Stdin, Lang: text.EnvLang(), Release: string(release),
		Terminal: terminal(os.Stdout) && os.Getenv("NO_COLOR") == "", Talks: terminal(os.Stdin) && terminal(os.Stdout),
		System: func() (cli.System, error) {
			conn, err := dbus.ConnectSystemBus()
			if err != nil {
				return nil, system.ErrMissing
			}
			return system.New(conn), nil
		},
		Session: func() (cli.Session, error) {
			conn, err := dbus.ConnectSessionBus()
			if err != nil {
				return nil, system.ErrMissing
			}
			return cli.Desktop{Conn: conn}, nil
		}, NotNow: notNow}
	code := app.Run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

// notNow says why the system is not updated on its own at the moment, and whether it
// may look for a new version all the same. That takes some fifty kilobytes. Somebody
// who only has the connection of a phone would otherwise never hear of one.
func notNow(ctx context.Context) (why string, look bool) {
	rules, problem, err := policy.Load("/usr/share/hale/policy.json", "/etc/hale/policy.json")
	switch {
	case err != nil:
		return err.Error(), false
	case problem != nil:
		return problem.Error(), false
	case rules.Updates != "auto":
		return "updates are only made when somebody asks for them", false
	}
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return err.Error(), false
	}
	switch online, costly := moment.Network(ctx, conn); {
	case !online:
		return "no internet", false
	case costly:
		return "the internet connection costs by the byte", true
	case moment.LowBattery("/"):
		return "the battery is low", true
	}
	return "", true
}

func terminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}
