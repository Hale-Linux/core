package action

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/words"
)

const toolServices = "sys_systemd_manage"

var unitArg = Arg{Name: "unit", Required: true, Check: unit}

var services = []*Def{
	{Tool: toolServices, Name: "status", Tier: policy.Read, Args: []Arg{unitArg}, Plan: serviceStatus},
	{Tool: toolServices, Name: "logs", Tier: policy.Read, Args: []Arg{unitArg, {Name: "lines", Check: number(1, 500)}}, Plan: serviceLogs},
	{Tool: toolServices, Name: "start", Tier: policy.System, Args: []Arg{unitArg}, Limit: 3 * time.Minute, Plan: serviceChange("start")},
	{Tool: toolServices, Name: "stop", Tier: policy.System, Args: []Arg{unitArg}, Limit: 3 * time.Minute, Plan: serviceChange("stop")},
	{Tool: toolServices, Name: "restart", Tier: policy.System, Args: []Arg{unitArg}, Limit: 3 * time.Minute, Plan: serviceChange("restart")},
	{Tool: toolServices, Name: "enable", Tier: policy.System, Args: []Arg{unitArg}, Plan: serviceChange("enable")},
	{Tool: toolServices, Name: "disable", Tier: policy.System, Args: []Arg{unitArg}, Plan: serviceChange("disable")},
}

// serviceTitles are completed with the name of the service.
var serviceTitles = map[string]Titles{
	"start": {text.New("%s başlatılacak", "%s will be started"), text.New("%s başlatılıyor", "Starting %s"),
		text.New("%s başlatıldı", "%s started"), text.New("%s başlatılamadı", "%s could not be started"), text.New("%s başlatılmadı", "%s was not started")},
	"stop": {text.New("%s durdurulacak", "%s will be stopped"), text.New("%s durduruluyor", "Stopping %s"),
		text.New("%s durduruldu", "%s stopped"), text.New("%s durdurulamadı", "%s could not be stopped"), text.New("%s durdurulmadı", "%s was not stopped")},
	"restart": {text.New("%s yeniden başlatılacak", "%s will be restarted"), text.New("%s yeniden başlatılıyor", "Restarting %s"),
		text.New("%s yeniden başlatıldı", "%s restarted"), text.New("%s yeniden başlatılamadı", "%s could not be restarted"), text.New("%s yeniden başlatılmadı", "%s was not restarted")},
	"enable": {text.New("%s açılışa eklenecek", "%s will start with the computer"), text.New("%s açılışa ekleniyor", "Adding %s to startup"),
		text.New("%s açılışa eklendi", "%s starts with the computer"), text.New("%s açılışa eklenemedi", "%s could not be added to startup"), text.New("%s açılışa eklenmedi", "%s was not added to startup")},
	"disable": {text.New("%s açılıştan çıkarılacak", "%s will not start with the computer"), text.New("%s açılıştan çıkarılıyor", "Removing %s from startup"),
		text.New("%s açılıştan çıkarıldı", "%s no longer starts with the computer"), text.New("%s açılıştan çıkarılamadı", "%s could not be removed from startup"), text.New("%s açılıştan çıkarılmadı", "%s was not removed from startup")},
}

// of puts a name into all titles.
func (t Titles) of(name text.T) Titles {
	return Titles{Will: t.Will.WithT(name), Doing: t.Doing.WithT(name), Done: t.Done.WithT(name),
		Failed: t.Failed.WithT(name), Refused: t.Refused.WithT(name)}
}

// looking has the titles of actions that only read. They are seen when somebody
// changes the policy so that even these have to be approved.
func looking(tr, en string) Titles {
	t := text.New(tr, en)
	return Titles{Will: t, Doing: t, Done: t, Failed: t, Refused: t}
}

// opposite takes a change back.
var opposite = map[string]string{"start": "stop", "stop": "start", "enable": "disable", "disable": "enable"}

