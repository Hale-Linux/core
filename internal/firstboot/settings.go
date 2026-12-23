package firstboot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// settings applies language, keyboard, time zone and name: the files that
// systemd's own services manage, and what is already running.
func (s *Setup) settings(ctx context.Context) {
	p := s.plan
	s.try("name", s.write("etc/hostname", p.Hostname+"\n", 0o644))
	s.try("name", s.Rename(p.Hostname))

	env := environment(p.Language, p.Locale)
	s.try("language", s.write("etc/locale.conf", strings.Join(env, "\n")+"\n", 0o644))
	// What starts from now on, the login screen first of all, gets it as well.
	s.try("language", s.must(ctx, Command{Args: append([]string{"/usr/bin/systemctl", "set-environment"}, env...)}))

	s.try("keyboard", s.write("etc/vconsole.conf", console(s.Root, p.Keyboard), 0o644))
	s.try("keyboard", s.write("etc/X11/xorg.conf.d/00-keyboard.conf", xorg(p.Keyboard), 0o644))
	s.try("keyboard", s.must(ctx, Command{Args: []string{"/usr/bin/systemctl", "restart", "--no-block", "systemd-vconsole-setup.service"}}))

	if p.Timezone == "" {
		return
	}
	s.try("time zone", s.clock(p.Timezone))
	if where, ok := place(s.Root, p.Timezone); ok {
		// Day and night follow the sun of the time zone. Nobody has to be asked where
		// the computer is.
		s.try("day and night", s.write("etc/hale/xdg/knighttimerc", where, 0o644))
	}
}

// environment is the content of locale.conf: the language of the sentences and,
// when it belongs to another country, how dates, numbers and money are written.
func environment(language, locale string) []string {
	if strings.HasPrefix(locale, language+"_") {
		return []string{"LANG=" + locale}
	}
	env := []string{"LANG=" + localeOf(language)}
	for _, part := range []string{"TIME", "NUMERIC", "MONETARY", "MEASUREMENT", "PAPER", "TELEPHONE", "ADDRESS", "NAME"} {
		env = append(env, "LC_"+part+"="+locale)
	}
	return env
}

// console is the content of vconsole.conf, for the text console and for
// everything that asks systemd-localed: the login screen and the desktop.
func console(root string, k Keyboard) string {
	name := k.Layout
	if k.Variant != "" {
		name += "-" + k.Variant
	}
	keymap := ""
	for _, n := range []string{name, k.Layout} { // made from the layouts of the desktop
		if keymap == "" && isFile(filepath.Join(root, "usr/lib/kbd/keymaps/xkb", n+".map.gz")) {
			keymap = n
		}
	}
	text := ""
	if keymap != "" {
		text = "KEYMAP=" + keymap + "\n"
	}
	return text + "FONT=eurlatgr\nXKBLAYOUT=" + k.Layout + "\nXKBMODEL=pc105\n" + optional("XKBVARIANT=%s\n", k.Variant)
}

func xorg(k Keyboard) string {
	return `# Written on the first start. "localectl set-x11-keymap" changes it.
Section "InputClass"
        Identifier "system-keyboard"
        MatchIsKeyboard "on"
        Option "XkbLayout" "` + k.Layout + `"
        Option "XkbModel" "pc105"
` + optional("        Option \"XkbVariant\" \"%s\"\n", k.Variant) + `EndSection
`
}

func optional(format, value string) string {
	if value == "" {
		return ""
	}
	return fmt.Sprintf(format, value)
}

// clock points /etc/localtime to the time zone, in one step.
func (s *Setup) clock(zone string) error {
	s.before()
	link, next := s.path("etc/localtime"), s.path("etc/.localtime.new")
	if err := os.Remove(next); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Symlink("../usr/share/zoneinfo/"+zone, next); err != nil {
		return err
	}
	s.touched = append(s.touched, "/etc/localtime")
	return os.Rename(next, link)
}

// place finds the main city of a time zone and returns the settings for the sun.
func place(root, zone string) (string, bool) {
	table, err := os.ReadFile(filepath.Join(root, "usr/share/zoneinfo/zone1970.tab"))
	if err != nil {
		return "", false
	}
	for line := range strings.Lines(string(table)) {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) < 3 || f[2] != zone {
			continue
		}
		i := strings.LastIndexAny(f[1], "+-")
		if i < 1 {
			return "", false
		}
		lat, latOK := degrees(f[1][:i], 2)
		lon, lonOK := degrees(f[1][i:], 3)
		return fmt.Sprintf("[General]\nSource=Location\n\n[Location]\nAutomatic=false\nLatitude=%.4f\nLongitude=%.4f\n", lat, lon), latOK && lonOK
	}
	return "", false
}

// degrees reads +DDMM, +DDDMM and the same with seconds. n is the number of
// digits of the degrees.
func degrees(s string, n int) (float64, bool) {
	digits := s[1:]
	if len(digits) != n+2 && len(digits) != n+4 {
		return 0, false
	}
	value, scale := 0.0, 1.0
	for i, part := range []string{digits[:n], digits[n : n+2], digits[n+2:]} {
		if i > 0 {
			scale *= 60
		}
		if part == "" {
			continue
		}
		v, err := strconv.Atoi(part)
		if err != nil {
			return 0, false
		}
		value += float64(v) / scale
	}
	if s[0] == '-' {
		value = -value
	}
	return value, true
}

// login lets the person in without the password, once after every start of the
// computer, if that was chosen. Whichever login screen is there reads its own file.
func (s *Setup) login() {
	name := ""
	if s.plan.User.Autologin {
		name = s.plan.User.Name
	}
	raw, err := json.Marshal(struct {
		Autologin string `json:"autologin"`
	}{name})
	if err == nil {
		err = s.write("etc/hale/login.json", string(raw)+"\n", 0o644)
	}
	s.try("login", err)
	if name == "" {
		return
	}
	s.try("login", s.write("etc/plasmalogin.conf.d/50-hale.conf", "[Autologin]\nUser="+name+"\nSession=plasma\nRelogin=false\n", 0o644))
	const greetd = "etc/greetd/config.toml"
	old, err := os.ReadFile(s.path(greetd))
	command, found := desktop(s.Root)
	if err != nil || !found {
		return
	}
	s.try("login", s.write(greetd, initialSession(string(old), command, name), 0o644))
}

// desktop returns the command that starts the desktop.
func desktop(root string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(root, "usr/share/wayland-sessions/plasma.desktop"))
	if err != nil {
		return "", false
	}
	for line := range strings.Lines(string(raw)) {
		if command, ok := strings.CutPrefix(strings.TrimSpace(line), "Exec="); ok && only(command, alphanumeric+" /._=-") {
			return "/usr/bin/env XDG_SESSION_TYPE=wayland XDG_SESSION_DESKTOP=KDE XDG_CURRENT_DESKTOP=KDE " + command, true
		}
	}
	return "", false
}

// initialSession puts the section with the first session into greetd's file, in
// place of one that is there.
func initialSession(config, command, name string) string {
	var keep []string
	skip := false
	for line := range strings.Lines(config) {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "[") {
			skip = strings.HasPrefix(t, "[initial_session]")
		}
		if !skip {
			keep = append(keep, line)
		}
	}
	return strings.TrimRight(strings.Join(keep, ""), "\n") + fmt.Sprintf("\n\n[initial_session]\ncommand = %q\nuser = %q\n", command, name)
}
