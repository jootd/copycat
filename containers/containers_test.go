package containers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"copycat/remote"
)

const id = "f76cfd440d5c9a39ba683f77acabad8a9a4b571229a848a863010f9e4013cf31"

func TestParse(t *testing.T) {
	got := parse(`WARNING: something about a config file
{"id":"` + id + `","name":"other/db,shop-db-1","image":"postgres:17","state":"running","status":"Up 2 hours (healthy)","ports":"5432/tcp","project":"shop","folder":"/srv/shop"}
{"id":"` + id + `","name":"$(reboot)","image":"x","state":"exited","status":"Exited (1) 3 days ago","ports":"","project":"","folder":""}
{"id":"--help","name":"x"}
`)
	want := []Container{
		{id, "shop-db-1", "postgres:17", "running", "Up 2 hours (healthy)", []string{}, "shop", "/srv/shop"},
		{id, id[:12], "x", "exited", "Exited (1) 3 days ago", []string{}, "", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestPublished(t *testing.T) {
	got := published("443/tcp, 0.0.0.0:8080->80/tcp, [::]:8080->80/tcp, :::8080->80/tcp, 127.0.0.1:22->22/tcp, 0.0.0.0:53->53/udp, 0.0.0.0:9000-9002->9000-9002/tcp")
	want := []string{"127.0.0.1:22→22", "53→53/udp", "8080→80", "9000-9002→9000-9002"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestUsage(t *testing.T) {
	got := usage("cores 4\n" + `{"id":"a","cpu":"200.00%","memory":"1.5GiB / 8GiB"}` + "\n" + `{"id":"b","cpu":"--","memory":"512B / 8GiB"}`)
	want := map[string]Usage{"a": {50, 3 << 29}, "b": {0, 512}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

type fake struct {
	remote.Conn
	args []string
	out  string
}

func (f *fake) Exec(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.args = args
	return []byte(f.out), nil
}

func TestRequests(t *testing.T) {
	send := func(control bool, out, method, path, body string) (*httptest.ResponseRecorder, []string) {
		f, mux, w := &fake{out: out}, http.NewServeMux(), httptest.NewRecorder()
		New(f, control).Register(mux)
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w, f.args
	}
	const act = "/api/containers/action"
	failed := "motd\n@@failed\n" + id + "\nError: no such thing\n"
	w, args := send(true, failed, "POST", act, `{"ids":["`+id+`"],"action":"stop"}`)
	if !slices.Equal(args, []string{"stop", id}) || !strings.Contains(w.Body.String(), `"message":"Error: no such thing"`) {
		t.Errorf("%v %s", args, w.Body)
	}
	for _, body := range []string{`{"ids":["--help"],"action":"stop"}`, `{"ids":[],"action":"stop"}`, `{"ids":["` + id + `"],"action":"rm"}`, `{`} {
		if w, args := send(true, "", "POST", act, body); w.Code != 400 || args != nil {
			t.Errorf("%s: %d %v", body, w.Code, args)
		}
	}
	if w, _ := send(false, "", "POST", act, `{}`); w.Code != 404 {
		t.Errorf("view only: %d", w.Code)
	}
	if w, args := send(true, "", "GET", "/api/containers/logs?id=-f", ""); w.Code != 400 || args != nil {
		t.Errorf("logs: %d %v", w.Code, args)
	}
	if w, _ := send(true, "@@ok\n\x1b[31mred\x1b[0m\r\n", "GET", "/api/containers/logs?id="+id, ""); !strings.Contains(w.Body.String(), `"text":"red"`) {
		t.Errorf("logs: %s", w.Body)
	}
	for out, want := range map[string]string{"@@none\n": `"available":false`, "@@denied\n": `"available":false`, "@@sudo\n": `"sudo":true`} {
		if w, _ := send(true, out, "GET", "/api/containers", ""); w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%q: %d %s", out, w.Code, w.Body)
		}
	}
	if w, _ := send(true, "@@failed\nCannot connect to the Docker daemon\n", "GET", "/api/containers", ""); w.Code != 502 {
		t.Errorf("stopped Docker: %d", w.Code)
	}
}
