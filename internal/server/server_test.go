package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/worldtest"
)

// rig is haled on a computer that does not exist, reached through real sockets.
type rig struct {
	*Server
	*worldtest.Computer
	t       *testing.T
	client  *http.Client
	request string // socket for requests
	screens string // socket for approval screens

	mu     sync.Mutex
	caller engine.Caller // everybody who connects is this one
}

// newRig starts it. prepare may change things before anybody can connect.
func newRig(t *testing.T, prepare ...func(*rig)) *rig {
	t.Helper()
	dir, err := os.MkdirTemp("", "haled")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	r := &rig{t: t, Computer: worldtest.New(), request: filepath.Join(dir, "sysd.sock"), screens: filepath.Join(dir, "approve.sock"),
		caller: engine.Caller{UID: worldtest.Deniz, Actor: api.ActorMemo, Asker: api.Asker{Who: "Memo", Known: true}}}
	p, problem, err := policy.Load("../../data/share/policy.json", filepath.Join(dir, "policy.json"))
	if err != nil || problem != nil {
		t.Fatal(err, problem)
	}
	j, err := journal.Open(filepath.Join(dir, "state"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	if testing.Verbose() {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	r.Server = New(log, "test")
	r.Who = func(uint32, int32) engine.Caller { r.mu.Lock(); defer r.mu.Unlock(); return r.caller }
	r.Engine = engine.New(r.World(t, p), j, r.Computer, r.Server, log)
	r.Engine.Times.Hold = 2 * time.Second
	for _, f := range prepare {
		f(r)
	}
	listen := func(name string) net.Listener {
		l, err := net.Listen("unix", name)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	requests, screens := listen(r.request), listen(r.screens)
	go func() { _ = r.ServeRequests(requests) }()
	go func() { _ = r.ServeScreens(screens, uint32(os.Getuid())) }()
	t.Cleanup(func() { r.Engine.Close(); j.Close() })
	r.client = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", r.request)
	}}}
	t.Cleanup(r.client.CloseIdleConnections)
	return r
}

func (r *rig) as(by engine.Caller) {
	r.mu.Lock()
	r.caller = by
	r.mu.Unlock()
	r.client.CloseIdleConnections()
}

// post sends a body as it is and returns code and answer.
func (r *rig) post(path, body string) (int, string) {
	r.t.Helper()
	res, err := r.client.Post("http://haled"+path, "application/json", strings.NewReader(body))
	if err != nil {
		r.t.Error(err)
		return 0, ""
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func (r *rig) execute(req api.Request) api.Answer {
	r.t.Helper()
	raw, _ := json.Marshal(req)
	code, body := r.post("/v1/execute", string(raw))
	var a api.Answer
	if err := json.Unmarshal([]byte(body), &a); err != nil || code != http.StatusOK {
		r.t.Errorf("%s: %d %s", raw, code, body)
	}
	return a
}

// approver is a pretend approval screen.
type approver struct {
	t     *testing.T
	conn  net.Conn
	lines *bufio.Scanner
}

func (r *rig) approver() *approver {
	r.t.Helper()
	c, err := net.Dial("unix", r.screens)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { c.Close() })
	return &approver{t: r.t, conn: c, lines: bufio.NewScanner(c)}
}

func (a *approver) say(format string, args ...any) {
	a.t.Helper()
	if _, err := fmt.Fprintf(a.conn, format+"\n", args...); err != nil {
		a.t.Fatal(err)
	}
}

type heard struct {
	Ev    string        `json:"ev"`
	Items []api.Pending `json:"items"`
	// Locked is only there while the screen of a person is locked.
	Locked *api.Locked `json:"locked"`
	ID     string      `json:"id"`
	OK     bool        `json:"ok"`
	Text   struct{ TR, EN string }
}

// until reads until a message is what one waits for.
func (a *approver) until(ok func(heard) bool) heard {
	a.t.Helper()
	_ = a.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for a.lines.Scan() {
		var h heard
		if err := json.Unmarshal(a.lines.Bytes(), &h); err != nil {
			a.t.Fatal(err)
		}
		if ok(h) {
			return h
		}
	}
	a.t.Fatal("the message did not come")
	return heard{}
}

func withItems(n int) func(heard) bool {
	return func(h heard) bool { return h.Ev == "pending" && len(h.Items) == n }
}

func result(h heard) bool { return h.Ev == "result" }

var restart = api.Request{Tool: "sys_systemd_manage", Action: "restart", Args: map[string]string{"unit": "bluetooth"}, Approved: true, Reason: "kulaklık bağlanmıyor"}

func TestFromRequestToDeed(t *testing.T) {
	r := newRig(t)
	screen := r.approver()
	screen.say(`{"op":"subscribe"}`)
	screen.until(withItems(0))

	answers := make(chan api.Answer, 1)
	go func() { answers <- r.execute(restart) }()
	p := screen.until(withItems(1)).Items[0]
	if p.Title.TR != "Bluetooth yeniden başlatılacak" || p.Asked.Quote != restart.Reason || p.Needs != api.NeedsHold {
		t.Errorf("got %+v", p)
	}
	if len(r.Done()) != 0 {
		t.Fatal("approved in the request means nothing")
	}
	screen.say(`{"op":"approve","id":%q,"hash":%q,"with":"hold"}`, p.ID, p.Hash)
	if h := screen.until(result); !h.OK || h.ID != p.ID {
		t.Errorf("got %+v", h)
	}
	if a := <-answers; a.Status != api.StatusOK || a.Ring != 2 || a.SnapshotID != p.ID {
		t.Errorf("got %+v", a)
	}
	// Once more with the same words: that was one approval, not a rule.
	screen.say(`{"op":"approve","id":%q,"hash":%q,"with":"hold"}`, p.ID, p.Hash)
	if h := screen.until(result); h.OK || h.Text.TR != "Bu istek artık beklemiyor." {
		t.Errorf("got %+v", h)
	}
	if got := r.Done(); len(got) != 1 {
		t.Errorf("done: %q", got)
	}
}

// Behind a lock the screen has a number, until it says that the password was right.
func TestReveal(t *testing.T) {
	r := newRig(t, func(r *rig) { r.Engine.Times.Hold = 50 * time.Millisecond })
	keeper := r.approver()
	keeper.say(`{"op":"subscribe"}`)
	r.With(func() { r.Screen[worldtest.Deniz], r.Shut[worldtest.Deniz] = true, true })
	r.execute(restart)
	locked := func(h heard) bool {
		if h.Ev == "pending" && h.Locked != nil && len(h.Items) > 0 {
			t.Errorf("both at once: %+v", h)
		}
		return h.Ev == "pending" && h.Locked != nil
	}
	if h := keeper.until(locked); *h.Locked != (api.Locked{UID: worldtest.Deniz, Count: 1}) || h.Items == nil {
		t.Errorf("got %+v", h)
	}
	screen := r.approver()
	screen.say(`{"op":"subscribe"}`)
	screen.until(locked)
	screen.say(`{"op":"reveal","uid":%d}`, worldtest.Ada) // that is somebody else
	screen.until(locked)
	screen.say(`{"op":"reveal","uid":%d}`, worldtest.Deniz)
	p := screen.until(withItems(1)).Items[0]
	if p.Needs != api.NeedsHold || p.Asked.Quote != restart.Reason {
		t.Errorf("got %+v", p)
	}
	// It is closed without an answer, and the lock screen is still there.
	screen.conn.Close()
	keeper.until(withItems(1))
	keeper.until(locked)
	keeper.say(`{"op":"approve","id":%q,"hash":%q,"with":"hold"}`, p.ID, p.Hash)
	if h := keeper.until(result); h.OK || h.Text.TR != "Ekran bu sırada kilitlendi. Önce parolanı yaz." {
		t.Errorf("got %+v", h)
	}
	if got := r.Done(); len(got) != 0 {
		t.Errorf("done: %q", got)
	}
}

func TestPendingAnswerAndRefusal(t *testing.T) {
	r := newRig(t, func(r *rig) { r.Engine.Times.Hold = 50 * time.Millisecond })
	a := r.execute(restart)
	for a.Status == api.StatusRunning {
		a = r.execute(restart)
	}
	if a.Status != api.StatusPending || a.SnapshotID == "" {
		t.Fatalf("got %+v", a)
	}
	// A screen that comes later sees it as well.
	screen := r.approver()
	screen.say(`{"op":"subscribe"}`)
	p := screen.until(withItems(1)).Items[0]
	screen.say(`{"op":"refuse","id":%q}`, p.ID)
	if h := screen.until(result); !h.OK {
		t.Errorf("got %+v", h)
	}
	if a := r.execute(restart); a.Status != api.StatusDenied {
		t.Errorf("got %+v", a)
	}
	if len(r.Done()) != 0 {
		t.Error("it was refused")
	}
}

func TestStrangeRequests(t *testing.T) {
	r := newRig(t)
	long := strings.Repeat("a", maxBody)
	for _, c := range []struct {
		path, body string
		code       int
	}{
		{"/v1/execute", ``, 400},
		{"/v1/execute", `{`, 400},
		{"/v1/execute", `[]`, 400},
		{"/v1/execute", `null`, 400},
		{"/v1/execute", `{"tool":"sys_systemd_manage","action":"status","args":{"unit":"cups"}} {"tool":"x"}`, 400},
		{"/v1/execute", `{"tool":"sys_systemd_manage","action":"status","args":{"unit":["cups"]}}`, 400},
		{"/v1/execute", `{"tool":"sys_systemd_manage","action":"status","args":{"unit":{"$ne":1}}}`, 400},
		{"/v1/execute", `{"tool":"sys_systemd_manage","action":"status","args":{"unit":"../../etc/shadow"}}`, 400},
		{"/v1/execute", `{"tool":"sys_systemd_manage","action":"status","args":{"unit":"cups; reboot"}}`, 400},
		{"/v1/execute", `{"tool":"sys_systemd_manage","action":"run","args":{"command":"id"}}`, 400},
		{"/v1/execute", `{"tool":"hale","action":"mode","args":{"mode":"autonomous"}}`, 400},
		{"/v1/execute", `{"tool":"sys_package_env","action":"bootc_undo_upgrade","args":{"digest":"x"}}`, 400},
		{"/v1/execute", `{"tool":"sys_systemd_manage","action":"status","args":{"unit":"` + long + `"}}`, 413},
		{"/v1/rollback", `{"snapshot_id":""}`, 404},
		{"/v1/rollback", `{"snapshot_id":"../journal"}`, 404},
		{"/v1/rollback", `{"snapshot_id":7}`, 400},
		{"/v1/mode", `{"mode":"root"}`, 400},
		{"/v1/mode", `{}`, 400},
		{"/v1/nothing", `{}`, 404},
		{"/", `{}`, 404},
	} {
		if code, body := r.post(c.path, c.body); code != c.code || !json.Valid([]byte(body)) && code != 404 {
			t.Errorf("%s %.100s: %d %s", c.path, c.body, code, body)
		}
	}
	res, err := r.client.Get("http://haled/v1/execute")
	if err != nil || res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("got %v, %v", res, err)
	}
	res.Body.Close()
	if len(r.Done()) != 0 {
		t.Errorf("done: %q", r.Done())
	}
}

func TestHealthModeRollback(t *testing.T) {
	r := newRig(t)
	health := func() string {
		res, err := r.client.Get("http://haled/v1/health")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return string(raw)
	}
	if got := health(); !strings.Contains(got, `"mode":"hybrid"`) || !strings.Contains(got, `"status":"ok"`) {
		t.Errorf("got %s", got)
	}
	a := r.execute(api.Request{Tool: "sys_kde_control", Action: "power_profile", Args: map[string]string{"profile": "performance"}})
	if !a.UndoAvailable {
		t.Fatalf("got %+v", a)
	}
	if code, body := r.post("/v1/rollback", `{"snapshot_id":"`+a.SnapshotID+`"}`); code != 200 || !strings.Contains(body, `"status":"ok"`) {
		t.Errorf("got %d %s", code, body)
	}
	if got := r.Done(); len(got) != 2 || got[1] != "power balanced" {
		t.Errorf("done: %q", got)
	}
	if code, body := r.post("/v1/mode", `{"mode":"locked"}`); code != 200 || !strings.Contains(body, `"status":"ok"`) || !strings.Contains(health(), "locked") {
		t.Errorf("got %d %s", code, body)
	}
}

func TestOnlyWhoSitsHere(t *testing.T) {
	r := newRig(t)
	r.With(func() { r.Away[worldtest.Deniz] = true })
	for _, path := range []string{"/v1/execute", "/v1/mode", "/v1/rollback"} {
		if code, _ := r.post(path, `{"tool":"sys_systemd_manage","action":"status","args":{"unit":"cups"},"mode":"locked","snapshot_id":"x"}`); code != http.StatusForbidden {
			t.Errorf("%s: %d", path, code)
		}
	}
	if r.Engine.Mode() != policy.Hybrid {
		t.Error("the mode was changed from outside")
	}
}

// Slow and greedy callers do not get in the way of others.
func TestSlowAndGreedyCallers(t *testing.T) {
	r := newRig(t)
	var open []net.Conn
	for range maxOpenEach + 20 {
		c, err := net.Dial("unix", r.request)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, _ = c.Write([]byte("POST /v1/execute HTTP/1.1\r\nHost: x\r\nContent-Le"))
		open = append(open, c)
	}
	// Those that are too many are closed at once.
	last := open[len(open)-1]
	_ = last.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := last.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Errorf("one caller can take all connections: %v", err)
	}
	for _, c := range open {
		c.Close()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.Server.mu.Lock()
		left := r.open
		r.Server.mu.Unlock()
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d connections are still counted", left)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a := r.execute(api.Request{Tool: "sys_systemd_manage", Action: "status", Args: map[string]string{"unit": "cups"}}); a.Status != api.StatusOK {
		t.Errorf("got %+v", a)
	}
}

