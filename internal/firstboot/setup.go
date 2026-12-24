package firstboot

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/atomicfile"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/text"
)

// AppsFile lists the applications that are installed later, in the background.
const AppsFile = "var/lib/hale/apps.json"

const (
	stateDir   = "var/lib/hale"
	journalMax = 2 << 20
)

// Command is a program with everything it gets.
type Command struct {
	Args  []string
	Input string   // on its standard input; secrets travel nowhere else
	As    *Account // nobody: root
	Limit time.Duration
}

// Setup is one run on one computer.
type Setup struct {
	Root string // of the file system
	Log  *slog.Logger
	Run  func(ctx context.Context, c Command) (string, error)
	// Btrfs reports whether a folder is on a Btrfs file system.
	Btrfs func(dir string) bool
	// Rename gives the running computer its name.
	Rename func(name string) error
	// Sync writes everything to the disk.
	Sync func()

	plan    *Plan
	shown   string
	touched []string // files that need their label
	step    func()   // before every change; for tests
}

// What the person reads while the computer starts.
var (
	sayBegin    = text.New("İlk açılış hazırlanıyor", "Getting ready for the first start")
	sayAccount  = text.New("Hesabın oluşturuluyor", "Creating your account")
	saySettings = text.New("Dil, klavye ve saat ayarlanıyor", "Setting language, keyboard and time")
	sayMemo     = text.New("Memo hazırlanıyor", "Preparing Memo")
	sayLabels   = text.New("Dosyalar düzenleniyor", "Putting your files in order")
	sayFailed   = text.New("Hesabın oluşturulamadı. Bilgisayarı yeniden başlat, yine olmazsa Hale’yi yeniden kur.",
		"Your account could not be created. Restart the computer. If that does not help, install Hale again.")
	sayDamaged = text.New("Kurulum bilgileri okunamadı. Hale’yi yeniden kur.",
		"What was chosen during installation cannot be read. Install Hale again.")
)

// Do carries out what the installer left to do. Without a file there is nothing.
func (s *Setup) Do(ctx context.Context) error {
	p, err := read(s.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = p.User.check()
	}
	if err != nil {
		s.plan = &Plan{Language: "tr"}
		s.say(ctx, sayDamaged)
		return err
	}
	s.plan = p
	if bad := p.mend(s.Root); len(bad) > 0 {
		s.Log.Warn("some choices cannot be used and were replaced", "fields", strings.Join(bad, " "))
	}
	s.say(ctx, sayBegin)

	s.say(ctx, sayAccount)
	who, err := s.account(ctx)
	if err != nil {
		s.say(ctx, sayFailed)
		return err
	}
	// From here on somebody can use the computer. What does not work now is
	// written to the log, and nothing keeps the login screen away.
	s.say(ctx, saySettings)
	s.settings(ctx)
	s.try("picture", s.picture())
	s.login()
	if len(p.Memo) > 0 {
		s.say(ctx, sayMemo)
		s.assistant(ctx, who)
	}
	s.apps()
	s.remember()
	s.say(ctx, sayLabels)
	s.labels(ctx)
	if err := s.remove(File); err != nil {
		return err
	}
	s.Sync()
	s.quiet(ctx)
	return nil
}

func (s *Setup) path(name string) string { return filepath.Join(s.Root, name) }

func (s *Setup) before() {
	if s.step != nil {
		s.step()
	}
}

