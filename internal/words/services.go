package words

import (
	"strings"

	"github.com/Hale-Linux/core/internal/text"
)

// services has names people use for what runs in the background.
var services = map[string]text.T{
	"bluetooth":             text.Same("Bluetooth"),
	"NetworkManager":        text.New("Ağ bağlantısı", "Network connection"),
	"ModemManager":          text.New("Mobil bağlantı", "Mobile connection"),
	"wpa_supplicant":        text.Same("Wi-Fi"),
	"iwd":                   text.Same("Wi-Fi"),
	"cups":                  text.New("Yazdırma", "Printing"),
	"cups-browsed":          text.New("Yazıcı bulma", "Printer discovery"),
	"avahi-daemon":          text.New("Yerel aygıt bulma", "Local device discovery"),
	"firewalld":             text.New("Güvenlik duvarı", "Firewall"),
	"sshd":                  text.New("Uzaktan erişim (SSH)", "Remote access (SSH)"),
	"pipewire":              text.New("Ses sistemi", "Sound system"),
	"pipewire-pulse":        text.New("Ses sistemi", "Sound system"),
	"wireplumber":           text.New("Ses sistemi", "Sound system"),
	"power-profiles-daemon": text.New("Güç yönetimi", "Power management"),
	"upower":                text.New("Pil takibi", "Battery monitor"),
	"thermald":              text.New("Isı yönetimi", "Heat management"),
	"fwupd":                 text.New("Aygıt yazılımı güncelleme", "Firmware updates"),
	"systemd-resolved":      text.New("Ad çözümleme (DNS)", "Name lookup (DNS)"),
	"systemd-timesyncd":     text.New("Saat eşitleme", "Clock sync"),
	"chronyd":               text.New("Saat eşitleme", "Clock sync"),
	"systemd-logind":        text.New("Oturum yönetimi", "Session management"),
	"systemd-journald":      text.New("Sistem kayıtları", "System logs"),
	"systemd-udevd":         text.New("Aygıt yönetimi", "Device management"),
	"systemd-oomd":          text.New("Bellek koruması", "Memory protection"),
	"dbus-broker":           text.New("Sistem haberleşmesi", "System messaging"),
	"dbus":                  text.New("Sistem haberleşmesi", "System messaging"),
	"polkit":                text.New("Yetki denetimi", "Permission checks"),
	"greetd":                text.New("Giriş ekranı", "Login screen"),
	"plasmalogin":           text.New("Giriş ekranı", "Login screen"),
	"display-manager":       text.New("Giriş ekranı", "Login screen"),
	"flatpak-system-helper": text.New("Uygulama kurucu", "App installer"),
	"packagekit":            text.New("Yazılım yöneticisi", "Software manager"),
	"docker":                text.Same("Docker"),
	"podman":                text.Same("Podman"),
	"tailscaled":            text.Same("Tailscale"),
	"syncthing":             text.Same("Syncthing"),
	"memo":                  text.Same("Memo"),
	"haled":                 text.New("Hale sistem hizmeti", "Hale system service"),
	"hale-approve":          text.New("Onay ekranı", "Approval screen"),
	"hale-guard":            text.New("Hale koruması", "Hale protection"),
	"hale-session":          text.New("Hale oturumu", "Hale session"),
	"plasma-plasmashell":    text.New("Masaüstü", "Desktop"),
	"plasma-kwin_wayland":   text.New("Pencere yöneticisi", "Window manager"),
	"fprintd":               text.New("Parmak izi", "Fingerprint reader"),
	"iio-sensor-proxy":      text.New("Ekran döndürme algılayıcısı", "Screen rotation sensor"),
	"bolt":                  text.Same("Thunderbolt"),
}

// Service names a systemd unit for people. A unit without a name of its own is
// shown by what the unit calls itself, without the suffix.
func Service(unit string) text.T {
	base := baseName(unit)
	if name, ok := services[base]; ok {
		return name
	}
	if tmpl, _, ok := strings.Cut(base, "@"); ok {
		if name, ok := services[tmpl]; ok {
			return name
		}
	}
	return text.Same(text.Clean(base, 40))
}

// looksFor names what a condition of a unit wants to find.
var looksFor = map[string]text.T{
	"ConditionPathIsDirectory=/sys/class/bluetooth": text.Same("Bluetooth"),
}

func missing(conditions []string) text.T {
	for _, c := range conditions {
		if name, ok := looksFor[c]; ok {
			return name
		}
	}
	return text.T{}
}

// Skipped says why a unit was left off. conditions are the ones that were not met,
// as the unit file has them.
func Skipped(conditions []string) text.T {
	if name := missing(conditions); !name.Empty() {
		return text.New("Bu bilgisayarda %s yok, hizmet açılmadı.", "This computer has no %s, so the service was not started.").WithT(name)
	}
	return text.New("Hizmet açılmadı, çalışma koşulu bu bilgisayarda sağlanmıyor.", "The service was not started. A condition for it is not met on this computer.")
}

// WillBeSkipped is for a unit that is to start with the computer and was left off.
func WillBeSkipped(conditions []string) text.T {
	if name := missing(conditions); !name.Empty() {
		return text.New("Bilgisayar her açıldığında denenecek, ama bu bilgisayarda %s yok.", "It will be tried every time the computer starts, but this computer has no %s.").WithT(name)
	}
	return text.New("Bilgisayar her açıldığında denenecek, ama çalışma koşulu şu an sağlanmıyor.", "It will be tried every time the computer starts, but a condition for it is not met at the moment.")
}

// HasName reports whether a unit has a name of its own in the table.
func HasName(unit string) bool {
	_, ok := services[baseName(unit)]
	return ok
}

// baseName is a unit without its suffix.
func baseName(unit string) string {
	if i := strings.LastIndexByte(unit, '.'); i > 0 {
		return unit[:i]
	}
	return unit
}
