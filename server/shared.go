package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"
)

// Access describes a shared link. Visitors can only ever look.
type Access struct {
	Host   string          // the only accepted Host header
	Target string          // the server's name, shown on the page
	Ends   time.Time       // when the link stops working
	Life   context.Context // ends when the link is removed earlier
	Visit  func()          // called when someone gets in; must not block
}

// Shared is the entrance for visitors from the internet. It has nothing in
// common with the local Server except the modules: other secrets, other cookie,
// other address. It refuses every request that is not for reading.
type Shared struct {
	Access
	link, session string
	handler       http.Handler
}

const sharedCookie = "__Host-copycat"

//go:embed shared.html
var sharedHTML string

// NewShared builds the entrance. Callers must leave out modules in which even
// reading would give visitors control, such as the terminal.
func NewShared(a Access, static fs.FS, modules ...Module) *Shared {
	a.Ends = a.Ends.Round(0) // compare by the clock on the wall, which runs while the computer sleeps
	return &Shared{Access: a, link: strings.ToLower(rand.Text()), session: rand.Text(),
		handler: routes(static, modules, func() map[string]any {
			return map[string]any{"target": a.Target, "readOnly": true, "secondsLeft": int(time.Until(a.Ends).Seconds())}
		})}
}

// Path is the secret part of the link.
func (s *Shared) Path() string { return "/s/" + s.link }

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (s *Shared) ended() bool { return s.Life.Err() != nil || !time.Now().Round(0).Before(s.Ends) }

func (s *Shared) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != s.Host {
		http.Error(w, "unexpected host name", http.StatusForbidden)
		return
	}
	headers(w)
	if s.ended() {
		s.refuse(w, r, http.StatusGone, "This shared link has ended.")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		Error(w, http.StatusForbidden, errors.New("this link is view only"))
		return
	}
	if given, ok := strings.CutPrefix(r.URL.Path, "/s/"); ok {
		if !same(given, s.link) {
			s.refuse(w, r, http.StatusNotFound, "This link isn’t valid. Check that you copied all of it.")
			return
		}
		// Lax, because people open the link from other sites, such as a web chat.
		http.SetCookie(w, &http.Cookie{Name: sharedCookie, Value: s.session, Path: "/",
			Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		s.Visit()
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	c, err := r.Cookie(sharedCookie)
	if err != nil || !same(c.Value, s.session) {
		s.refuse(w, r, http.StatusUnauthorized, "Open the link you were given.")
		return
	}
	s.handler.ServeHTTP(w, r)
}

// refuse explains why in a way that suits the request. message is put into the
// page as it is, so it must never contain anything a visitor sent.
func (s *Shared) refuse(w http.ResponseWriter, r *http.Request, status int, message string) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		Error(w, status, errors.New(message))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, strings.Replace(sharedHTML, "MESSAGE", message, 1))
}
