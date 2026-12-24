package action

import (
	"context"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/grants"
	"github.com/Hale-Linux/core/internal/policy"
)

// World is the computer as actions see it. Tests put something else in its place.
type World struct {
	Policy   *policy.Policy
	Units    Units
	Programs Programs
	Firewall Firewall
	Power    Power
	People   People
	Root     string // where the file system begins, "/" on a real computer
	Now      func() time.Time
	// NewID gives restore points their names.
	NewID func() string
	// Settle is how long a service is watched after it was started.
	Settle time.Duration
	// Subvolume reports whether a folder can be kept as a whole.
	Subvolume func(path string) bool
	// Grants is what people allowed their widgets.
	Grants *grants.Keeper
	// SetMode changes how much the assistant may do alone.
	SetMode func(policy.Mode) error
}

// Unit is what the service manager knows about one service.
type Unit struct {
	ID          string // the real name, also when an alias was asked for
	Names       []string
	Description string
	Load        string // loaded, not-found, masked, ...
	Active      string // active, inactive, failed, activating, ...
	Sub         string
	Result      string
	File        string // enabled, disabled, static, ...
	Since       time.Time
	Memory      uint64
	Restarts    uint32
	// Followers are stopped when this unit stops, Rivals when it starts.
	Followers []string
	Rivals    []string
	// Triggers can start it again on their own.
	Triggers []string
	// Unmet are the conditions that kept it off when it was last to be started, as
	// the unit file has them. systemd does not call that a failure.
	Unmet    []string
	Template bool // an instance of a template, such as getty@tty2.service
}

// Exists reports whether there is such a unit at all.
func (u Unit) Exists() bool { return u.ID != "" && u.Load != "not-found" }

// Running reports whether it runs or is about to.
func (u Unit) Running() bool {
	return u.Active == "active" || u.Active == "activating" || u.Active == "reloading"
}

// Starts reports whether it starts with the computer.
func (u Unit) Starts() bool { return strings.HasPrefix(u.File, "enabled") || u.File == "linked" }

// Units is the service manager of the computer.
type Units interface {
	Unit(ctx context.Context, name string) (Unit, error)
	// Change starts, stops, restarts, enables or disables a unit and returns once
	// that has really happened.
	Change(ctx context.Context, verb, name string) error
	// Similar returns a few units whose names look alike.
	Similar(ctx context.Context, name string) []string
}

// Program is something to run. There is never a shell in between.
type Program struct {
	Args []string
	// As is 0 for root. Anybody else runs it in their own service manager, with
	// their own rights and nothing more.
	As uint32
	// Look marks programs that only read: they need no unit of their own.
	Look bool
	// Name is shown in the system log.
	Name string
	// Line is called for every line of output as it comes.
	Line func(string)
	// Progress is called for every line the program writes about how far it is, for
	// root's programs that have an option for the file descriptor to write it to. A
	// program that cannot do it after all runs once more without.
	Progress       func(string)
	ProgressOption string
	// Merge puts errors and output into one text, as in a terminal.
	Merge bool
	// Input is what it reads from its standard input. Unlike an argument, nobody else
	// on the computer sees it.
	Input string
	// Limits are properties of the unit it runs in, such as MemoryMax=2G.
	Limits []string
}

// Programs runs programs and returns what they wrote, also when they fail. A
// program that ends with anything but success is an *ExitError.
type Programs interface {
	Run(ctx context.Context, p Program) (string, error)
}

// ExitError is a program that did not succeed.
type ExitError struct {
	Code int
	Text string // the end of what it said
}

func (e *ExitError) Error() string {
	if e.Text != "" {
		return e.Text
	}
	return "the program failed"
}

// Firewall is the firewall of the computer.
type Firewall interface {
	// Zone returns the default zone and the ports and services it lets in.
	Zone(ctx context.Context) (Zone, error)
	// Port opens or closes a port, now and for good.
	Port(ctx context.Context, zone, port, proto string, open bool) error
}

// Zone is a set of rules of the firewall.
type Zone struct {
	Name     string
	Ports    []string // "8080/tcp", "6881-6889/udp"
	Services []string
}

// Power chooses between saving energy and speed.
type Power interface {
	Profile(ctx context.Context) (now string, choices []string, err error)
	SetProfile(ctx context.Context, name string) error
}

// Person is an account of this computer.
type Person struct {
	UID  uint32
	GID  uint32
	Name string
	Home string
}

// People knows the accounts.
type People interface {
	Person(uid uint32) (Person, error)
}

// Standing is how a person stands to the keyboard of this computer.
type Standing struct {
	Here   bool // they are logged in
	Locked bool // their screen was locked, and nobody has proved since to be them
	Behind bool // more than one person is logged in, and another one is in front
	// Account is their login name while more than one person is logged in.
	Account string
}
