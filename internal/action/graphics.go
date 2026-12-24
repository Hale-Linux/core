package action

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

const toolGraphics = "sys_gpu_model_orchestrator"

var graphics = []*Def{
	{Tool: toolGraphics, Name: "gpu_telemetry", Tier: policy.Read, Plan: graphicsStatus},
}

// card is what the kernel says about a graphics card. Values that a driver does
// not offer are left out.
type card struct {
	Name     string `json:"name"`
	Vendor   string `json:"vendor"`
	Driver   string `json:"driver"`
	Busy     *int64 `json:"busy_percent,omitempty"`
	Total    int64  `json:"memory_total_mb,omitempty"`
	Used     int64  `json:"memory_used_mb,omitempty"`
	Shared   int64  `json:"shared_memory_total_mb,omitempty"`
	SharedIn int64  `json:"shared_memory_used_mb,omitempty"`
	Celsius  int64  `json:"temperature_c,omitempty"`
}

var (
	cardName = regexp.MustCompile(`^card\d+$`)
	vendors  = map[string]string{"0x1002": "AMD", "0x10de": "NVIDIA", "0x8086": "Intel", "0x1af4": "Virtual", "0x1234": "Virtual", "0x15ad": "VMware"}
)

func readText(name string) string {
	raw, err := os.ReadFile(name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func readNumber(name string) int64 {
	n, _ := strconv.ParseInt(readText(name), 10, 64)
	return n
}

func graphicsStatus(_ context.Context, w *World, _ Call) (*Plan, error) {
	return &Plan{Titles: looking("Ekran kartına bakılacak", "Look at the graphics card"), Undo: undoNil,
		Do: func(ctx context.Context, _ Tell) (Result, error) {
			cards := w.cards(ctx)
			raw, err := json.Marshal(map[string]any{"cards": cards, "memory_total_mb": w.memory()})
			return Result{Output: string(raw)}, err
		}}, nil
}

func (w *World) cards(ctx context.Context) []card {
	found := []card{}
	entries, _ := os.ReadDir(w.path("/sys/class/drm"))
	for _, e := range entries {
		if !cardName.MatchString(e.Name()) {
			continue
		}
		dir := filepath.Join(w.path("/sys/class/drm"), e.Name(), "device")
		vendor, device := readText(dir+"/vendor"), readText(dir+"/device")
		if vendor == "" {
			continue // a display without a card behind it
		}
		c := card{Vendor: vendors[vendor], Name: w.pciName(vendor, device)}
		if link, err := os.Readlink(dir + "/driver"); err == nil {
			c.Driver = filepath.Base(link)
		}
		if t := readText(dir + "/gpu_busy_percent"); t != "" {
			n := readNumber(dir + "/gpu_busy_percent")
			c.Busy = &n
		}
		c.Total, c.Used = readNumber(dir+"/mem_info_vram_total")>>20, readNumber(dir+"/mem_info_vram_used")>>20
		c.Shared, c.SharedIn = readNumber(dir+"/mem_info_gtt_total")>>20, readNumber(dir+"/mem_info_gtt_used")>>20
		if sensors, _ := filepath.Glob(dir + "/hwmon/hwmon*/temp1_input"); len(sensors) > 0 {
			c.Celsius = readNumber(sensors[0]) / 1000
		}
		if vendor == "0x10de" {
			w.nvidia(ctx, &c)
		}
		found = append(found, c)
	}
	return found
}

// nvidia asks the maker's own program, if that driver is in use.
func (w *World) nvidia(ctx context.Context, c *card) {
	const program = "/usr/bin/nvidia-smi"
	if _, err := os.Stat(w.path(program)); err != nil || c.Driver != "nvidia" {
		return
	}
	out, err := w.Programs.Run(ctx, Program{Look: true, Args: []string{program,
		"--query-gpu=memory.total,memory.used,utilization.gpu,temperature.gpu", "--format=csv,noheader,nounits"}})
	if err != nil {
		return
	}
	line, _, _ := strings.Cut(out, "\n")
	v := strings.Split(line, ",")
	if len(v) != 4 {
		return
	}
	n := make([]int64, 4)
	for i := range v {
		n[i], _ = strconv.ParseInt(strings.TrimSpace(v[i]), 10, 64)
	}
	c.Total, c.Used, c.Busy, c.Celsius = n[0], n[1], &n[2], n[3]
}

// pciName looks a card up in the list every Linux has.
func (w *World) pciName(vendor, device string) string {
	vendor, device = strings.TrimPrefix(vendor, "0x"), strings.TrimPrefix(device, "0x")
	f, err := os.Open(w.path("/usr/share/hwdata/pci.ids"))
	if err != nil {
		return vendor + ":" + device
	}
	defer f.Close()
	in := false
	for lines := bufio.NewScanner(f); lines.Scan(); {
		line := lines.Text()
		switch {
		case strings.HasPrefix(line, "#") || line == "":
		case !strings.HasPrefix(line, "\t"):
			if in {
				return vendor + ":" + device
			}
			in = strings.HasPrefix(line, vendor+"  ")
		case in && strings.HasPrefix(line, "\t"+device+"  "):
			name := strings.TrimSpace(strings.TrimPrefix(line, "\t"+device))
			// "Navi 21 [Radeon RX 6800]": people know the part in brackets.
			if a, b := strings.IndexByte(name, '['), strings.LastIndexByte(name, ']'); a >= 0 && b > a {
				name = name[a+1 : b]
			}
			return text.Clean(name, 80)
		}
	}
	return vendor + ":" + device
}

// memory is the main memory in megabytes; built-in graphics borrow from it.
func (w *World) memory() int64 {
	for line := range strings.Lines(readText(w.path("/proc/meminfo"))) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "MemTotal:" {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n >> 10
		}
	}
	return 0
}
