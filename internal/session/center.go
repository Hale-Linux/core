package session

import (
	"context"

	"github.com/godbus/dbus/v5"
)

// Center opens Hale Center on one of its pages. A token of the desktop lets the
// window come to the front.
func Center(ctx context.Context, page, token string) error {
	return open(ctx, "org.halelinux.center", token, "hale-center", page)
}

// Restart asks the desktop to restart the computer. Plasma shows its own question
// before, and open programs can save first.
func Restart(ctx context.Context, bus *dbus.Conn) error {
	const prompt = "org.kde.LogoutPrompt"
	return bus.Object(prompt, "/LogoutPrompt").CallWithContext(ctx, prompt+".promptReboot", 0).Err
}
