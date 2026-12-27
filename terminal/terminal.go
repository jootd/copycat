// Package terminal is the integrated terminal feature.
//
// Protocol, over one WebSocket per terminal: binary messages carry raw terminal
// bytes in both directions; a text message from the browser is JSON
// {"cols":80,"rows":24} and resizes the terminal.
package terminal

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"

	"copycat/remote"
	"copycat/server"

	"github.com/coder/websocket"
)

type Module struct {
	conn    remote.Conn
	resolve func(ctx context.Context, rel string) (string, error)
}

// New creates the feature. resolve maps the page's path to the directory in
// which a terminal should start.
func New(conn remote.Conn, resolve func(context.Context, string) (string, error)) *Module {
	return &Module{conn: conn, resolve: resolve}
}

func (m *Module) Name() string { return "terminal" }

func (m *Module) Register(mux *http.ServeMux) { mux.HandleFunc("GET /api/terminal", m.serve) }

func size(s string, fallback uint16) uint16 {
	if n, err := strconv.ParseUint(s, 10, 16); err == nil && n > 0 {
		return uint16(n)
	}
	return fallback
}

func (m *Module) serve(w http.ResponseWriter, r *http.Request) {
	dir, err := m.resolve(r.Context(), r.FormValue("path"))
	if err != nil {
		server.Error(w, http.StatusBadRequest, err)
		return
	}
	// Accept rejects connections whose Origin is not our own host and port.
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(4 << 20) // room for large pastes

	term, err := m.conn.Shell(dir, size(r.FormValue("cols"), 80), size(r.FormValue("rows"), 24))
	if err != nil {
		log.Printf("terminal: %v", err)
		_ = ws.Close(websocket.StatusInternalError, "could not start a terminal")
		return
	}
	defer term.Close()

	ctx := context.Background() // the request context is unreliable once hijacked
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := term.Read(buf)
			if n > 0 && ws.Write(ctx, websocket.MessageBinary, buf[:n]) != nil {
				return
			}
			if err != nil { // the shell exited
				_ = ws.Close(websocket.StatusNormalClosure, "ended")
				return
			}
		}
	}()
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageBinary {
			if _, err := term.Write(data); err != nil {
				return
			}
			continue
		}
		var s struct{ Cols, Rows uint16 }
		if json.Unmarshal(data, &s) == nil && s.Cols > 0 && s.Rows > 0 {
			_ = term.Resize(s.Cols, s.Rows)
		}
	}
}