// find looks a unit up in the system first and then among the person's own ones.
// own tells which of the two it was.
func find(ctx context.Context, w *World, c Call) (u Unit, own bool, err error) {
	name := c.Args["unit"]
	if u, err = w.Units.Unit(ctx, name); err != nil || u.Exists() {
		return u, false, err
	}
	if c.UID != 0 {
		if u, err := ownUnit(ctx, w, c.UID, name); err == nil && u.Exists() {
			return u, true, nil
		}
	}
	output := name + " does not exist."
	if similar := w.Units.Similar(ctx, name); len(similar) > 0 {
		output += " Similar names: " + strings.Join(similar, ", ")
	}
	return u, false, problem("Bu adda bir hizmet yok.", "There is no service with this name.", output)
}

func serviceStatus(ctx context.Context, w *World, c Call) (*Plan, error) {
	u, own, err := find(ctx, w, c)
	if err != nil {
		return nil, err
	}
	return &Plan{Titles: looking("Bir hizmete bakılacak", "Look at a service"), Undo: undoNil,
		Do: func(context.Context, Tell) (Result, error) {
			return Result{Output: describe(u, own)}, nil
		}}, nil
}

func describe(u Unit, own bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n", u.ID, u.Description)
	if own {
		b.WriteString("belongs to: the person's session, not the system\n")
	}
	fmt.Fprintf(&b, "state: %s (%s)", u.Active, u.Sub)
	if !u.Since.IsZero() {
		fmt.Fprintf(&b, " since %s", u.Since.Format("2006-01-02 15:04"))
	}
	fmt.Fprintf(&b, "\nat startup: %s\nlast result: %s\n", orDash(u.File), orDash(u.Result))
	if len(u.Unmet) > 0 && !u.Running() {
		fmt.Fprintf(&b, "was not started because this is not met: %s\n", strings.Join(u.Unmet, ", "))
	}
	if u.Load != "loaded" {
		fmt.Fprintf(&b, "configuration: %s\n", u.Load)
	}
	if u.Memory > 0 {
		fmt.Fprintf(&b, "memory: %.1f MB\n", float64(u.Memory)/(1<<20))
	}
	if u.Restarts > 0 {
		fmt.Fprintf(&b, "restarted by itself: %d times\n", u.Restarts)
	}
	return b.String()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func serviceLogs(ctx context.Context, w *World, c Call) (*Plan, error) {
	u, own, err := find(ctx, w, c)
	if err != nil {
		return nil, err
	}
	lines, err := strconv.Atoi(c.Args["lines"])
	if err != nil {
		lines = 50
	}
	// The logs of the system mention other people, too.
	return &Plan{Titles: looking("Bir hizmetin kayıtları okunacak", "Read the logs of a service"), Undo: undoNil, Admin: !own,
		Do: func(ctx context.Context, _ Tell) (Result, error) {
			out, err := logs(ctx, w, c.UID, u.ID, own, lines)
			if err != nil {
				return Result{}, problem("Kayıtlar okunamadı.", "The logs could not be read.", err.Error())
			}
			if strings.TrimSpace(out) == "" {
				out = "No log lines for " + u.ID + "."
			}
			return Result{Output: out}, nil
		}}, nil
}

func logs(ctx context.Context, w *World, uid uint32, unit string, own bool, lines int) (string, error) {
	args := []string{"/usr/bin/journalctl", "--no-pager", "--quiet", "--output=short-iso", "--lines=" + strconv.Itoa(lines)}
	if own {
		args = append(args, "_SYSTEMD_USER_UNIT="+unit, "_UID="+strconv.FormatUint(uint64(uid), 10))
	} else {
		args = append(args, "--unit="+unit)
	}
	return w.Programs.Run(ctx, Program{Args: args, Look: true})
}

func serviceChange(verb string) func(context.Context, *World, Call) (*Plan, error) {
	return func(ctx context.Context, w *World, c Call) (*Plan, error) {
		u, own, err := find(ctx, w, c)
		if err != nil {
			return nil, err
		}
		verb, rules := verb, []string{verb}
		if verb == "restart" && !u.Running() {
			// That starts it, so it is shown and done as what it is.
			verb, rules = "start", []string{"restart", "start"}
		}
		plan := &Plan{Titles: serviceTitles[verb].of(words.Service(u.ID)), Undo: undoYes, Own: own}
		if verb == "restart" {
			plan.Undo = undoNil
		}
		if u.Load == "masked" {
			return nil, problem("Bu hizmet kapatılmış, açılamaz.", "This service has been locked and cannot be used.", u.ID+" is masked")
		}
		if t := already(verb, u); !t.Empty() {
			plan.Nothing = t
			return plan, nil
		}
		if (verb == "enable" || verb == "disable") && !slices.Contains([]string{"enabled", "enabled-runtime", "disabled", "linked", "indirect"}, u.File) {
			return nil, problem("Bu hizmetin açılış ayarı yok, onu gerektiğinde başka hizmetler başlatıyor.",
				"This service has no startup setting, others start it when they need it.", u.ID+" is "+orDash(u.File))
		}

		change := api.Row{Label: labelChange, Text: serviceChanges(verb, u), Code: u.ID}
		plan.Rows = []api.Row{change, {Label: labelHappens, Text: words.Effect(u.ID, verb)}}

		// Everything that goes down together counts, not only what was named.
		var guard policy.Protection
		judge := func(names []string, verb string) {
			if g := w.Policy.Protect(names, verb); (g.Refused && !guard.Refused) || (g.Critical && !guard.Critical) {
				guard = g
			}
		}
		for _, rule := range rules {
			judge(append([]string{u.ID}, u.Names...), rule)
		}
		also := func(units []string, verb string) {
			for _, other := range units {
				judge([]string{other}, verb)
			}
			// A socket or path of the same service is judged, but it is nothing else for a person.
			name := words.Service(u.ID)
			units = slices.DeleteFunc(slices.Clone(units), func(other string) bool { return words.Service(other) == name })
			if len(units) > 0 {
				plan.Rows = append(plan.Rows, api.Row{Label: labelAlso, Text: listed(verb, units)})
			}
		}
		if verb == "stop" || verb == "restart" {
			also(u.Followers, verb)
		}
		if verb == "start" || verb == "restart" {
			also(u.Rivals, "stop") // what excludes it has to go
		}
		if guard.Refused {
			plan.Refuse = guard.Why
			return plan, nil
		}
		if guard.Critical {
			plan.Tier = policy.Critical
			plan.Rows = append(plan.Rows, api.Row{Label: labelCare, Text: guard.Why})
		}
		// Whoever may start any instance of a template chooses what it works on.
		if u.Template && !u.Running() && (verb == "start" || verb == "enable") {
			plan.Tier = policy.Critical
		}
		plan.Do = func(ctx context.Context, _ Tell) (Result, error) {
			return changeService(ctx, w, c, u, own, verb)
		}
		return plan, nil
	}
}

func already(verb string, u Unit) text.T {
	switch {
	case verb == "start" && u.Active == "active":
		return text.New("Zaten çalışıyor.", "It is already running.")
	case verb == "stop" && u.Active == "inactive":
		return text.New("Zaten çalışmıyor.", "It is not running anyway.")
	case verb == "enable" && u.Starts():
		return text.New("Zaten bilgisayarla birlikte açılıyor.", "It already starts with the computer.")
	case verb == "disable" && u.File == "disabled":
		return text.New("Zaten bilgisayarla birlikte açılmıyor.", "It does not start with the computer anyway.")
	}
	return text.T{}
}

func serviceChanges(verb string, u Unit) text.T {
	switch verb {
	case "start":
		if u.Starts() {
			return text.New("Hizmet çalışmaya başlar.", "The service starts.")
		}
		return text.New("Hizmet çalışmaya başlar. Bilgisayar yeniden açılınca kapalı kalır.", "The service starts. After the next restart of the computer it is off again.")
	case "stop":
		if u.Starts() {
			return text.New("Hizmet durur. Bilgisayar yeniden açılınca geri gelir.", "The service stops. It comes back when the computer restarts.")
		}
		return text.New("Hizmet durur.", "The service stops.")
	case "restart":
		return text.New("Hizmet kapanıp yeniden açılır. Ayarları değişmez.", "The service closes and opens again. Its settings stay the same.")
	case "enable":
		if u.Running() {
			return text.New("Açılış ayarı değişir. Hizmet şu an da çalışıyor.", "Its startup setting changes. The service is running now, too.")
		}
		return text.New("Açılış ayarı değişir. Hizmet şu an başlatılmaz.", "Its startup setting changes. The service is not started now.")
	}
	if u.Running() {
		return text.New("Açılış ayarı değişir. Hizmet şu an çalışmaya devam eder.", "Its startup setting changes. The service keeps running for now.")
	}
	return text.New("Açılış ayarı değişir.", "Its startup setting changes.")
}

// listed names the units that are affected as well, at most four of them.
func listed(verb string, units []string) text.T {
	var tr, en []string
	for _, u := range units {
		n := words.Service(u)
		if !slices.Contains(tr, n.TR) {
			tr, en = append(tr, n.TR), append(en, n.EN)
		}
	}
	more := text.T{}
	if n := len(tr) - 4; n > 0 {
		tr, en = tr[:4], en[:4]
		more = text.New(" ve %d hizmet daha", " and %d more").With(n)
	}
	list := text.New(strings.Join(tr, ", ")+more.TR, strings.Join(en, ", ")+more.EN)
	if verb == "restart" {
		return text.New("%s de yeniden başlar.", "%s will restart, too.").WithT(list)
	}
	return text.New("%s de durur.", "%s will stop, too.").WithT(list)
}

var serviceDone = map[string]text.T{
	"start":   text.New("Çalışıyor.", "It is running."),
	"stop":    text.New("Artık çalışmıyor.", "It is no longer running."),
	"restart": text.New("Yeniden açıldı, çalışıyor.", "It is running again."),
	"enable":  text.New("Bilgisayar her açıldığında başlayacak.", "It will start every time the computer does."),
	"disable": text.New("Bilgisayar açılırken artık başlamayacak.", "It will no longer start with the computer."),
}

// changeService does it and looks whether it is really so.
func changeService(ctx context.Context, w *World, c Call, before Unit, own bool, verb string) (Result, error) {
	look := func() (Unit, error) { return w.Units.Unit(ctx, before.ID) }
	var err error
	if own {
		look = func() (Unit, error) { return ownUnit(ctx, w, c.UID, before.ID) }
		_, err = w.Programs.Run(ctx, Program{As: c.UID, Look: true, Args: []string{"/usr/bin/systemctl", "--user", "--quiet", verb, "--", before.ID}})
	} else {
		err = w.Units.Change(ctx, verb, before.ID)
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	after, lookErr := look()
	if err == nil && lookErr == nil && (verb == "start" || verb == "restart") {
		// A program that falls over right after the start counts as failed.
		if !pause(ctx, w.Settle) {
			return Result{}, ctx.Err()
		}
		after, lookErr = look()
	}
	if err == nil {
		err = lookErr
	}
	var said text.T
	if err == nil {
		var ok bool
		if said, ok = came(verb, after); !ok && !said.Empty() {
			return Result{}, &Problem{Text: said, Output: describe(after, own)} // it is known why
		} else if !ok {
			err = fmt.Errorf("%s is %s (%s), last result %s, at startup: %s", after.ID, after.Active, after.Sub, orDash(after.Result), orDash(after.File))
		}
	}
	if err != nil {
		output := err.Error()
		if recent, logErr := logs(ctx, w, c.UID, before.ID, own, 15); logErr == nil && recent != "" && verb != "enable" && verb != "disable" {
			output += "\nlatest log lines:\n" + recent
		}
		return Result{}, problem("Hizmet istenen duruma gelmedi.", "The service did not get there.", output)
	}
	res := Result{Output: describe(after, own), Detail: said}
	if other := opposite[verb]; other != "" {
		res.Back = back(toolServices, other, map[string]string{"unit": before.ID})
	}
	return res, nil
}

// SomeCondition stands for a condition nobody can name.
const SomeCondition = "a condition of the unit"

// came says what a job really came to, and whether that is what was wanted; it says
// nothing when only the logs can tell why not. That the job itself went well means
// little: systemd is done, too, when it left a unit off for want of a condition.
func came(verb string, u Unit) (said text.T, ok bool) {
	switch verb {
	case "start", "restart":
		switch {
		case u.Active == "active" && u.Sub == "exited", u.Active == "inactive" && u.Result == "success" && len(u.Unmet) == 0:
			return text.New("İşini yapıp bitirdi.", "It did its work and ended."), true
		case u.Active == "active" || u.Active == "reloading":
			return serviceDone[verb], true
		case u.Active == "inactive" && len(u.Unmet) > 0:
			return words.Skipped(u.Unmet), false
		}
		return text.T{}, false // also when it falls over and is started again and again
	case "stop":
		ok = u.Active == "inactive" || u.Active == "failed" || u.Active == "deactivating"
	case "enable":
		ok = u.Starts() || u.File == "indirect"
		if ok && !u.Running() && len(u.Unmet) > 0 {
			return words.WillBeSkipped(u.Unmet), true
		}
	default:
		ok = !u.Starts()
	}
	if !ok {
		return text.T{}, false
	}
	return serviceDone[verb], true
}

// pause waits, unless the action is stopped in the meantime.
func pause(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ownUnit asks the person's own service manager.
func ownUnit(ctx context.Context, w *World, uid uint32, name string) (Unit, error) {
	show := func(properties string, names ...string) (string, error) {
		return w.Programs.Run(ctx, Program{As: uid, Look: true, Args: append([]string{"/usr/bin/systemctl", "--user", "show",
			"--property=" + properties, "--timestamp=unix", "--"}, names...)})
	}
	out, err := show("Id,Names,Description,LoadState,ActiveState,SubState,Result,UnitFileState,ActiveEnterTimestamp,MemoryCurrent,NRestarts,RequiredBy,BoundBy,ConsistsOf,Conflicts,ConflictedBy", name)
	if err != nil {
		return Unit{}, err
	}
	u := parseUnit(out)
	if others := slices.Concat(u.Followers, u.Rivals); len(others) > 0 {
		if out, err = show("Id,ActiveState", others...); err != nil {
			return Unit{}, err
		}
		var running []string
		for one := range strings.SplitSeq(out, "\n\n") {
			if other := parseUnit(one); other.Running() {
				running = append(running, other.ID)
			}
		}
		off := func(name string) bool { return !slices.Contains(running, name) }
		u.Followers, u.Rivals = slices.DeleteFunc(u.Followers, off), slices.DeleteFunc(u.Rivals, off)
	}
	return u, nil
}

// parseUnit reads what systemctl show prints.
func parseUnit(out string) Unit {
	v := map[string]string{}
	for line := range strings.Lines(out) {
		if key, value, ok := strings.Cut(strings.TrimRight(line, "\n"), "="); ok {
			v[key] = value
		}
	}
	u := Unit{ID: v["Id"], Names: strings.Fields(v["Names"]), Description: v["Description"], Load: v["LoadState"], Active: v["ActiveState"],
		Sub: v["SubState"], Result: v["Result"], File: v["UnitFileState"], Template: strings.Contains(v["Id"], "@")}
	names := func(keys ...string) []string {
		var all []string
		for _, key := range keys {
			for _, name := range strings.Fields(v[key]) {
				// Targets are only milestones: nothing visible happens to them.
				if !strings.HasSuffix(name, ".target") && !slices.Contains(all, name) {
					all = append(all, name)
				}
			}
		}
		return all
	}
	u.Followers, u.Rivals = names("RequiredBy", "BoundBy", "ConsistsOf"), names("Conflicts", "ConflictedBy")
	if v["ConditionResult"] == "no" && strings.TrimPrefix(v["ConditionTimestamp"], "@") > "0" {
		u.Unmet = []string{SomeCondition}
	}
	if sec, err := strconv.ParseInt(strings.TrimPrefix(v["ActiveEnterTimestamp"], "@"), 10, 64); err == nil && sec > 0 {
		u.Since = time.Unix(sec, 0)
	}
	if n, err := strconv.ParseUint(v["MemoryCurrent"], 10, 64); err == nil && n < 1<<50 {
		u.Memory = n
	}
	if n, err := strconv.ParseUint(v["NRestarts"], 10, 32); err == nil {
		u.Restarts = uint32(n)
	}
	return u
}
