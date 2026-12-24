package action

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
)

// An update that came by itself and was not wanted does not come back by itself.
func TestUpdatesOnTheirOwn(t *testing.T) {
	upgrade := func(f *fake, uid uint32) *Plan {
		t.Helper()
		d, a, err := Resolve(api.Request{Tool: toolPackages, Action: "bootc_upgrade"}, false)
		if err != nil {
			t.Fatal(err)
		}
		p, err := planned(t, d, f.World, Call{UID: uid, Admin: true, Args: a})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	const notWanted = "Sürüm 45.2 istenmemişti, kendiliğinden kurulmaz."
	f := newFake(t)
	f.file("var/lib/hale/journal.jsonl", "")
	f.image = "1///2"
	res, err := do(t, upgrade(f, 0))
	if err != nil || res.Back == nil {
		t.Fatal(res, err)
	}
	_, back, err := plan(t, f, *res.Back, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, back); err != nil {
		t.Fatal(err)
	}
	sentence(t, upgrade(f, 0).Nothing)
	if got := upgrade(f, 0).Nothing.TR; got != notWanted {
		t.Errorf("after the update was dropped: %q", got)
	}
	if got := upgrade(f, 1000).Nothing; !got.Empty() { // a person may change their mind
		t.Errorf("for a person: %q", got.TR)
	}
	if _, err := do(t, upgrade(f, 1000)); err != nil || unwanted(f.World) != "" {
		t.Errorf("%v, still dropped: %q", err, unwanted(f.World))
	}
	for image, want := range map[string]string{
		"1//2/2": notWanted, // went back from 2 to 1
		"1//2/3": "",        // something newer than that
		"2//1/3": "",
	} {
		f.image = image
		if got := upgrade(f, 0).Nothing.TR; got != want {
			t.Errorf("%s: %q, want %q", image, got, want)
		}
	}
	f.image = "2//1/3!"
	if upgrade(f, 0).Nothing.Empty() {
		t.Error("an update would push aside the version that somebody chose for the next start")
	}
}

// Only the version that was shown is installed. When the server hands out another
// one, nothing is, and the request is worth another question.
func TestOnlyWhatWasShownIsInstalled(t *testing.T) {
	upgrade := api.Request{Tool: toolPackages, Action: "bootc_upgrade"}
	f := newFake(t)
	f.file("var/lib/hale/journal.jsonl", "")
	f.image = "1//0/2"
	_, p, err := plan(t, f, upgrade, false)
	if err != nil {
		t.Fatal(err)
	}
	f.surprise = "3"
	var problem *Problem
	if _, err := do(t, p); !errors.As(err, &problem) || !problem.Again || f.image != "1//0/3" {
		t.Fatalf("got %+v, now %s", err, f.image)
	}
	sentence(t, problem.Text)
	f.surprise = ""
	_, p, err = plan(t, f, upgrade, false)
	if err != nil || !strings.Contains(p.Rows[0].Text.TR, "45.3") {
		t.Fatal(err, p.Rows)
	}
	if _, err := do(t, p); err != nil || f.image != "1/3/0/3" {
		t.Fatal(err, f.image)
	}
	// Until it is known what came, nothing may start it: not even when haled is
	// killed at that moment, or when the second step fails.
	f = newFake(t)
	f.file("var/lib/hale/journal.jsonl", "")
	f.image = "1//0/2"
	good := f.programs["bootc"]
	f.programs["bootc"] = func(a []string) (string, error) {
		if slices.Contains(a, "--from-downloaded") {
			return "", &ExitError{Code: 1, Text: "error: the disk is full"}
		}
		return good(a)
	}
	if _, p, err = plan(t, f, upgrade, false); err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, p); err == nil || f.image != "1/2-/0/2" {
		t.Fatal(err, f.image)
	}
	i, err := readImages(t.Context(), f.World)
	if err != nil || i.Next != nil || i.Loaded == nil || i.Newer == nil || i.news().TR != "Yeni bir sürüm var: 45.2." {
		t.Fatalf("%+v %v", i, err)
	}
	f.programs["bootc"] = good
	if _, p, err = plan(t, f, upgrade, false); err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, p); err != nil || f.image != "1/2/0/2" {
		t.Fatal(err, f.image)
	}
}

