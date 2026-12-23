// Package moment finds out whether now is a good moment for a big download that
// nobody is waiting for: the internet is there, it does not cost by the byte, and
// the battery is not about to run out.
package moment

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/godbus/dbus/v5"
)

const (
	nmName    = "org.freedesktop.NetworkManager"
	nmPath    = dbus.ObjectPath("/org/freedesktop/NetworkManager")
	connected = 70 // NM_STATE_CONNECTED_GLOBAL
)

// Network reports whether the internet can be reached and whether it costs by the
// byte. Without NetworkManager nobody knows, and trying is the way to find out.
func Network(ctx context.Context, conn *dbus.Conn) (online, costly bool) {
	var p map[string]dbus.Variant
	if err := conn.Object(nmName, nmPath).CallWithContext(ctx, "org.freedesktop.DBus.Properties.GetAll", dbus.FlagNoAutoStart, nmName).Store(&p); err != nil {
		return true, false
	}
	state, _ := p["State"].Value().(uint32)
	metered, _ := p["Metered"].Value().(uint32)
	return state == connected, metered == 1 || metered == 3 // yes, or probably
}

// Wait returns once the internet can be reached without cost by the byte.
func Wait(ctx context.Context, conn *dbus.Conn) error {
	news := make(chan *dbus.Signal, 16)
	conn.Signal(news)
	defer conn.RemoveSignal(news)
	rules := [][]dbus.MatchOption{
		{dbus.WithMatchObjectPath(nmPath), dbus.WithMatchInterface("org.freedesktop.DBus.Properties"), dbus.WithMatchMember("PropertiesChanged")},
		{dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, nmName)},
	}
	for _, r := range rules {
		if err := conn.AddMatchSignalContext(ctx, r...); err != nil {
			return err
		}
		defer func() { _ = conn.RemoveMatchSignal(r...) }()
	}
	for {
		if online, costly := Network(ctx, conn); online && !costly {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-conn.Context().Done():
			return conn.Context().Err()
		case <-news:
		}
	}
}

// LowBattery reports whether the computer runs on a battery that is less than
// half full.
func LowBattery(root string) bool {
	supplies, err := filepath.Glob(filepath.Join(root, "sys/class/power_supply/*"))
	if err != nil {
		return false
	}
	for _, dir := range supplies {
		get := func(name string) string {
			raw, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				return ""
			}
			return strings.TrimSpace(string(raw))
		}
		// Mice and headphones have batteries as well; those say so.
		if get("type") != "Battery" || get("scope") == "Device" || get("status") != "Discharging" {
			continue
		}
		if level, err := strconv.Atoi(get("capacity")); err == nil && level < 50 {
			return true
		}
	}
	return false
}
