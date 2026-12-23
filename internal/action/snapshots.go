package action

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/atomicfile"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/restore"
	"github.com/Hale-Linux/core/internal/text"
)

const toolSnapshots = "sys_btrfs_snapshot"

var whereArg = Arg{Name: "target_subvol", Check: label}

// A restore point is a read-only copy of one person's home folder, made in a
// moment and taking space only for what changes later.
var snapshots = []*Def{
	{Tool: toolSnapshots, Name: "create", Tier: policy.Session, Lane: "snapshots", Args: []Arg{whereArg, {Name: "label", Check: label}}, Plan: pointCreate},
	{Tool: toolSnapshots, Name: "list", Tier: policy.Read, Args: []Arg{whereArg}, Plan: pointList},
	{Tool: toolSnapshots, Name: "diff", Tier: policy.Read, Lane: "snapshots", Limit: 5 * time.Minute,
		Args: []Arg{whereArg, {Name: "base_id", Required: true, Check: eventID}, {Name: "target_id", Check: eventID}}, Plan: pointDiff},
	{Tool: toolSnapshots, Name: "rollback", Tier: policy.Critical, Lane: "snapshots", Args: []Arg{whereArg, {Name: "snapshot_id", Required: true, Check: eventID}}, Plan: pointRestore},
	{Tool: toolSnapshots, Name: "delete", Tier: policy.Session, Internal: true, Lane: "snapshots", Args: []Arg{{Name: "snapshot_id", Required: true, Check: eventID}}, Plan: pointDelete},
	{Tool: toolSnapshots, Name: "undo_rollback", Tier: policy.Critical, Internal: true, Lane: "snapshots", Args: []Arg{{Name: "snapshot_id", Required: true, Check: eventID}}, Plan: pointUndoRestore},
}

// point describes a restore point next to its folder.
type point struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Time  int64  `json:"time"`
}

func (p point) when(w *World) text.T { return moment(time.UnixMilli(p.Time), w.Now()) }

var monthsTR = []string{"Ocak", "Şubat", "Mart", "Nisan", "Mayıs", "Haziran", "Temmuz", "Ağustos", "Eylül", "Ekim", "Kasım", "Aralık"}

// moment writes a time the way people say it.
func moment(t, now time.Time) text.T {
	t = t.In(now.Location())
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return text.New(t.Format("bugün 15.04"), "today at "+t.Format("15:04"))
	}
	return text.New(fmt.Sprintf("%d %s %s", t.Day(), monthsTR[t.Month()-1], t.Format("15.04")), t.Format("2 January at 15:04"))
}

func (w *World) pointDir(uid uint32) string {
	return filepath.Join(w.path(w.Policy.Snapshots.Store), strconv.FormatUint(uint64(uid), 10))
}

// points lists the restore points of a person, oldest first.
func (w *World) points(uid uint32) []point {
	dir := w.pointDir(uid)
	entries, _ := os.ReadDir(dir)
	var all []point
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		var p point
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil || json.Unmarshal(raw, &p) != nil || p.ID != name {
			continue
		}
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.IsDir() {
			all = append(all, p)
		}
	}
	slices.SortFunc(all, func(a, b point) int { return int(a.Time - b.Time) })
	return all
}

// homeOf returns the home folder of the caller, if it can be kept as a whole.
func homeOf(w *World, c Call) (string, error) {
	if !slices.Contains([]string{"", "home", "@home", "/home", "/var/home"}, c.Args["target_subvol"]) {
		return "", problem("Geri dönüş noktası yalnızca ev klasörün için alınır.", "Restore points are only made of your home folder.",
			"The system itself has versions instead: see bootc_status and bootc_rollback.")
	}
	person, err := w.People.Person(c.UID)
	if err != nil {
		return "", err
	}
	if home, err := filepath.EvalSymlinks(w.path(person.Home)); err == nil && w.Subvolume(home) {
		return home, nil
	}
	return "", problem("Bu bilgisayarda geri dönüş noktası alınamıyor.", "Restore points do not work on this computer.", person.Home+" is not a btrfs subvolume")
}

func btrfs(ctx context.Context, w *World, args ...string) (string, error) {
	return w.Programs.Run(ctx, Program{Name: "btrfs", Args: append([]string{"/usr/bin/btrfs"}, args...)})
}

