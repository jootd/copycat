package storage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"copycat/remote"
)

const sample = `Welcome!
@@root
M	/dev/sda1	100000 60000 40000	1000 900 100	/
M	/dev/sda1	100000 60000 40000	1000 900 100	/var
M	/dev/sdb1	50000 20000 30000	0 0 0	/my data
.
S	/
d	50000	/
d	9000	/usr
d	8000	/usr/lib
d	30000	/var
d	25000	/var/lib
d	20000	/var/lib/docker
d	14000	/var/lib/docker/overlay2
d	2000	/var/lib/docker/volumes
d	1500	/var/lib/docker/volumes/shop_data
f	3000	/var/lib/docker/containers/abc/abc-json.log
d	3000	/var/lib/docker/containers/abc
d	3100	/var/lib/docker/containers
d	4000	/var/lib/mysql
d	3500	/var/lib/mysql/shop
.
d	3000	/var/www
d	2900	/var/www/html
d	2800	/var/www/html/up	loads
d	5000	/home
d	5000	/home/ann
f	2000	/home/ann/big ` + "\xff" + `.iso
d	2500	/opt/tool
denied
S	/my data
d	18000	/my data
f	17000	/my data/backup.tar
R	/var/lib/docker
C	abc	shop-db
D	10MB	Images
D	2.5MB	Build Cache
D	0B	Containers
P	5000	git
P	3000	vim
end
`

func TestGroup(t *testing.T) {
	f := parse(sample)
	if len(f.disks) != 2 || f.disks[0].Free != 40000<<10 || f.disks[0].Inodes != 90 || f.disks[1].Path != "/my data" || !f.denied || !f.complete {
		t.Errorf("found %+v", f)
	}
	apps := group(f)
	var sum int64
	got := map[string]App{}
	for _, a := range apps {
		sum += a.Size
		got[a.Name] = a
		var check func(Item)
		check = func(i Item) {
			if len(i.Parts) > 0 && total(i.Parts) != i.Size {
				t.Errorf("%s %s: parts are %d of %d", i.Name, i.Path, total(i.Parts), i.Size)
			}
			for _, p := range i.Parts {
				check(p)
			}
		}
		check(a.Item)
	}
	if sum != 68000<<10 {
		t.Errorf("sum = %d KB", sum>>10)
	}
	for name, kb := range map[string]int64{"Docker": 20000, "MySQL or MariaDB": 4000, "Websites": 3000, "Home of ann": 5000,
		"tool": 2500, installed: 9000, "Files in /my data": 18000, "Other files": 6500} {
		if got[name].Size != kb<<10 {
			t.Errorf("%s = %d KB, want %d", name, got[name].Size>>10, kb)
		}
	}
	if p := got["Websites"].Parts; p[0].Name != "html/up\tloads" || !p[0].Dir {
		t.Errorf("websites = %+v", p)
	}
	outline := func(items []Item) string {
		var write func([]Item) string
		write = func(items []Item) string {
			s := []string{}
			for _, i := range items {
				n := i.Name
				if len(i.Parts) > 0 {
					n += "(" + write(i.Parts) + ")"
				}
				s = append(s, n)
			}
			return strings.Join(s, ", ")
		}
		return write(items)
	}
	if o := outline(got["Docker"].Parts); o != "Image and container layers(Images, Build Cache, Not listed by Docker), "+
		"shop-db log, Volumes(shop_data, Smaller files and folders), Smaller files and folders" {
		t.Errorf("docker = %s", o)
	}
	if o := outline(got[installed].Parts); o != "git, vim, Smaller packages and other files" {
		t.Errorf("installed = %s", o)
	}
	f.packages = f.packages[:1] // too little to explain /usr
	for _, a := range group(f) {
		if o := outline(a.Parts); a.Name == installed && o != "lib, Smaller files and folders" {
			t.Errorf("installed without packages = %s", o)
		}
	}
	if p := got["Home of ann"].Parts; p[1].Dir || p[1].Name != "big \uFFFD.iso" {
		t.Errorf("home = %+v", p)
	}
	if apps[0].Name != "Docker" {
		t.Errorf("first = %s", apps[0].Name)
	}
}

func TestDockerUnreadable(t *testing.T) {
	a := group(parse("@@user\nS\t/\nd\t9000\t/\nR\t/data/docker\nD\t3GB\tImages\n"))
	if a[0].Name != "Docker" || a[0].Size != 3e9 || a[0].Path != "/data/docker" {
		t.Errorf("got %+v", a[0])
	}
}

func TestContainerd(t *testing.T) {
	const in = "@@root\nS\t/\nd\t90000\t/\nd\t60000\t/var/lib/containerd\nd\t9000\t/var/lib/docker\nR\t/var/lib/docker\nD\t%s\tImages\nD\t9MB\tLocal Volumes\n"
	for size, want := range map[string]string{"40MB": "Images", "62MB": "Images", "90MB": ""} { // rounded, and counted twice
		a := group(parse(strings.Replace(in, "%s", size, 1)))
		got := ""
		if p := a[0].Parts[0].Parts; len(p) > 0 {
			got = p[0].Name
			if total(p) != 60000<<10 {
				t.Errorf("%s: %+v", size, p)
			}
		}
		if a[0].Size != 69000<<10 || got != want {
			t.Errorf("%s: got %q in %+v", size, got, a[0])
		}
	}
}

func TestSharedLocations(t *testing.T) {
	// A separate /var, and a disk that belongs to one app only.
	a := group(parse("@@root\nS\t/var\nd\t9000\t/var\nd\t4000\t/var/log\nS\t/var/lib/mysql\nd\t7000\t/var/lib/mysql\n"))
	if len(a) != 3 || a[0].Name != "MySQL or MariaDB" || a[1].Name != "Files in /var" || a[1].Size != 5000<<10 || a[2].Name != "Logs" {
		t.Errorf("got %+v", a)
	}
}

type fake struct {
	remote.Conn
	out     string
	started chan struct{}
	release chan struct{}
}

func (f *fake) Exec(ctx context.Context, _ string, _ ...string) ([]byte, error) {
	if f.started != nil {
		f.started <- struct{}{}
		select {
		case <-f.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return []byte(f.out), nil
}

func TestRequests(t *testing.T) {
	f := &fake{out: sample}
	mux := http.NewServeMux()
	New(f).Register(mux)
	send := func(ctx context.Context, want int, method, path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(ctx, method, path, nil))
		if w.Code != want {
			t.Errorf("%s %s = %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w.Body.String()
	}
	if b := send(t.Context(), 200, "GET", "/api/storage"); !strings.Contains(b, `"last":null`) {
		t.Errorf("before = %s", b)
	}
	send(t.Context(), 405, "GET", "/api/storage/scan")
	send(t.Context(), 200, "POST", "/api/storage/scan")

	f.started, f.release = make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { send(ctx, 502, "POST", "/api/storage/scan"); close(done) }()
	<-f.started
	send(t.Context(), 409, "POST", "/api/storage/scan")
	cancel()
	<-done

	f.started, f.out = nil, "@@root\nS\t/\n" // cut off
	send(t.Context(), 502, "POST", "/api/storage/scan")
	if b := send(t.Context(), 200, "GET", "/api/storage"); !strings.Contains(b, "Docker") || !strings.Contains(b, `"incomplete":true`) {
		t.Errorf("after = %s", b) // failures keep the last result
	}
}
