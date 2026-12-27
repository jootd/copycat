// Package containers lists the server's Docker containers, shows their logs,
// and starts, stops and restarts them.
package containers

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"copycat/remote"
	"copycat/server"
)

var (
	//go:embed docker.sh
	dockerScript string
	//go:embed list.sh
	listScript string
	//go:embed stats.sh
	statsScript string
	//go:embed action.sh
	actionScript string
	//go:embed logs.sh
	logsScript string
)

type Container struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Image  string   `json:"image"`
	State  string   `json:"state"`  // running, exited, restarting, paused, created, dead
	Status string   `json:"status"` // Docker's own words, such as "Up 2 hours (healthy)"
	Ports  []string `json:"ports"`  // published ones only, such as "8080→80"
	// Project and Folder are set for containers started by Docker Compose.
	Project string `json:"project"`
	Folder  string `json:"folder"`
}

type Usage struct {
	CPU    float64 `json:"cpu"` // percent of the whole server, as for processes
	Memory int64   `json:"memory"`
}

type Module struct {
	conn    remote.Conn
	control bool
}

// New creates the feature. Without control, containers can only be viewed.
// Whoever controls Docker controls the server, so never offer it to visitors
// who don't have full access.
func New(conn remote.Conn, control bool) *Module { return &Module{conn, control} }

func (m *Module) Name() string { return "containers" }

func (m *Module) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/containers", m.list)
	mux.HandleFunc("GET /api/containers/stats", m.stats)
	mux.HandleFunc("GET /api/containers/logs", m.logs)
	if m.control {
		mux.HandleFunc("POST /api/containers/action", m.action)
	}
}

// run returns a script's "@@result" line and the text after it.
func (m *Module) run(r *http.Request, limit time.Duration, script string, args ...string) (result, text string, err error) {
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	defer cancel()
	out, err := m.conn.Exec(ctx, dockerScript+script, args...)
	if err != nil {
		return "", "", err
	}
	_, rest, _ := strings.Cut("\n"+string(out), "\n@@") // skips any login greeting
	result, text, _ = strings.Cut(rest, "\n")
	return strings.TrimSpace(result), text, nil
}

func (m *Module) list(w http.ResponseWriter, r *http.Request) {
	result, text, err := m.run(r, 20*time.Second, listScript)
	if err == nil && result == "failed" {
		err = errors.New(strings.TrimSpace(text))
	}
	if err != nil {
		server.Error(w, http.StatusBadGateway, err)
		return
	}
	server.JSON(w, http.StatusOK, map[string]any{
		"available": result == "ok" || result == "sudo", "sudo": result == "sudo", "control": m.control, "containers": parse(text),
	})
}

// objects decodes the lines that are JSON objects. Docker may print warnings
// between them.
func objects[T any](text string) []T {
	found := []T{}
	for line := range strings.SplitSeq(text, "\n") {
		var v T
		if strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &v) == nil {
			found = append(found, v)
		}
	}
	return found
}

