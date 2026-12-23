package words

import "github.com/Hale-Linux/core/internal/text"

// effects says what a person notices when a service is started, stopped or
// restarted. Only what is worth saying is here.
var effects = map[string]map[string]text.T{
	"bluetooth": {
		"restart": text.New("Bluetooth aygıtların birkaç saniye kopar, sonra kendiliğinden bağlanır.", "Bluetooth devices drop for a few seconds and come back on their own."),
		"stop":    text.New("Bluetooth aygıtlarının bağlantısı kesilir.", "Your Bluetooth devices are disconnected."),
	},
	"NetworkManager": {
		"restart": text.New("İnternet birkaç saniye kesilir, sonra geri gelir.", "You go offline for a few seconds, then the connection comes back."),
		"stop":    text.New("İnternet kesilir, yardımcı da çevrimdışı kalır.", "You go offline, and so does the assistant."),
	},
	"wpa_supplicant": {
		"restart": text.New("Wi-Fi birkaç saniye kesilir, sonra geri gelir.", "Wi-Fi drops for a few seconds, then comes back."),
		"stop":    text.New("Wi-Fi kesilir.", "Wi-Fi goes off."),
	},
	"cups": {
		"restart": text.New("Bekleyen yazdırma işleri birkaç saniye durur.", "Waiting print jobs pause for a few seconds."),
		"stop":    text.New("Hiçbir yazıcıdan çıktı alınamaz.", "Nothing can be printed."),
	},
	"firewalld": {
		"restart": text.New("Güvenlik duvarı bir an kapanıp yeniden açılır. Kuralları değişmez.", "The firewall closes for a moment and opens again. Its rules stay the same."),
		"stop":    text.New("Aynı ağdaki herkes bu bilgisayarda çalışan programlara ulaşmayı deneyebilir.", "Anyone on the same network can try to reach the programs on this computer."),
	},
	"sshd": {
		"start":  text.New("Şifreni bilen biri ağdan bu bilgisayara girebilir.", "Someone who knows your password can log in to this computer over the network."),
		"enable": text.New("Şifreni bilen biri, bilgisayar her açıkken ağdan girebilir.", "Someone who knows your password can log in over the network whenever the computer is on."),
	},
	"pipewire": {
		"restart": text.New("Ses birkaç saniye kesilir, sonra geri gelir.", "The sound stops for a few seconds, then comes back."),
		"stop":    text.New("Bilgisayardan ses çıkmaz.", "The computer goes silent."),
	},
	"systemd-resolved": {
		"restart": text.New("Sayfalar birkaç saniye açılmayabilir.", "Pages may not open for a few seconds."),
		"stop":    text.New("İnternet adresleri açılmayabilir.", "Web addresses may not open."),
	},
	"plasma-plasmashell": {
		"restart": text.New("Panel ve masaüstü birkaç saniye kaybolur. Açık pencerelerin kalır.", "The panel and the desktop disappear for a few seconds. Open windows stay."),
	},
	"display-manager": {
		"restart": text.New("Oturumun kapanır. Açık programlar ve kaydedilmemiş işler gider.", "Your session ends. Open programs and unsaved work are lost."),
	},
	"power-profiles-daemon": {
		"stop": text.New("Pil tasarrufu ve yüksek başarım arasında geçiş yapılamaz.", "You cannot switch between saving power and performance."),
	},
}

// sameEffect points to a service that behaves the same way.
var sameEffect = map[string]string{
	"iwd": "wpa_supplicant", "pipewire-pulse": "pipewire", "wireplumber": "pipewire",
	"greetd": "display-manager", "plasmalogin": "display-manager",
}

var usual = map[string]text.T{
	"start":   text.New("Hizmet şimdi çalışmaya başlar.", "The service starts now."),
	"stop":    text.New("Onu kullanan programlar çalışmayabilir.", "Programs that use it may stop working."),
	"restart": text.New("Onu kullanan programlar birkaç saniye bekleyebilir.", "Programs that use it may wait for a few seconds."),
	"enable":  text.New("Bilgisayar her açıldığında başlar.", "It starts every time the computer does."),
	"disable": text.New("Bilgisayar açılırken artık başlamaz.", "It no longer starts with the computer."),
}

// Effect says what a person notices when a verb is applied to a unit.
func Effect(unit, verb string) text.T {
	base := baseName(unit)
	if other, ok := sameEffect[base]; ok {
		base = other
	}
	if t, ok := effects[base][verb]; ok {
		return t
	}
	return usual[verb]
}
