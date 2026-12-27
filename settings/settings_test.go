package settings

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"copycat/server"
)

func TestSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "settings.json")
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}
	srv, err := server.New(addr, "test", fstest.MapFS{}, New(path))
	if err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRecorder()
	srv.ServeHTTP(login, httptest.NewRequest("GET", srv.URL(), nil))
	cookie := login.Result().Cookies()[0]

	do := func(method, body, origin string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:9/api/settings", strings.NewReader(body))
		r.AddCookie(cookie)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, body, w.Code, want, w.Body)
		}
		return strings.TrimSpace(w.Body.String())
	}

	if got := do("GET", "", "", http.StatusOK); got != `{"vim":false}` {
		t.Errorf("defaults = %s", got)
	}
	do("PUT", `{"vim":true}`, "", http.StatusOK)
	if !New(path).load().Vim {
		t.Error("setting was not kept for the next run")
	}
	do("PUT", `{"vim":false}`, "http://evil.example", http.StatusForbidden)
	do("PUT", `{"emacs":true}`, "", http.StatusBadRequest)
	if got := do("GET", "", "", http.StatusOK); got != `{"vim":true}` {
		t.Errorf("after refused writes = %s", got)
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := do("GET", "", "", http.StatusOK); got != `{"vim":false}` {
		t.Errorf("damaged file = %s", got)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".settings-*")); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
}
