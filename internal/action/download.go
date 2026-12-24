package action

import (
	"encoding/json"
	"math"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/text"
)

// followImage makes words and numbers out of what bootc writes while it gets a new
// version ready. The lines are described in bootc-experimental-progress-fd(7); new
// kinds of them may come at any time, so whatever is not known here is skipped.
func followImage(now func() time.Time, tell Tell, version text.T) func(string) {
	downloading := text.New("Sürüm %s indiriliyor.", "Downloading version %s.").WithT(version)
	m, stage := meter{}, ""
	return func(line string) {
		var said struct {
			Type       string `json:"type"`
			Task       string `json:"task"`
			ID         string `json:"id"`
			Bytes      uint64 `json:"bytes"`
			BytesTotal uint64 `json:"bytesTotal"`
		}
		if json.Unmarshal([]byte(line), &said) != nil {
			return
		}
		before := stage
		stage = said.Task
		switch {
		case said.Type == "ProgressBytes" && said.Task == "pulling":
			if p := m.read(now(), said.Bytes, said.BytesTotal); p != nil {
				tell(News{Detail: downloading, Progress: p})
			}
		case said.ID == "pull-retry":
			tell.Say("Bağlantı koptu, birazdan yeniden denenecek.", "The connection was lost. It will be tried again in a moment.")
		case (said.Task == "importing" || said.Task == "staging") && before != "importing" && before != "staging":
			tell.Say("İndirildi, hazırlanıyor.", "Downloaded, getting it ready.")
		}
	}
}

// meter makes out of bytes that are counted what a person wants to know.
type meter struct {
	at           time.Time
	bytes, total uint64
	rate         float64 // bytes per second, evened out
}

// apart is the time between two readings. Nobody looks more often than that, and
// everybody who listens has to do something for each of them.
const apart = 2 * time.Second

// read returns how far it is, or nil when there is nothing new to say yet.
func (m *meter) read(now time.Time, bytes, total uint64) *api.Progress {
	if total == 0 {
		return nil
	}
	bytes = min(bytes, total)
	passed := now.Sub(m.at)
	switch {
	case m.at.IsZero() || total != m.total || bytes < m.bytes: // it begins, perhaps once more
		m.rate = 0
	case passed < apart:
		return nil
	default:
		speed := float64(bytes-m.bytes) / passed.Seconds()
		if m.rate == 0 {
			m.rate = speed
		}
		m.rate += 0.4 * (speed - m.rate)
	}
	m.at, m.bytes, m.total = now, bytes, total
	p := &api.Progress{Part: math.Round(1000*float64(bytes)/float64(total)) / 1000, Bytes: bytes, Total: total, Rate: uint64(m.rate)}
	if p.Rate > 0 {
		p.ETA = (total - bytes) / p.Rate
	}
	return p
}
