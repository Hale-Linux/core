// Package api has the shapes that travel between the parts of Hale. They are
// described for people in CONTRACTS.md, sections 3 and 4.
package api

import "github.com/Hale-Linux/core/internal/text"

// Where the parts meet.
const (
	SocketExecute = "/run/hale/sysd.sock"
	SocketApprove = "/run/hale/approve.sock"

	SystemName = "org.halelinux.System1"
	SystemPath = "/org/halelinux/System1"

	SessionName = "org.halelinux.Session1"
	SessionPath = "/org/halelinux/Session1"
)

// Request asks haled for one typed action.
type Request struct {
	Tool         string            `json:"tool"`
	Action       string            `json:"action"`
	Args         map[string]string `json:"args,omitempty"`
	TargetSubvol string            `json:"target_subvol,omitempty"`
	// Approved is accepted and means nothing: only the approval screen approves.
	Approved bool `json:"approved,omitempty"`
	// Reason says why, in the words of the caller.
	Reason string `json:"reason,omitempty"`
	// Assistant is the id of the one that Memo asks for. Only Memo itself is believed.
	Assistant string `json:"assistant,omitempty"`
}

// Status values of an Answer.
const (
	StatusOK      = "ok"
	StatusFailed  = "failed"
	StatusDenied  = "denied"
	StatusPending = "pending_approval"
	StatusRunning = "running"
)

// Answer is what haled says to a Request.
type Answer struct {
	Status        string `json:"status"`
	Ring          int    `json:"ring"`
	Output        string `json:"output"`
	Reason        string `json:"reason"`
	SnapshotID    string `json:"snapshot_id"`
	UndoAvailable bool   `json:"undo_available"`
	// Text says the same as Reason, for people.
	Text text.T `json:"text,omitzero"`
	// Remote is set when it failed for a cause outside of this computer: there is
	// no network, or a server does not do its part.
	Remote bool `json:"remote,omitempty"`
}

// State values of an Event.
const (
	StateRunning = "running"
	StateWaiting = "waiting"
	StateDone    = "done"
	StateFailed  = "failed"
	StateRefused = "refused"
	StateUndone  = "undone"
)

// Undo values of an Event.
const (
	UndoYes  = "yes"
	UndoNo   = "no"
	UndoDone = "done"
)

// ToolAsk is the tool of an Event that is a request to the assistant itself.
const ToolAsk = "ask"

// Actor values of an Event.
const (
	ActorMemo   = "memo"
	ActorUser   = "user"
	ActorSystem = "system"
)

// Event is one line of the flow: something that was done, tried or asked for.
type Event struct {
	ID     string `json:"id"`
	Time   int64  `json:"time"` // milliseconds since 1970
	Actor  string `json:"actor"`
	UID    uint32 `json:"uid"`
	Tool   string `json:"tool"`
	Action string `json:"action"`
	Title  text.T `json:"title"`
	Detail text.T `json:"detail"`
	State  string `json:"state"`
	Undo   string `json:"undo"`
	Reason string `json:"reason"`
	// Asked is who asked first, also when somebody else tries it again or takes it
	// back. The words that came with it are in Reason.
	Asked *Asker `json:"asked,omitempty"`
	// Progress is there while something runs and somebody knows how far it is.
	Progress *Progress `json:"progress,omitempty"`
	// Remote is as in Answer.
	Remote bool `json:"remote,omitempty"`
}

// Progress is how far something is.
type Progress struct {
	Part  float64 `json:"part"` // from 0 to 1
	Bytes uint64  `json:"bytes"`
	Total uint64  `json:"total"`
	Rate  uint64  `json:"rate"` // bytes per second, 0: nobody knows
	ETA   uint64  `json:"eta"`  // seconds that are left, 0: nobody knows
}

// Rules is what the rules in force come to on this computer.
type Rules struct {
	Updates string `json:"updates"` // auto, off
	Kinds   []Kind `json:"kinds"`
}

