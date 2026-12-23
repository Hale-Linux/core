package action

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

const toolNetwork = "sys_network_security"

var (
	portArg = Arg{Name: "port", Required: true, Check: port}
	zoneArg = Arg{Name: "zone", Required: true, Check: matches(regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`), "zone")}
)

var network = []*Def{
	{Tool: toolNetwork, Name: "audit", Tier: policy.Read, Plan: networkAudit},
	{Tool: toolNetwork, Name: "firewall_add_port", Tier: policy.System, Lane: "firewall", Args: []Arg{portArg}, Plan: portOpen},
	{Tool: toolNetwork, Name: "firewall_remove_port", Tier: policy.System, Internal: true, Lane: "firewall", Args: []Arg{portArg, zoneArg}, Plan: portClose},
	{Tool: toolNetwork, Name: "sandbox_run", Tier: policy.Session, Limit: 10 * time.Minute,
		Args: []Arg{{Name: "work_dir", Check: workDir}, {Name: "command", Required: true, Check: command}, {Name: "allow_net", Check: yesNo}}, Plan: sandboxRun},
}

// listener is a program that waits for connections.
type listener struct {
	Proto     string `json:"proto"`
	Address   string `json:"address"`
	Port      uint16 `json:"port"`
	Program   string `json:"program,omitempty"`
	Reachable bool   `json:"reachable_from_network"`
}

var processName = regexp.MustCompile(`\(\("([^"]+)"`)

func listeners(ctx context.Context, w *World, programs bool) ([]listener, error) {
	args := []string{"/usr/bin/ss", "--no-header", "--listening", "--tcp", "--udp", "--numeric"}
	if programs {
		args = append(args, "--processes")
	}
	out, err := w.Programs.Run(ctx, Program{Look: true, Args: args})
	if err != nil {
		return nil, err
	}
	var all []listener
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		i := strings.LastIndexByte(f[4], ':')
		if i < 0 {
			continue
		}
		n, err := strconv.ParseUint(f[4][i+1:], 10, 16)
		if err != nil {
			continue
		}
		l := listener{Proto: f[0], Address: strings.Trim(f[4][:i], "[]"), Port: uint16(n)}
		if m := processName.FindStringSubmatch(line); m != nil {
			l.Program = text.Clean(m[1], 40)
		}
		if !slices.Contains(all, l) {
			all = append(all, l)
		}
	}
	return all, nil
}

// local reports addresses nobody outside this computer can reach.
func (l listener) local() bool {
	host, _, _ := strings.Cut(l.Address, "%")
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}

// covers reports whether a list such as 80/tcp, 6000-6010/udp has a port.
func covers(ports []string, n uint16, proto string) bool {
	return slices.ContainsFunc(ports, func(p string) bool {
		numbers, kind, _ := strings.Cut(p, "/")
		first, last, isRange := strings.Cut(numbers, "-")
		if !isRange {
			last = first
		}
		a, err1 := strconv.ParseUint(first, 10, 16)
		b, err2 := strconv.ParseUint(last, 10, 16)
		return kind == proto && err1 == nil && err2 == nil && uint64(n) >= a && uint64(n) <= b
	})
}

var servicePort = regexp.MustCompile(`<port\s[^>]*>`)
var xmlAttribute = regexp.MustCompile(`(port|protocol)="([^"]*)"`)

// allowed lists every port a zone lets in, also those that belong to a service.
func (w *World) allowed(z Zone) []string {
	ports := slices.Clone(z.Ports)
	for _, s := range z.Services {
		if strings.ContainsAny(s, "/.") {
			continue
		}
		raw := readText(w.path("/etc/firewalld/services/" + s + ".xml"))
		if raw == "" {
			raw = readText(w.path("/usr/lib/firewalld/services/" + s + ".xml"))
		}
		for _, tag := range servicePort.FindAllString(raw, -1) {
			v := map[string]string{}
			for _, a := range xmlAttribute.FindAllStringSubmatch(tag, -1) {
				v[a[1]] = a[2]
			}
			if v["port"] != "" {
				ports = append(ports, v["port"]+"/"+v["protocol"])
			}
		}
	}
	return ports
}

func networkAudit(_ context.Context, w *World, c Call) (*Plan, error) {
	return &Plan{Titles: looking("Ağdan görünenlere bakılacak", "Look at what is reachable from the network"), Undo: undoNil,
		Do: func(ctx context.Context, _ func(text.T)) (Result, error) {
			all, err := listeners(ctx, w, c.Admin)
			if err != nil {
				return Result{}, problem("Açık portlar okunamadı.", "The open ports cannot be read.", err.Error())
			}
			report := struct {
				Firewall  string     `json:"firewall"`
				Zone      string     `json:"zone,omitempty"`
				Ports     []string   `json:"open_ports"`
				Services  []string   `json:"open_services"`
				Listening []listener `json:"listening"`
			}{Firewall: "on", Ports: []string{}, Services: []string{}, Listening: []listener{}}
			zone, zoneErr := w.Firewall.Zone(ctx)
			if zoneErr != nil {
				report.Firewall = "off or not reachable"
			} else {
				report.Zone = zone.Name
				report.Ports, report.Services = append(report.Ports, zone.Ports...), append(report.Services, zone.Services...)
			}
			open := w.allowed(zone)
			for _, l := range all {
				l.Reachable = !l.local() && (zoneErr != nil || covers(open, l.Port, l.Proto))
				report.Listening = append(report.Listening, l)
			}
			raw, err := json.Marshal(report)
			return Result{Output: string(raw)}, err
		}}, nil
}

// portName is a port as people write it: 8080, or 6881-6889 (UDP).
func portName(p string) text.T {
	numbers, proto, _ := strings.Cut(p, "/")
	if proto == "udp" {
		numbers += " (UDP)"
	}
	return text.Same(numbers)
}

func portOpen(ctx context.Context, w *World, c Call) (*Plan, error) {
	p := c.Args["port"]
	numbers, proto, _ := strings.Cut(p, "/")
	first, last, isRange := strings.Cut(numbers, "-")
	zone, err := w.Firewall.Zone(ctx)
	if err != nil {
		return nil, problem("Güvenlik duvarına ulaşılamadı.", "The firewall cannot be reached.", err.Error())
	}
	plan := &Plan{Undo: undoYes, Titles: Titles{text.New("%s portu dışarıya açılacak", "Port %s will be opened to the network"), text.New("%s portu açılıyor", "Opening port %s"),
		text.New("%s portu dışarıya açıldı", "Port %s is open to the network"), text.New("%s portu açılamadı", "Port %s could not be opened"), text.New("%s portu açılmadı", "Port %s was not opened")}.of(portName(p))}
	a, _ := strconv.Atoi(first)
	b := a
	if isRange {
		b, _ = strconv.Atoi(last)
	}
	allowed, open := w.allowed(zone), true
	for n := a; n <= b && open; n++ {
		open = covers(allowed, uint16(n), proto)
	}
	if open {
		plan.Nothing = text.New("Zaten açık.", "It is already open.")
		return plan, nil
	}
	happens := text.New("Aynı ağdaki herkes bu porttan bilgisayarına bağlanabilir.", "Anyone on the same network can connect to your computer through it.")
	if all, err := listeners(ctx, w, true); err == nil && !isRange {
		i := slices.IndexFunc(all, func(l listener) bool { return int(l.Port) == a && l.Proto == proto && l.Program != "" })
		if i >= 0 {
			happens = text.New("Aynı ağdaki herkes şu programa bağlanabilir: %s.", "Anyone on the same network can connect to this program: %s.").With(all[i].Program)
		} else {
			happens = text.New("Aynı ağdaki herkes bu porttan bağlanabilir. Şu an orada çalışan bir program yok.", "Anyone on the same network can connect through it. No program is waiting there now.")
		}
	}
	plan.Rows = []api.Row{{Label: labelChange, Text: text.New("Güvenlik duvarında bir istisna açılır, bilgisayar yeniden açılınca da kalır.", "The firewall gets an exception that stays after a restart."), Code: p},
		{Label: labelHappens, Text: happens}}
	if b-a >= 100 {
		plan.Tier = policy.Critical
		plan.Rows = append(plan.Rows, api.Row{Label: labelCare, Text: text.New("Tek seferde %d port açılıyor.", "This opens %d ports at once.").With(b - a + 1)})
	}
	plan.Do = func(ctx context.Context, _ func(text.T)) (Result, error) {
		return changePort(ctx, w, zone.Name, p, true)
	}
	return plan, nil
}

func portClose(ctx context.Context, w *World, c Call) (*Plan, error) {
	p, zoneName := c.Args["port"], c.Args["zone"]
	return &Plan{Undo: undoNo, Titles: Titles{text.New("%s portu kapatılacak", "Port %s will be closed"), text.New("%s portu kapatılıyor", "Closing port %s"),
		text.New("%s portu kapatıldı", "Port %s is closed"), text.New("%s portu kapatılamadı", "Port %s could not be closed"), text.New("%s portu kapatılmadı", "Port %s was not closed")}.of(portName(p)),
		Rows: []api.Row{{Label: labelChange, Text: text.New("Güvenlik duvarındaki istisna kaldırılır.", "The exception in the firewall is removed."), Code: p},
			row(labelHappens, "Başka bilgisayarlar bu porttan artık bağlanamaz.", "Other computers can no longer connect through it.")},
		Do: func(ctx context.Context, _ func(text.T)) (Result, error) {
			return changePort(ctx, w, zoneName, p, false)
		}}, nil
}

func changePort(ctx context.Context, w *World, zone, p string, open bool) (Result, error) {
	numbers, proto, _ := strings.Cut(p, "/")
	if err := w.Firewall.Port(ctx, zone, numbers, proto, open); err != nil {
		return Result{}, problem("Güvenlik duvarı değiştirilemedi.", "The firewall could not be changed.", err.Error())
	}
	if now, err := w.Firewall.Zone(ctx); err != nil {
		return Result{}, problem("Güvenlik duvarına ulaşılamadı.", "The firewall cannot be reached.", err.Error())
	} else if now.Name == zone && slices.Contains(now.Ports, p) != open {
		return Result{}, problem("Güvenlik duvarı değişikliği kabul etmedi.", "The firewall did not take the change.", fmt.Sprint(now.Ports))
	}
	if !open {
		return Result{Output: p + " is closed in zone " + zone + "."}, nil
	}
	return Result{Output: p + " is open in zone " + zone + ".", Detail: text.New("İşin bitince Akış’tan kapatabilirsin.", "When you are done, close it from the flow."),
		Back: back(toolNetwork, "firewall_remove_port", map[string]string{"port": p, "zone": zone})}, nil
}

var errFolder = errors.New("work_dir must be a folder inside the home folder, not a hidden one and not the home folder itself")

// workFolder finds the folder a sandbox may write to.
func workFolder(home, dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(home, strings.TrimPrefix(dir, "~/"))
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", errFolder
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", errFolder
	}
	rel, err := filepath.Rel(realHome, real)
	if err != nil || rel == "." || slices.ContainsFunc(strings.Split(rel, "/"), func(part string) bool { return strings.HasPrefix(part, ".") }) {
		return "", errFolder
	}
	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return "", errFolder
	}
	return real, nil
}

