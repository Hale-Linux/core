// Package notify shows messages on the desktop and hears what a person does with
// them, as in the notification specification of freedesktop.org.
package notify

import (
	"context"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/text"
)

const (
	name = "org.freedesktop.Notifications"
	path = dbus.ObjectPath("/org/freedesktop/Notifications")
	// Default is the action of a click on the message itself.
	Default = "default"
)

// Longest texts: more does not fit on a message.
const (
	maxTitle = 120
	maxText  = 300
)

// Action is something a person can choose on a message.
type Action struct{ Key, Label string }

// Sender is a program in whose name a message appears: what people call it, and its
// desktop file without the ending, which lends the message its icon and settings.
type Sender struct{ Name, Entry string }

// Message is what appears.
type Message struct {
	From        Sender // instead of the client's own name
	Title, Text string // plain text
	Actions     []Action
	Stay        bool   // until somebody closes it or it is taken away
	Replaces    uint32 // a message that is still there
}

// Client shows messages under one name.
type Client struct {
	conn *dbus.Conn
	self Sender

	// showing is held until the desktop has given a message its number, which can
	// take long while it starts. A choice may be heard of before that.
	showing sync.Mutex

	mu      sync.Mutex
	hears   bool
	waiting map[uint32]func(action, token string)
	tokens  map[uint32]string
}

// New returns a client. Its messages are from self unless they say otherwise.
func New(conn *dbus.Conn, self Sender) *Client {
	return &Client{conn: conn, self: self, waiting: map[uint32]func(action, token string){}, tokens: map[uint32]string{}}
}

// Show puts a message on the desktop. chosen is called with the key of the action
// a person chooses, at most once, and a token with which a window may come to the
// front, if the desktop gives one.
func (c *Client) Show(ctx context.Context, m Message, chosen func(action, token string)) (uint32, error) {
	c.showing.Lock()
	defer c.showing.Unlock()
	if err := c.listen(ctx); err != nil {
		return 0, err
	}
	actions := []string{}
	for _, a := range m.Actions {
		actions = append(actions, a.Key, a.Label)
	}
	from := m.From
	if from == (Sender{}) {
		from = c.self
	}
	limit := int32(-1) // as long as the desktop thinks right
	hints := map[string]dbus.Variant{"desktop-entry": dbus.MakeVariant(from.Entry)}
	if m.Stay {
		limit = 0
		hints["resident"] = dbus.MakeVariant(false)
	}
	var id uint32
	err := c.conn.Object(name, path).CallWithContext(ctx, name+".Notify", 0, from.Name, m.Replaces, "",
		text.Clean(m.Title, maxTitle), plain(text.Clean(m.Text, maxText)), actions, hints, limit).Store(&id)
	if err != nil {
		return 0, err
	}
	if len(m.Actions) > 0 && chosen != nil {
		c.mu.Lock()
		c.waiting[id] = chosen
		c.mu.Unlock()
	}
	return id, nil
}

// plain keeps text from being read as markup.
func plain(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// Close takes a message with actions away, unless it is gone already.
func (c *Client) Close(ctx context.Context, id uint32) error {
	c.mu.Lock()
	there := c.waiting[id] != nil
	delete(c.waiting, id)
	c.mu.Unlock()
	if !there {
		return nil
	}
	return c.conn.Object(name, path).CallWithContext(ctx, name+".CloseNotification", dbus.FlagNoAutoStart, id).Err
}

// ours tells whether a message is one of these. The answer waits for a message
// that is just being shown.
func (c *Client) ours(id uint32) bool {
	known := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.waiting[id] != nil
	}
	if known() {
		return true
	}
	c.showing.Lock()
	defer c.showing.Unlock()
	return known()
}

// fromDesktop tells whether a signal is from the program that shows the messages.
// Any other one could send the same signal straight to this connection.
func (c *Client) fromDesktop(sender string) bool {
	var desktop string
	err := c.conn.BusObject().Call("org.freedesktop.DBus.GetNameOwner", 0, name).Store(&desktop)
	return err == nil && sender == desktop
}

// listen begins to hear about messages when the first one is shown.
func (c *Client) listen(ctx context.Context) error {
	if c.hears {
		return nil
	}
	for _, rule := range [][]dbus.MatchOption{
		{dbus.WithMatchSender(name), dbus.WithMatchInterface(name), dbus.WithMatchObjectPath(path)},
		{dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, name)},
	} {
		if err := c.conn.AddMatchSignalContext(ctx, rule...); err != nil {
			return err
		}
	}
	c.hears = true
	signals := make(chan *dbus.Signal, 16)
	c.conn.Signal(signals)
	go func() {
		for s := range signals {
			c.hear(s)
		}
	}()
	return nil
}

func (c *Client) hear(s *dbus.Signal) {
	if s.Sender == "org.freedesktop.DBus" && s.Name == "org.freedesktop.DBus.NameOwnerChanged" && len(s.Body) > 1 && s.Body[0] == name && s.Body[1] != "" {
		// The desktop has ended, and the next one gives these numbers to other messages.
		c.mu.Lock()
		clear(c.waiting)
		clear(c.tokens)
		c.mu.Unlock()
		return
	}
	if s.Path != path || len(s.Body) < 2 {
		return
	}
	id, ok := s.Body[0].(uint32)
	if !ok || !c.ours(id) || !c.fromDesktop(s.Sender) {
		return
	}
	said, _ := s.Body[1].(string)
	switch s.Name {
	case name + ".ActivationToken": // comes just before the choice
		c.mu.Lock()
		c.tokens[id] = said
		c.mu.Unlock()
	case name + ".ActionInvoked":
		c.chosen(id, said)
	case name + ".NotificationClosed":
		c.mu.Lock()
		delete(c.waiting, id)
		delete(c.tokens, id)
		c.mu.Unlock()
	}
}

func (c *Client) chosen(id uint32, key string) {
	c.mu.Lock()
	do, token := c.waiting[id], c.tokens[id]
	delete(c.waiting, id)
	delete(c.tokens, id)
	c.mu.Unlock()
	if do != nil {
		go do(key, token)
	}
}
