// Command hale-firstboot finishes the installation when the computer starts for
// the first time. "hale-firstboot apps" installs, later and in the background,
// the applications that the installer could not get.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/firstboot"
	"github.com/Hale-Linux/core/internal/moment"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/version"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: withoutTime}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	syscall.Umask(0o022)
	var err error
	switch args := os.Args[1:]; {
	case len(args) == 0:
		err = firstboot.Here(log).Do(ctx)
	case len(args) == 1 && args[0] == "apps":
		err = apps(ctx, log)
	case len(args) == 1 && args[0] == "--version":
		fmt.Println("hale-firstboot", version.Version)
	default:
		err = errors.New("usage: hale-firstboot [apps]")
	}
	if err != nil && ctx.Err() == nil {
		log.Error("it did not work", "error", err)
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

// apps asks haled for one application after the other, so that the person sees
// them among everything else that is done on the computer.
func apps(ctx context.Context, log *slog.Logger) error {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	haled := system.New(conn)
	later := firstboot.Later{File: "/" + firstboot.AppsFile, Log: log,
		Online: func(ctx context.Context) error { return moment.Wait(ctx, conn) },
		Install: func(ctx context.Context, app string) error {
			e, err := haled.Finish(ctx, api.Request{Tool: "sys_package_env", Action: "flatpak_install", Args: map[string]string{"app_id": app}})
			switch {
			case err != nil:
				return err
			case e.State == api.StateRefused:
				return firstboot.ErrNever
			case e.State != api.StateDone:
				return errors.New(e.Detail.EN)
			}
			return nil
		},
		Pauses: []time.Duration{time.Minute, 5 * time.Minute, 20 * time.Minute, time.Hour}}
	return later.Do(ctx)
}
