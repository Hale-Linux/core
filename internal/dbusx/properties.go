// Package dbusx has the few things about D-Bus that the library leaves to us.
package dbusx

import (
	"errors"
	"maps"
	"reflect"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
)

const propertiesInterface = "org.freedesktop.DBus.Properties"

// Properties is a set of read-only properties of one interface. Changes that
// belong together are announced together, so nobody sees half of them.
type Properties struct {
	conn  *dbus.Conn
	path  dbus.ObjectPath
	iface string

	mu     sync.Mutex
	values map[string]dbus.Variant
}

// ExportProperties puts the first values on the bus.
func ExportProperties(conn *dbus.Conn, path dbus.ObjectPath, iface string, values map[string]any) (*Properties, error) {
	p := &Properties{conn: conn, path: path, iface: iface, values: make(map[string]dbus.Variant, len(values))}
	for name, v := range values {
		p.values[name] = dbus.MakeVariant(v)
	}
	return p, conn.Export(p, path, propertiesInterface)
}

// Update stores new values and announces those that really changed.
func (p *Properties) Update(values map[string]any) error {
	p.mu.Lock()
	changed := map[string]dbus.Variant{}
	for name, v := range values {
		next := dbus.MakeVariant(v)
		if old, ok := p.values[name]; ok && reflect.DeepEqual(old.Value(), next.Value()) {
			continue
		}
		p.values[name] = next
		changed[name] = next
	}
	p.mu.Unlock()
	if len(changed) == 0 {
		return nil
	}
	return p.conn.Emit(p.path, propertiesInterface+".PropertiesChanged", p.iface, changed, []string{})
}

// Get is org.freedesktop.DBus.Properties.Get.
func (p *Properties) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.values[name]
	if !ok || (iface != "" && iface != p.iface) {
		return dbus.Variant{}, Error("org.freedesktop.DBus.Error.UnknownProperty", "no such property")
	}
	return v, nil
}

// GetAll is org.freedesktop.DBus.Properties.GetAll.
func (p *Properties) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	if iface != "" && iface != p.iface {
		return map[string]dbus.Variant{}, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.values), nil
}

// Set is org.freedesktop.DBus.Properties.Set; everything here is read-only.
func (p *Properties) Set(string, string, dbus.Variant) *dbus.Error {
	return Error("org.freedesktop.DBus.Error.PropertyReadOnly", "read-only property")
}

// Error makes a D-Bus error with a name and a sentence.
func Error(name, message string) *dbus.Error {
	return dbus.NewError(name, []any{message})
}

const propertiesXML = `<interface name="org.freedesktop.DBus.Properties">` +
	`<method name="Get"><arg name="interface" direction="in" type="s"/><arg name="property" direction="in" type="s"/><arg name="value" direction="out" type="v"/></method>` +
	`<method name="GetAll"><arg name="interface" direction="in" type="s"/><arg name="properties" direction="out" type="a{sv}"/></method>` +
	`<method name="Set"><arg name="interface" direction="in" type="s"/><arg name="property" direction="in" type="s"/><arg name="value" direction="in" type="v"/></method>` +
	`<signal name="PropertiesChanged"><arg name="interface" type="s"/><arg name="changed" type="a{sv}"/><arg name="invalidated" type="as"/></signal></interface>`

// ExportIntrospection publishes the description of an object. document is the
// interface file that is also installed for others; the interfaces every object
// has are added to it.
func ExportIntrospection(conn *dbus.Conn, path dbus.ObjectPath, document string) error {
	body, end := strings.TrimSpace(document), "</node>"
	if !strings.HasSuffix(body, end) {
		return errors.New("the description is not a <node>")
	}
	standard := introspect.IntrospectDataString
	if strings.Contains(document, "<property ") {
		standard += propertiesXML
	}
	return conn.Export(introspect.Introspectable(strings.TrimSuffix(body, end)+standard+end), path, "org.freedesktop.DBus.Introspectable")
}
