package computer

import (
	"context"
	"errors"
	"strings"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/action"
)

const (
	firewallName = "org.fedoraproject.FirewallD1"
	firewallPath = dbus.ObjectPath("/org/fedoraproject/FirewallD1")
	powerName    = "org.freedesktop.UPower.PowerProfiles"
	powerPath    = dbus.ObjectPath("/org/freedesktop/UPower/PowerProfiles")
)

// Firewall is firewalld, asked over the system bus. It is never started from
// here: somebody who turned it off gets to hear that.
type Firewall struct{ Conn *dbus.Conn }

func (f *Firewall) call(ctx context.Context, path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	return f.Conn.Object(firewallName, path).CallWithContext(ctx, firewallName+method, dbus.FlagNoAutoStart, args...)
}

// Zone implements action.Firewall.
func (f *Firewall) Zone(ctx context.Context) (action.Zone, error) {
	var z action.Zone
	if err := f.call(ctx, firewallPath, ".getDefaultZone").Store(&z.Name); err != nil {
		return z, err
	}
	var ports [][]string
	if err := f.call(ctx, firewallPath, ".zone.getPorts", z.Name).Store(&ports); err != nil {
		return z, err
	}
	for _, p := range ports {
		if len(p) >= 2 {
			z.Ports = append(z.Ports, p[0]+"/"+p[1])
		}
	}
	err := f.call(ctx, firewallPath, ".zone.getServices", z.Name).Store(&z.Services)
	return z, err
}

// Port implements action.Firewall. The rules in force and those for the next
// start are two different things to firewalld; both have to change or none.
func (f *Firewall) Port(ctx context.Context, zone, port, proto string, open bool) error {
	now := func(ctx context.Context, open bool) error {
		var applied string
		if open {
			return settled(f.call(ctx, firewallPath, ".zone.addPort", zone, port, proto, int32(0)).Store(&applied))
		}
		return settled(f.call(ctx, firewallPath, ".zone.removePort", zone, port, proto).Store(&applied))
	}
	if err := now(ctx, open); err != nil {
		return err
	}
	later := func() error {
		var path dbus.ObjectPath
		if err := f.call(ctx, firewallPath+"/config", ".config.getZoneByName", zone).Store(&path); err != nil {
			return err
		}
		if open {
			return settled(f.call(ctx, path, ".config.zone.addPort", port, proto).Err)
		}
		return settled(f.call(ctx, path, ".config.zone.removePort", port, proto).Err)
	}
	if err := later(); err != nil {
		return errors.Join(err, now(context.WithoutCancel(ctx), !open))
	}
	return nil
}

// settled takes away the errors which only say that it is already so.
func settled(err error) error {
	if err != nil && (strings.Contains(err.Error(), "ALREADY_ENABLED") || strings.Contains(err.Error(), "NOT_ENABLED")) {
		return nil
	}
	return err
}

// Power chooses the power profile of the computer.
type Power struct{ Conn *dbus.Conn }

func (p *Power) object() dbus.BusObject { return p.Conn.Object(powerName, powerPath) }

// Profile implements action.Power.
func (p *Power) Profile(ctx context.Context) (string, []string, error) {
	var all map[string]dbus.Variant
	if err := p.object().CallWithContext(ctx, getAll, 0, powerName).Store(&all); err != nil {
		return "", nil, err
	}
	var choices []string
	profiles, _ := all["Profiles"].Value().([]map[string]dbus.Variant)
	for _, one := range profiles {
		if name := str(one["Profile"]); name != "" {
			choices = append(choices, name)
		}
	}
	return str(all["ActiveProfile"]), choices, nil
}

// SetProfile implements action.Power.
func (p *Power) SetProfile(ctx context.Context, name string) error {
	return p.object().CallWithContext(ctx, "org.freedesktop.DBus.Properties.Set", 0, powerName, "ActiveProfile", dbus.MakeVariant(name)).Err
}