// write replaces a file as a whole.
func (s *Setup) write(name, content string, perm os.FileMode) error {
	s.before()
	full := s.path(name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	s.touched = append(s.touched, "/"+name)
	return atomicfile.Write(full, []byte(content), perm)
}

// remove deletes a file for good.
func (s *Setup) remove(name string) error {
	s.before()
	if !exists(filepath.Dir(s.path(name))) {
		return nil
	}
	return atomicfile.Remove(s.path(name))
}

// save writes the plan back, without what is not needed any more.
func (s *Setup) save() error {
	raw, err := json.MarshalIndent(s.plan, "", "  ")
	if err != nil {
		return err
	}
	s.Sync() // what replaces it must be on the disk before a secret goes
	return s.write(File, string(raw)+"\n", 0o600)
}

// must runs a program that has to succeed.
func (s *Setup) must(ctx context.Context, c Command) error {
	s.before()
	if c.Limit == 0 {
		c.Limit = time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, c.Limit)
	defer cancel()
	out, err := s.Run(ctx, c)
	if err != nil {
		if s.plan != nil {
			for _, secret := range s.plan.secrets() {
				out = strings.ReplaceAll(out, secret, "…")
			}
		}
		s.Log.Error("a program did not succeed", "program", filepath.Base(c.Args[0]), "error", err, "output", text.Clean(out, 500))
	}
	return err
}

// try reports what goes wrong and goes on.
func (s *Setup) try(what string, err error) {
	if err != nil {
		s.Log.Error("a setting could not be made", "setting", what, "error", err)
	}
}

// say shows a sentence on the splash.
func (s *Setup) say(ctx context.Context, what text.T) {
	s.Log.Info(what.EN)
	if s.shown == "" && !s.splash(ctx, "--ping") {
		return
	}
	s.quiet(ctx)
	s.shown = what.In(s.plan.Language)
	s.splash(ctx, "display-message", "--text="+s.shown)
}

func (s *Setup) quiet(ctx context.Context) {
	if s.shown != "" {
		s.splash(ctx, "hide-message", "--text="+s.shown)
	}
}

// splash talks to Plymouth, which may not be there and must not hold us up.
func (s *Setup) splash(ctx context.Context, args ...string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := s.Run(ctx, Command{Args: append([]string{"/usr/bin/plymouth"}, args...)})
	return err == nil
}

// assistant hands over what was chosen for the assistant, with the rights of the
// person. Its key is gone from the file afterwards, whether that worked or not.
func (s *Setup) assistant(ctx context.Context, who *Account) {
	const program = "/usr/lib/memo/setup"
	if isFile(s.path(program)) {
		s.try("assistant", s.must(ctx, Command{Args: []string{program}, Input: string(s.plan.Memo), As: who, Limit: 90 * time.Second}))
	} else {
		s.Log.Warn("the assistant is not installed")
	}
	s.plan.Memo = nil
	s.try("assistant", s.save())
}

// apps leaves the list of missing applications for the unit that installs them.
func (s *Setup) apps() {
	if len(s.plan.Apps) == 0 {
		return
	}
	raw, err := json.Marshal(list{Apps: s.plan.Apps})
	if err == nil {
		err = s.write(AppsFile, string(raw)+"\n", 0o600)
	}
	s.try("apps", err)
}

// remember makes the installation the first entry of the journal.
func (s *Setup) remember() {
	s.before()
	book, err := journal.Open(s.path(stateDir), journalMax)
	if err != nil {
		s.try("journal", err)
		return
	}
	defer book.Close()
	if len(book.List(1, 0, func(r journal.Record) bool { return r.Tool == "hale" && r.Action == "install" })) > 0 {
		return
	}
	s.try("journal", book.Put(journal.Record{Event: api.Event{ID: id.New(), Time: time.Now().UnixMilli(), Actor: api.ActorSystem, Tool: "hale", Action: "install",
		Title: text.New("Hale kuruldu", "Hale was installed"), Detail: text.New("Bilgisayarın kullanıma hazır.", "Your computer is ready to use."),
		State: api.StateDone, Undo: api.UndoNo}}))
}

// labels gives the files that the installer and this program wrote the labels
// that SELinux expects.
func (s *Setup) labels(ctx context.Context) {
	if !exists(s.path("sys/fs/selinux/enforce")) {
		return
	}
	args := append([]string{"/usr/bin/restorecon", "-RF", "-T", "0", "/var", "/etc/hale"}, s.touched...)
	s.try("labels", s.must(ctx, Command{Args: args, Limit: 20 * time.Minute}))
}

func exists(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}
