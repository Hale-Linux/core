package action

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	{Tool: toolSnapshots, Name: "delete", Tier: policy.Critical, Lane: "snapshots", Args: []Arg{whereArg, {Name: "snapshot_id", Required: true, Check: eventID}}, Plan: pointDelete},
	{Tool: toolSnapshots, Name: "undo_rollback", Tier: policy.Critical, Internal: true, Lane: "snapshots", Args: []Arg{{Name: "snapshot_id", Required: true, Check: eventID}}, Plan: pointUndoRestore},
}

// point describes a restore point next to its folder.
type point struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Time  int64  `json:"time"`
}

// when is for now, date for what is read later as well.
func (p point) when(w *World) text.T { return moment(time.UnixMilli(p.Time), w.Now()) }
func (p point) date(w *World) text.T { return day(time.UnixMilli(p.Time).In(w.Now().Location())) }

var monthsTR = []string{"Ocak", "Şubat", "Mart", "Nisan", "Mayıs", "Haziran", "Temmuz", "Ağustos", "Eylül", "Ekim", "Kasım", "Aralık"}

// moment writes a time the way people say it.
func moment(t, now time.Time) text.T {
	t = t.In(now.Location())
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return text.New(t.Format("bugün 15.04"), "today at "+t.Format("15:04"))
	}
	return day(t)
}