// Nothing goes back on its own. A person may choose an older version, with the
// password and knowing what it is.
func TestNeverBackByAccident(t *testing.T) {
	upgrade := func(f *fake, uid uint32) *Plan {
		t.Helper()
		d, a, err := Resolve(api.Request{Tool: toolPackages, Action: "bootc_upgrade"}, false)
		if err != nil {
			t.Fatal(err)
		}
		p, err := planned(t, d, f.World, Call{UID: uid, Admin: true, Args: a})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for state, older := range map[string]bool{"2///3": false, "2///1": true, "2/4//3": true, "2/3//4": false, "3/2-//1": true} {
		f := newFake(t)
		f.image = state
		alone, asked := upgrade(f, 0), upgrade(f, 1000)
		if alone.Nothing.Empty() == older || !asked.Nothing.Empty() {
			t.Errorf("%s: on its own %q, for a person %q", state, alone.Nothing.TR, asked.Nothing.TR)
		}
		said := slices.ContainsFunc(asked.Rows, func(r api.Row) bool { return strings.HasPrefix(r.Text.TR, "Bu daha eski bir sürüm.") })
		if said != older || (asked.Tier == policy.Critical) != older {
			t.Errorf("%s: older %t, tier %q, rows %+v", state, older, asked.Tier, asked.Rows)
		}
		if older {
			sentence(t, alone.Nothing)
		}
	}
	// Without a date nobody knows, and that is no better than older.
	f := newFake(t)
	f.image = "1///2"
	good := f.programs["bootc"]
	for _, odd := range []string{"", "yesterday", "2026-12-02"} {
		f.programs["bootc"] = func(a []string) (string, error) {
			out, err := good(a)
			return strings.Replace(out, `"2026-12-02T10:00:00Z"`, `"`+odd+`"`, 1), err
		}
		if upgrade(f, 0).Nothing.Empty() || upgrade(f, 1000).Tier != policy.Critical {
			t.Errorf("the date %q was taken for a newer one", odd)
		}
	}
}

// What went wrong is only named when the program named it, and what it said is kept.
func TestWhyThereIsNoAnswer(t *testing.T) {
	defer func(d time.Duration) { serverWaits = d }(serverWaits)
	check := func(f *fake) *Problem {
		t.Helper()
		_, p, err := plan(t, f, api.Request{Tool: toolPackages, Action: "bootc_check"}, false)
		if err != nil {
			t.Fatal(err)
		}
		_, err = do(t, p)
		var problem *Problem
		if !errors.As(err, &problem) {
			t.Fatalf("got %v", err)
		}
		sentence(t, problem.Text)
		return problem
	}
	const pinging = `error: Creating importer: failed to invoke method OpenImage: pinging container registry ghcr.io: `
	for said, want := range map[string]struct {
		text   string
		remote bool
	}{
		pinging + `Get "https://ghcr.io/v2/": dial tcp: lookup ghcr.io: no such host`:                                 {"İnternete ulaşılamadı.", true},
		pinging + `Get "https://ghcr.io/v2/": dial tcp: lookup ghcr.io on 127.0.0.53:53: server misbehaving`:          {"İnternete ulaşılamadı.", true},
		pinging + `Get "https://ghcr.io/v2/": dial tcp 140.82.121.34:443: connect: network is unreachable`:            {"İnternete ulaşılamadı.", true},
		pinging + `Get "https://ghcr.io/v2/": dial tcp 140.82.121.34:443: connect: connection refused`:                {"Sunucuya ulaşılamadı.", true},
		pinging + `Get "https://ghcr.io/v2/": net/http: TLS handshake timeout`:                                        {"Sunucu yanıt vermedi.", true},
		pinging + `Get "https://ghcr.io/v2/": tls: failed to verify certificate: x509: certificate is valid for wifi`: {"Sunucunun kimliği doğrulanamadı.", true},
		pinging + `received unexpected HTTP status: 503 Service Unavailable`:                                          {"Sunucu isteği geri çevirdi.", true},
		`Failed to start transient service unit: Connection reset by peer`:                                            {"Yeni sürüm aranamadı.", false},
		`Failed to connect to bus: Connection refused`:                                                                {"Yeni sürüm aranamadı.", false},
		`dial unix /run/x.sock: connect: permission denied`:                                                           {"Yeni sürüm aranamadı.", false},
		`error: System not booted via bootc`:                                                                          {"Yeni sürüm aranamadı.", false},
		`error: write: No space left on device`:                                                                       {"Diskte yeterli boş yer yok.", false},
		`error: Upgrading: Insufficient free space for /ostree (available: 1.2 GB required: 1.6 GB)`:                  {"Diskte yeterli boş yer yok.", false},
		`error: Importing: min-free-space-percent '3%' would be exceeded, at least 13.1 MB requested`:                 {"Diskte yeterli boş yer yok.", false},
		`error: Upgrading: Deployment contains local rpm-ostree modifications; cannot upgrade via bootc.`:             {layered.TR, false},
	} {
		f := newFake(t)
		f.programs["bootc"] = func([]string) (string, error) { return "", &ExitError{Code: 1, Text: said} }
		if p := check(f); p.Text.TR != want.text || p.Remote != want.remote || !strings.Contains(p.Output, said) {
			t.Errorf("%s: %+v", said, p)
		}
	}
	// Nothing came for a long time. That much is known, and no more.
	serverWaits = 20 * time.Millisecond
	f := newFake(t)
	f.programs["bootc"] = func([]string) (string, error) { time.Sleep(60 * time.Millisecond); return "", errors.New("killed") }
	if p := check(f); !p.Remote || p.Text.TR != "Güncelleme sunucusundan yanıt gelmedi." {
		t.Errorf("%+v", p)
	}
}

// Somebody followed a guide for another system and added packages with rpm-ostree. Until they are gone bootc
// neither names the image nor updates it.
func TestAddedPackagesAreNamed(t *testing.T) {
	f := newFake(t)
	f.programs["bootc"] = func([]string) (string, error) {
		return `{"status":{"booted":{"image":null,"cachedUpdate":null,"incompatible":true,"ostree":{"checksum":"` + strings.Repeat("a", 64) + `","deploySerial":0}}}}`, nil
	}
	_, err := readImages(t.Context(), f.World)
	var p *Problem
	if !errors.As(err, &p) || p.Text != layered {
		t.Errorf("got %v", err)
	}
	sentence(t, layered)
}

// Two versions with the same name are told apart by when they were made.
func TestVersionsWithOneName(t *testing.T) {
	made := func(digest, at string) *image { return &image{Version: "0.1", Digest: "sha256:" + digest, Time: at} }
	i := &images{Running: made("aaaa", "2026-12-24T01:56:00Z"), Previous: made("bbbb", "2026-12-24T01:01:30Z"), zone: time.FixedZone("TRT", 3*3600)}
	if a, b := i.name(i.Running), i.name(i.Previous); a.TR != "0.1 (24 Aralık 04.56)" || b.TR != "0.1 (24 Aralık 04.01)" || b.EN != "0.1 (24 December at 04:01)" {
		t.Error(a, b)
	}
	i.Previous.Time = "2026-12-24T01:56:40Z" // the same minute
	if a, b := i.name(i.Running), i.name(i.Previous); a.TR != "0.1 (aaaa)" || b.TR != "0.1 (bbbb)" {
		t.Error(a, b)
	}
	i.Previous.Time = ""
	if a, b := i.name(i.Running), i.name(i.Previous); a.TR == b.TR || b.TR != "0.1 (bbbb)" {
		t.Error(a, b)
	}
	i.Previous.Version = "0.2"
	if a, b := i.name(i.Running), i.name(i.Previous); a.TR != "0.1" || b.TR != "0.2" {
		t.Error(a, b)
	}
}

// Before another version is chosen, it gets the people, passwords and settings of
// now. When that fails, nothing is chosen.
func TestGoingBackTakesPeopleAlong(t *testing.T) {
	rollback := api.Request{Tool: toolPackages, Action: "bootc_rollback"}
	f := newFake(t)
	f.image = "2/3/1/"
	_, p, err := plan(t, f, rollback, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(p.Rows, func(r api.Row) bool {
		return strings.Contains(r.Text.TR, "Dosyaların, uygulamaların, parolan ve ayarların kalır.") &&
			strings.Contains(r.Text.EN, "Your files, apps, password and settings stay.")
	}) {
		t.Errorf("the screen does not say what stays: %+v", p.Rows)
	}
	good := f.programs["haled"]
	f.programs["haled"] = func([]string) (string, error) {
		return "", &ExitError{Code: 1, Text: "passwd: deniz is there twice"}
	}
	var problem *Problem
	if _, err := do(t, p); !errors.As(err, &problem) || !strings.Contains(problem.Text.TR, "hiçbir şey değiştirilmedi") || !strings.Contains(problem.Output, "twice") {
		t.Errorf("got %v", err)
	}
	sentence(t, problem.Text)
	if f.image != "2/3/1/" || slices.ContainsFunc(f.ran, func(p Program) bool { return p.Name == "bootc-rollback" }) {
		t.Errorf("another version was chosen all the same: %s", f.image)
	}
	f.programs["haled"] = good
	res, err := do(t, p)
	if err != nil || f.image != "2//1/!" || !slices.Equal(f.carried, []string{"11111111.0"}) {
		t.Fatal(err, f.image, f.carried)
	}
	// Changing one's mind before the restart touches nothing else.
	if _, p, err = plan(t, f, *res.Back, true); err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, p); err != nil || f.image != "2//1/" || len(f.carried) != 1 {
		t.Fatal(err, f.image, f.carried)
	}
	// After the restart the newer one is the other one, and gets what is true now.
	f.image = "1//2/"
	if _, p, err = plan(t, f, *res.Back, true); err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, p); err != nil || f.image != "1//2/!" || !slices.Equal(f.carried, []string{"11111111.0", "22222222.0"}) {
		t.Fatal(err, f.image, f.carried)
	}
}

