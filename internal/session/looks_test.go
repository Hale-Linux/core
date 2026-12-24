package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var names = Names{Looks: map[string]string{Night: "org.halelinux.gece.desktop", Day: "org.halelinux.gunduz.desktop"},
	Schemes: map[string]string{Night: "HaleGece", Day: "HaleGunduz"}}

func TestMood(t *testing.T) {
	const shipped = "# defaults\n[General]\nColorScheme=HaleGece\n[KDE]\nLookAndFeelPackage=org.halelinux.gece.desktop\nAutomaticLookAndFeel=true\n"
	for name, c := range map[string]struct {
		own, brought, shipped string
		hour                  int
		want                  string
	}{
		"a new account":             {"", "", shipped, 12, "night auto"},
		"switched to day":           {"[KDE]\nLookAndFeelPackage=org.halelinux.gunduz.desktop\n", "[General]\nColorScheme=HaleGunduz\n", shipped, 23, "day auto"},
		"day by hand":               {"[KDE]\nAutomaticLookAndFeel=false\nLookAndFeelPackage=org.halelinux.gunduz.desktop\n", "[General]\nColorScheme=HaleGunduz\n", shipped, 23, "day day"},
		"night by hand":             {"[KDE]\nAutomaticLookAndFeel[$i]=false\n", "", shipped, 12, "night night"},
		"colours of somebody else":  {"[General]\nColorScheme=BreezeLight\n[Colors:Window]\nBackgroundNormal=239,240,241\n[KDE]\nAutomaticLookAndFeel=false\n", "", shipped, 23, "day day"},
		"dark ones":                 {"[General]\nColorScheme=BreezeDark\n[Colors:Window]\nBackgroundNormal=32,35,38\n[KDE]\nAutomaticLookAndFeel=false\n", "", shipped, 12, "night night"},
		"only the look is known":    {"[KDE]\nLookAndFeelPackage=org.halelinux.gunduz.desktop\n", "", "", 23, "day day"},
		"nothing is known, by day":  {"", "", "", 7, "day day"},
		"nothing is known, at dusk": {"", "", "", 19, "night night"},
		"nonsense":                  {"=\n[[[\nx\n[Colors:Window]\nBackgroundNormal=a,b,c\n", "", "", 3, "night night"},
	} {
		home, system := t.TempDir(), t.TempDir()
		files := Settings(home, func(string) string { return system })
		files[0] = filepath.Join(home, ".config", "kdeglobals")
		files[1] = filepath.Join(home, ".config", "kdedefaults", "kdeglobals")
		for i, content := range []string{c.own, c.brought, c.shipped} {
			if content == "" {
				continue
			}
			if err := errors.Join(os.MkdirAll(filepath.Dir(files[i]), 0o700), os.WriteFile(files[i], []byte(content), 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		l := Looks{Files: files, Names: names, Now: func() time.Time { return time.Date(2026, 12, 24, c.hour, 0, 0, 0, time.Local) }}
		if mood, choice := l.Mood(); mood+" "+choice != c.want {
			t.Errorf("%s: %s %s, want %s", name, mood, choice, c.want)
		}
	}
}

func TestSettingsFiles(t *testing.T) {
	env := map[string]string{"XDG_CONFIG_DIRS": "/etc/hale/xdg:relative:/etc/xdg"}
	got := Settings("/home/deniz", func(k string) string { return env[k] })
	want := []string{"/home/deniz/.config/kdeglobals", "/home/deniz/.config/kdedefaults/kdeglobals", "/etc/hale/xdg/kdeglobals", "/etc/xdg/kdeglobals"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
	env["XDG_CONFIG_HOME"] = "/elsewhere"
	if got := Settings("/home/deniz", func(k string) string { return env[k] }); got[0] != "/elsewhere/kdeglobals" {
		t.Errorf("got %v", got)
	}
}

func TestSetMood(t *testing.T) {
	var ran []string
	l := Looks{Names: names, Run: func(_ context.Context, name string, args ...string) error {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return nil
	}}
	for _, choice := range []string{Auto, Night, Day} {
		if err := l.Set(t.Context(), choice); err != nil {
			t.Error(err)
		}
	}
	want := []string{"kwriteconfig6 --notify --file kdeglobals --group KDE --key AutomaticLookAndFeel --type bool true",
		"plasma-apply-lookandfeel --apply org.halelinux.gece.desktop", "plasma-apply-lookandfeel --apply org.halelinux.gunduz.desktop"}
	if !slices.Equal(ran, want) {
		t.Errorf("ran %q", ran)
	}
	for _, choice := range []string{"", "dusk", "--reset"} {
		if err := l.Set(t.Context(), choice); !errors.Is(err, ErrInvalid) || len(ran) != 3 {
			t.Errorf("%q: %v, ran %q", choice, err, ran)
		}
	}
}

func TestShippedNames(t *testing.T) {
	got, err := ReadNames("../../data/share/session.json")
	if err != nil || got.Looks[Night] != names.Looks[Night] || got.Schemes[Day] != names.Schemes[Day] {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := ReadNames("../../data/share/policy.json"); err == nil {
		t.Error("anything passes")
	}
}
