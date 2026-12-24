// Package bustest starts a message bus of its own for a test.
package bustest

import (
	"bufio"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
)

const config = `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig><listen>unix:dir=DIR</listen><auth>EXTERNAL</auth>
<policy context="default"><allow user="*"/><allow own="*"/><allow send_type="method_call"/><allow send_type="signal"/>
<allow send_requested_reply="true" send_type="method_return"/><allow send_requested_reply="true" send_type="error"/>
<allow receive_type="method_call"/><allow receive_type="method_return"/><allow receive_type="error"/><allow receive_type="signal"/></policy>
</busconfig>`

// Bus is a private message bus. It ends with the test.
type Bus struct {
	t       *testing.T
	Address string
}

// New starts a bus, or skips the test where there is no dbus-daemon.
func New(t *testing.T) *Bus {
	t.Helper()
	program, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("there is no dbus-daemon here")
	}
	// The path of a socket may not be long, and that of t.TempDir can be.
	dir, err := os.MkdirTemp("", "bus")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "bus.conf")
	if err := os.WriteFile(file, []byte(strings.Replace(config, "DIR", dir, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program, "--config-file="+file, "--print-address=1", "--nofork", "--nopidfile")
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	address, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return &Bus{t: t, Address: strings.TrimSpace(address)}
}

// Connect returns a new connection that ends with the test.
func (b *Bus) Connect() *dbus.Conn {
	b.t.Helper()
	conn, err := dbus.Connect(b.Address)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { conn.Close() })
	return conn
}

// Own connects and takes names.
func (b *Bus) Own(names ...string) *dbus.Conn {
	b.t.Helper()
	conn := b.Connect()
	for _, name := range names {
		if reply, err := conn.RequestName(name, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
			b.t.Fatalf("cannot own %s: %v, %v", name, reply, err)
		}
	}
	return conn
}

// Conforms checks that an object has exactly the methods its description in XML
// promises, with the same arguments.
func Conforms(t *testing.T, description, iface string, object any) {
	t.Helper()
	var node introspect.Node
	if err := xml.Unmarshal([]byte(description), &node); err != nil {
		t.Fatal(err)
	}
	write := func(methods []introspect.Method) string {
		var lines []string
		for _, m := range methods {
			in, out := "", ""
			for _, a := range m.Args {
				if a.Direction == "out" {
					out += a.Type
				} else {
					in += a.Type
				}
			}
			lines = append(lines, m.Name+"("+in+") → "+out)
		}
		slices.Sort(lines)
		return strings.Join(lines, "\n")
	}
	for _, i := range node.Interfaces {
		if i.Name == iface {
			if promised, have := write(i.Methods), write(introspect.Methods(object)); promised != have {
				t.Errorf("%s promises\n%s\nbut there is\n%s", iface, promised, have)
			}
			return
		}
	}
	t.Errorf("%s is not described", iface)
}

// Describes checks that an object on the bus says what it can do, the way every
// tool and toolkit can read it.
func Describes(t *testing.T, object dbus.BusObject, iface string, properties bool) {
	t.Helper()
	node, err := introspect.Call(object)
	if err != nil {
		t.Fatal(err)
	}
	has := func(name string) bool {
		return slices.ContainsFunc(node.Interfaces, func(i introspect.Interface) bool { return i.Name == name })
	}
	if !has(iface) || !has("org.freedesktop.DBus.Introspectable") || has("org.freedesktop.DBus.Properties") != properties {
		t.Errorf("it describes %d interfaces: %+v", len(node.Interfaces), node.Interfaces)
	}
}
