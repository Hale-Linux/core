// Package words says in plain Turkish and English what the assistant is doing.
// Names of tools never reach a person.
package words

import "github.com/Hale-Linux/core/internal/text"

// Phrase is one activity while it happens and once it is over.
type Phrase struct {
	Doing text.T
	Did   text.T
}

func p(doingTR, didTR, doingEN, didEN string) Phrase {
	return Phrase{Doing: text.New(doingTR, doingEN), Did: text.New(didTR, didEN)}
}

// The words of the ring, one for each state.
var (
	Idle      = text.New("Hazır", "Ready")
	Working   = text.New("Çalışıyor", "Working")
	WaitingOn = text.New("Onayını bekliyor", "Waiting for you")
	Failed    = text.New("Olmadı", "Didn’t work")
	Off       = text.New("Kapalı", "Off")
)

// State returns the word that goes with a state of the session.
func State(state string) text.T {
	switch state {
	case "working":
		return Working
	case "waiting":
		return WaitingOn
	case "failed":
		return Failed
	case "off":
		return Off
	}
	return Idle
}

// Short sentences that stand next to the word.
var (
	StartTyping   = text.New("yazmaya başla", "start typing")
	Thinking      = text.New("Düşünüyor", "Thinking")
	Answering     = text.New("Yanıt hazırlıyor", "Preparing an answer")
	Writing       = text.New("Yazıyor", "Writing")
	Speaking      = text.New("Konuşuyor", "Speaking")
	WakingUp      = text.New("Uyanıyor", "Waking up")
	NotInstalled  = text.New("Memo kurulu değil", "Memo is not installed")
	NotConfigured = text.New("Memo’nun ayarı yapılmadı", "Memo is not set up yet")
	Cancelled     = text.New("Durduruldu", "Stopped")
	Finished      = text.New("Bitti.", "Done.")
	GoesOn        = text.New("Arkada sürüyor", "Goes on in the background")
	NotAllowed    = text.New("İzin verilmedi", "Not allowed")
	Asks          = text.New("Memo bir şey soruyor", "Memo has a question")
	NewChat       = text.New("Yeni sohbet", "New chat")
	LookAtIt      = text.New("Bu resme bir bak.", "Have a look at this picture.")
)

// general is for tools this table does not know.
var general = p("Bir iş yapıyor", "Bir adım bitirdi", "Working on it", "Finished a step")

