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

// Message is what appears.
type Message struct {
	Title, Text string // plain text
	Actions     []Action
	Stay        bool   // until somebody closes it or it is taken away
	Replaces    uint32 // a message that is still there
}

// Client shows messages under one name.
type Client struct {
	conn       *dbus.Conn
	app, entry string

	mu      sync.Mutex
	hears   bool
	waiting map[uint32]func(action, token string)
	tokens  map[uint32]string
}

// New returns a client. app is the name on the messages, entry the program (its
// desktop file without the ending) that lends them its icon and settings.
func New(conn *dbus.Conn, app, entry string) *Client {
	return &Client{conn: conn, app: app, entry: entry, waiting: map[uint32]func(action, token string){}, tokens: map[uint32]string{}}
}

// Show puts a message on the desktop. chosen is called with the key of the action
// a person chooses, at most once, and a token with which a window may come to the
// front, if the desktop gives one.
func (c *Client) Show(ctx context.Context, m Message, chosen func(action, token string)) (uint32, error) {
	// The lock is held until the id is known: the choice may come very soon.
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.listen(ctx); err != nil {
		return 0, err
	}
	actions := []string{}
	for _, a := range m.Actions {
		actions = append(actions, a.Key, a.Label)
	}
	limit := int32(-1) // as long as the desktop thinks right
	hints := map[string]dbus.Variant{"desktop-entry": dbus.MakeVariant(c.entry)}
	if m.Stay {
		limit = 0
		hints["resident"] = dbus.MakeVariant(false)
	}
	var id uint32
	err := c.conn.Object(name, path).CallWithContext(ctx, name+".Notify", 0, c.app, m.Replaces, "",
		text.Clean(m.Title, maxTitle), plain(text.Clean(m.Text, maxText)), actions, hints, limit).Store(&id)
	if err != nil {
		return 0, err
	}
	if len(m.Actions) > 0 && chosen != nil {
		c.waiting[id] = chosen
	}
	return id, nil
}

// plain keeps text from being read as markup.
func plain(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// Close takes a message away.
func (c *Client) Close(ctx context.Context, id uint32) error {
	c.mu.Lock()
	delete(c.waiting, id)
	c.mu.Unlock()
	return c.conn.Object(name, path).CallWithContext(ctx, name+".CloseNotification", dbus.FlagNoAutoStart, id).Err
}

// listen begins to hear about messages when the first one is shown. The caller
// holds the lock.
func (c *Client) listen(ctx context.Context) error {
	if c.hears {
		return nil
	}
	if err := c.conn.AddMatchSignalContext(ctx, dbus.WithMatchSender(name), dbus.WithMatchInterface(name), dbus.WithMatchObjectPath(path)); err != nil {
		return err
	}
	c.hears = true
	signals := make(chan *dbus.Signal, 16)
	c.conn.Signal(signals)
	go func() {
		for s := range signals {
			if s.Path != path || len(s.Body) < 2 {
				continue
			}
			id, ok := s.Body[0].(uint32)
			if !ok {
				continue
			}
			switch s.Name {
			case name + ".ActivationToken": // comes just before the choice
				if token, ok := s.Body[1].(string); ok {
					c.mu.Lock()
					if _, ours := c.waiting[id]; ours {
						c.tokens[id] = token
					}
					c.mu.Unlock()
				}
			case name + ".ActionInvoked":
				if key, ok := s.Body[1].(string); ok {
					c.chosen(id, key)
				}
			case name + ".NotificationClosed":
				c.mu.Lock()
				delete(c.waiting, id)
				delete(c.tokens, id)
				c.mu.Unlock()
			}
		}
	}()
	return nil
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