func day(t time.Time) text.T {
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

// room says why there is no place for another restore point. Nobody who asks for a
// new one may push out an old one with it: making many would destroy the good ones.
func (w *World) room(uid uint32) error {
	if have, keep := len(w.points(uid)), w.Policy.Snapshots.Keep; have >= keep {
		return &Problem{Text: text.New("Geri dönüş noktaları için yer kalmadı, en çok %d tane saklanır. Birini silmeden yenisi alınmaz.",
			"There is no room for another restore point, %d are kept at most. Delete one before making another.").With(keep),
			Output: fmt.Sprintf("%d of %d are in use. See list and delete.", have, keep)}
	}
	return nil
}

func pointCreate(_ context.Context, w *World, c Call) (*Plan, error) {
	home, err := homeOf(w, c)
	if err != nil {
		return nil, err
	}
	if err := w.room(c.UID); err != nil {
		return nil, err
	}
	name := c.Args["label"]
	return &Plan{Undo: undoYes,
		Titles: Titles{text.New("Geri dönüş noktası alınacak", "A restore point will be saved"), text.New("Geri dönüş noktası alınıyor", "Saving a restore point"), text.New("Geri dönüş noktası alındı", "Restore point saved"),
			text.New("Geri dönüş noktası alınamadı", "The restore point could not be saved"), text.New("Geri dönüş noktası alınmadı", "No restore point was saved")},
		Rows: []api.Row{row(labelChange, "Ev klasörünün şu anki hâli saklanır.", "Your home folder is kept as it is now.")},
		Do: func(ctx context.Context, _ Tell) (Result, error) {
			if err := w.room(c.UID); err != nil { // others were made while this one waited
				return Result{}, err
			}
			p, err := keep(ctx, w, c.UID, home, w.NewID(), name)
			if err != nil {
				return Result{}, failure(err, "Geri dönüş noktası alınamadı.", "The restore point could not be saved.")
			}
			res := Result{Output: "snapshot_id: " + p.ID, Back: back(toolSnapshots, "delete", map[string]string{"snapshot_id": p.ID}),
				Detail: text.New("Ev klasörünün %s olan hâli saklandı.", "Your home folder was kept as it was on %s.").WithT(p.date(w))}
			if name != "" {
				res.Detail = text.Same(text.Clean(name, 60))
			}
			return res, nil
		}}, nil
}

func pointList(_ context.Context, w *World, c Call) (*Plan, error) {
	return &Plan{Titles: looking("Geri dönüş noktalarına bakılacak", "Look at the restore points"), Undo: undoNil,
		Do: func(context.Context, Tell) (Result, error) {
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
		Do: func(ctx context.Context, _ Tell) (Result, error) {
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
			found := comparison{}
			if err == nil { // line by line, because this can be very long
				_, err = w.Programs.Run(ctx, Program{Name: "btrfs", Args: []string{"/usr/bin/btrfs", "receive", "--dump", "-f", stream}, Line: found.read})
			}
			if err != nil {
				return Result{}, failure(err, "Dosyalar karşılaştırılamadı.", "The files could not be compared.")
			}
			raw, err := json.Marshal(found.changes())
			return Result{Output: string(raw)}, err
		}}, nil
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
	titles := restoreTitles.of(p.date(w))
	titles.Will = restoreTitles.Will.WithT(p.when(w))
	return &Plan{Titles: titles,
		Undo: api.PendingUndo{Possible: true, Text: text.New("Evet, şimdiki hâli de saklanır.", "Yes, the present state is kept, too.")},
		Rows: []api.Row{{Label: labelChange, Text: text.New("Ev klasörün %s olan hâline döner.", "Your home folder goes back to how it was %s.").WithT(p.when(w))},
			row(labelHappens, "Bilgisayarı yeniden başlatınca olur. O zamandan beri yaptığın değişiklikler ev klasöründen kalkar.", "It happens with the next restart. What you changed since then disappears from your home folder.")},
		Do: func(context.Context, Tell) (Result, error) {
			if _, err := w.point(c.UID, p.ID); err != nil { // it was deleted while this waited
				return Result{}, err
			}
			kept := w.NewID()
			dir := w.pointDir(c.UID)
			raw, err := json.Marshal(point{ID: kept, Label: "", Time: w.Now().UnixMilli()})
			if err == nil {
				err = atomicfile.Write(filepath.Join(dir, kept+".json"), raw, 0o600)
			}
			if err == nil {
				err = restore.Schedule(w.path(restore.File), restore.Order{Home: home, From: filepath.Join(dir, p.ID), Keep: filepath.Join(dir, kept), Event: c.Event,
					Done: text.New("Ev klasörün eski hâline döndü (%s)", "Your home folder went back (%s)").WithT(p.date(w)), Failed: titles.Failed})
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
			Do: func(context.Context, Tell) (Result, error) {
				err := errors.Join(atomicfile.Remove(file), atomicfile.Remove(folder+".json"))
				if err != nil {
					return Result{}, problem("Geri dönüş iptal edilemedi.", "Going back could not be cancelled.", err.Error())
				}
				return Result{Output: "Cancelled."}, nil
			}}, nil
	}
	return pointRestore(ctx, w, c)
}

// fresh is how long a restore point can be taken back without a question.
const fresh = 10 * time.Minute

// justMade reports whether a restore point was made a moment ago and is the newest
// one: without it everything is as it was before.
func (w *World) justMade(uid uint32, p point) bool {
	all := w.points(uid)
	age := w.Now().Sub(time.UnixMilli(p.Time))
	return age >= 0 && age < fresh && all[len(all)-1].ID == p.ID
}

// needed says why a restore point may not go: the home folder is about to go back
// to it, or to be kept as it.
func (w *World) needed(uid uint32, p point) error {
	folder := filepath.Join(w.pointDir(uid), p.ID)
	if order, err := restore.Read(w.path(restore.File)); err == nil && (order.From == folder || order.Keep == folder) {
		return problem("Ev klasörün bir sonraki açılışta bu noktaya dönecek. Önce onu iptal et.", "Your home folder goes back to this point with the next restart. Cancel that first.", p.ID+" is in use")
	}
	return nil
}

func pointDelete(_ context.Context, w *World, c Call) (*Plan, error) {
	p, err := w.point(c.UID, c.Args["snapshot_id"])
	if err != nil {
		return nil, err
	}
	if err := w.needed(c.UID, p); err != nil {
		return nil, err
	}
	return &Plan{Undo: undoNo, Fresh: c.Undoes && w.justMade(c.UID, p), Titles: Titles{text.New("Geri dönüş noktası silinecek", "The restore point will be deleted"), text.New("Geri dönüş noktası siliniyor", "Deleting the restore point"), text.New("Geri dönüş noktası silindi", "The restore point was deleted"),
		text.New("Geri dönüş noktası silinemedi", "The restore point could not be deleted"), text.New("Geri dönüş noktası silinmedi", "The restore point was not deleted")},
		Rows: []api.Row{{Label: labelChange, Text: text.New("Ev klasörünün %s olan hâline artık dönülemez.", "Your home folder can no longer go back to how it was %s.").WithT(p.when(w)), Code: text.Code(p.Label, 60)}},
		Do: func(ctx context.Context, _ Tell) (Result, error) {
			if err := w.needed(c.UID, p); err != nil { // somebody chose it while this waited
				return Result{}, err
			}
			if err := drop(ctx, w, c.UID, p.ID); err != nil {
				return Result{}, problem("Geri dönüş noktası silinemedi.", "The restore point could not be deleted.", err.Error())
			}
			return Result{Output: "Deleted " + p.ID + "."}, nil
		}}, nil
}