// keep makes a restore point and describes it.
func keep(ctx context.Context, w *World, uid uint32, home, id, label string) (point, error) {
	dir := w.pointDir(uid)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return point{}, err
	}
	p := point{ID: id, Label: label, Time: w.Now().UnixMilli()}
	if _, err := btrfs(ctx, w, "subvolume", "snapshot", "-r", home, filepath.Join(dir, id)); err != nil {
		return point{}, err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return point{}, err
	}
	return p, atomicfile.Write(filepath.Join(dir, id+".json"), raw, 0o600)
}

func drop(ctx context.Context, w *World, uid uint32, id string) error {
	folder := filepath.Join(w.pointDir(uid), id)
	if _, err := os.Stat(folder); err == nil {
		if _, err := btrfs(ctx, w, "subvolume", "delete", folder); err != nil {
			return err
		}
	}
	return atomicfile.Remove(folder + ".json")
}

// young restore points are never thrown away to make room for new ones, so that
// making many of them does not get rid of the good ones.
const young = 7 * 24 * time.Hour

func pointCreate(_ context.Context, w *World, c Call) (*Plan, error) {
	home, err := homeOf(w, c)
	if err != nil {
		return nil, err
	}
	have := w.points(c.UID)
	var oldest *point
	if len(have) >= w.Policy.Snapshots.Keep {
		oldest = &have[0]
		if w.Now().Sub(time.UnixMilli(oldest.Time)) < young {
			return nil, problem("Son günlerde çok fazla geri dönüş noktası alındı. Birini silmeden yenisi alınmaz.",
				"Too many restore points were made in the last days. Delete one before making another.", fmt.Sprintf("%d of %d are in use", len(have), w.Policy.Snapshots.Keep))
		}
	}
	name := c.Args["label"]
	return &Plan{Undo: undoYes,
		Titles: Titles{text.New("Geri dönüş noktası alınacak", "A restore point will be saved"), text.New("Geri dönüş noktası alınıyor", "Saving a restore point"), text.New("Geri dönüş noktası alındı", "Restore point saved"),
			text.New("Geri dönüş noktası alınamadı", "The restore point could not be saved"), text.New("Geri dönüş noktası alınmadı", "No restore point was saved")},
		Rows: []api.Row{row(labelChange, "Ev klasörünün şu anki hâli saklanır.", "Your home folder is kept as it is now.")},
		Do: func(ctx context.Context, _ func(text.T)) (Result, error) {
			p, err := keep(ctx, w, c.UID, home, w.NewID(), name)
			if err != nil {
				return Result{}, failure(err, "Geri dönüş noktası alınamadı.", "The restore point could not be saved.")
			}
			if oldest != nil {
				_ = drop(ctx, w, c.UID, oldest.ID) // room can also be made next time
			}
			res := Result{Output: "snapshot_id: " + p.ID, Back: back(toolSnapshots, "delete", map[string]string{"snapshot_id": p.ID}),
				Detail: text.New("Ev klasörünün %s olan hâli saklandı.", "Your home folder was kept as it was %s.").WithT(p.when(w))}
			if name != "" {
				res.Detail = text.Same(text.Clean(name, 60))
			}
			return res, nil
		}}, nil
}

func pointList(_ context.Context, w *World, c Call) (*Plan, error) {
	return &Plan{Titles: looking("Geri dönüş noktalarına bakılacak", "Look at the restore points"), Undo: undoNil,
		Do: func(context.Context, func(text.T)) (Result, error) {
			type line struct {
				ID    string `json:"snapshot_id"`
				Label string `json:"label"`
				Time  string `json:"time"`
			}
			list := []line{}
			for _, p := range slices.Backward(w.points(c.UID)) {
				list = append(list, line{p.ID, p.Label, time.UnixMilli(p.Time).In(w.Now().Location()).Format("2006-01-02 15:04")})
			}
			raw, err := json.Marshal(list)
			return Result{Output: string(raw)}, err
		}}, nil
}

func (w *World) point(uid uint32, id string) (point, error) {
	for _, p := range w.points(uid) {
		if p.ID == id {
			return p, nil
		}
	}
	return point{}, problem("Böyle bir geri dönüş noktası yok.", "There is no such restore point.", "Use list to see them.")
}