func TestStrangersAtTheApprovalSocket(t *testing.T) {
	r := newRig(t)
	other := filepath.Join(filepath.Dir(r.screens), "other.sock")
	l, err := net.Listen("unix", other)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() { _ = r.ServeScreens(l, uint32(os.Getuid())+1) }() // only somebody else may
	c, err := net.Dial("unix", other)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write([]byte(`{"op":"subscribe"}` + "\n"))
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if n, err := c.Read(make([]byte, 100)); n != 0 || err == nil || os.IsTimeout(err) {
		t.Errorf("a stranger hears %d bytes, %v", n, err)
	}
	// Nonsense from a real screen ends the connection and nothing else.
	for _, line := range []string{"hello", `{"op":"run"}`, `{"op":7}`, "{" + strings.Repeat("a", maxBody+10)} {
		screen := r.approver()
		_, _ = screen.conn.Write([]byte(line + "\n"))
		_ = screen.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := screen.conn.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
			t.Errorf("%.20s: %v", line, err)
		}
	}
}

func TestScreenIsStartedWhenWanted(t *testing.T) {
	started := make(chan struct{}, 10)
	r := newRig(t, func(r *rig) { r.Start = func() error { started <- struct{}{}; return nil } })
	r.as(engine.Caller{UID: worldtest.Deniz, Actor: api.ActorUser, Asker: api.Asker{Who: "Terminal (hale)", Known: true}, Direct: true})
	go r.execute(restart)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("the screen was not started")
	}
	screen := r.approver()
	screen.say(`{"op":"subscribe"}`)
	screen.until(withItems(1))
	screen.until(func(h heard) bool { return h.Ev == "show" })
}

