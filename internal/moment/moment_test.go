package moment

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"

	"github.com/Hale-Linux/core/internal/bustest"
)

func TestWait(t *testing.T) {
	bus := bustest.New(t)
	me := bus.Connect()
	if online, costly := Network(t.Context(), me); !online || costly {
		t.Error("without NetworkManager trying is the way to find out")
	}
	nm := bus.Own(nmName)
	props, err := prop.Export(nm, nmPath, prop.Map{nmName: {
		"State":   {Value: uint32(20), Emit: prop.EmitTrue},
		"Metered": {Value: uint32(3), Emit: prop.EmitTrue},
	}})
	if err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := Wait(short, me); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("offline: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- Wait(t.Context(), me) }()
	set := func(name string, v uint32) {
		t.Helper()
		if err := props.Set(nmName, name, dbus.MakeVariant(v)); err == nil {
			t.Fatal("others can change it")
		}
		props.SetMust(nmName, name, v)
	}
	time.Sleep(50 * time.Millisecond)
	set("State", connected)
	select {
	case err := <-done:
		t.Fatalf("it did not wait for a connection without costs: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	set("Metered", 4)
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("it is still waiting")
	}
}

func TestLowBattery(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string
		low   bool
	}{
		"desktop":   {nil, false},
		"on power":  {map[string]string{"BAT0/type": "Battery", "BAT0/status": "Charging", "BAT0/capacity": "9"}, false},
		"full":      {map[string]string{"BAT0/type": "Battery", "BAT0/status": "Discharging", "BAT0/capacity": "80"}, false},
		"low":       {map[string]string{"AC/type": "Mains", "BAT0/type": "Battery", "BAT0/status": "Discharging", "BAT0/capacity": "30"}, true},
		"low mouse": {map[string]string{"hid/type": "Battery", "hid/scope": "Device", "hid/status": "Discharging", "hid/capacity": "3"}, false},
	} {
		root := t.TempDir()
		for file, content := range c.files {
			file = filepath.Join(root, "sys/class/power_supply", file)
			if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte(content+"\n"), 0o644)); err != nil {
				t.Fatal(err)
			}
		}
		if got := LowBattery(root); got != c.low {
			t.Errorf("%s: %v", name, got)
		}
	}
}
