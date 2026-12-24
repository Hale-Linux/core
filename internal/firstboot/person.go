package firstboot

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// What the person chose for the desktop.
const (
	night = "night"
	day   = "day"
	auto  = "auto"
)

// looks are the packages with the two looks of Hale.
var looks = map[string]string{night: "org.halelinux.gece.desktop", day: "org.halelinux.gunduz.desktop"}

// look writes the look into the settings of a home folder that has no name yet, so
// that there is no moment in which the desktop starts with another one. Plasma
// makes everything else from these keys before it shows its first picture. With
// auto it finds out itself whether it is night, at the time of the login.
func (s *Setup) look(a *Account, home string) error {
	content := "\n[KDE]\nAutomaticLookAndFeel=true\n"
	if name, ok := looks[s.plan.Look]; ok {
		content = "\n[KDE]\nAutomaticLookAndFeel=false\nLookAndFeelPackage=" + name + "\n"
	}
	dir := filepath.Join(home, ".config")
	s.before()
	if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return errors.Join(err, errors.New("the folder for settings is not a folder"))
	}
	// The first files may have settings already. In a file of KDE a group can come
	// twice, and what is written later counts.
	f, err := os.OpenFile(filepath.Join(dir, "kdeglobals"), os.O_APPEND|os.O_CREATE|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	return errors.Join(err, f.Chown(int(a.UID), int(a.GID)), f.Close(), os.Lchown(dir, int(a.UID), int(a.GID)))
}

const (
	avatars    = "usr/share/hale/avatars"
	accounts   = "var/lib/AccountsService"
	maxPicture = 4 << 20
)

// picture gives the account its picture, where the login screen, Plasma and the
// settings look for it. Without one the ring stays empty.
func (s *Setup) picture() error {
	u := s.plan.User
	if u.Picture == "" {
		return nil
	}
	f, err := os.Open(s.path(filepath.Join(avatars, u.Picture+".png")))
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxPicture+1))
	if err != nil {
		return err
	}
	if len(raw) > maxPicture {
		return errors.New("the picture is too large")
	}
	size, err := png.DecodeConfig(bytes.NewReader(raw))
	if err == nil && (size.Width > 2048 || size.Height > 2048) {
		err = fmt.Errorf("the picture has %d x %d dots", size.Width, size.Height)
	}
	if err == nil {
		_, err = png.Decode(bytes.NewReader(raw))
	}
	if err != nil {
		return err
	}
	icon, entry := accounts+"/icons/"+u.Name, accounts+"/users/"+u.Name
	if err := s.write(icon, string(raw), 0o644); err != nil {
		return err
	}
	old, err := os.ReadFile(s.path(entry))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	// Only root looks in there.
	if err := os.MkdirAll(filepath.Dir(s.path(entry)), 0o700); err != nil {
		return err
	}
	return s.write(entry, withIcon(string(old), "/"+icon), 0o600)
}

// withIcon sets the picture in the entry of an account and keeps the rest.
func withIcon(entry, icon string) string {
	const group = "[User]"
	line := "Icon=" + icon + "\n"
	var out strings.Builder
	set := false
	for l := range strings.Lines(entry) {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "Icon=") {
			continue
		}
		out.WriteString(strings.TrimRight(l, "\n") + "\n")
		if t == group && !set {
			out.WriteString(line)
			set = true
		}
	}
	if !set {
		out.WriteString(group + "\n" + line)
	}
	return out.String()
}
