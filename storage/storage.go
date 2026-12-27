// Package storage shows how full the server's disks are and which apps use the
// space. It only reads.
package storage

import (
	"context"
	_ "embed"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"copycat/remote"
	"copycat/server"
)

var (
	//go:embed disks.sh
	disksScript string
	//go:embed run.sh
	runScript string
	//go:embed scan.sh
	scanScript string
)

const scanLimit = 10 * time.Minute

type Disk struct {
	Path   string  `json:"path"`
	Total  int64   `json:"total"`
	Used   int64   `json:"used"`
	Free   int64   `json:"free"`   // what programs can still use, less than total - used
	Inodes float64 `json:"inodes"` // percent of the possible number of files, 0 if there is no limit

	device string
}

type Scan struct {
	At         time.Time `json:"at"`
	Seconds    float64   `json:"seconds"`
	Incomplete bool      `json:"incomplete"` // some folders could not be read
	Used       int64     `json:"used"`       // on all disks
	Apps       []App     `json:"apps"`
}

type Module struct {
	conn     remote.Conn
	scanning sync.Mutex

	mu   sync.Mutex
	last *Scan
}

// New creates the feature. It shows names from the whole server, so it is not
// for visitors.
func New(conn remote.Conn) *Module { return &Module{conn: conn} }

func (m *Module) Name() string { return "storage" }

func (m *Module) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/storage", m.show)
	mux.HandleFunc("POST /api/storage/scan", m.scan) // POST, so that no other website can start one
}

func (m *Module) show(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	out, err := m.conn.Exec(ctx, disksScript+"echo '@@'\ndisks")
	if err != nil {
		server.Error(w, http.StatusBadGateway, err)
		return
	}
	m.mu.Lock()
	last := m.last
	m.mu.Unlock()
	server.JSON(w, http.StatusOK, map[string]any{"disks": parse(string(out)).disks, "last": last})
}

func (m *Module) scan(w http.ResponseWriter, r *http.Request) {
	if !m.scanning.TryLock() {
		server.Error(w, http.StatusConflict, errors.New("a scan is already running"))
		return
	}
	defer m.scanning.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), scanLimit) // also ends when the page goes away
	defer cancel()
	start := time.Now()
	out, err := m.conn.Exec(ctx, runScript, disksScript+scanScript)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = errors.New("the scan was stopped because it took longer than 10 minutes")
	}
	f := parse(string(out))
	if err == nil && !f.complete {
		err = errors.New("the scan ended early")
	}
	if err != nil {
		server.Error(w, http.StatusBadGateway, err)
		return
	}
	s := &Scan{At: start, Seconds: time.Since(start).Seconds(), Incomplete: f.denied, Apps: group(f)}
	for _, d := range f.disks {
		s.Used += d.Used
	}
	m.mu.Lock()
	m.last = s
	m.mu.Unlock()
	server.JSON(w, http.StatusOK, s)
}

// found is what the scripts print.
type found struct {
	disks            []Disk
	trees            []tree
	docker, packages []Item
	dockerRoot       string
	containers       map[string]string // ID -> name
	denied, complete bool
}

// tree is one filesystem's large folders and files.
type tree struct {
	root    string
	entries map[string]entry
}

type entry struct {
	size int64
	dir  bool
}

func parse(out string) found {
	f := found{disks: []Disk{}, containers: map[string]string{}}
	_, out, _ = strings.Cut("\n"+out, "\n@@") // skips any login greeting
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.ToValidUTF8(line, "\uFFFD")
		kind, rest, _ := strings.Cut(line, "\t")
		a, b, _ := strings.Cut(rest, "\t")
		switch kind {
		case "M":
			if p := strings.SplitN(rest, "\t", 4); len(p) == 4 {
				f.disks = addDisk(f.disks, p[0], numbers(p[1]), numbers(p[2]), p[3])
			}
		case "S":
			f.trees = append(f.trees, tree{rest, map[string]entry{}})
		case "d", "f":
			if kb, err := strconv.ParseInt(a, 10, 64); err == nil && len(f.trees) > 0 {
				f.trees[len(f.trees)-1].entries[b] = entry{kb << 10, kind == "d"}
			}
		case "D":
			if n := decimal(a); n > 0 {
				f.docker = append(f.docker, Item{Name: b, Size: n})
			}
		case "C":
			f.containers[a] = b
		case "R":
			f.dockerRoot = rest
		case "P":
			if kb, _ := strconv.ParseInt(a, 10, 64); kb > 0 {
				f.packages = append(f.packages, Item{Name: b, Size: kb << 10})
			}
		case "denied":
			f.denied = true
		case "end":
			f.complete = true
		}
	}
	return f
}

func numbers(s string) (n [3]int64) {
	for i, v := range strings.Fields(s) {
		if i < len(n) {
			n[i], _ = strconv.ParseInt(v, 10, 64)
		}
	}
	return n
}

// addDisk leaves out further parts of a disk that is already listed, such as
// btrfs subvolumes, which share its free space.
func addDisk(disks []Disk, device string, kb, files [3]int64, path string) []Disk {
	if kb[0] == 0 {
		return disks
	}
	for _, d := range disks {
		if d.device == device {
			return disks
		}
	}
	d := Disk{Path: path, Total: kb[0] << 10, Used: kb[1] << 10, Free: kb[2] << 10, device: device}
	if files[0] > 0 {
		d.Inodes = 100 * float64(files[1]) / float64(files[0])
	}
	return append(disks, d)
}

// decimal reads Docker's sizes, such as "58.14GB".
func decimal(s string) int64 {
	unit := 1.0
	for _, u := range []struct {
		name string
		size float64
	}{{"kB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"TB", 1e12}, {"B", 1}} {
		if n, ok := strings.CutSuffix(s, u.name); ok {
			s, unit = n, u.size
			break
		}
	}
	v, _ := strconv.ParseFloat(s, 64)
	return int64(v * unit)
}