// Looking for a new version says what there is and changes nothing.
func TestCheck(t *testing.T) {
	for state, want := range map[string]string{
		"1///":  "Sistem güncel, sürüm 45.1.",
		"1///2": "Yeni bir sürüm var: 45.2.",
		"1/2//": "Sürüm 45.2 hazır, bilgisayarı yeniden başlatınca geçer.",
	} {
		f := newFake(t)
		f.image = state
		d, p, err := plan(t, f, api.Request{Tool: toolPackages, Action: "bootc_check"}, false)
		if err != nil || d.Tier != policy.Read {
			t.Fatal(d.Tier, err)
		}
		res, err := do(t, p)
		if err != nil || res.Detail.TR != want || !strings.Contains(res.Output, `"running":{`) || f.image != state {
			t.Errorf("%s: got %+v, %v, now %s", state, res, err, f.image)
		}
		sentence(t, res.Detail)
		if !slices.ContainsFunc(f.ran, func(p Program) bool { return slices.Contains(p.Args, "--check") }) {
			t.Errorf("%s: nobody asked the server", state)
		}
	}
	f := newFake(t)
	f.programs["bootc"] = func([]string) (string, error) {
		return "", &ExitError{Code: 1, Text: "error: Creating importer: failed to invoke method OpenImage: pinging container registry ghcr.io: dial tcp: lookup ghcr.io: no such host"}
	}
	_, p, err := plan(t, f, api.Request{Tool: toolPackages, Action: "bootc_check"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var problem *Problem
	if _, err := do(t, p); !errors.As(err, &problem) || problem.Text.Empty() {
		t.Errorf("got %v", err)
	}
}

// What bootc 1.17 writes, one line for each call of its progress writer.
func TestDownloadIsFollowed(t *testing.T) {
	f := newFake(t)
	f.image = "1///2"
	now := f.Now()
	f.World.Now = func() time.Time { return now }
	_, p, err := plan(t, f, api.Request{Tool: toolPackages, Action: "bootc_upgrade"}, false)
	if err != nil {
		t.Fatal(err)
	}
	pulling := func(bytes, total uint64) string {
		return fmt.Sprintf(`{"bytes":%d,"bytesCached":1000,"bytesTotal":%d,"description":"Pulling Image: sha256:1","id":"sha256:1","steps":0,"stepsCached":60,"stepsTotal":3,`+
			`"subtasks":[{"bytes":1,"bytesCached":0,"bytesTotal":2,"description":"layer: sha256:2","id":"sha256:2","subtask":"layer"}],"task":"pulling","type":"ProgressBytes"}`, bytes, total)
	}
	steps := func(task, id string) string {
		return fmt.Sprintf(`{"description":"x","id":%q,"steps":0,"stepsCached":0,"stepsTotal":3,"subtasks":[],"task":%q,"type":"ProgressSteps"}`, id, task)
	}
	good, news := f.programs["bootc"], []string{}
	f.programs["bootc"] = func(a []string) (string, error) {
		if !slices.Contains(a, "--download-only") {
			return good(a)
		}
		ran := f.ran[len(f.ran)-1]
		if ran.ProgressOption != "--progress-fd" {
			t.Errorf("bootc is not asked how far it is: %+v", ran)
		}
		for _, l := range []struct {
			after time.Duration
			line  string
		}{
			{0, `{"type":"Start","version":"0.1.0"}`},
			{0, "not json"},
			{0, pulling(0, 0)}, // nothing is known yet
			{0, pulling(0, 400_000_000)},
			{time.Second, pulling(5_000_000, 400_000_000)}, // too soon
			{time.Second, pulling(20_000_000, 400_000_000)},
			{2 * time.Second, pulling(60_000_000, 400_000_000)},
			{0, steps("pulling", "pull-retry")},
			{5 * time.Second, pulling(0, 340_000_000)}, // it begins again with what is left
			{10 * time.Second, pulling(900_000_000, 340_000_000)},
			{0, steps("importing", "sha256:1")},
			{0, steps("staging", "sha256:1")},
			{0, steps("staging", "sha256:1")},
			{0, `{"type":"SomethingNew","task":"dancing"}`},
		} {
			now = now.Add(l.after)
			ran.Progress(l.line)
		}
		return good(a)
	}
	if _, err := p.Do(t.Context(), func(n News) {
		sentence(t, n.Detail)
		line := n.Detail.TR
		if p := n.Progress; p != nil {
			line += fmt.Sprintf(" %.3f %d/%d %d/s %ds", p.Part, p.Bytes, p.Total, p.Rate, p.ETA)
		}
		news = append(news, line)
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Sürüm 45.2 indiriliyor. 0.000 0/400000000 0/s 0s",
		"Sürüm 45.2 indiriliyor. 0.050 20000000/400000000 10000000/s 38s",
		"Sürüm 45.2 indiriliyor. 0.150 60000000/400000000 14000000/s 24s",
		"Bağlantı koptu, birazdan yeniden denenecek.",
		"Sürüm 45.2 indiriliyor. 0.000 0/340000000 0/s 0s",
		"Sürüm 45.2 indiriliyor. 1.000 340000000/340000000 34000000/s 0s",
		"İndirildi, hazırlanıyor.",
	}
	if !slices.Equal(news, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(news, "\n"), strings.Join(want, "\n"))
	}
}

// Everything that can be asked for belongs to one kind, and the kinds say the same
// as the table of the contract.
func TestKinds(t *testing.T) {
	where := map[string]int{}
	for _, k := range kinds {
		sentence(t, k.title)
		for _, name := range k.actions {
			if byName[name] == nil || byName[name].Internal {
				t.Errorf("%s cannot be asked for", name)
			}
			where[name]++
		}
	}
	for name, d := range byName {
		if want := map[bool]int{true: 0, false: 1}[d.Internal]; where[name] != want {
			t.Errorf("%s belongs to %d kinds, want %d", name, where[name], want)
		}
	}

	f := newFake(t)
	show := func(admin bool) string {
		var b strings.Builder
		r := Rules(f.Policy, admin)
		fmt.Fprintln(&b, r.Updates)
		for _, k := range r.Kinds {
			fmt.Fprintf(&b, "%s: %s %s %s\n", k.Title.EN, k.Locked, k.Hybrid, k.Autonomous)
		}
		return b.String()
	}
	f.Policy.Tiers = map[string]policy.Tier{"sys_package_env.flatpak_install": policy.System, "sys_kde_control.theme_apply": policy.Read}
	if got, want := show(true), `auto
Looking and reading: run run run
Installing and removing apps: refuse hold run
Sound, display, looks, power: hold run run
Running commands in a separate place: hold run run
Making a restore point of your files: hold run run
Services: refuse hold run
Firewall: refuse hold run
The version of the system: refuse hold run
What cannot be undone or is protected: refuse password password
`; got != want {
		t.Errorf("for an administrator, with stricter rules for apps:\n%s", got)
	}
	f.Policy.Tiers = nil
	if got, want := show(false), `auto
Looking and reading: run run run
Installing and removing apps: refuse refuse refuse
Sound, display, looks, power: hold run run
Running commands in a separate place: hold run run
Making a restore point of your files: hold run run
Services: refuse refuse refuse
Firewall: refuse refuse refuse
The version of the system: refuse refuse refuse
What cannot be undone or is protected: refuse refuse refuse
`; got != want {
		t.Errorf("for somebody else:\n%s", got)
	}
}
