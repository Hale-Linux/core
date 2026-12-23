package action

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

const toolPackages = "sys_package_env"

var (
	appArg = Arg{Name: "app_id", Required: true, Check: app}
	boxArg = Arg{Name: "name", Required: true, Check: boxName}
)

var packages = []*Def{
	{Tool: toolPackages, Name: "flatpak_install", Tier: policy.Session, Admin: true, Lane: "apps", Limit: time.Hour, Args: []Arg{appArg}, Plan: appInstall},
	{Tool: toolPackages, Name: "flatpak_remove", Tier: policy.Session, Admin: true, Lane: "apps", Limit: 15 * time.Minute, Args: []Arg{appArg}, Plan: appRemove},
	{Tool: toolPackages, Name: "distrobox_create", Tier: policy.Session, Lane: "boxes", Limit: time.Hour,
		Args: []Arg{boxArg, {Name: "template", Required: true, Check: boxName}}, Plan: boxCreate},
	{Tool: toolPackages, Name: "distrobox_exec", Tier: policy.Session, Limit: 30 * time.Minute,
		Args: []Arg{boxArg, {Name: "command", Required: true, Check: command}}, Plan: boxRun},
	{Tool: toolPackages, Name: "distrobox_remove", Tier: policy.Session, Internal: true, Lane: "boxes", Limit: 5 * time.Minute, Args: []Arg{boxArg}, Plan: boxRemove},
}

// said is what a program's complaint means for the person.
var said = []struct {
	part string
	text text.T
}{
	{"no remote refs found", text.New("Flathub’da bu adda bir uygulama yok.", "There is no app with this name on Flathub.")},
	{"nothing matches", text.New("Flathub’da bu adda bir uygulama yok.", "There is no app with this name on Flathub.")},
	{"no space left", text.New("Diskte yeterli boş yer yok.", "There is not enough free space.")},
	{"not enough space", text.New("Diskte yeterli boş yer yok.", "There is not enough free space.")},
	{"not enough disk space", text.New("Diskte yeterli boş yer yok.", "There is not enough free space.")},
	{"could not resolve", text.New("İnternete ulaşılamadı.", "The internet cannot be reached.")},
	{"couldn't resolve", text.New("İnternete ulaşılamadı.", "The internet cannot be reached.")},
	{"no such host", text.New("İnternete ulaşılamadı.", "The internet cannot be reached.")},
	{"network is unreachable", text.New("İnternete ulaşılamadı.", "The internet cannot be reached.")},
	{"temporary failure in name resolution", text.New("İnternete ulaşılamadı.", "The internet cannot be reached.")},
	{"error sending request", text.New("Güncelleme sunucusuna ulaşılamadı.", "The update server cannot be reached.")},
	{"connection timed out", text.New("Sunucu yanıt vermedi.", "The server did not answer.")},
	{"timeout was reached", text.New("Sunucu yanıt vermedi.", "The server did not answer.")},
	{"signature", text.New("Dosyanın imzası doğrulanamadı.", "The signature of the file could not be verified.")},
	{"is running", text.New("Uygulama açık. Kapatıp yeniden dene.", "The app is open. Close it and try again.")},
}

// failure turns the error of a program into one a person understands.
func failure(err error, tr, en string) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	low := strings.ToLower(err.Error())
	for _, s := range said {
		if strings.Contains(low, s.part) {
			return &Problem{Text: s.text, Output: err.Error()}
		}
	}
	return problem(tr, en, err.Error())
}

func (w *World) path(name string) string { return filepath.Join(w.Root, name) }

func (w *World) installed(id string) bool {
	_, err := os.Stat(w.path("/var/lib/flatpak/app/" + id + "/current"))
	return err == nil
}

// appName is what people call an app. An installed one knows its own name; for
// another the last meaningful part of its id has to do.
func (w *World) appName(id string) text.T {
	if raw, err := os.ReadFile(w.path("/var/lib/flatpak/exports/share/applications/" + id + ".desktop")); err == nil {
		if name := desktopName(string(raw)); !name.Empty() {
			return name
		}
	}
	parts := strings.Split(id, ".")
	name := parts[len(parts)-1]
	if slices.Contains([]string{"desktop", "app", "client", "application", "linux", "gui"}, strings.ToLower(name)) {
		name = parts[len(parts)-2]
	}
	name = strings.ReplaceAll(name, "_", " ")
	if name == strings.ToLower(name) {
		name = strings.ToUpper(name[:1]) + name[1:]
	}
	return text.Same(text.Clean(name, 40))
}