func pointDiff(_ context.Context, w *World, c Call) (*Plan, error) {
	home, err := homeOf(w, c)
	if err != nil {
		return nil, err
	}
	base, err := w.point(c.UID, c.Args["base_id"])
	if err != nil {
		return nil, err
	}
	target := c.Args["target_id"]
	if target != "" {
		if _, err := w.point(c.UID, target); err != nil {
			return nil, err
		}
	}
	return &Plan{Titles: looking("Değişen dosyalar karşılaştırılacak", "Compare changed files"), Undo: undoNil,
		Do: func(ctx context.Context, _ func(text.T)) (Result, error) {
			dir := w.pointDir(c.UID)
			if target == "" { // compare with now: keep the present for as long as it takes
				target = w.NewID()
				defer func() {
					clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
					defer cancel()
					_ = drop(clean, w, c.UID, target)
				}()
				if _, err := btrfs(ctx, w, "subvolume", "snapshot", "-r", home, filepath.Join(dir, target)); err != nil {
					return Result{}, failure(err, "Dosyalar karşılaştırılamadı.", "The files could not be compared.")
				}
			}
			stream := filepath.Join(dir, "compare")
			defer os.Remove(stream)
			_, err := btrfs(ctx, w, "send", "--quiet", "--no-data", "-f", stream, "-p", filepath.Join(dir, base.ID), filepath.Join(dir, target))
			out := ""
			if err == nil {
				out, err = btrfs(ctx, w, "receive", "--dump", "-f", stream)
			}
			if err != nil {
				return Result{}, failure(err, "Dosyalar karşılaştırılamadı.", "The files could not be compared.")
			}
			raw, err := json.Marshal(readDump(out))
			return Result{Output: string(raw)}, err
		}}, nil
}

// changes is what is different between two restore points.
type changes struct {
	Added   []string `json:"added"`
	Changed []string `json:"changed"`
	Deleted []string `json:"deleted"`
	Moved   []string `json:"moved"`
	More    int      `json:"not_shown,omitempty"`
}

var orphan = regexp.MustCompile(`^o\d+-\d+-\d+$`)

// readDump understands the text of "btrfs receive --dump": one change per line,
// new files first under a temporary name.
func readDump(out string) changes {
	c := changes{Added: []string{}, Changed: []string{}, Deleted: []string{}, Moved: []string{}}
	seen := map[string]bool{}
	add := func(list *[]string, name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		if len(*list) >= 100 {
			c.More++
			return
		}
		*list = append(*list, name)
	}
	for line := range strings.Lines(out) {
		op, rest, ok := strings.Cut(strings.TrimRight(line, "\n"), " ")
		if !ok {
			continue
		}
		from, args := dumpPath(strings.TrimLeft(rest, " "))
		temporary := orphan.MatchString(filepath.Base(from))
		switch op {
		case "rename":
			to, _ := dumpPath(strings.TrimPrefix(args, "dest="))
			switch {
			case temporary:
				add(&c.Added, to)
			case orphan.MatchString(filepath.Base(to)):
				add(&c.Deleted, from)
			default:
				add(&c.Moved, from+" → "+to)
				seen[to] = true
			}
		case "unlink", "rmdir":
			if !temporary {
				add(&c.Deleted, from)
			}
		case "write", "update_extent", "clone", "truncate":
			if !temporary {
				add(&c.Changed, from)
			}
		}
	}
	return c
}

// dumpPath takes the path from the start of s. The first part of it is the name
// of the restore point; blanks inside a path are written with a backslash.
func dumpPath(s string) (name, rest string) {
	var b strings.Builder
	i := 0
	for ; i < len(s) && s[i] != ' '; i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	_, name, _ = strings.Cut(strings.TrimPrefix(b.String(), "./"), "/")
	return name, strings.TrimLeft(s[i:], " ")
}

