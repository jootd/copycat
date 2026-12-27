package processes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"copycat/remote"
)

const linux = `Welcome to the server!
@@linux 900 800 4096
@@cpu
cpu  100 0 100 700 100 0 0 0 50 0
cpu0 50 0 50 350 50 0 0 0 0 0
cpu1 50 0 50 350 50 0 0 0 0 0
@@mem
MemTotal:       1000 kB
MemFree:         100 kB
MemAvailable:    600 kB
@@load
0.50 0.25 0.10 1/200 901
@@uptime
3600.55 7000.00
@@stat
1 (systemd) S 0 1 1 0 -1 0 0 0 0 0 10 10 0 0 20 0 1 0 5 1000 10 0
2 (kthreadd) S 0 0 0 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 5 0 0 0
9 (kworker/0:1) I 2 0 0 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 6 0 0 0
50 (a (b) c) R 1 1 1 0 -1 0 0 0 0 0 30 10 0 0 20 0 1 0 77 1000 25 0
60 (systemd-journal) S 1 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 8 1000 2 0
broken line
700 (sshd) S 1 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 9 1000 2 0
800 (sshd) S 700 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 90 1000 2 0
900 (sh) S 800 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 91 1000 2 0
901 (cat) R 900 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 92 1000 2 0
@@ps
    1 root     /sbin/init
   50 www-data a (b) c  --two  spaces
   60 root     /lib/systemd/systemd-journald
@@ports
Netid State  Recv-Q Send-Q Local Address:Port Peer Address:Port Process
tcp   LISTEN 0      511          0.0.0.0:443       0.0.0.0:*     users:(("a",pid=50,fd=6),("a",pid=60,fd=6))
tcp   LISTEN 0      511             [::]:80           [::]:*     users:(("a",pid=50,fd=7))
tcp   LISTEN 0      511          0.0.0.0:80        0.0.0.0:*     users:(("a",pid=50,fd=8))
udp   UNCONN 0      0            0.0.0.0:53        0.0.0.0:*     users:(("a",pid=50,fd=9))
@@end
`

func find(t *testing.T, s *Snapshot, pid int) *Process {
	t.Helper()
	i := slices.IndexFunc(s.Processes, func(p *Process) bool { return p.PID == pid })
	if i < 0 {
		t.Fatalf("process %d is missing", pid)
	}
	return s.Processes[i]
}

func TestLinux(t *testing.T) {
	s := parse(linux)
	if s.Cores != 2 || s.MemTotal != 1000*1024 || s.MemUsed != 400*1024 || s.Uptime != 3600 || !slices.Equal(s.Load, []float64{.5, .25, .1}) {
		t.Errorf("summary = %+v", s)
	}
	if len(s.Processes) != 7 { // without the shell and cat that took the snapshot
		t.Errorf("%d processes", len(s.Processes))
	}
	p := find(t, s, 50)
	if p.Name != "a (b) c" || p.User != "www-data" || p.Command != "a (b) c  --two  spaces" || p.Start != "77" || p.Memory != 25*4096 || p.ticks != 40 {
		t.Errorf("process = %+v", p)
	}
	if !slices.Equal(p.Ports, []string{"53/udp", "80", "443"}) {
		t.Errorf("ports = %v", p.Ports)
	}
	if n := find(t, s, 60).Name; n != "systemd-journald" {
		t.Errorf("cut off name = %s", n)
	}
	if !find(t, s, 9).Kernel || find(t, s, 50).Kernel {
		t.Error("kernel threads")
	}
	if !find(t, s, 800).Link || !find(t, s, 700).Link || find(t, s, 50).Link || find(t, s, 1).Link {
		t.Error("own connection")
	}
}

func TestMeasure(t *testing.T) {
	before, now := parse(linux), parse(linux)
	now.total, now.idle = before.total+200, before.idle+100
	find(t, now, 50).ticks += 50
	reused := find(t, now, 60)
	reused.Start, reused.ticks = "999", 10 // same PID, different process
	find(t, before, 60).ticks = 5000
	now.measure(before)
	if now.CPU != 50 || find(t, now, 50).CPU != 25 || reused.CPU != 5 || find(t, now, 1).CPU != 0 {
		t.Errorf("cpu = %v, %v, %v", now.CPU, find(t, now, 50).CPU, reused.CPU)
	}
}

func TestNetstat(t *testing.T) {
	got := parsePorts(strings.Split(`Active Internet connections (only servers)
Proto Recv-Q Send-Q Local Address  Foreign Address State  PID/Program name
tcp        0      0 0.0.0.0:22     0.0.0.0:*       LISTEN 7/sshd: /usr/sbin/s
tcp        0      0 0.0.0.0:25     0.0.0.0:*       LISTEN -
udp        0      0 :::68          :::*                   8/dhcp`, "\n"))
	if len(got) != 2 || !slices.Equal(got[7], []string{"22"}) || !slices.Equal(got[8], []string{"68/udp"}) {
		t.Errorf("ports = %v", got)
	}
}

func TestPlain(t *testing.T) {
	s := parse(`@@ps-only 30 20
@@sysctl
hw.ncpu: 4
hw.memsize: 1024
kern.boottime: { sec = 1000, usec = 5 } Thu Jan  1 04:16:40 1970
vm.loadavg: { 1.50 2.00 3.00 }
@@now
1060
@@full
   20     1   100  40.0 Ss   me               Sat Dec 27 19:28:01 2026     /Apps/My App.app/My App  -x
@@comm
   20 /Apps/My App.app/My App
@@end`)
	p := find(t, s, 20)
	if !s.Average || s.Cores != 4 || s.Uptime != 60 || len(s.Load) != 3 || p.CPU != 10 || p.Name != "My App" ||
		p.Command != "/Apps/My App.app/My App  -x" || p.Start != "Sat Dec 27 19:28:01 2026" || !p.Link {
		t.Errorf("%+v %+v", s, p)
	}
}

type fake struct {
	remote.Conn
	args []string
}

func (f *fake) Exec(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.args = args
	return []byte("motd\n@@sent 50\n@@gone 51\n@@denied 52\n@@denied 53\n"), nil
}

func TestStop(t *testing.T) {
	post := func(control bool, body string) (*httptest.ResponseRecorder, []string) {
		f, mux, w := &fake{}, http.NewServeMux(), httptest.NewRecorder()
		New(f, control).Register(mux)
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/processes/stop", strings.NewReader(body)))
		return w, f.args
	}
	for _, bad := range []string{
		`{}`, `{"targets":[{"pid":1,"start":"5"}]}`, `{"targets":[{"pid":0,"start":"5"}]}`, `{"targets":[{"pid":-1,"start":"5"}]}`,
		`{"targets":[{"pid":50,"start":""}]}`, `{"targets":[{"pid":50,"start":"$(id)"}]}`, `{"targets":[{"pid":"50; id","start":"5"}]}`,
	} {
		if w, args := post(true, bad); w.Code != http.StatusBadRequest || args != nil {
			t.Errorf("%s = %d, ran %v", bad, w.Code, args)
		}
	}
	const good = `{"targets":[{"pid":50,"start":"77"}],"force":true}`
	w, args := post(true, good)
	if w.Code != http.StatusOK || !slices.Equal(args, []string{"KILL", "50", "77"}) || !strings.Contains(w.Body.String(), `"command":"sudo kill -s KILL 52 53"`) {
		t.Errorf("stop = %d %s, ran %v", w.Code, w.Body, args)
	}
	if w, args := post(false, good); w.Code == http.StatusOK || args != nil {
		t.Error("stopping works without control")
	}
}