// desktopName reads the name out of a .desktop file.
func desktopName(content string) text.T {
	var name text.T
	main := false
	for line := range strings.Lines(content) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			main = line == "[Desktop Entry]"
		}
		if !main {
			continue
		}
		if v, ok := strings.CutPrefix(line, "Name="); ok {
			name.EN = text.Clean(v, 40)
		}
		if v, ok := strings.CutPrefix(line, "Name[tr]="); ok {
			name.TR = text.Clean(v, 40)
		}
	}
	if name.TR == "" {
		name.TR = name.EN
	}
	return name
}

var (
	installTitles = Titles{text.New("%s kurulacak", "%s will be installed"), text.New("%s kuruluyor", "Installing %s"),
		text.New("%s kuruldu", "%s installed"), text.New("%s kurulamadı", "%s could not be installed"), text.New("%s kurulmadı", "%s was not installed")}
	removeTitles = Titles{text.New("%s kaldırılacak", "%s will be removed"), text.New("%s kaldırılıyor", "Removing %s"),
		text.New("%s kaldırıldı", "%s removed"), text.New("%s kaldırılamadı", "%s could not be removed"), text.New("%s kaldırılmadı", "%s was not removed")}
)

func appInstall(_ context.Context, w *World, c Call) (*Plan, error) {
	id := c.Args["app_id"]
	plan := &Plan{Titles: installTitles.of(w.appName(id)), Undo: undoYes,
		Rows: []api.Row{
			{Label: labelChange, Text: text.New("Uygulama bu bilgisayardaki herkes için kurulur.", "The app is installed for everybody on this computer."), Code: id},
			row(labelHappens, "Flathub’dan indirilir. Sistem dosyalarına dokunmaz.", "It is downloaded from Flathub. System files are not touched."),
		}}
	if slices.ContainsFunc(w.Policy.Apps.Refuse, func(p string) bool { ok, _ := path.Match(p, id); return ok }) {
		plan.Refuse = text.New("Bu uygulama bu bilgisayarda kapalı.", "This app is not allowed on this computer.")
		return plan, nil
	}
	if w.installed(id) {
		plan.Nothing = text.New("Zaten kurulu.", "It is already installed.")
		return plan, nil
	}
	plan.Do = func(ctx context.Context, say func(text.T)) (Result, error) {
		say(text.New("İndiriliyor.", "Downloading."))
		_, err := w.Programs.Run(ctx, Program{Name: "flatpak-install", Limits: quietly(c.UID), Line: func(line string) {
			if strings.HasPrefix(line, "Installing ") && !strings.Contains(line, id) {
				say(text.New("Gerekli parçalar indiriliyor.", "Downloading what it needs."))
			} else if strings.HasPrefix(line, "Installing ") {
				say(text.New("Uygulamanın kendisi indiriliyor.", "Downloading the app itself."))
			}
		}, Args: []string{"/usr/bin/flatpak", "install", "--system", "--app", "--noninteractive", "--assumeyes", w.Policy.Apps.Remote, id}})
		if err == nil && !w.installed(id) {
			err = errors.New("flatpak reported success but " + id + " is not there")
		}
		if err != nil {
			return Result{}, failure(err, "Uygulama kurulamadı, hiçbir şey değişmedi.", "The app was not installed. Nothing was changed.")
		}
		return Result{Output: id + " is installed.", Title: installTitles.of(w.appName(id)),
			Detail: text.New("Uygulamaların arasında bulabilirsin.", "You will find it among your apps."),
			Back:   back(toolPackages, "flatpak_remove", map[string]string{"app_id": id})}, nil
	}
	return plan, nil
}