func sandboxRun(_ context.Context, w *World, c Call) (*Plan, error) {
	cmd, net := c.Args["command"], c.Args["allow_net"] == "true"
	folder := ""
	if dir := c.Args["work_dir"]; dir != "" {
		person, err := w.People.Person(c.UID)
		if err != nil {
			return nil, err
		}
		if folder, err = workFolder(w.path(person.Home), dir); err != nil {
			return nil, problem("Bu klasör kapalı alanda kullanılamaz.", "This folder cannot be used in the sandbox.", err.Error())
		}
	}
	args := []string{"/usr/bin/bwrap", "--unshare-all", "--die-with-parent", "--new-session", "--clearenv",
		"--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin", "--symlink", "usr/bin", "/sbin", "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64"}
	for _, f := range []string{"/etc/alternatives", "/etc/ld.so.cache", "/etc/nsswitch.conf", "/etc/pki", "/etc/ssl", "/etc/crypto-policies", "/etc/localtime"} {
		args = append(args, "--ro-bind-try", f, f)
	}
	args = append(args, "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--tmpfs", "/run")
	reach := text.New("Hiçbir dosyana ulaşamaz, internete çıkamaz.", "It cannot reach your files or the internet.")
	if folder != "" {
		args = append(args, "--bind", folder, "/work")
		reach = text.New("Yalnızca aşağıdaki klasöre ulaşabilir, internete çıkamaz.", "It can only reach the folder below, not the internet.")
	} else {
		args = append(args, "--tmpfs", "/work")
	}
	if net {
		args = append(args, "--share-net", "--ro-bind-try", "/etc/resolv.conf", "/etc/resolv.conf", "--ro-bind-try", "/etc/hosts", "/etc/hosts")
		reach = text.New("Dosyalarına ulaşamaz ama internete çıkabilir.", "It cannot reach your files but can use the internet.")
		if folder != "" {
			reach = text.New("Yalnızca aşağıdaki klasöre ulaşabilir ve internete çıkabilir.", "It can reach the folder below and the internet, nothing else.")
		}
	}
	args = append(args, "--chdir", "/work", "--setenv", "HOME", "/tmp", "--setenv", "PATH", "/usr/bin", "--setenv", "LANG", "C.UTF-8", "--setenv", "TERM", "dumb",
		"--", "/bin/sh", "-c", cmd)
	rows := []api.Row{{Label: labelCommand, Text: reach, Code: text.Code(cmd, 1500)}}
	if folder != "" {
		rows = append(rows, api.Row{Label: text.New("Klasör", "Folder"), Text: text.New("Komut buradaki dosyaları değiştirebilir.", "The command may change the files in here."), Code: text.Code(folder, 300)})
	}
	return &Plan{Undo: undoNo, Rows: rows,
		Titles: Titles{text.New("Kapalı alanda bir komut denenecek", "A command will be tried in a sandbox"), text.New("Kapalı alanda bir komut deneniyor", "Trying a command in a sandbox"),
			text.New("Kapalı alanda bir komut denendi", "A command was tried in a sandbox"), text.New("Kapalı alanda denenen komut hata verdi", "A command failed in the sandbox"),
			text.New("Komut denenmedi", "The command was not tried")},
		Do: func(ctx context.Context, _ func(text.T)) (Result, error) {
			out, err := w.Programs.Run(ctx, Program{As: c.UID, Name: "sandbox", Args: args, Merge: true, Limits: []string{"MemoryMax=4G", "TasksMax=1024"}})
			if err != nil {
				return Result{}, commandFailed(err, out)
			}
			return Result{Output: out, Detail: text.Same(text.Clean(cmd, 80))}, nil
		}}, nil
}