// system has the actions haled performs, by tool and action.
var system = map[string]Phrase{
	"sys_systemd_manage/status":  p("Hizmete bakıyor", "Hizmete baktı", "Checking a service", "Checked a service"),
	"sys_systemd_manage/logs":    p("Kayıtları okuyor", "Kayıtları okudu", "Reading the logs", "Read the logs"),
	"sys_systemd_manage/start":   p("Hizmeti başlatıyor", "Hizmeti başlattı", "Starting a service", "Started a service"),
	"sys_systemd_manage/stop":    p("Hizmeti durduruyor", "Hizmeti durdurdu", "Stopping a service", "Stopped a service"),
	"sys_systemd_manage/restart": p("Hizmeti yeniden başlatıyor", "Hizmeti yeniden başlattı", "Restarting a service", "Restarted a service"),
	"sys_systemd_manage/enable":  p("Açılışa ekliyor", "Açılışa ekledi", "Turning a service on", "Turned a service on"),
	"sys_systemd_manage/disable": p("Açılıştan çıkarıyor", "Açılıştan çıkardı", "Turning a service off", "Turned a service off"),

	"sys_package_env/flatpak_install":  p("Uygulama kuruyor", "Uygulamayı kurdu", "Installing an app", "Installed an app"),
	"sys_package_env/flatpak_remove":   p("Uygulama kaldırıyor", "Uygulamayı kaldırdı", "Removing an app", "Removed an app"),
	"sys_package_env/distrobox_create": p("Çalışma ortamı kuruyor", "Çalışma ortamı kurdu", "Setting up a workspace", "Set up a workspace"),
	"sys_package_env/distrobox_exec":   p("Komut çalıştırıyor", "Komut çalıştırdı", "Running a command", "Ran a command"),
	"sys_package_env/bootc_status":     p("Sistem sürümüne bakıyor", "Sistem sürümüne baktı", "Checking the system version", "Checked the system version"),
	"sys_package_env/bootc_check":      p("Yeni sürüm arıyor", "Yeni sürüm aradı", "Looking for a new version", "Looked for a new version"),
	"sys_package_env/bootc_upgrade":    p("Güncellemeyi indiriyor", "Güncellemeyi hazırladı", "Downloading the update", "Prepared the update"),
	"sys_package_env/bootc_rollback":   p("Önceki sürüme dönüyor", "Önceki sürümü seçti", "Going back a version", "Chose the previous version"),

	"sys_btrfs_snapshot/create":   p("Geri dönüş noktası alıyor", "Geri dönüş noktası aldı", "Saving a restore point", "Saved a restore point"),
	"sys_btrfs_snapshot/list":     p("Geri dönüş noktalarına bakıyor", "Geri dönüş noktalarına baktı", "Looking at restore points", "Looked at restore points"),
	"sys_btrfs_snapshot/diff":     p("Değişenleri karşılaştırıyor", "Değişenleri karşılaştırdı", "Comparing changes", "Compared changes"),
	"sys_btrfs_snapshot/rollback": p("Eski hâline getiriyor", "Eski hâline getirdi", "Restoring files", "Restored files"),
	"sys_btrfs_snapshot/delete":   p("Geri dönüş noktasını siliyor", "Geri dönüş noktasını sildi", "Deleting a restore point", "Deleted a restore point"),

	"sys_kde_control/display_set":   p("Ekranı ayarlıyor", "Ekranı ayarladı", "Adjusting the display", "Adjusted the display"),
	"sys_kde_control/audio_route":   p("Sesi yönlendiriyor", "Sesi yönlendirdi", "Switching the sound", "Switched the sound"),
	"sys_kde_control/power_profile": p("Güç ayarını değiştiriyor", "Güç ayarını değiştirdi", "Changing the power mode", "Changed the power mode"),
	"sys_kde_control/theme_apply":   p("Görünümü değiştiriyor", "Görünümü değiştirdi", "Changing the look", "Changed the look"),
	"sys_kde_control/kwin_tile":     p("Pencereleri diziyor", "Pencereleri dizdi", "Arranging windows", "Arranged windows"),

	"sys_kde_control/design_show":    p("Tasarıma bakıyor", "Tasarıma baktı", "Looking at the design", "Looked at the design"),
	"sys_kde_control/design_help":    p("Tasarıma bakıyor", "Tasarıma baktı", "Looking at the design", "Looked at the design"),
	"sys_kde_control/design_palette": p("Resmin renklerine bakıyor", "Resmin renklerine baktı", "Reading a picture’s colours", "Read a picture’s colours"),
	"sys_kde_control/design_apply":   p("Tasarımı değiştiriyor", "Tasarımı değiştirdi", "Changing the design", "Changed the design"),
	"sys_kde_control/design_undo":    p("Önceki tasarıma dönüyor", "Önceki tasarıma döndü", "Going back to the design before", "Went back to the design before"),
	"sys_kde_control/design_reset":   p("İlk hâline getiriyor", "İlk hâline getirdi", "Going back to how it came", "Went back to how it came"),

	"sys_kde_control/design_widget_show":   p("Masaüstü parçasına bakıyor", "Masaüstü parçasına baktı", "Checking a desktop piece", "Checked a desktop piece"),
	"sys_kde_control/design_widget_put":    p("Masaüstü parçası hazırlıyor", "Masaüstü parçası hazırladı", "Making a desktop piece", "Made a desktop piece"),
	"sys_kde_control/design_widget_allow":  p("Parça için izin istiyor", "Parça için izin istedi", "Asking for a permission", "Asked for a permission"),
	"sys_kde_control/design_widget_revoke": p("Parçanın iznini geri alıyor", "Parçanın iznini geri aldı", "Taking a permission back", "Took a permission back"),
	"sys_kde_control/design_widget_remove": p("Masaüstü parçasını kaldırıyor", "Masaüstü parçasını kaldırdı", "Removing a desktop piece", "Removed a desktop piece"),

	"sys_gpu_model_orchestrator/gpu_telemetry": p("Ekran kartına bakıyor", "Ekran kartına baktı", "Checking the graphics card", "Checked the graphics card"),

	"sys_network_security/audit":             p("Açık portlara bakıyor", "Açık portlara baktı", "Checking open ports", "Checked open ports"),
	"sys_network_security/firewall_add_port": p("Güvenlik duvarını ayarlıyor", "Güvenlik duvarını ayarladı", "Changing the firewall", "Changed the firewall"),
	"sys_network_security/sandbox_run":       p("Kapalı alanda deniyor", "Kapalı alanda denedi", "Trying it in a sandbox", "Tried it in a sandbox"),
}

