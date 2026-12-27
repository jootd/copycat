package server

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

type echo struct{}

func (echo) Name() string { return "echo" }
func (echo) Register(mux *http.ServeMux) {
	mux.HandleFunc("/api/echo", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, r.Method) })
}

type visitor struct {
	*testing.T
	base   string
	s      *Shared
	c      *http.Client
	visits atomic.Int32
	end    context.CancelFunc
}

func share(t *testing.T, lasts time.Duration) *visitor {
	v := &visitor{T: t}
	a := Access{Target: "me@host", Ends: time.Now().Add(lasts), Visit: func() { v.visits.Add(1) }}
	a.Life, v.end = context.WithCancel(t.Context())
	ts := httptest.NewUnstartedServer(nil)
	a.Host = ts.Listener.Addr().String()
	v.s = NewShared(a, fstest.MapFS{"index.html": {Data: []byte("the page")}}, echo{})
	ts.Config.Handler = v.s
	ts.StartTLS()
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	v.base, v.c = ts.URL, &http.Client{Jar: jar, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	return v
}

func (v *visitor) want(status int, method, path string, edit ...func(*http.Request)) string {
	v.Helper()
	r, _ := http.NewRequest(method, v.base+path, nil)
	for _, e := range edit {
		e(r)
	}
	res, err := v.c.Do(r)
	if err != nil {
		v.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != status {
		v.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, status, b)
	}
	return string(b)
}

func TestSharedLink(t *testing.T) {
	v := share(t, time.Hour)
	if b := v.want(401, "GET", "/"); !strings.Contains(b, "<h1>Open the link you were given.</h1>") {
		t.Errorf("page = %s", b)
	}
	v.want(401, "GET", "/api/echo")
	v.want(401, "GET", "/api/echo", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sharedCookie, Value: "x"}) })
	for _, p := range []string{"/s/", "/s/wrong", v.s.Path() + "/", v.s.Path()[:20], "/?token=" + v.s.link} {
		if b := v.want(map[bool]int{true: 401, false: 404}[strings.HasPrefix(p, "/?")], "GET", p); strings.Contains(b, "the page") {
			t.Errorf("%s got in", p)
		}
	}
	v.want(403, "GET", v.s.Path(), func(r *http.Request) { r.Host = "evil.example" })
	v.want(403, "POST", v.s.Path())
	if v.visits.Load() != 0 {
		t.Error("counted a visit")
	}
	if b := v.want(200, "GET", v.s.Path()); b != "the page" || v.visits.Load() != 1 {
		t.Errorf("link gave %q, %d visits", b, v.visits.Load())
	}
	if b := v.want(200, "GET", "/api/info"); !strings.Contains(b, `"readOnly":true`) || !strings.Contains(b, `"secondsLeft":35`) {
		t.Errorf("info = %s", b)
	}
	v.want(200, "GET", "/api/echo")
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH", "OPTIONS", "ANYTHING"} {
		v.want(403, m, "/api/echo")
	}
	u, _ := url.Parse(v.base)
	if c := v.c.Jar.Cookies(u); len(c) != 1 {
		t.Errorf("cookies = %v", c)
	}
}

func TestSharedEnds(t *testing.T) {
	v := share(t, 700*time.Millisecond)
	v.want(200, "GET", v.s.Path())
	time.Sleep(800 * time.Millisecond)
	v.want(410, "GET", "/api/echo")
	v.want(410, "GET", v.s.Path())

	v = share(t, time.Hour)
	v.want(200, "GET", v.s.Path())
	v.end()
	v.want(410, "GET", "/api/echo")
}
