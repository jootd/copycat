// Package services lists the server's systemd services, shows their logs, and
// starts, stops and restarts them.
package services

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"copycat/remote"
	"copycat/server"
)

var (
	//go:embed list.sh
	listScript string
	//go:embed action.sh
	actionScript string
	//go:embed logs.sh
	logsScript string
)

type Service struct {
	Name        string `json:"name"` // without ".service"
	Description string `json:"description"`
	Active      string `json:"active"` // active, inactive, failed, activating, ...
	Sub         string `json:"sub"`    // running, exited, dead, ...
	Boot        string `json:"boot"`   // enabled, disabled, static, masked, ...
}

type Module struct {
	conn    remote.Conn
	control bool

	// NoSudo makes logs show only what the SSH user can read directly.
	NoSudo bool
}

// New creates the feature. Without control, services can only be viewed.
func New(conn remote.Conn, control bool) *Module { return &Module{conn: conn, control: control} }

func (m *Module) Name() string { return "services" }

func (m *Module) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/services", m.list)
	mux.HandleFunc("GET /api/services/logs", m.logs)
	if m.control {
		mux.HandleFunc("POST /api/services/action", m.action)
	}
}

func (m *Module) run(r *http.Request, limit time.Duration, script string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	defer cancel()
	out, err := m.conn.Exec(ctx, script, args...)
	return string(out), err
}

func (m *Module) list(w http.ResponseWriter, r *http.Request) {
	out, err := m.run(r, 15*time.Second, listScript)
	if err != nil {
		server.Error(w, http.StatusBadGateway, err)
		return
	}
	found, ok := parse(out)
	server.JSON(w, http.StatusOK, map[string]any{"available": ok, "control": m.control, "services": found})
}

// parse returns false when the server does not use systemd.
func parse(out string) ([]Service, bool) {
	found, seen := []Service{}, map[string]bool{}
	_, out, ok := strings.Cut("\n"+out, "\n@@units\n") // skips any login greeting
	if !ok {
		return found, false
	}
	units, files, _ := strings.Cut(out, "\n@@files\n")
	for block := range strings.SplitSeq(units, "\n\n") {
		v := map[string]string{}
		for line := range strings.SplitSeq(block, "\n") {
			if key, value, ok := strings.Cut(line, "="); ok {
				v[key] = value
			}
		}
		id := v["Id"]
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if v["LoadState"] == "not-found" { // only mentioned by another unit
			continue
		}
		found = append(found, Service{strings.TrimSuffix(id, ".service"), v["Description"], v["ActiveState"], v["SubState"], v["UnitFileState"]})
	}
	for line := range strings.SplitSeq(files, "\n") {
		f := strings.Fields(line)
		// "name@.service" is a template, and an alias is another name for a
		// service that is listed already.
		if len(f) < 2 || seen[f[0]] || strings.Contains(f[0], "@.") || f[1] == "alias" {
			continue
		}
		seen[f[0]] = true
		found = append(found, Service{Name: strings.TrimSuffix(f[0], ".service"), Active: "inactive", Sub: "dead", Boot: f[1]})
	}
	return found, true
}

// These are the characters systemd allows in names. The first must not be "-",
// which would make the name an option.
var validName = regexp.MustCompile(`^[A-Za-z0-9:_.@\\][A-Za-z0-9:_.@\\-]{0,240}$`)

func (m *Module) action(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, Action string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		server.Error(w, http.StatusBadRequest, fmt.Errorf("bad request: %w", err))
		return
	}
	if !validName.MatchString(in.Name) {
		server.Error(w, http.StatusBadRequest, errors.New("that is not a service name"))
		return
	}
	switch in.Action {
	case "start", "stop", "restart":
	default:
		server.Error(w, http.StatusBadRequest, errors.New("unknown action"))
		return
	}
	unit := in.Name + ".service"
	// systemd gives a service 90 seconds to stop before it forces it.
	out, err := m.run(r, 2*time.Minute, actionScript, in.Action, unit)
	if err != nil {
		server.Error(w, http.StatusBadGateway, err)
		return
	}
	result, message := outcome(out)
	server.JSON(w, http.StatusOK, map[string]string{"result": result, "message": message, "command": "sudo systemctl " + in.Action + " " + word(unit)})
}

func (m *Module) logs(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("name")
	if !validName.MatchString(name) {
		server.Error(w, http.StatusBadRequest, errors.New("that is not a service name"))
		return
	}
	unit := name + ".service"
	out, err := m.run(r, 20*time.Second, logsScript, unit, map[bool]string{true: "nosudo"}[m.NoSudo])
	if err != nil {
		server.Error(w, http.StatusBadGateway, err)
		return
	}
	result, text := outcome(out)
	server.JSON(w, http.StatusOK, map[string]string{"result": result, "text": text, "command": "sudo journalctl -n 200 -f -u " + word(unit)})
}

// outcome splits a script's "@@result" line from the text after it.
func outcome(out string) (result, text string) {
	_, out, _ = strings.Cut("\n"+out, "\n@@")
	result, text, _ = strings.Cut(out, "\n")
	return strings.TrimSpace(result), strings.TrimSpace(text)
}

// word quotes a valid name for a command line where that is needed.
func word(name string) string {
	if strings.Contains(name, `\`) {
		return "'" + name + "'"
	}
	return name
}
