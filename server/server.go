// Package server hosts feature modules behind copycat's local web server.
//
// The page it serves can control a remote machine, so every request must be
// addressed to a loopback name, come from our own page, and carry the session
// secret.
package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strings"
)

// Module is one feature. Register adds its routes, which should live under
// /api/<name>. All of them are authenticated.
type Module interface {
	Name() string
	Register(mux *http.ServeMux)
}

type Server struct {
	token, cookie, addr, port string
	handler                   http.Handler
}

// New builds a server for the given listen address, page and modules.
func New(addr net.Addr, target string, static fs.FS, modules ...Module) (*Server, error) {
	_, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return nil, err
	}
	// Cookies are shared by all ports on a host, so name ours after the port.
	s := &Server{token: rand.Text(), cookie: "copycat_" + port, addr: addr.String(), port: port}

	mux := routes(static, modules, func() map[string]any { return map[string]any{"target": target} })
	s.handler = s.guard(http.NewCrossOriginProtection().Handler(mux))
	return s, nil
}

// routes serves the page, the modules, and /api/info, which describes them.
func routes(static fs.FS, modules []Module, info func() map[string]any) *http.ServeMux {
	names := []string{}
	mux := http.NewServeMux()
	for _, m := range modules {
		names = append(names, m.Name())
		m.Register(mux)
	}
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		v := info()
		v["modules"] = names
		JSON(w, http.StatusOK, v)
	})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		Error(w, http.StatusNotFound, errors.New("no such endpoint"))
	})
	mux.Handle("/", http.FileServerFS(static))
	return mux
}

// headers sets what every response needs. sockets are WebSocket addresses the
// page may use, because not every browser counts its own as 'self'.
func headers(w http.ResponseWriter, sockets ...string) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; "+
		"img-src 'self' data: blob:; connect-src 'self' "+strings.Join(sockets, " ")+"; "+
		"object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
}

// URL logs the browser in when opened.
func (s *Server) URL() string { return "http://" + s.addr + "/?token=" + s.token }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

func (s *Server) valid(secret string) bool {
	return subtle.ConstantTimeCompare([]byte(secret), []byte(s.token)) == 1
}

func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Rejecting other names defeats DNS rebinding.
		if r.Host != "127.0.0.1:"+s.port && r.Host != "localhost:"+s.port {
			Error(w, http.StatusForbidden, errors.New("unexpected host name"))
			return
		}
		headers(w, "ws://"+r.Host)

		if r.Method == http.MethodGet && r.URL.Path == "/" && r.URL.Query().Has("token") {
			if !s.valid(r.URL.Query().Get("token")) {
				Error(w, http.StatusUnauthorized, errors.New("this link has expired, use the one copycat printed most recently"))
				return
			}
			http.SetCookie(w, &http.Cookie{Name: s.cookie, Value: s.token, Path: "/",
				HttpOnly: true, SameSite: http.SameSiteStrictMode})
			// Drop the secret from the address bar and history.
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		c, err := r.Cookie(s.cookie)
		if err != nil || !s.valid(c.Value) {
			Error(w, http.StatusUnauthorized, errors.New("not logged in, open the link copycat printed"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// JSON writes v as the response.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write response: %v", err)
	}
}

// Error writes err as {"error": "..."}.
func Error(w http.ResponseWriter, status int, err error) {
	JSON(w, status, map[string]string{"error": err.Error()})
}
