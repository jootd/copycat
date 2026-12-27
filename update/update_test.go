package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v0.1.10", "v0.1.9", true}, {"v0.1.9", "v0.1.10", false}, {"v0.1.2", "v0.1.2", false}, {"v1.0.0", "v0.9.9", true},
		{"v0.2.0", "0.1.9", true}, {"", "v0.1.0", false}, {"v0.2.0", "", false}, {"v0.2", "v0.1.0", false}, {"v0.2.x", "v0.1.0", false}, {"v0.-2.0", "v0.1.0", false},
	} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// github stands in for the real one. files are the downloads of the release.
func github(t *testing.T, latest string, files map[string][]byte) *atomic.Int32 {
	var asked atomic.Int32
	mux := http.NewServeMux()
	s := httptest.NewServer(mux)
	mux.HandleFunc("/old/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if ua := r.UserAgent(); ua != "copycat" {
			t.Errorf("User-Agent %q", ua)
		}
		http.Redirect(w, r, "/me/copycat/releases/latest", http.StatusMovedPermanently) // renamed
	})
	mux.HandleFunc("/me/copycat/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/me/copycat/releases/tag/"+latest, http.StatusFound)
	})
	mux.HandleFunc("/me/copycat/releases/tag/", func(w http.ResponseWriter, r *http.Request) { t.Error("the release page was read") })
	mux.HandleFunc("/old/releases/download/"+latest+"/{file}", func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.PathValue("file")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	})
	use(t, s.URL+"/old")
	t.Cleanup(s.Close)
	return &asked
}

func use(t *testing.T, url string) {
	before := source
	source = url
	t.Cleanup(func() { source = before })
	t.Setenv(Off, "")
}

func check(t *testing.T, version, path string) (*Module, string) {
	m := New(version, path)
	m.Start(t.Context())
	return m, m.Message(t.Context())
}

func TestOnceADay(t *testing.T) {
	asked := github(t, "v0.1.10", nil)
	path := filepath.Join(t.TempDir(), "new", "update.json")
	const want = "copycat 0.1.10 is available (you have 0.1.9)."
	for range 3 {
		if _, got := check(t, "v0.1.9", path); got != want {
			t.Fatalf("got %q", got)
		}
	}
	if n := asked.Load(); n != 1 {
		t.Fatalf("asked %d times", n)
	}
	// Nothing to say after the update, without asking again.
	if _, got := check(t, "v0.1.10", path); got != "" || asked.Load() != 1 {
		t.Fatalf("got %q after the update, asked %d times", got, asked.Load())
	}
	for i, checked := range []time.Time{time.Now().Add(-25 * time.Hour), time.Now().Add(time.Hour)} { // also a wrong clock
		b, _ := json.Marshal(state{Checked: checked, Latest: "v0.1.9"})
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, got := check(t, "v0.1.9", path); got != want || asked.Load() != int32(i+2) {
			t.Fatalf("got %q, asked %d times", got, asked.Load())
		}
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, got := check(t, "v0.1.9", path); got != want {
		t.Fatalf("got %q with a broken file", got)
	}
}

func TestTurnedOff(t *testing.T) {
	asked := github(t, "v9.0.0", nil)
	path := filepath.Join(t.TempDir(), "update.json")
	if _, got := check(t, "", path); got != "" {
		t.Errorf("a development build said %q", got)
	}
	t.Setenv(Off, "1")
	if _, got := check(t, "v0.1.0", path); got != "" {
		t.Errorf("turned off, but said %q", got)
	}
	if asked.Load() != 0 {
		t.Error("GitHub was asked")
	}
}

func TestSilentFailures(t *testing.T) {
	answer := func(h http.HandlerFunc) string {
		s := httptest.NewServer(h)
		t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
		return s.URL
	}
	closed := httptest.NewServer(nil)
	closed.Close()
	for name, url := range map[string]string{
		"offline":   closed.URL,
		"slow":      answer(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }),
		"no answer": answer(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "busy", http.StatusTooManyRequests) }),
		"strange": answer(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/releases/tag/v9.9.9%0Aevil", http.StatusFound)
		}),
		"endless": answer(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/again", http.StatusFound) }),
	} {
		use(t, url)
		began := time.Now()
		if _, got := check(t, "v0.1.0", filepath.Join(t.TempDir(), "update.json")); got != "" {
			t.Errorf("%s: %q", name, got)
		}
		if took := time.Since(began); took > patient+time.Second {
			t.Errorf("%s took %v", name, took)
		}
	}
}

func TestPageOnceADay(t *testing.T) {
	github(t, "v0.2.0", nil)
	path := filepath.Join(t.TempDir(), "update.json")
	ask := func() string {
		m := New("v0.1.0", path)
		m.Start(t.Context())
		mux := http.NewServeMux()
		m.Register(mux)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/update", nil))
		var got struct{ Message string }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got.Message
	}
	if first, second := ask(), ask(); first == "" || second != "" {
		t.Fatalf("got %q, then %q", first, second)
	}
	m := New("v0.1.0", path)
	if !m.show(time.Now().AddDate(0, 0, 1)) {
		t.Error("not shown the next day")
	}
}