// Kind is one kind of action, and what happens to it in each mode: run, hold,
// password or refuse.
type Kind struct {
	Title      text.T `json:"title"`
	Locked     string `json:"locked"`
	Hybrid     string `json:"hybrid"`
	Autonomous string `json:"autonomous"`
}

// Row is one line of the approval screen.
type Row struct {
	Label text.T `json:"label"`
	Text  text.T `json:"text"`
	Code  string `json:"code,omitempty"`
}

// How a request has to be approved.
const (
	NeedsHold     = "hold"
	NeedsPassword = "password"
)

// Pending is a request that waits for the person.
type Pending struct {
	ID      string      `json:"id"`
	Hash    string      `json:"hash"`
	Created int64       `json:"created"`
	Expires int64       `json:"expires"`
	UID     uint32      `json:"uid"`
	Title   text.T      `json:"title"`
	Rows    []Row       `json:"rows"`
	Undo    PendingUndo `json:"undo"`
	Needs   string      `json:"needs"`
	Asked   Asked       `json:"asked"`
}

// PendingUndo tells whether and how a change can be taken back.
type PendingUndo struct {
	Possible bool   `json:"possible"`
	Text     text.T `json:"text"`
}

// Asker is the program that asks.
type Asker struct {
	Who string `json:"who"`
	// Known is set when haled has verified the name. Otherwise it is the name of a
	// file, and Path says of which one.
	Known bool   `json:"known"`
	Path  string `json:"path"`
	// Assistant is the name of the one that Memo asks for, in the words of Memo. It is
	// empty for Memo itself. Nothing is decided because of it.
	Assistant string `json:"assistant,omitempty"`
}

// Locked stands for the requests of a person whose screen is locked.
type Locked struct {
	UID     uint32 `json:"uid"`
	Count   int    `json:"count"`
	Account string `json:"account"` // as in Asked
}

// Asked tells who wants it and why.
type Asked struct {
	Asker
	// Account is the login name of the person, while there is more than one of them.
	Account string `json:"account"`
	Quote   string `json:"quote"` // the words of the program
}

// Step is one thing the assistant did on the way to an answer.
type Step struct {
	Name  string `json:"name"`
	Found string `json:"found"`
	State string `json:"state"` // working, done, failed
}

// Where something that waits is answered.
const (
	WhereHere     = "here"     // in the session, with Decide
	WhereApproval = "approval" // on the approval screen
)

// Waiting is the one thing the person is asked about, in the session's language.
type Waiting struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Text  string `json:"text"`
	Where string `json:"where"`
}

// Current is the running or the last request of a session.
type Current struct {
	ID        string   `json:"id"`
	Chat      string   `json:"chat"`      // empty until there is one
	Assistant string   `json:"assistant"` // who answers; empty until that is known
	Ask       string   `json:"ask"`
	State     string   `json:"state"` // working, waiting, done, failed, cancelled
	Answer    string   `json:"answer"`
	Steps     []Step   `json:"steps"`
	Pending   *Waiting `json:"pending"`
}

// Assistant is one that the person can talk to.
type Assistant struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
	Main  bool   `json:"main"` // answers in every new chat
}

// States of an assistant.
const (
	AssistantReady   = "ready"
	AssistantSignIn  = "sign-in"
	AssistantMissing = "missing"
)

// Chat is one entry of the list of chats.
type Chat struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Time      int64  `json:"time"`
	Messages  int    `json:"messages"`
	Current   bool   `json:"current"` // the next question of the field goes on here
	Assistant string `json:"assistant"`
}

// Who said a message of a chat.
const (
	FromPerson = "you"
	FromMemo   = "memo"
)

// History is what was said in a chat.
type History struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Assistant string    `json:"assistant"`
	Messages  []Message `json:"messages"`
}

// Message is one of them.
type Message struct {
	From     string   `json:"from"`
	Text     string   `json:"text"`
	Time     int64    `json:"time"`
	Pictures []string `json:"pictures"`
	Steps    []Step   `json:"steps"`
}