func TestIdle(t *testing.T) {
	r := newRig(t)
	r.client.CloseIdleConnections()
	if r.Idle(time.Hour) {
		t.Error("somebody was here just now")
	}
	time.Sleep(20 * time.Millisecond)
	if !r.Idle(10 * time.Millisecond) {
		t.Error("nobody is here")
	}
	screen := r.approver()
	screen.say(`{"op":"subscribe"}`)
	screen.until(withItems(0))
	time.Sleep(20 * time.Millisecond)
	if r.Idle(10 * time.Millisecond) {
		t.Error("the approval screen is there")
	}
}

func TestReadsPeer(t *testing.T) {
	seen := make(chan [2]int, 1)
	r := newRig(t, func(r *rig) {
		r.Who = func(uid uint32, pid int32) engine.Caller {
			seen <- [2]int{int(uid), int(pid)}
			return callerOf(uid, pid)
		}
	})
	res, err := r.client.Get("http://haled/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if got := <-seen; got != [2]int{os.Getuid(), os.Getpid()} {
		t.Errorf("got %v", got)
	}
	exe, _ := os.Executable()
	if by := callerOf(1000, int32(os.Getpid())); by.Actor != api.ActorUser || by.Direct || by.Asker != (api.Asker{Who: "server.test", Path: exe}) {
		t.Errorf("an unknown program is called by its file: %+v", by)
	}
	if by := callerOf(1000, 1<<30); by.Asker != (api.Asker{Who: "?"}) || by.Direct {
		t.Errorf("got %+v", by)
	}
	if by := callerOf(0, 1); by.Actor != api.ActorSystem || !by.Asker.Known {
		t.Errorf("got %+v", by)
	}
}

// A body that is announced but never sent must not hold anything up for long.
func TestBodyThatNeverComes(t *testing.T) {
	if testing.Short() {
		t.Skip("takes ten seconds")
	}
	r := newRig(t)
	c, err := net.Dial("unix", r.request)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write([]byte("POST /v1/execute HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\n{"))
	_ = c.SetReadDeadline(time.Now().Add(15 * time.Second))
	raw, err := io.ReadAll(c)
	if err != nil || !bytes.Contains(raw, []byte("400")) {
		t.Errorf("got %q, %v", raw, err)
	}
}
