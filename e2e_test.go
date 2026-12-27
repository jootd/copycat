// End-to-end tests: the real modules over the real ssh command, talking to a
// private sshd started by the test on a loopback port.
package copycat_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"copycat/files"
	"copycat/remote"
	"copycat/server"
	"copycat/terminal"
	"copycat/web"

	"github.com/coder/websocket"
)

type env struct {
	*testing.T
	root, base, socketDir string
	conn                  *remote.SSH
	http                  *http.Client
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) *env { return setupAt(t, 0) }

// distant returns a port that leads to port, with a delay each way.
func distant(t *testing.T, port int, delay time.Duration) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { l.Close() })
	type chunk struct {
		data []byte
		due  time.Time
	}
	carry := func(dst, src net.Conn) {
		ch := make(chan chunk, 4096)
		go func() {
			for c := range ch {
				time.Sleep(time.Until(c.due))
				_, _ = dst.Write(c.data)
			}
			dst.Close()
		}()
		for {
			b := make([]byte, 32<<10)
			n, err := src.Read(b)
			ch <- chunk{b[:n], time.Now().Add(delay)}
			if err != nil {
				close(ch)
				return
			}
		}
	}
	go func() {
		for {
			a, err := l.Accept()
			if err != nil {
				return
			}
			b, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				a.Close()
				continue
			}
			go carry(a, b)
			go carry(b, a)
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func setupAt(t *testing.T, delay time.Duration) *env {
	sshd := "/usr/sbin/sshd"
	if _, err := os.Stat(sshd); err != nil {
		t.Skip("sshd is not installed")
	}
	d := t.TempDir()
	for _, k := range []string{"host", "id"} {
		out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(d, k)).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	conf := fmt.Sprintf("Port %d\nListenAddress 127.0.0.1\nHostKey %s/host\nAuthorizedKeysFile %s/id.pub\nStrictModes no\nPidFile none\nUsePAM no\nSubsystem sftp internal-sftp\n", port, d, d)
	must(t, os.WriteFile(d+"/conf", []byte(conf), 0o600))
	daemon := exec.Command(sshd, "-D", "-e", "-f", d+"/conf")
	var log bytes.Buffer
	daemon.Stderr = &log
	must(t, daemon.Start())
	t.Cleanup(func() { _ = daemon.Process.Kill(); _ = daemon.Wait() })
	for i := 0; ; i++ {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			c.Close()
			break
		}
		if i == 50 {
			t.Fatalf("sshd did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}

	if delay > 0 {
		port = distant(t, port, delay)
	}
	u, err := user.Current()
	must(t, err)
	conn, err := remote.NewSSH(u.Username+"@127.0.0.1", []string{"-F", "/dev/null", "-p", fmt.Sprint(port), "-i", d + "/id",
		"-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR"})
	must(t, err)
	t.Cleanup(func() { conn.Close() })
	must(t, conn.Connect(t.Context()))

	root := filepath.Join(d, "it's a root")
	must(t, os.Mkdir(root, 0o755))
	fm, err := files.New(t.Context(), conn, root)
	must(t, err)
	ts := httptest.NewUnstartedServer(nil)
	srv, err := server.New(ts.Listener.Addr(), "test", web.Static(), fm, terminal.New(conn, fm.Resolve))
	must(t, err)
	ts.Config.Handler = srv
	ts.Start()
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	e := &env{T: t, root: root, base: ts.URL, conn: conn, http: &http.Client{Jar: jar}}
	res, err := e.http.Get(srv.URL())
	must(t, err)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("login: %d", res.StatusCode)
	}
	return e
}

func (e *env) do(want int, method, p, body string) []byte {
	e.Helper()
	req, _ := http.NewRequest(method, e.base+p, strings.NewReader(body))
	res, err := e.http.Do(req)
	must(e, err)
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	must(e, err)
	if res.StatusCode != want {
		e.Fatalf("%s %s = %d, want %d: %s", method, p, res.StatusCode, want, b)
	}
	return b
}

func (e *env) disk(name, want string) {
	e.Helper()
	b, err := os.ReadFile(filepath.Join(e.root, name))
	must(e, err)
	if string(b) != want {
		e.Fatalf("%s = %q, want %q", name, b, want)
	}
}

func TestFiles(t *testing.T) {
	e := setup(t)
	const c = "/api/files/content?path="

	e.do(200, "PUT", c+"new/deep/a.txt", "one")
	e.disk("new/deep/a.txt", "one")
	e.do(409, "PUT", c+"new/deep/a.txt", "two")
	e.disk("new/deep/a.txt", "one")
	must(t, os.Chmod(e.root+"/new/deep/a.txt", 0o750))
	e.do(200, "PUT", c+"new/deep/a.txt&overwrite=1", "two")
	e.disk("new/deep/a.txt", "two")
	if fi, _ := os.Stat(e.root + "/new/deep/a.txt"); fi.Mode().Perm() != 0o750 {
		t.Errorf("replacing changed mode to %v", fi.Mode())
	}
	e.do(409, "PUT", c+"new/deep/a.txt&overwrite=1&mtime=5", "stale")
	if got := e.do(200, "GET", c+"new/deep/a.txt", ""); string(got) != "two" {
		t.Errorf("download = %q", got)
	}

	big := strings.Repeat("0123456789abcdef", 1<<19) // 8 MiB
	e.do(200, "PUT", c+"big", big)
	if got := e.do(200, "GET", c+"big", ""); string(got) != big {
		t.Error("large file did not survive a round trip")
	}
	e.do(200, "PUT", c+"empty", "")
	e.disk("empty", "")

	e.do(204, "POST", "/api/files/mkdir", `{"path":"dir"}`)
	e.do(409, "POST", "/api/files/mkdir", `{"path":"dir"}`)
	e.do(204, "POST", "/api/files/rename", `{"from":"big","to":"dir/big ü"}`)
	e.do(409, "POST", "/api/files/rename", `{"from":"empty","to":"new"}`)
	e.do(400, "POST", "/api/files/rename", `{"from":"new","to":"new/deep/x"}`)
	if got := e.do(200, "POST", "/api/files/check", `{"paths":["empty","nope/x"]}`); !strings.Contains(string(got), `["empty"]`) {
		t.Errorf("check = %s", got)
	}

	b := e.do(200, "GET", "/api/files/zip?path=new", "")
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	must(t, err)
	f, err := z.Open("deep/a.txt")
	must(t, err)
	if got, _ := io.ReadAll(f); string(got) != "two" {
		t.Errorf("zipped file = %q", got)
	}

	b = e.do(200, "GET", "/api/files/zip?path=new/deep&path=empty", "")
	z, err = zip.NewReader(bytes.NewReader(b), int64(len(b)))
	must(t, err)
	for _, name := range []string{"deep/a.txt", "empty"} {
		if _, err := z.Open(name); err != nil {
			t.Errorf("zip of several items: %v", err)
		}
	}

	e.do(204, "DELETE", "/api/files?path=new", "")
	e.do(404, "GET", "/api/files?path=new", "")
	left, _ := filepath.Glob(e.root + "/.copycat-*")
	if len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

// Working on a distant server must not need many round trips one after another.
func TestRoundTrips(t *testing.T) {
	const trip = 100 * time.Millisecond
	e := setupAt(t, trip/2)
	must(t, os.WriteFile(e.root+"/f", []byte("old"), 0o600))
	for i := range 20 {
		must(t, os.Symlink("f", fmt.Sprintf("%s/link%d", e.root, i)))
	}
	e.do(200, "GET", "/api/files", "") // starts SFTP
	for _, c := range []struct {
		what, method, path string
		most               int // round trips, with some room for a busy computer
	}{
		{"save", "PUT", "/api/files/content?path=f&overwrite=1", 7},
		{"open", "GET", "/api/files/content?path=f", 5},
		{"list", "GET", "/api/files", 7},
	} {
		start := time.Now()
		e.do(200, c.method, c.path, "new")
		if took := time.Since(start); took > time.Duration(c.most)*trip {
			t.Errorf("%s took %v, more than %d round trips", c.what, took, c.most)
		}
	}
	e.disk("f", "new")
}

// Someone else may change a file while its replacement is still being sent.
func TestChangedWhileSaving(t *testing.T) {
	e := setup(t)
	f := e.root + "/f"
	must(t, os.WriteFile(f, []byte("old"), 0o600))
	then := time.Now().Add(-time.Hour)
	must(t, os.Chtimes(f, then, then))
	body, send := io.Pipe()
	req, _ := http.NewRequest("PUT", fmt.Sprintf("%s/api/files/content?path=f&overwrite=1&mtime=%d", e.base, then.Unix()), body)
	go func() {
		_, _ = send.Write([]byte("mine"))
		for range 100 { // until the temporary file is there
			if tmp, _ := filepath.Glob(e.root + "/.copycat-*"); len(tmp) > 0 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		_ = os.WriteFile(f, []byte("theirs"), 0o600)
		send.Close()
	}()
	res, err := e.http.Do(req)
	must(t, err)
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Errorf("status = %d", res.StatusCode)
	}
	e.disk("f", "theirs")
	if left, _ := filepath.Glob(e.root + "/.copycat-*"); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}

	// The answer carries what the next save has to match.
	var got struct{ Mtime, Size int64 }
	must(t, json.Unmarshal(e.do(200, "PUT", "/api/files/content?path=f&overwrite=1", "hello"), &got))
	fi, err := os.Stat(f)
	must(t, err)
	if got.Mtime != fi.ModTime().Unix() || got.Size != 5 || fi.Mode().Perm() != 0o600 {
		t.Errorf("answer = %+v, file = %v %v", got, fi.ModTime().Unix(), fi.Mode())
	}
}

// Saving replaces the file, which must not give it to someone else.
func TestKeepsGroup(t *testing.T) {
	e := setup(t)
	must(t, os.WriteFile(e.root+"/f", []byte("old"), 0o640))
	group := func() uint32 {
		fi, err := os.Stat(e.root + "/f")
		must(t, err)
		return fi.Sys().(*syscall.Stat_t).Gid
	}
	usual := group()
	groups, err := os.Getgroups()
	must(t, err)
	for _, g := range groups {
		if uint32(g) == usual || os.Chown(e.root+"/f", -1, g) != nil {
			continue
		}
		got := e.do(200, "PUT", "/api/files/content?path=f&overwrite=1", "new")
		if group() != uint32(g) || strings.Contains(string(got), `"newOwner":true`) {
			t.Errorf("group = %d, want %d: %s", group(), g, got)
		}
		return
	}
	t.Skip("this user has only one group")
}

func TestConfinement(t *testing.T) {
	e := setup(t)
	out := filepath.Dir(e.root) + "/outside"
	must(t, os.Mkdir(out, 0o755))
	must(t, os.WriteFile(out+"/secret", []byte("s"), 0o600))
	must(t, os.Symlink(out, e.root+"/link"))
	must(t, os.Symlink(out+"/created", e.root+"/dangling"))

	e.do(404, "GET", "/api/files/content?path=../outside/secret", "")
	e.do(403, "GET", "/api/files?path=link", "")
	e.do(403, "GET", "/api/files/content?path=link/secret", "")
	e.do(403, "PUT", "/api/files/content?path=link/new", "x")
	e.do(403, "DELETE", "/api/files?path=link/secret", "")
	e.do(403, "DELETE", "/api/files?path=/", "")
	req, _ := http.NewRequest("PUT", e.base+"/api/files/content?path=dangling&overwrite=1", strings.NewReader("x"))
	res, err := e.http.Do(req)
	must(t, err)
	res.Body.Close()
	if _, err := os.Stat(out + "/created"); err == nil {
		t.Error("wrote through a dangling symlink")
	}
	// Deleting a link removes the link, not what it points to.
	e.do(204, "DELETE", "/api/files?path=link", "")
	if _, err := os.Stat(out + "/secret"); err != nil {
		t.Error("deleting a link deleted its target")
	}
}

func TestAccess(t *testing.T) {
	e := setup(t)
	status := func(c *http.Client, method string, edit func(*http.Request)) int {
		req, _ := http.NewRequest(method, e.base+"/api/files?path=x", nil)
		edit(req)
		res, err := c.Do(req)
		must(t, err)
		res.Body.Close()
		return res.StatusCode
	}
	if s := status(http.DefaultClient, "GET", func(*http.Request) {}); s != 401 {
		t.Errorf("no cookie: %d", s)
	}
	if s := status(e.http, "GET", func(r *http.Request) { r.Host = "evil.example" }); s != 403 {
		t.Errorf("rebinding: %d", s)
	}
	if s := status(e.http, "DELETE", func(r *http.Request) { r.Header.Set("Origin", "http://localhost:1") }); s != 403 {
		t.Errorf("cross-origin: %d", s)
	}
	_, res, err := websocket.Dial(t.Context(), e.base+"/api/terminal", &websocket.DialOptions{
		HTTPClient: e.http, HTTPHeader: http.Header{"Origin": {"http://localhost:1"}}})
	if err == nil || res == nil || res.StatusCode != 403 {
		t.Errorf("cross-origin terminal: %v", err)
	}
}

func TestTerminal(t *testing.T) {
	e := setup(t)
	must(t, os.Mkdir(e.root+"/sub", 0o755))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, e.base+"/api/terminal?cols=91&rows=31&path="+url.QueryEscape("sub"),
		&websocket.DialOptions{HTTPClient: e.http})
	must(t, err)
	defer ws.CloseNow()
	var out strings.Builder
	until := func(want string) {
		t.Helper()
		for !strings.Contains(out.String(), want) {
			_, b, err := ws.Read(ctx)
			if err != nil {
				t.Fatalf("waiting for %q: %v\n%s", want, err, out.String())
			}
			out.Write(b)
		}
	}
	send := func(s string) { must(t, ws.Write(ctx, websocket.MessageBinary, []byte(s))) }
	send("pwd > where; stty size; echo do''ne1\n")
	until("done1")
	until("31 91")
	b, err := os.ReadFile(e.root + "/sub/where")
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(b)), "it's a root/sub") {
		t.Errorf("started in %q (%v)", b, err)
	}
	must(t, ws.Write(ctx, websocket.MessageText, []byte(`{"cols":100,"rows":40}`)))
	time.Sleep(500 * time.Millisecond)
	send("stty size\n")
	until("40 100")
	send("exit\n")
	for {
		if _, _, err := ws.Read(ctx); err != nil {
			if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				t.Errorf("exit closed with %v", err)
			}
			return
		}
	}
}

