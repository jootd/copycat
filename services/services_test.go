package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"copycat/remote"
)

func TestParse(t *testing.T) {
	got, ok := parse(`Welcome!
@@units
Id=nginx.service
Description=A web server = fast
LoadState=loaded
ActiveState=active
SubState=running
UnitFileState=enabled

Id=missing.service
LoadState=not-found
ActiveState=inactive

Id=nginx.service
Description=again
LoadState=loaded
@@files
nginx.service    enabled enabled
missing.service  enabled enabled
idle.service     disabled enabled
getty@.service   enabled enabled
www.service      alias -
`)
	want := []Service{{"nginx", "A web server = fast", "active", "running", "enabled"}, {"idle", "", "inactive", "dead", "disabled"}}
	if !ok || !slices.Equal(got, want) {
		t.Errorf("got %+v", got)
	}
	if _, ok := parse("motd\n@@none\n"); ok {
		t.Error("found systemd where there is none")
	}
}

type fake struct {
	remote.Conn
	args []string
}

func (f *fake) Exec(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.args = args
	return []byte("motd\n@@failed\nline one\nline two\n"), nil
}

func TestRequests(t *testing.T) {
	send := func(control bool, method, path, body string) (*httptest.ResponseRecorder, []string) {
		f, mux, w := &fake{}, http.NewServeMux(), httptest.NewRecorder()
		New(f, control).Register(mux)
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w, f.args
	}
	for _, bad := range []string{
		`{"name":"--root=/x","action":"stop"}`, `{"name":"a; id","action":"stop"}`, `{"name":"","action":"stop"}`, `{"name":"$(id)","action":"stop"}`,
		`{"name":"a/b","action":"stop"}`, `{"name":"nginx\n","action":"stop"}`, `{"name":"nginx","action":"mask"}`, `{"name":"nginx"}`,
	} {
		if w, args := send(true, "POST", "/api/services/action", bad); w.Code != http.StatusBadRequest || args != nil {
			t.Errorf("%s = %d, ran %v", bad, w.Code, args)
		}
	}
	if w, args := send(true, "GET", "/api/services/logs?name=-f", ""); w.Code != http.StatusBadRequest || args != nil {
		t.Errorf("logs = %d, ran %v", w.Code, args)
	}
	const good = `{"name":"a-b@c\\x2d","action":"restart"}`
	w, args := send(true, "POST", "/api/services/action", good)
	if !slices.Equal(args, []string{"restart", `a-b@c\x2d.service`}) || !strings.Contains(w.Body.String(), `"message":"line one\nline two"`) ||
		!strings.Contains(w.Body.String(), `sudo systemctl restart 'a-b@c\\x2d.service'`) {
		t.Errorf("restart = %s, ran %q", w.Body, args)
	}
	if w, args := send(false, "POST", "/api/services/action", good); w.Code == http.StatusOK || args != nil {
		t.Error("actions work without control")
	}
}
