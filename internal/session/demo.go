package session

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/words"
)

// Script is a scenario for screenshots and for working on the desktop: it needs
// neither the assistant nor the system service.
type Script struct {
	Mood       string            `json:"mood"`       // night, day; default night
	Ready      *bool             `json:"ready"`      // default true
	Configured *bool             `json:"configured"` // default true
	ModelKind  string            `json:"model_kind"` // local, key, free
	ModelName  string            `json:"model_name"`
	State      string            `json:"state"` // at the start; default idle
	Detail     text.T            `json:"detail"`
	Flow       []ScriptEvent     `json:"flow"`
	Start      string            `json:"start"`  // scene to play at once
	OnAsk      string            `json:"on_ask"` // scene to play when somebody asks
	Scenes     map[string][]Beat `json:"scenes"`
	Chats      []ScriptChat      `json:"chats"`      // newest first
	Assistants []api.Assistant   `json:"assistants"` // default Memo alone
}

// ScriptEvent is an event with a time that makes sense whenever it is shown.
type ScriptEvent struct {
	At  string `json:"at"`  // "23.47": that time today, or yesterday if it is still to come
	Ago string `json:"ago"` // "12m"
	api.Event
}

// Beat is one moment of a scene. Everything except Wait is optional.
type Beat struct {
	Wait    int          `json:"wait"` // milliseconds before it happens
	Mark    string       `json:"mark"` // a place for --at to stop
	State   string       `json:"state"`
	Detail  *text.T      `json:"detail"`
	Ask     *text.T      `json:"ask"`
	Step    *ScriptStep  `json:"step"` // a new step, or the end of the last one
	Text    *text.T      `json:"text"`
	Think   *text.T      `json:"thinking"`
	Pending *ScriptAsk   `json:"pending"`
	Until   string       `json:"until"` // "decided": wait for OpenApproval or Decide
	Auto    int          `json:"auto"`  // decide by itself after this many milliseconds
	Event   *ScriptEvent `json:"event"`
	Done    bool         `json:"done"`
	Error   *text.T      `json:"error"`
	Steps   int32        `json:"steps"`
}

// ScriptStep is a step in both languages.
type ScriptStep struct {
	Name  text.T `json:"name"`
	Found text.T `json:"found"`
	State string `json:"state"`
}

// ScriptAsk is the question of a scene.
type ScriptAsk struct {
	Title text.T `json:"title"`
	Text  text.T `json:"text"`
}

// LoadScript reads and checks a scenario.
func LoadScript(path string) (*Script, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Script
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, name := range []string{s.Start, s.OnAsk} {
		if _, ok := s.Scenes[name]; name != "" && !ok {
			return nil, fmt.Errorf("%s: there is no scene %q", path, name)
		}
	}
	if len(s.Assistants) == 0 {
		s.Assistants = []api.Assistant{{ID: "memo", Name: "Memo", State: api.AssistantReady, Main: true}}
	}
	mains := 0
	for _, a := range s.Assistants {
		if a.Main {
			mains++
		}
	}
	if s.Assistants[0].ID != "memo" || mains != 1 {
		return nil, fmt.Errorf("%s: memo has to be the first assistant, and one the main one", path)
	}
	return &s, nil
}

// Demo plays a Script. It answers to the same calls as the real thing.
type Demo struct {
	script *Script
	lang   string
	speed  float64
	at     string
	out    Listener
	now    func() time.Time

	mu      sync.Mutex
	view    View
	current api.Current
	flow    []api.Event
	chats   []api.History
	scene   string // the scene that is playing
	stop    chan struct{}
	decided chan bool
}

// NewDemo prepares a scenario. speed 2 is twice as fast; at names a mark to jump
// to and stay at.
func NewDemo(s *Script, lang string, speed float64, at string, out Listener) *Demo {
	d := &Demo{script: s, lang: lang, speed: speed, at: at, out: out, now: time.Now}
	d.view = View{State: orElse(s.State, Idle), Detail: s.Detail.In(lang), Ready: s.Ready == nil || *s.Ready,
		Model: Model{Configured: s.Configured == nil || *s.Configured, Kind: s.ModelKind, Name: s.ModelName},
		Mood:  orElse(s.Mood, "night"), MoodChoice: "auto", Since: d.now().UnixMilli(), Assistants: slices.Clone(s.Assistants)}
	if s.Detail.Empty() && d.view.State == Idle {
		d.view.Detail = words.StartTyping.In(lang)
	}
	for _, e := range s.Flow {
		d.flow = append(d.flow, d.event(e))
	}
	for _, c := range s.Chats {
		d.chats = append(d.chats, d.chat(c))
	}
	return d
}