func appRemove(_ context.Context, w *World, c Call) (*Plan, error) {
	id := c.Args["app_id"]
	plan := &Plan{Titles: removeTitles.of(w.appName(id)),
		Undo: api.PendingUndo{Possible: true, Text: text.New("Evet, yeniden kurulur. Verilerin yerinde kalır.", "Yes, it can be installed again. Your data stays.")},
		Rows: []api.Row{
			{Label: labelChange, Text: text.New("Uygulama bu bilgisayardaki herkes için kaldırılır.", "The app is removed for everybody on this computer."), Code: id},
			row(labelHappens, "Uygulamanın içindeki verilerin silinmez.", "Your data inside the app is not deleted."),
		}}
	if !w.installed(id) {
		plan.Nothing = text.New("Zaten kurulu değil.", "It is not installed anyway.")
		return plan, nil
	}
	plan.Do = func(ctx context.Context, _ func(text.T)) (Result, error) {
		_, err := w.Programs.Run(ctx, Program{Name: "flatpak-remove",
			Args: []string{"/usr/bin/flatpak", "uninstall", "--system", "--app", "--noninteractive", "--assumeyes", id}})
		if err == nil && w.installed(id) {
			err = errors.New("flatpak reported success but " + id + " is still there")
		}
		if err != nil {
			return Result{}, failure(err, "Uygulama kaldırılamadı.", "The app could not be removed.")
		}
		return Result{Output: id + " is removed. Its data was kept.", Detail: text.New("Uygulamanın verileri duruyor.", "The data of the app was kept."),
			Back: back(toolPackages, "flatpak_install", map[string]string{"app_id": id})}, nil
	}
	return plan, nil
}

// boxes lists the developer boxes of a person.
func boxes(ctx context.Context, w *World, uid uint32) ([]string, error) {
	out, err := w.Programs.Run(ctx, Program{As: uid, Name: "podman", Args: []string{"/usr/bin/podman", "ps", "--all", "--format", "{{.Names}}"}})
	if err != nil {
		return nil, problem("Çalışma ortamlarına ulaşılamadı.", "The workspaces cannot be reached.", err.Error())
	}
	return strings.Fields(out), nil
}

func boxCreate(ctx context.Context, w *World, c Call) (*Plan, error) {
	name, template := c.Args["name"], c.Args["template"]
	image, ok := w.Policy.Boxes[template]
	if !ok {
		var known []string
		for t := range w.Policy.Boxes {
			known = append(known, t)
		}
		return nil, problem("Böyle bir çalışma ortamı yok.", "There is no such kind of workspace.", "templates: "+strings.Join(sorted(known), ", "))
	}
	plan := &Plan{Undo: undoYes,
		Titles: Titles{text.New("%s çalışma ortamı kurulacak", "The workspace %s will be set up"), text.New("%s çalışma ortamı kuruluyor", "Setting up the workspace %s"),
			text.New("%s çalışma ortamı kuruldu", "The workspace %s is ready"), text.New("%s çalışma ortamı kurulamadı", "The workspace %s could not be set up"),
			text.New("%s çalışma ortamı kurulmadı", "The workspace %s was not set up")}.of(text.Same(name)),
		Rows: []api.Row{
			{Label: labelChange, Text: text.New("Geliştirme araçları için ayrı bir ortam kurulur. Sistemin kendisi değişmez.", "A separate place for developer tools is set up. The system itself does not change."), Code: image},
			row(labelHappens, "Araçlar indirilir, birkaç dakika sürebilir.", "The tools are downloaded, which can take a few minutes."),
		}}
	have, err := boxes(ctx, w, c.UID)
	if err != nil {
		return nil, err
	}
	if slices.Contains(have, name) {
		plan.Nothing = text.New("Bu ortam zaten kurulu.", "This workspace is already there.")
		return plan, nil
	}
	plan.Do = func(ctx context.Context, say func(text.T)) (Result, error) {
		args := []string{"/usr/bin/distrobox", "create", "--yes", "--no-entry", "--name", name, "--image", image}
		if extra := w.Policy.BoxPackages[template]; extra != "" {
			args = append(args, "--additional-packages", extra)
		}
		say(text.New("İndiriliyor.", "Downloading."))
		_, err := w.Programs.Run(ctx, Program{As: c.UID, Name: "distrobox-create", Args: args})
		if err == nil {
			// The first visit installs the tools.
			say(text.New("Araçlar kuruluyor.", "Installing the tools."))
			_, err = w.Programs.Run(ctx, Program{As: c.UID, Name: "distrobox-setup", Args: []string{"/usr/bin/distrobox", "enter", "--no-tty", "--name", name, "--", "true"}})
		}
		if err != nil {
			// Half a workspace is of no use to anybody.
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			_, _ = w.Programs.Run(clean, Program{As: c.UID, Name: "distrobox-remove", Args: []string{"/usr/bin/distrobox", "rm", "--force", name}})
			return Result{}, failure(err, "Çalışma ortamı kurulamadı.", "The workspace could not be set up.")
		}
		return Result{Output: fmt.Sprintf("The box %q is ready. Run commands in it with distrobox_exec.", name),
			Detail: text.New("Terminalde “distrobox enter %s” ile girebilirsin.", "Enter it with “distrobox enter %s” in a terminal.").With(name),
			Back:   back(toolPackages, "distrobox_remove", map[string]string{"name": name})}, nil
	}
	return plan, nil
}

