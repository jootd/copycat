// Package processes shows what is running on the server and can stop it. It
// only runs standard commands there; nothing is installed.
package processes

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"copycat/remote"
	"copycat/server"
)

//go:embed sample.sh
var sampleScript string

//go:embed stop.sh
var stopScript string

const (
	fresh      = time.Second      // share one snapshot between requests this close
	stale      = 15 * time.Second // too old to measure current CPU use against
	portsEvery = 10 * time.Second // listing ports is the slowest part
)

type Module struct {
	conn    remote.Conn
	control bool

	mu      sync.Mutex
	last    *Snapshot
	taken   time.Time
	ports   map[string][]string // by PID and start time
	portsAt time.Time
}

// New creates the feature. Without control, processes can only be viewed.
func New(conn remote.Conn, control bool) *Module { return &Module{conn: conn, control: control} }

func (m *Module) Name() string { return "processes" }

func (m *Module) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/processes", m.list)
	if m.control {
		mux.HandleFunc("POST /api/processes/stop", m.stop)
	}
}

func (m *Module) sample(ctx context.Context) (*Snapshot, error) {
	ports := "0"
	if time.Since(m.portsAt) > portsEvery {
		ports = "1"
	}
	out, err := m.conn.Exec(ctx, sampleScript, ports)
	if err != nil {
		return nil, err
	}
	s := parse(string(out))
	if len(s.Processes) == 0 {
		return nil, errors.New("this server did not report its processes")
	}
	key := func(p *Process) string { return strconv.Itoa(p.PID) + " " + p.Start }
	if s.hasPorts {
		m.ports, m.portsAt = map[string][]string{}, time.Now()
		for _, p := range s.Processes {
			m.ports[key(p)] = p.Ports
		}
	}
	for _, p := range s.Processes {
		p.Ports = m.ports[key(p)]
	}
	return s, nil
}

func (m *Module) snapshot(ctx context.Context) (*Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.last != nil && time.Since(m.taken) < fresh {
		return m.last, nil
	}
	before := m.last
	if before == nil || time.Since(m.taken) > stale {
		first, err := m.sample(ctx)
		if err != nil {
			return nil, err
		}
		if !first.Average {
			select {
			case <-time.After(500 * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		before = first
	}
	s, err := m.sample(ctx)
	if err != nil {
		return nil, err
	}
	s.measure(before)
	m.last, m.taken = s, time.Now()
	return s, nil
}

func (m *Module) list(w http.ResponseWriter, r *http.Request) {
	s, err := m.snapshot(r.Context())
	if err != nil {
		server.Error(w, http.StatusBadGateway, err)
		return
	}
	server.JSON(w, http.StatusOK, struct {
		*Snapshot
		Control bool `json:"control"`
	}{s, m.control})
}

// Linux start times are a number; ps prints a date.
var validStart = regexp.MustCompile(`^[A-Za-z0-9: ]{1,40}$`)

type target struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
}

func (m *Module) stop(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Targets []target
		Force   bool
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		server.Error(w, http.StatusBadRequest, fmt.Errorf("bad request: %w", err))
		return
	}
	if len(in.Targets) == 0 || len(in.Targets) > 1000 {
		server.Error(w, http.StatusBadRequest, errors.New("choose between 1 and 1000 processes"))
		return
	}
	signal := "TERM"
	if in.Force {
		signal = "KILL"
	}
	args := []string{signal}
	for _, t := range in.Targets {
		// 1 is the system itself. 0 and negative numbers mean whole groups.
		if t.PID <= 1 || !validStart.MatchString(t.Start) {
			server.Error(w, http.StatusBadRequest, fmt.Errorf("process %d cannot be stopped", t.PID))
			return
		}
		args = append(args, strconv.Itoa(t.PID), t.Start)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	out, err := m.conn.Exec(ctx, stopScript, args...)
	if err != nil {
		server.Error(w, http.StatusBadGateway, err)
		return
	}
	result := parseStop(string(out))
	command := ""
	if len(result["denied"]) > 0 {
		command = "sudo kill -s " + signal
		for _, pid := range result["denied"] {
			command += " " + strconv.Itoa(pid)
		}
	}
	server.JSON(w, http.StatusOK, map[string]any{
		"sent": result["sent"], "gone": result["gone"], "denied": result["denied"], "command": command,
	})
}