func orElse(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

func (d *Demo) event(e ScriptEvent) api.Event {
	ev, now := e.Event, d.now()
	switch {
	case e.At != "":
		if t, err := time.ParseInLocation("15.04", strings.Replace(e.At, ":", ".", 1), now.Location()); err == nil {
			when := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
			if when.After(now) {
				when = when.AddDate(0, 0, -1)
			}
			ev.Time = when.UnixMilli()
		}
	case e.Ago != "":
		if ago, err := time.ParseDuration(e.Ago); err == nil {
			ev.Time = now.Add(-ago).UnixMilli()
		}
	}
	if ev.Time == 0 {
		ev.Time = now.UnixMilli()
	}
	ev.ID, ev.Actor, ev.UID = orElse(ev.ID, id.New()), orElse(ev.Actor, api.ActorMemo), uint32(os.Getuid())
	ev.State, ev.Undo = orElse(ev.State, api.StateDone), orElse(ev.Undo, api.UndoNo)
	return ev
}

// Run plays the first scene, if there is one.
func (d *Demo) Run() {
	if d.script.Start != "" {
		d.play(d.script.Start, "", "", "")
	}
}

// play begins a scene in a chat, or with an assistant in a new one. Without both the
// main one answers.
func (d *Demo) play(scene, chat, assistant, ask string) string {
	d.mu.Lock()
	if i := d.find(chat); i >= 0 {
		assistant = d.chats[i].Assistant
	} else if assistant == "" {
		assistant = d.main()
	}
	if d.stop != nil {
		close(d.stop)
	}
	stop, decided := make(chan struct{}), make(chan bool, 1)
	d.stop, d.decided, d.scene = stop, decided, scene
	d.current = api.Current{ID: id.New(), Chat: orElse(chat, id.New()), Assistant: assistant, Ask: ask, State: Working, Steps: []api.Step{}}
	d.view.Step, d.view.Steps, d.view.Pending = 0, 0, 0
	d.view.Chat, d.view.ChatTitle = d.current.Chat, d.title(d.current.Chat)
	key := d.current.ID
	d.mu.Unlock()
	go func() {
		jump := d.at != ""
		for _, b := range d.script.Scenes[scene] {
			if !jump && d.speed > 0 && !sleep(stop, time.Duration(float64(b.Wait)*float64(time.Millisecond)/d.speed)) {
				return
			}
			if !d.beat(key, b) {
				return
			}
			if jump && b.Mark == d.at {
				return // stay here for the picture
			}
			if b.Until == "decided" && !jump && !d.wait(key, b, stop, decided) {
				return
			}
		}
	}()
	return key
}

func sleep(stop <-chan struct{}, t time.Duration) bool {
	if t <= 0 {
		return true
	}
	select {
	case <-stop:
		return false
	case <-time.After(t):
		return true
	}
}

// wait holds the scene until the person decides, or a while if the scene says so.
func (d *Demo) wait(key string, b Beat, stop <-chan struct{}, decided <-chan bool) bool {
	var auto <-chan time.Time
	if b.Auto > 0 && d.speed > 0 {
		auto = time.After(time.Duration(float64(b.Auto) * float64(time.Millisecond) / d.speed))
	}
	yes := true
	select {
	case <-stop:
		return false
	case yes = <-decided:
	case <-auto:
	}
	d.change(key, func() { d.current.Pending, d.view.Pending = nil, 0 })
	if !yes {
		d.finish(key, words.Cancelled.In(d.lang), Idle, "cancelled")
	}
	return yes
}

// change edits the state under the lock and announces the result.
func (d *Demo) change(key string, edit func()) bool {
	d.mu.Lock()
	if key != "" && d.current.ID != key {
		d.mu.Unlock()
		return false
	}
	edit()
	v := d.view
	d.mu.Unlock()
	d.out.ViewChanged(v)
	return true
}

func (d *Demo) beat(key string, b Beat) bool {
	flow := false
	var say [][2]string
	ok := d.change(key, func() {
		if b.Ask != nil && d.current.Ask == "" {
			d.current.Ask = b.Ask.In(d.lang)
		}
		if b.State != "" && b.State != d.view.State {
			d.view.State, d.view.Since = b.State, d.now().UnixMilli()
		}
		if b.Detail != nil {
			d.view.Detail = b.Detail.In(d.lang)
		}
		if b.Steps > 0 {
			d.view.Steps = b.Steps
		}
		if b.Step != nil {
			d.step(b.Step)
			say = append(say, [2]string{KindStep, b.Step.Name.In(d.lang)})
		}
		if b.Think != nil {
			say = append(say, [2]string{KindThinking, b.Think.In(d.lang)})
		}
		if b.Text != nil {
			d.current.Answer += b.Text.In(d.lang)
			say = append(say, [2]string{KindText, b.Text.In(d.lang)})
		}
		if b.Pending != nil {
			d.current.Pending = &api.Waiting{ID: id.New(), Title: b.Pending.Title.In(d.lang), Text: b.Pending.Text.In(d.lang), Where: api.WhereApproval}
			d.current.State, d.view.Pending = Waiting, 1
		}
		if b.Event != nil {
			d.flow = append([]api.Event{d.event(*b.Event)}, d.flow...)
			flow = true
		}
	})
	if !ok {
		return false
	}
	for _, s := range say {
		d.out.Answered(key, s[0], s[1])
	}
	if flow {
		d.out.FlowChanged()
	}
	if b.Error != nil {
		d.finish(key, b.Error.In(d.lang), Failed, Failed)
	} else if b.Done {
		d.finish(key, "", Idle, "done")
	}
	return true
}

// step adds a step, or ends the one that is running.
func (d *Demo) step(s *ScriptStep) {
	next := api.Step{Name: s.Name.In(d.lang), Found: s.Found.In(d.lang), State: orElse(s.State, Working)}
	steps := slices.Clone(d.current.Steps)
	if n := len(steps); n > 0 && steps[n-1].State == Working {
		steps[n-1] = next
	} else {
		steps = append(steps, next)
	}
	d.current.Steps, d.view.Step = steps, int32(len(steps))
	if next.State == Working {
		d.view.Detail = next.Name
	}
}

func (d *Demo) finish(key, sentence, view, state string) {
	kind, said := KindDone, ""
	if !d.change(key, func() {
		if sentence != "" {
			d.current.Answer, kind = sentence, KindError
		}
		d.keep()
		d.current.State, d.current.Pending = state, nil
		d.view.State, d.view.Pending, d.view.Since = view, 0, d.now().UnixMilli()
		d.view.Detail = sentence
		if view == Idle {
			d.view.Detail = words.StartTyping.In(d.lang)
		}
		said = d.current.Answer
	}) {
		return
	}
	d.out.Answered(key, kind, said)
	d.out.ChatsChanged()
}

// View implements Source.
func (d *Demo) View() View {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.view
}

// Ask implements Source.
func (d *Demo) Ask(ask string) (string, error) {
	rest, word := goOn(strings.TrimSpace(ask))
	if word && rest == "" {
		return "", nil
	}
	return d.AskIn(d.View().Chat, rest, nil)
}

// Cancel implements Source.
func (d *Demo) Cancel(key string) error {
	d.mu.Lock()
	if d.current.ID != key || d.stop == nil {
		d.mu.Unlock()
		return ErrUnknown
	}
	close(d.stop)
	d.stop = nil
	d.mu.Unlock()
	d.finish(key, words.Cancelled.In(d.lang), Idle, "cancelled")
	return nil
}

// Current implements Source.
func (d *Demo) Current() api.Current {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.current
}

// Flow implements Source.
func (d *Demo) Flow(limit int, before int64) ([]api.Event, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []api.Event{}
	for _, e := range d.flow {
		if (before <= 0 || e.Time < before) && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}

// Undo implements Source.
func (d *Demo) Undo(event string) (api.Answer, error) {
	return d.mark(event, func(e *api.Event) bool {
		if e.Undo != api.UndoYes {
			return false
		}
		e.Undo, e.State = api.UndoDone, api.StateUndone
		return true
	})
}

// Retry implements Source.
func (d *Demo) Retry(event string) error {
	_, err := d.mark(event, func(e *api.Event) bool {
		if e.State != api.StateFailed {
			return false
		}
		e.State, e.Time = api.StateRunning, d.now().UnixMilli()
		return true
	})
	return err
}

func (d *Demo) mark(event string, edit func(*api.Event) bool) (api.Answer, error) {
	d.mu.Lock()
	i := slices.IndexFunc(d.flow, func(e api.Event) bool { return e.ID == event })
	if i < 0 {
		d.mu.Unlock()
		return api.Answer{}, ErrUnknown
	}
	ok := edit(&d.flow[i])
	d.mu.Unlock()
	if !ok {
		return api.Answer{Status: api.StatusDenied, SnapshotID: event}, ErrInvalid
	}
	d.out.FlowChanged()
	return api.Answer{Status: api.StatusOK, SnapshotID: event}, nil
}

// Decide implements Source.
func (d *Demo) Decide(key string, allow bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.current.Pending == nil || d.decided == nil || (key != "" && key != d.current.Pending.ID) {
		return ErrUnknown
	}
	select {
	case d.decided <- allow:
	default:
	}
	return nil
}

// OpenApproval implements Source. In a demo opening the screen approves.
func (d *Demo) OpenApproval() error { return d.Decide("", true) }

// OpenAssistant implements Source.
func (d *Demo) OpenAssistant() error { return nil }

// SetMood implements Source.
func (d *Demo) SetMood(choice string) error {
	if choice != "auto" && choice != "night" && choice != "day" {
		return ErrInvalid
	}
	d.change("", func() {
		d.view.MoodChoice, d.view.Mood = choice, choice
		if choice == "auto" {
			d.view.Mood = orElse(d.script.Mood, "night")
		}
	})
	return nil
}
