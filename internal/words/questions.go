package words

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/Hale-Linux/core/internal/text"
)

// question is what the assistant wants when it asks for permission itself, and
// the arguments that say what it is about, the most important first.
type question struct {
	title text.T
	show  []string
}

func q(tr, en string, show ...string) question {
	return question{text.New("Memo "+tr+" istiyor", "Memo wants to "+en), show}
}

var questions = map[string]question{
	"run_command":        q("bir komut çalıştırmak", "run a command", "command", "cwd"),
	"read_env":           q("oturumunun ayarlarını okumak", "read the settings of your session"),
	"write_file":         q("bir dosya yazmak", "write a file", "path"),
	"edit_file":          q("bir dosyayı değiştirmek", "change a file", "path"),
	"insert_line":        q("bir dosyayı değiştirmek", "change a file", "path"),
	"delete_lines":       q("bir dosyayı değiştirmek", "change a file", "path"),
	"delete_file":        q("bir dosyayı silmek", "delete a file", "path"),
	"change_directory":   q("başka bir klasörde çalışmak", "work in another folder", "path"),
	"share_file":         q("bir dosyayı paylaşmak", "share a file", "path"),
	"open_app":           q("bir uygulama açmak", "open an app", "app_name"),
	"browser_navigate":   q("bir sayfa açmak", "open a page", "url"),
	"browser_click":      q("sayfada bir yere tıklamak", "click on a page"),
	"browser_type":       q("sayfaya yazmak", "type into a page", "text"),
	"whatsapp_send":      q("bir mesaj göndermek", "send a message", "jid", "text"),
	"telegram_send":      q("bir mesaj göndermek", "send a message", "text"),
	"mail_send":          q("bir posta göndermek", "send a mail", "to", "cc", "subject", "body"),
	"mail_save_draft":    q("bir posta taslağı kaydetmek", "save the draft of a mail", "to", "subject", "body"),
	"create_routine":     q("düzenli bir iş kurmak", "set up a routine", "text"),
	"cancel_routine":     q("düzenli bir işi kaldırmak", "remove a routine"),
	"remember_fact":      q("bir şeyi aklında tutmak", "remember something", "fact"),
	"create_task_md":     q("bir plan yazmak", "write down a plan", "path"),
	"edit_task_md":       q("planı değiştirmek", "change the plan", "path"),
	"save_code_plan":     q("bir plan yazmak", "write down a plan"),
	"configure_provider": q("kullandığı modeli değiştirmek", "change the model it uses", "name", "model"),

	"start_self_driving_task": q("uzun bir işe başlamak", "start a long job", "title"),
	"install_project_skill":   q("yeni bir beceri kurmak", "install a skill", "source"),

	"sys_package_env/distrobox_exec":   q("ayrı bir ortamda komut çalıştırmak", "run a command in a workspace", "command"),
	"sys_network_security/sandbox_run": q("kapalı alanda bir komut çalıştırmak", "run a command in a sandbox", "command"),
}

// By lets another assistant than Memo want what a question says.
func By(title text.T, name string) text.T {
	for _, s := range []*string{&title.TR, &title.EN} {
		if rest, ok := strings.CutPrefix(*s, "Memo "); ok && name != "" {
			*s = name + " " + rest
		}
	}
	return title
}

var something = question{title: text.New("Memo bir adım için iznini istiyor", "Memo asks for your permission for one step")}

// notHere stands for what cannot be shown.
var notHere = text.New("Ayrıntısı Memo’nun penceresinde.", "The details are in Memo’s window.")

// maxShown is how much of the matter is shown. More is said to be missing.
const maxShown = 600

// Question says what the assistant wants to do and with what. args is the JSON
// that came with it. clear is false when something is missing that a person has
// to know before saying yes. Arguments nobody knows are not shown: they can hold
// secrets or names of internal parts.
func Question(tool, action, args string) (title, about text.T, clear bool) {
	w, known := questions[tool+"/"+action]
	if !known {
		if w, known = questions[tool]; !known {
			return something.title, notHere, false
		}
	}
	if len(w.show) == 0 {
		return w.title, text.T{}, true
	}
	var values map[string]any
	_ = json.Unmarshal([]byte(args), &values) // without values the most important one is missing
	if written(values[w.show[0]]) == "" {
		return w.title, notHere, false
	}
	var lines []string
	for _, name := range w.show {
		if s := written(values[name]); s != "" {
			if name == "jid" { // the number, without the address of the service
				s, _, _ = strings.Cut(s, "@")
			}
			lines = append(lines, s)
		}
	}
	all := strings.Join(lines, "\n")
	return w.title, text.Same(text.Code(all, maxShown)), utf8.RuneCountInString(all) <= maxShown
}

func written(v any) string {
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		var all []string
		for _, one := range v {
			if s, ok := one.(string); ok {
				all = append(all, s)
			}
		}
		return strings.Join(all, ", ")
	}
	return ""
}