func pointRestore(_ context.Context, w *World, c Call) (*Plan, error) {
	home, err := homeOf(w, c)
	if err != nil {
		return nil, err
	}
	p, err := w.point(c.UID, c.Args["snapshot_id"])
	if err != nil {
		return nil, err
	}
	return &Plan{Titles: restoreTitles.of(p.when(w)),
		Undo: api.PendingUndo{Possible: true, Text: text.New("Evet, şimdiki hâli de saklanır.", "Yes, the present state is kept, too.")},
		Rows: []api.Row{{Label: labelChange, Text: text.New("Ev klasörün %s olan hâline döner.", "Your home folder goes back to how it was %s.").WithT(p.when(w))},
			row(labelHappens, "Bilgisayarı yeniden başlatınca olur. O zamandan beri yaptığın değişiklikler ev klasöründen kalkar.", "It happens with the next restart. What you changed since then disappears from your home folder.")},
		Do: func(context.Context, func(text.T)) (Result, error) {
			kept := w.NewID()
			dir := w.pointDir(c.UID)
			raw, err := json.Marshal(point{ID: kept, Label: "", Time: w.Now().UnixMilli()})
			if err == nil {
				err = atomicfile.Write(filepath.Join(dir, kept+".json"), raw, 0o600)
			}
			if err == nil {
				err = restore.Schedule(w.path(restore.File), restore.Order{Home: home, From: filepath.Join(dir, p.ID), Keep: filepath.Join(dir, kept)})
			}
			if err != nil {
				return Result{}, problem("Geri dönüş hazırlanamadı.", "Going back could not be prepared.", err.Error())
			}
			return Result{Output: "The home folder goes back with the next restart.", Detail: text.New("Bilgisayarı yeniden başlatınca olacak.", "It will happen with the next restart."),
				Back: back(toolSnapshots, "undo_rollback", map[string]string{"snapshot_id": kept})}, nil
		}}, nil
}

var restoreTitles = Titles{text.New("Ev klasörün eski hâline dönecek (%s)", "Your home folder will go back (%s)"), text.New("Ev klasörünün eski hâli hazırlanıyor (%s)", "Preparing your home folder (%s)"),
	text.New("Ev klasörün eski hâline dönmeye hazır (%s)", "Your home folder is ready to go back (%s)"), text.New("Ev klasörünün eski hâline dönülemedi (%s)", "Your home folder could not go back (%s)"),
	text.New("Ev klasörüne dokunulmadı (%s)", "Your home folder was not touched (%s)")}

func pointUndoRestore(ctx context.Context, w *World, c Call) (*Plan, error) {
	kept := c.Args["snapshot_id"]
	file := w.path(restore.File)
	folder := filepath.Join(w.pointDir(c.UID), kept)
	order, err := restore.Read(file)
	if err == nil && order.Keep == folder { // the computer was not restarted yet
		return &Plan{Undo: undoNo, Titles: Titles{text.New("Ev klasörü geri dönmeyecek", "The home folder will not go back"), text.New("Geri dönüş iptal ediliyor", "Cancelling"), text.New("Ev klasörünün geri dönüşü iptal edildi", "The home folder stays as it is"),
			text.New("Geri dönüş iptal edilemedi", "Going back could not be cancelled"), text.New("Geri dönüş iptal edilmedi", "Going back was not cancelled")},
			Rows: []api.Row{row(labelChange, "Ev klasörün şimdiki hâliyle kalır.", "Your home folder stays as it is now.")},
			Do: func(context.Context, func(text.T)) (Result, error) {
				err := errors.Join(atomicfile.Remove(file), atomicfile.Remove(folder+".json"))
				if err != nil {
					return Result{}, problem("Geri dönüş iptal edilemedi.", "Going back could not be cancelled.", err.Error())
				}
				return Result{Output: "Cancelled."}, nil
			}}, nil
	}
	return pointRestore(ctx, w, c)
}

func pointDelete(_ context.Context, w *World, c Call) (*Plan, error) {
	p, err := w.point(c.UID, c.Args["snapshot_id"])
	if err != nil {
		return nil, err
	}
	return &Plan{Undo: undoNo, Titles: Titles{text.New("Geri dönüş noktası silinecek", "The restore point will be deleted"), text.New("Geri dönüş noktası siliniyor", "Deleting the restore point"), text.New("Geri dönüş noktası silindi", "The restore point was deleted"),
		text.New("Geri dönüş noktası silinemedi", "The restore point could not be deleted"), text.New("Geri dönüş noktası silinmedi", "The restore point was not deleted")},
		Rows: []api.Row{{Label: labelChange, Text: text.New("Ev klasörünün %s olan hâline artık dönülemez.", "Your home folder can no longer go back to how it was %s.").WithT(p.when(w))}},
		Do: func(ctx context.Context, _ func(text.T)) (Result, error) {
			if err := drop(ctx, w, c.UID, p.ID); err != nil {
				return Result{}, problem("Geri dönüş noktası silinemedi.", "The restore point could not be deleted.", err.Error())
			}
			return Result{Output: "Deleted " + p.ID + "."}, nil
		}}, nil
}