// own has the tools the assistant runs by itself, as the person.
var own = map[string]Phrase{
	"read_file":            p("Dosya okuyor", "Dosyayı okudu", "Reading a file", "Read a file"),
	"get_file_info":        p("Dosyaya bakıyor", "Dosyaya baktı", "Looking at a file", "Looked at a file"),
	"write_file":           p("Dosya yazıyor", "Dosyayı yazdı", "Writing a file", "Wrote a file"),
	"edit_file":            p("Dosyayı düzenliyor", "Dosyayı düzenledi", "Editing a file", "Edited a file"),
	"insert_line":          p("Dosyayı düzenliyor", "Dosyayı düzenledi", "Editing a file", "Edited a file"),
	"delete_lines":         p("Dosyayı düzenliyor", "Dosyayı düzenledi", "Editing a file", "Edited a file"),
	"delete_file":          p("Dosya siliyor", "Dosyayı sildi", "Deleting a file", "Deleted a file"),
	"list_directory":       p("Klasöre bakıyor", "Klasöre baktı", "Looking in a folder", "Looked in a folder"),
	"change_directory":     p("Klasör değiştiriyor", "Klasör değiştirdi", "Moving to another folder", "Moved to another folder"),
	"search_files":         p("Dosya arıyor", "Dosyaları aradı", "Looking for files", "Looked for files"),
	"search_content":       p("Dosyaların içinde arıyor", "Dosyaların içinde aradı", "Searching inside files", "Searched inside files"),
	"share_file":           p("Dosya paylaşıyor", "Dosyayı paylaştı", "Sharing a file", "Shared a file"),
	"run_command":          p("Komut çalıştırıyor", "Komut çalıştırdı", "Running a command", "Ran a command"),
	"run_command_readonly": p("Sisteme bakıyor", "Sisteme baktı", "Looking at the system", "Looked at the system"),
	"read_env":             p("Ayarlara bakıyor", "Ayarlara baktı", "Looking at settings", "Looked at settings"),
	"open_app":             p("Uygulama açıyor", "Uygulamayı açtı", "Opening an app", "Opened an app"),

	"web_search":         p("Web’de arıyor", "Web’de aradı", "Searching the web", "Searched the web"),
	"fetch_page":         p("Sayfa okuyor", "Sayfayı okudu", "Reading a page", "Read a page"),
	"browser_navigate":   p("Tarayıcıda sayfa açıyor", "Tarayıcıda sayfa açtı", "Opening a page", "Opened a page"),
	"browser_get_text":   p("Sayfa okuyor", "Sayfayı okudu", "Reading a page", "Read a page"),
	"browser_screenshot": p("Sayfaya bakıyor", "Sayfaya baktı", "Looking at a page", "Looked at a page"),
	"browser_click":      p("Sayfada geziniyor", "Sayfada gezindi", "Moving around a page", "Moved around a page"),
	"browser_scroll":     p("Sayfada geziniyor", "Sayfada gezindi", "Moving around a page", "Moved around a page"),
	"browser_type":       p("Sayfaya yazıyor", "Sayfaya yazdı", "Typing into a page", "Typed into a page"),
	"browser_close":      p("Tarayıcıyı kapatıyor", "Tarayıcıyı kapattı", "Closing the browser", "Closed the browser"),

	"get_calendar_events": p("Takvime bakıyor", "Takvime baktı", "Checking the calendar", "Checked the calendar"),
	"check_availability":  p("Takvime bakıyor", "Takvime baktı", "Checking the calendar", "Checked the calendar"),
	"get_weather":         p("Hava durumuna bakıyor", "Hava durumuna baktı", "Checking the weather", "Checked the weather"),

	"whatsapp_latest":          p("Mesajlara bakıyor", "Mesajlara baktı", "Looking at messages", "Looked at messages"),
	"whatsapp_messages":        p("Mesajlara bakıyor", "Mesajlara baktı", "Looking at messages", "Looked at messages"),
	"whatsapp_search":          p("Mesajlarda arıyor", "Mesajlarda aradı", "Searching messages", "Searched messages"),
	"whatsapp_send":            p("Mesaj gönderiyor", "Mesajı gönderdi", "Sending a message", "Sent a message"),
	"telegram_send":            p("Mesaj gönderiyor", "Mesajı gönderdi", "Sending a message", "Sent a message"),
	"mail_accounts":            p("Postaya bakıyor", "Postaya baktı", "Checking mail", "Checked mail"),
	"mail_inbox":               p("Postaya bakıyor", "Postaya baktı", "Checking mail", "Checked mail"),
	"mail_search":              p("Postada arıyor", "Postada aradı", "Searching mail", "Searched mail"),
	"mail_read":                p("Posta okuyor", "Postayı okudu", "Reading a mail", "Read a mail"),
	"mail_download_attachment": p("Eki indiriyor", "Eki indirdi", "Downloading an attachment", "Downloaded an attachment"),
	"mail_send":                p("Posta gönderiyor", "Postayı gönderdi", "Sending a mail", "Sent a mail"),
	"mail_save_draft":          p("Posta taslağı yazıyor", "Posta taslağı yazdı", "Drafting a mail", "Drafted a mail"),
	"twin_contacts":            p("Kişilere bakıyor", "Kişilere baktı", "Looking at contacts", "Looked at contacts"),
	"contact_timeline":         p("Eski yazışmalara bakıyor", "Eski yazışmalara baktı", "Looking at past messages", "Looked at past messages"),
	"twin_commitments":         p("Verilen sözlere bakıyor", "Verilen sözlere baktı", "Checking promises", "Checked promises"),
	"twin_pending_actions":     p("Taslaklara bakıyor", "Taslaklara baktı", "Looking at drafts", "Looked at drafts"),

	"create_routine": p("Düzenli iş kuruyor", "Düzenli iş kurdu", "Setting up a routine", "Set up a routine"),
	"list_routines":  p("Düzenli işlere bakıyor", "Düzenli işlere baktı", "Looking at routines", "Looked at routines"),
	"cancel_routine": p("Düzenli işi kaldırıyor", "Düzenli işi kaldırdı", "Removing a routine", "Removed a routine"),

	"create_task_md":          p("Plan yapıyor", "Planı yazdı", "Making a plan", "Made a plan"),
	"edit_task_md":            p("Planı düzenliyor", "Planı düzenledi", "Changing the plan", "Changed the plan"),
	"save_code_plan":          p("Plan yapıyor", "Planı yazdı", "Making a plan", "Made a plan"),
	"start_self_driving_task": p("Uzun işe başlıyor", "Uzun işe başladı", "Starting a long job", "Started a long job"),
	"get_task_status":         p("İşin durumuna bakıyor", "İşin durumuna baktı", "Checking on a job", "Checked on a job"),
	"pause_task":              p("İşi duraklatıyor", "İşi duraklattı", "Pausing a job", "Paused a job"),
	"resume_task":             p("İşe devam ediyor", "İşe devam etti", "Resuming a job", "Resumed a job"),
	"git_project_status":      p("Projeye bakıyor", "Projeye baktı", "Looking at a project", "Looked at a project"),
	"dev_status":              p("Projelere bakıyor", "Projelere baktı", "Looking at projects", "Looked at projects"),
	"spawn_agent":             p("İşi bölüşüyor", "İşi bölüştü", "Sharing out the work", "Shared out the work"),
	"send_agent":              p("İşi bölüşüyor", "İşi bölüştü", "Sharing out the work", "Shared out the work"),
	"list_agents":             p("Yardımcılarına bakıyor", "Yardımcılarına baktı", "Checking on its helpers", "Checked on its helpers"),
	"merge_agent":             p("Sonuçları birleştiriyor", "Sonuçları birleştirdi", "Putting results together", "Put results together"),
	"use_skill":               p("Hazırlanıyor", "Hazırlandı", "Getting ready", "Got ready"),
}

// For returns the phrase for a tool. The action only matters for the tools that
// haled performs.
func For(tool, action string) Phrase {
	if ph, ok := system[tool+"/"+action]; ok {
		return ph
	}
	if ph, ok := own[tool]; ok {
		return ph
	}
	return general
}

// Known reports whether the table has words for this tool and action.
func Known(tool, action string) bool {
	if _, ok := system[tool+"/"+action]; ok {
		return true
	}
	_, ok := own[tool]
	return ok
}

// Performed reports whether a tool is performed by haled, which asks the person
// itself when it has to.
func Performed(tool string) bool {
	switch tool {
	case "sys_btrfs_snapshot", "sys_systemd_manage", "sys_package_env", "sys_kde_control",
		"sys_gpu_model_orchestrator", "sys_network_security":
		return true
	}
	return false
}
