package computer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/action"
)

func write(t *testing.T, name, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func people(t *testing.T) *People {
	me := strconv.Itoa(os.Getuid())
	return &People{
		Passwd: write(t, "passwd", "root:x:0:0:Super User:/root:/bin/bash\nbroken\nada:x:1001:1001:Ada:/var/home/ada:/usr/bin/fish\n"+
			"deniz:x:1000:1000:Deniz Kaya:/var/home/deniz:/usr/bin/fish\nodd:x:1002:none:Odd:/var/home/odd:/bin/sh\nme:x:4242"+me+":0:Me:/:/bin/sh\n", 0o644),
		Group: write(t, "group", "root:x:0:\nwheel:x:10:deniz\nvideo:x:39:ada,deniz\nbroken\ndeniz:x:1000:\n", 0o644),
	}
}

func TestPeople(t *testing.T) {
	p := people(t)
	got, err := p.Person(1000)
	if want := (action.Person{UID: 1000, GID: 1000, Name: "deniz", Home: "/var/home/deniz"}); err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
	a, err := p.account(1000)
	if err != nil || !slices.Equal(a.groups, []uint32{1000, 10, 39}) || a.shell != "/usr/bin/fish" {
		t.Errorf("got %+v, %v", a, err)
	}
	if !p.Admin(1000) || p.Admin(1001) || p.Admin(1002) || p.Admin(5) {
		t.Error("only members of wheel administer the computer")
	}
	for _, uid := range []uint32{5, 1002} {
		if _, err := p.Person(uid); err == nil {
			t.Errorf("%d is nobody", uid)
		}
	}
	p.Group = "/nowhere"
	if p.Admin(1000) {
		t.Error("in doubt, nobody is an administrator")
	}
}

// programs has a systemd-run that writes down how it was called and then runs
// the command itself. Like systemd it opens a file for it.
func programs(t *testing.T) (*Programs, func() []string) {
	calls := filepath.Join(t.TempDir(), "calls")
	runner := write(t, "systemd-run", `#!/bin/sh
echo "run $*" >>`+calls+`
while [ "$1" != "--" ]; do
	case $1 in --property=OpenFile=*) file=${1#--property=OpenFile=}; esac
	shift
done
shift
if [ -n "$file" ]; then exec 3<>"${file%:progress}"; fi
exec "$@"
`, 0o755)
	control := write(t, "systemctl", "#!/bin/sh\necho \"control $*\" >>"+calls+"\npkill -P $PPID -f '^/usr/bin/sleep 987$'\n", 0o755)
	return &Programs{People: people(t), Runner: runner, Control: control, Bind: "haled.service", Pipes: t.TempDir()}, func() []string {
		raw, _ := os.ReadFile(calls)
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
}

// What a program reads is handed on and stands in no command line.
func TestInput(t *testing.T) {
	r, calls := programs(t)
	out, err := r.Run(t.Context(), action.Program{Name: "design", Input: "{\"a\":1}\n", Args: []string{"/usr/bin/cat"}})
	if err != nil || out != "{\"a\":1}\n" || strings.Contains(strings.Join(calls(), "\n"), `"a"`) {
		t.Errorf("%q, %v, called %q", out, err, calls())
	}
}

func TestRunsPrograms(t *testing.T) {
	r, calls := programs(t)
	out, err := r.Run(t.Context(), action.Program{Look: true, Args: []string{"/usr/bin/printf", "%s|", "$HOME", "a b", "*", ";id"}})
	if err != nil || out != "$HOME|a b|*|;id|" {
		t.Errorf("got %q, %v", out, err)
	}
	if got := calls(); got[0] != "" {
		t.Errorf("looking needs no unit: %q", got)
	}

	var lines []string
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	out, err = r.Run(ctx, action.Program{Name: "try", Limits: []string{"MemoryMax=1G"}, Line: func(l string) { lines = append(lines, l) },
		Args: []string{"/usr/bin/printf", "one\r two \nthree\n\nfour"}})
	if err != nil || out != "one\r two \nthree\n\nfour" || !slices.Equal(lines, []string{"one", "two", "three"}) {
		t.Errorf("got %q, %q, %v", out, lines, err)
	}
	call := calls()[0]
	for _, want := range []string{"--wait", "--pipe", "--collect", "--expand-environment=no", "--unit=hale-job-try-", "--property=BindsTo=haled.service",
		"--property=RuntimeMaxSec=8", "--property=MemoryMax=1G -- /usr/bin/printf"} {
		if !strings.Contains(call, want) {
			t.Errorf("%q is missing in %q", want, call)
		}
	}
	if strings.Contains(call, "--user") {
		t.Errorf("root does not work in a person's service manager: %q", call)
	}
}

func TestProgramsThatFail(t *testing.T) {
	r, _ := programs(t)
	fail := func(p action.Program) *action.ExitError {
		t.Helper()
		_, err := r.Run(t.Context(), p)
		var exit *action.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("got %v", err)
		}
		return exit
	}
	if e := fail(action.Program{Look: true, Args: []string{"/usr/bin/cat", "/does/not/exist"}}); e.Code != 1 || !strings.Contains(e.Text, "No such file") {
		t.Errorf("got %+v", e)
	}
	if e := fail(action.Program{Look: true, Merge: true, Args: []string{"/usr/bin/cat", "/does/not/exist"}}); e.Text != "" {
		t.Errorf("the text is in the output already: %+v", e)
	}
	for _, args := range [][]string{nil, {"cat"}, {"../bin/cat"}, {"/no/such/program"}} {
		if _, err := r.Run(t.Context(), action.Program{Look: true, Args: args}); err == nil {
			t.Errorf("%q ran", args)
		}
	}
	if _, err := r.Run(t.Context(), action.Program{Look: true, As: 77, Args: []string{"/usr/bin/true"}}); err == nil {
		t.Error("ran as nobody")
	}
}

func TestStopsWhatIsCancelled(t *testing.T) {
	r, calls := programs(t)
	for _, look := range []bool{true, false} {
		ctx, cancel := context.WithCancelCause(t.Context())
		why := errors.New("the person said so")
		time.AfterFunc(200*time.Millisecond, func() { cancel(why) })
		start := time.Now()
		_, err := r.Run(ctx, action.Program{Name: "long", Look: look, Args: []string{"/usr/bin/sleep", "987"}})
		if !errors.Is(err, why) || time.Since(start) > 4*time.Second {
			t.Errorf("look %t: %v after %s", look, err, time.Since(start))
		}
	}
	got := calls()
	if len(got) != 2 || !strings.HasPrefix(got[1], "control stop hale-job-long-") {
		t.Errorf("got %q", got)
	}
}

func TestOutputIsLimited(t *testing.T) {
	r, _ := programs(t)
	out, err := r.Run(t.Context(), action.Program{Look: true, Args: []string{"/usr/bin/seq", "1", "400000"}})
	if err != nil || len(out) > keepOutput || !strings.HasSuffix(out, "\n400000\n") {
		t.Errorf("got %d bytes, %v", len(out), err)
	}
	var n int
	w := &tail{keep: 100, line: func(s string) { n = len(s) }}
	for range 100 {
		_, _ = w.Write([]byte(strings.Repeat("x", 1000)))
	}
	_, _ = w.Write([]byte("\n"))
	if len(w.partial) != 0 || n > longest || w.buf.Len() > 300 {
		t.Errorf("a line without an end needs %d bytes and %d", n, w.buf.Len())
	}
}

// Only root can become somebody else, so this runs where the tests are root.
func TestBecomesThePerson(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	r, calls := programs(t)
	os.Chmod(filepath.Dir(r.Runner), 0o755)
	out, err := r.Run(t.Context(), action.Program{As: 1000, Look: true, Args: []string{"/usr/bin/id"}})
	if err != nil || !strings.HasPrefix(out, "uid=1000") || !strings.Contains(out, "gid=1000") || strings.Contains(out, "0(root)") {
		t.Errorf("got %q, %v", out, err)
	}
	out, err = r.Run(t.Context(), action.Program{As: 1000, Look: true, Args: []string{"/usr/bin/env"}})
	for _, want := range []string{"HOME=/var/home/deniz\n", "USER=deniz\n", "XDG_RUNTIME_DIR=/run/user/1000\n", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus\n"} {
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("%q is missing in %q, %v", want, out, err)
		}
	}
	args := r.wrap(t.Context(), action.Program{As: 1000, Name: "x", Args: []string{"/usr/bin/true"}}, "u.service", "")
	if args[1] != "--user" || slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "BindsTo") }) {
		t.Errorf("got %q after %q", args, calls())
	}
}