func TestReconnect(t *testing.T) {
	e := setup(t)
	e.do(200, "GET", "/api/files", "")
	e.conn.Drop()
	time.Sleep(500 * time.Millisecond)
	e.do(200, "GET", "/api/files", "")
}

// Visitors can read files but not change them, and ending the link leaves the
// local page alone.
func TestShared(t *testing.T) {
	e := setup(t)
	fm, err := files.New(t.Context(), e.conn, e.root)
	must(t, err)
	must(t, os.WriteFile(e.root+"/f", []byte("x"), 0o600))
	life, end := context.WithCancel(t.Context())
	ts := httptest.NewUnstartedServer(nil)
	s := server.NewShared(server.Access{Host: ts.Listener.Addr().String(), Ends: time.Now().Add(time.Hour), Life: life, Visit: func() {}},
		web.Static(), fm)
	ts.Config.Handler = s
	ts.StartTLS()
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	c := ts.Client()
	c.Jar = jar
	res, err := c.Get(ts.URL + s.Path())
	must(t, err)
	res.Body.Close()
	send := func(want int, method, path string) {
		t.Helper()
		r, _ := http.NewRequest(method, ts.URL+path, strings.NewReader("changed"))
		res, err := c.Do(r)
		must(t, err)
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("%s %s = %d, want %d", method, path, res.StatusCode, want)
		}
	}
	const f = "/api/files/content?path=f"
	send(200, "GET", f)
	send(403, "PUT", f+"&overwrite=1")
	send(403, "DELETE", "/api/files?path=f")
	send(404, "GET", "/api/terminal")
	e.disk("f", "x")
	end()
	send(410, "GET", f)
	e.do(200, "GET", "/api/files", "") // the local page carries on
}

func TestListen(t *testing.T) {
	e := setup(t)
	ln, port, err := e.conn.Listen(t.Context())
	must(t, err)
	addr := fmt.Sprintf("127.0.0.1:%d", port) // "on the server", which is this computer
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); c.Close() }()
		}
	}()
	c, err := net.Dial("tcp", addr)
	must(t, err)
	defer c.Close()
	_, err = c.Write([]byte("hello"))
	must(t, err)
	b := make([]byte, 5)
	_, err = io.ReadFull(c, b)
	must(t, err)
	if string(b) != "hello" {
		t.Errorf("got %q", b)
	}
	must(t, ln.Close())
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		c.Close()
		t.Error("the port is still open")
	}
}