func boxRun(ctx context.Context, w *World, c Call) (*Plan, error) {
	name, cmd := c.Args["name"], c.Args["command"]
	have, err := boxes(ctx, w, c.UID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(have, name) {
		return nil, problem("Bu adda bir çalışma ortamı yok.", "There is no workspace with this name.", "boxes: "+strings.Join(have, ", "))
	}
	return &Plan{Undo: undoNo,
		Titles: Titles{text.New("%s ortamında bir komut çalıştırılacak", "A command will run in %s"), text.New("%s ortamında bir komut çalışıyor", "Running a command in %s"),
			text.New("%s ortamında bir komut çalıştı", "A command ran in %s"), text.New("%s ortamındaki komut başarısız oldu", "A command in %s failed"),
			text.New("%s ortamında komut çalıştırılmadı", "No command ran in %s")}.of(text.Same(name)),
		Rows: []api.Row{
			{Label: labelCommand, Text: text.New("Senin yetkinle çalışır, dosyalarına ulaşabilir.", "It runs as you and can reach your files."), Code: text.Code(cmd, 1500)},
		},
		Do: func(ctx context.Context, _ func(text.T)) (Result, error) {
			out, err := w.Programs.Run(ctx, Program{As: c.UID, Name: "distrobox-exec", Merge: true,
				Args: []string{"/usr/bin/distrobox", "enter", "--no-tty", "--name", name, "--", "/bin/sh", "-c", cmd}})
			if err != nil {
				return Result{}, commandFailed(err, out)
			}
			return Result{Output: out, Detail: text.Same(text.Clean(cmd, 80))}, nil
		}}, nil
}

// commandFailed keeps what a command printed before it failed.
func commandFailed(err error, out string) error {
	var exit *ExitError
	if !errors.As(err, &exit) {
		return failure(err, "Komut çalıştırılamadı.", "The command could not be run.")
	}
	return &Problem{Text: text.New("Komut hata verdi.", "The command failed."), Output: fmt.Sprintf("exit code %d\n%s", exit.Code, out)}
}

func boxRemove(ctx context.Context, w *World, c Call) (*Plan, error) {
	name := c.Args["name"]
	have, err := boxes(ctx, w, c.UID)
	if err != nil {
		return nil, err
	}
	plan := &Plan{Undo: undoNo,
		Titles: Titles{text.New("%s çalışma ortamı kaldırılacak", "The workspace %s will be removed"), text.New("%s çalışma ortamı kaldırılıyor", "Removing the workspace %s"),
			text.New("%s çalışma ortamı kaldırıldı", "The workspace %s was removed"), text.New("%s çalışma ortamı kaldırılamadı", "The workspace %s could not be removed"),
			text.New("%s çalışma ortamı kaldırılmadı", "The workspace %s was not removed")}.of(text.Same(name)),
		Rows: []api.Row{row(labelChange, "Ortama kurulan araçlar silinir. Dosyaların kalır.", "The tools installed in it are deleted. Your files stay.")},
	}
	if !slices.Contains(have, name) {
		plan.Nothing = text.New("Zaten yok.", "It is not there anyway.")
		return plan, nil
	}
	plan.Do = func(ctx context.Context, _ func(text.T)) (Result, error) {
		if _, err := w.Programs.Run(ctx, Program{As: c.UID, Name: "distrobox-remove", Args: []string{"/usr/bin/distrobox", "rm", "--force", name}}); err != nil {
			return Result{}, failure(err, "Çalışma ortamı kaldırılamadı.", "The workspace could not be removed.")
		}
		return Result{Output: "The box " + name + " is removed.", Detail: text.New("Dosyaların yerinde.", "Your files are still there.")}, nil
	}
	return plan, nil
}
