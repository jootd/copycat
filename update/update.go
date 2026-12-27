// Package update tells the user about newer releases, and installs one when
// asked to. It sends nothing about the user, this version or their servers.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"copycat/server"
)

// source is where releases are published. Tests replace it.
var source = "https://github.com/jootd/copycat"

const (
	Off     = "COPYCAT_NO_UPDATE_CHECK" // the environment variable that turns the check off
	every   = 24 * time.Hour
	patient = 3 * time.Second
)

// state is kept on disk between runs.
type state struct {
	Checked time.Time `json:"checked"`
	Latest  string    `json:"latest"`
	Shown   time.Time `json:"shown"` // on the web page
}

type Module struct {
	version, path string
	done          chan struct{} // closed when the check is over
	mu            sync.Mutex
	state         state
}

// New takes this program's version, which is empty in a development build, and
// the file that remembers the last check.
func New(version, path string) *Module {
	m := &Module{version: version, path: path, done: make(chan struct{})}
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &m.state) != nil {
		m.state = state{}
	}
	return m
}

// Start looks for a newer release in the background, at most once a day. A
// failure is silent: it must never get in the way of the user's work.
func (m *Module) Start(ctx context.Context) {
	go func() {
		defer close(m.done)
		if since := time.Since(m.state.Checked); m.off() || since >= 0 && since < every {
			return
		}
		ctx, cancel := context.WithTimeout(ctx, patient)
		defer cancel()
		latest, answered := newest(ctx)
		if !answered {
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.state.Checked = time.Now()
		if latest != "" {
			m.state.Latest = latest
		}
		m.save()
	}()
}

func (m *Module) off() bool { return m.version == "" || os.Getenv(Off) != "" }

// Message waits for the check, and is empty when there is nothing to say.
func (m *Module) Message(ctx context.Context) string {
	select {
	case <-m.done:
	case <-ctx.Done():
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.off() || !newer(m.state.Latest, m.version) {
		return ""
	}
	return fmt.Sprintf("copycat %s is available (you have %s).", plain(m.state.Latest), plain(m.version))
}

func (m *Module) Name() string { return "update" }

func (m *Module) Register(mux *http.ServeMux) {
	// The page shows the message at most once a day.
	mux.HandleFunc("GET /api/update", func(w http.ResponseWriter, r *http.Request) {
		text := m.Message(r.Context())
		if text != "" && !m.show(time.Now()) {
			text = ""
		}
		server.JSON(w, http.StatusOK, map[string]string{"message": text})
	})
}

func (m *Module) show(now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.Format(time.DateOnly) == m.state.Shown.Local().Format(time.DateOnly) {
		return false
	}
	m.state.Shown = now
	m.save()
	return true
}

// save ignores errors: the worst result is another check tomorrow, or sooner.
func (m *Module) save() {
	b, err := json.Marshal(m.state)
	dir := filepath.Dir(m.path)
	if err != nil || os.MkdirAll(dir, 0o700) != nil {
		return
	}
	// Write beside the old file and swap, so a crash cannot leave half a file.
	f, err := os.CreateTemp(dir, ".update-")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil && cerr == nil {
		_ = os.Rename(f.Name(), m.path)
	}
}

var release = regexp.MustCompile(`/releases/tag/(v\d{1,6}\.\d{1,6}\.\d{1,6})$`)

// newest returns the latest release, such as v1.2.3. GitHub redirects to it, so
// its page does not have to be read. answered is false if GitHub was not reached.
func newest(ctx context.Context) (version string, answered bool) {
	client := &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if release.MatchString(r.URL.Path) || len(via) >= 5 {
			return http.ErrUseLastResponse
		}
		return nil // the project may have moved
	}}
	resp, err := get(ctx, client, http.MethodHead, source+"/releases/latest")
	if err != nil {
		return "", false
	}
	resp.Body.Close()
	to, err := resp.Location()
	if err != nil {
		return "", true
	}
	if found := release.FindStringSubmatch(to.Path); found != nil {
		return found[1], true
	}
	return "", true
}

func get(ctx context.Context, client *http.Client, method, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "copycat")
	return client.Do(req)
}

func plain(version string) string { return strings.TrimPrefix(version, "v") }

// newer compares versions as numbers. Anything that is not a version is not newer.
func newer(a, b string) bool {
	x, okA := parse(a)
	y, okB := parse(b)
	if !okA || !okB {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

func parse(version string) (n [3]int, ok bool) {
	parts := strings.Split(plain(version), ".")
	if len(parts) != 3 {
		return n, false
	}
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 {
			return n, false
		}
		n[i] = v
	}
	return n, true
}