type file struct {
	name, body string
	kind       byte
}

func pack(t *testing.T, files ...file) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for _, f := range files {
		h := &tar.Header{Name: f.name, Typeflag: f.kind, Mode: 0o755, Size: int64(len(f.body))}
		if f.kind == tar.TypeSymlink {
			h.Linkname, h.Size = f.body, 0
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			_, _ = w.Write([]byte(f.body))
		}
	}
	w.Close()
	z.Close()
	return b.Bytes()
}

func TestInstall(t *testing.T) {
	name := fmt.Sprintf("copycat-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	program := func(says string) file { return file{"copycat", "#!/bin/sh\necho '" + says + "'\n", tar.TypeReg} }
	good := pack(t, file{"LICENSE", "text", tar.TypeReg}, program("copycat 0.2.0"))
	sums := func(b []byte) []byte {
		return fmt.Appendf(nil, "%x  other.tar.gz\n%x  %s\n", sha256.Sum256(nil), sha256.Sum256(b), name)
	}
	release := func(b []byte) map[string][]byte { return map[string][]byte{name: b, "checksums.txt": sums(b)} }
	for _, c := range []struct {
		name, latest, problem string
		files                 map[string][]byte
	}{
		{"works", "v0.2.0", "", release(good)},
		{"wrong checksum", "v0.2.0", "checksum", map[string][]byte{name: good, "checksums.txt": sums([]byte("x"))}},
		{"not in the checksums", "v0.2.0", "checksum", map[string][]byte{name: good, "checksums.txt": []byte("\n")}},
		{"no checksums", "v0.2.0", "404", map[string][]byte{name: good}},
		{"no archive", "v0.2.0", "404", map[string][]byte{"checksums.txt": sums(good)}},
		{"cut off", "v0.2.0", "damaged", release(good[:len(good)/2])},
		{"no archive at all", "v0.2.0", "damaged", release([]byte("<html>"))},
		{"other paths", "v0.2.0", "does not contain", release(pack(t, file{"../copycat", "x", tar.TypeReg}, file{"/copycat", "x", tar.TypeReg}, file{"copycat", "/bin/sh", tar.TypeSymlink}))},
		{"other version", "v0.2.0", "instead of", release(pack(t, program("copycat 0.1.5")))},
		{"does not start", "v0.2.0", "does not work", release(pack(t, file{"copycat", "#!/bin/sh\nexit 3\n", tar.TypeReg}))},
		{"same version", "v0.1.0", "", nil},
		{"older version", "v0.0.9", "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			github(t, c.latest, c.files)
			dir := t.TempDir()
			real, link := filepath.Join(dir, "real", "copycat"), filepath.Join(dir, "copycat")
			if err := os.Mkdir(filepath.Dir(real), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(real, []byte("old"), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, link); err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			err := New("v0.1.0", filepath.Join(dir, "update.json")).Install(context.Background(), link, &out)
			if c.problem == "" && err != nil || c.problem != "" && (err == nil || !strings.Contains(err.Error(), c.problem)) {
				t.Fatalf("got error %v", err)
			}
			b, _ := os.ReadFile(real)
			info, _ := os.Lstat(link)
			if updated := string(b) != "old"; updated != (c.name == "works") {
				t.Errorf("the program is now %q", b)
			}
			if info.Mode()&os.ModeSymlink == 0 {
				t.Error("the link was replaced")
			}
			if at, _ := os.Stat(real); at.Mode().Perm() != 0o750 {
				t.Errorf("mode %v", at.Mode())
			}
			if left, _ := os.ReadDir(filepath.Dir(real)); len(left) != 1 {
				t.Errorf("left behind: %v", left)
			}
			if c.files == nil && !strings.Contains(out.String(), "newest version") {
				t.Errorf("said %q", out.String())
			}
		})
	}
	t.Run("not allowed", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root may write anywhere")
		}
		github(t, "v0.2.0", release(good))
		dir := t.TempDir()
		path := filepath.Join(dir, "copycat")
		_ = os.WriteFile(path, []byte("old"), 0o755)
		_ = os.Chmod(dir, 0o555)
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		err := New("v0.1.0", filepath.Join(dir, "x")).Install(t.Context(), path, &strings.Builder{})
		if b, _ := os.ReadFile(path); err == nil || !strings.Contains(err.Error(), "allowed") || string(b) != "old" {
			t.Fatalf("error %v, program %q", err, b)
		}
	})
	if err := New("", "").Install(t.Context(), "x", &strings.Builder{}); err == nil {
		t.Error("a development build updated itself")
	}
}