var (
	validID   = regexp.MustCompile(`^[0-9a-f]{12,64}$`)
	validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

func parse(text string) []Container {
	type line struct {
		Container
		Ports string `json:"ports"`
	}
	found := []Container{}
	for _, l := range objects[line](text) {
		c := l.Container
		if !validID.MatchString(c.ID) {
			continue
		}
		// Links from other containers appear as extra names with a slash.
		names := strings.Split(c.Name, ",")
		c.Name = names[max(0, slices.IndexFunc(names, validName.MatchString))]
		if !validName.MatchString(c.Name) { // the page puts names on command lines
			c.Name = c.ID[:12]
		}
		c.Ports = published(l.Ports)
		found = append(found, c)
	}
	return found
}

// published turns "0.0.0.0:8080->80/tcp, [::]:8080->80/tcp, 443/tcp" into
// "8080→80". An address is kept if the port is only open there.
func published(ports string) []string {
	out := []string{}
	for p := range strings.SplitSeq(ports, ", ") {
		from, to, ok := strings.Cut(p, "->")
		if !ok {
			continue
		}
		for _, any := range []string{"0.0.0.0:", "[::]:", ":::"} {
			from = strings.TrimPrefix(from, any)
		}
		if s := from + "→" + strings.TrimSuffix(to, "/tcp"); !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	number := func(s string) int {
		s = s[:strings.Index(s, "→")]
		n, _, _ := strings.Cut(s[strings.LastIndex(s, ":")+1:], "-")
		v, _ := strconv.Atoi(n)
		return v
	}
	slices.SortStableFunc(out, func(a, b string) int { return cmp.Compare(number(a), number(b)) })
	return out
}

func (m *Module) stats(w http.ResponseWriter, r *http.Request) {
	result, text, err := m.run(r, 30*time.Second, statsScript)
	if err == nil && result == "failed" {
		err = errors.New(strings.TrimSpace(text))
	}
	if err != nil {
		server.Error(w, http.StatusBadGateway, err)
		return
	}
	server.JSON(w, http.StatusOK, usage(text))
}

func usage(text string) map[string]Usage {
	first, rest, _ := strings.Cut(text, "\n")
	cores, _ := strconv.Atoi(strings.TrimPrefix(first, "cores "))
	found := map[string]Usage{}
	for _, l := range objects[struct{ ID, CPU, Memory string }](rest) {
		// Docker counts one fully used core as 100%.
		cpu, _ := strconv.ParseFloat(strings.TrimSuffix(l.CPU, "%"), 64)
		used, _, _ := strings.Cut(l.Memory, " / ")
		found[l.ID] = Usage{cpu / float64(max(1, cores)), size(used)}
	}
	return found
}

// size reads amounts such as "73.19MiB".
func size(s string) int64 {
	for i, unit := range []string{"KiB", "MiB", "GiB", "TiB"} {
		if n, ok := strings.CutSuffix(s, unit); ok {
			v, _ := strconv.ParseFloat(n, 64)
			return int64(v * float64(int64(1)<<(10*(i+1))))
		}
	}
	v, _ := strconv.ParseFloat(strings.TrimSuffix(s, "B"), 64)
	return int64(v)
}

func (m *Module) action(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs    []string
		Action string
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		server.Error(w, http.StatusBadRequest, fmt.Errorf("bad request: %w", err))
		return
	}
	if len(in.IDs) == 0 || slices.ContainsFunc(in.IDs, func(id string) bool { return !validID.MatchString(id) }) {
		server.Error(w, http.StatusBadRequest, errors.New("that is not a container ID"))
		return
	}
	switch in.Action {
	case "start", "stop", "restart":
	default:
		server.Error(w, http.StatusBadRequest, errors.New("unknown action"))
		return
	}
	// Docker gives each container 10 seconds to stop, or as long as it asks for.
	result, text, err := m.run(r, 3*time.Minute, actionScript, append([]string{in.Action}, in.IDs...)...)
	if err != nil {
		server.Error(w, http.StatusBadGateway, err)
		return
	}
	// Docker also prints the IDs that worked.
	lines := slices.DeleteFunc(strings.Split(strings.TrimSpace(text), "\n"), validID.MatchString)
	server.JSON(w, http.StatusOK, map[string]string{"result": result, "message": strings.Join(lines, "\n")})
}

// colours and cursor movements, which only a terminal understands
var escapes = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func (m *Module) logs(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("id")
	if !validID.MatchString(id) {
		server.Error(w, http.StatusBadRequest, errors.New("that is not a container ID"))
		return
	}
	result, text, err := m.run(r, 30*time.Second, logsScript, id)
	if err != nil {
		server.Error(w, http.StatusBadGateway, err)
		return
	}
	text = strings.ReplaceAll(escapes.ReplaceAllString(text, ""), "\r\n", "\n")
	server.JSON(w, http.StatusOK, map[string]string{"result": result, "text": strings.TrimRight(text, "\n")})
}
