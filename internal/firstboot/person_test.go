package firstboot

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"
)

func avatar(t *testing.T, size int) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, size, size))); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// with puts fields into the usual plan.
func with(look, picture string) string {
	p := strings.Replace(plan, `"hostname"`, look+`"hostname"`, 1)
	return strings.Replace(p, `"autologin"`, picture+`"autologin"`, 1)
}

const (
	moodFile     = "var/lib/hale/mood/deniz"
	settingsFile = "var/home/deniz/.config/kdeglobals"
	onlyNight    = "\n[KDE]\nAutomaticLookAndFeel=false\nLookAndFeelPackage=org.halelinux.gece.desktop\n"
)

// The login screen knows the look before anybody has logged in.
func TestMoodBeforeTheFirstLogin(t *testing.T) {
	for look, want := range map[string]string{`"look":"day",`: "day\n", `"look":"auto",`: "auto\n", `"look":"?",`: "night\n"} {
		c := newPC(t, with(look, ""))
		if err, _ := c.start(); err != nil {
			t.Fatal(err)
		}
		if got := c.get(moodFile); got != want {
			t.Errorf("%s %q, want %q", look, got, want)
		}
		if info, err := os.Stat(c.file(moodFile)); err != nil || info.Mode().Perm() != 0o644 {
			t.Errorf("%v, %v", info, err)
		}
	}
}

// Whoever chose night, or was never asked, gets it for good and not by the clock.
func TestLook(t *testing.T) {
	for look, want := range map[string]string{"": onlyNight, `"look":"night",`: onlyNight, `"look":"purple",`: onlyNight,
		`"look":"day",`:  "\n[KDE]\nAutomaticLookAndFeel=false\nLookAndFeelPackage=org.halelinux.gunduz.desktop\n",
		`"look":"auto",`: "\n[KDE]\nAutomaticLookAndFeel=true\n"} {
		c := newPC(t, with(look, ""))
		if err, _ := c.start(); err != nil {
			t.Fatal(err)
		}
		if got := c.get(settingsFile); got != want {
			t.Errorf("%s %q, want %q", look, got, want)
		}
		if info, err := os.Stat(c.file("var/home/deniz/.config")); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%v, %v", info, err)
		}
	}
	c := newPC(t, with(`"look":"day",`, ""))
	c.put("etc/skel/.config/kdeglobals", "[KDE]\nSingleClick=true")
	if err, _ := c.start(); err != nil || !strings.HasPrefix(c.get(settingsFile), "[KDE]\nSingleClick=true\n[KDE]\n") || !strings.HasSuffix(c.get(settingsFile), "gunduz.desktop\n") {
		t.Errorf("%v, %q", err, c.get(settingsFile))
	}
}

func TestPicture(t *testing.T) {
	good := avatar(t, 512)
	start := func(name, content string, before ...func(*pc)) *pc {
		c := newPC(t, with("", `"picture":"`+name+`",`))
		if content != "" {
			c.put("usr/share/hale/avatars/tutulma.png", content)
		}
		for _, do := range before {
			do(c)
		}
		if err, _ := c.start(); err != nil {
			t.Fatal("no picture is no reason to stop", err)
		}
		return c
	}
	const icon, entry = "var/lib/AccountsService/icons/deniz", "var/lib/AccountsService/users/deniz"
	c := start("tutulma", good)
	if c.get(icon) != good || c.get(entry) != "[User]\nIcon=/"+icon+"\n" {
		t.Errorf("%d bytes, %q", len(c.get(icon)), c.get(entry))
	}
	if a, err := os.Stat(c.file(icon)); err != nil || a.Mode().Perm() != 0o644 {
		t.Errorf("%v, %v", a, err)
	}
	c = start("tutulma", good, func(c *pc) { c.put(entry, "[User]\nLanguage=tr_TR.UTF-8\nIcon=/old\nSession=plasma") })
	if got := c.get(entry); got != "[User]\nIcon=/"+icon+"\nLanguage=tr_TR.UTF-8\nSession=plasma\n" {
		t.Errorf("%q", got)
	}
	for name, content := range map[string][2]string{"missing": {"tutulma", ""}, "half": {"tutulma", good[:len(good)-40]}, "text": {"tutulma", "hello"}, "huge": {"tutulma", avatar(t, 2049)},
		"path": {"../../../etc/shadow", good}, "none": {"", good}} {
		c := start(content[0], content[1])
		if c.get(icon) != "" || c.get(entry) != "" {
			t.Errorf("%s: %q", name, c.get(entry))
		}
	}
}
