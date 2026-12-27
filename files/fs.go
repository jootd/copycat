package files

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
)

var (
	errOutside = errors.New("that path is outside the shared directory")
	errRoot    = errors.New("the shared directory itself cannot be changed")
	errExists  = errors.New("something with that name already exists")
	errChanged = errors.New("the file changed on the server since you opened it")
	errIsDir   = errors.New("that is a folder")
	errInside  = errors.New("a folder cannot be moved into itself")
)

// tree is a directory on the server. Paths given to it are relative to root and
// cannot leave it, neither with ".." nor through symlinks.
//
// This keeps the file browser on the chosen directory. It is not a sandbox: the
// terminal has whatever access the SSH user has.
type tree struct {
	c    *sftp.Client
	root string // absolute, symlinks resolved
}

func (t tree) contains(p string) bool {
	return p == t.root || strings.HasPrefix(p, strings.TrimSuffix(t.root, "/")+"/")
}

// together runs independent steps at the same time and returns the error of the
// first one listed that failed. Every request waits for the network, so on a
// distant server one after the other is what makes things slow.
func together(steps ...func() error) error {
	errs := make([]error, len(steps))
	var wg sync.WaitGroup
	for i, step := range steps {
		wg.Go(func() { errs[i] = step() })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// join returns the absolute path of rel, without looking at symlinks.
func (t tree) join(rel string) string { return path.Join(t.root, path.Clean("/"+rel)) }

// resolve returns the real absolute path of rel, following symlinks. The path
// need not exist, but its deepest existing parent must be inside root.
func (t tree) resolve(rel string) (string, error) {
	p, rest := t.join(rel), ""
	for {
		var real string
		var realErr error
		err := together(
			func() error { _, err := t.c.Lstat(p); return err },
			func() error { real, realErr = t.c.RealPath(p); return nil },
		)
		if err == nil {
			if realErr != nil {
				return "", realErr
			}
			if !t.contains(real) {
				return "", errOutside
			}
			return path.Join(real, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || p == t.root || p == "/" {
			return "", err
		}
		rest = path.Join(path.Base(p), rest)
		p = path.Dir(p)
	}
}

// entry returns the absolute path of the directory entry rel itself: if it is a
// symlink, the link and not what it points to.
func (t tree) entry(rel string) (string, error) {
	clean := path.Clean("/" + rel)
	if clean == "/" {
		return "", errRoot
	}
	parent, err := t.resolve(path.Dir(clean))
	if err != nil {
		return "", err
	}
	return path.Join(parent, path.Base(clean)), nil
}

func (t tree) exists(p string) (bool, error) {
	_, err := t.c.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Entry describes one item in a directory listing.
type Entry struct {
	Name  string    `json:"name"`
	Dir   bool      `json:"dir"`
	Link  bool      `json:"link"`
	Size  int64     `json:"size"`
	Mode  string    `json:"mode"`
	Mtime time.Time `json:"mtime"`
}

func (t tree) list(rel string) ([]Entry, error) {
	var p string
	var infos []fs.FileInfo
	// The listing is thrown away if the path turns out to be outside.
	err := together(
		func() (err error) { p, err = t.resolve(rel); return },
		func() (err error) { infos, err = t.c.ReadDir(t.join(rel)); return },
	)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, len(infos))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 64)
	for i, fi := range infos {
		e := &out[i]
		*e = Entry{Name: fi.Name(), Dir: fi.IsDir(), Size: fi.Size(), Mode: fi.Mode().String(), Mtime: fi.ModTime()}
		if fi.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		e.Link = true
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			// A broken link simply stays a non-directory.
			if target, err := t.c.Stat(path.Join(p, e.Name)); err == nil {
				e.Dir, e.Size = target.IsDir(), target.Size()
			}
		})
	}
	wg.Wait()
	return out, nil
}

func (t tree) mkdir(rel string, parents bool) error {
	p, err := t.resolve(rel)
	if err != nil {
		return err
	}
	if parents {
		return t.c.MkdirAll(p)
	}
	if found, err := t.exists(p); err != nil {
		return err
	} else if found {
		return errExists
	}
	return t.c.Mkdir(p)
}

func (t tree) rename(from, to string) error {
	src, err := t.entry(from)
	if err != nil {
		return err
	}
	dst, err := t.entry(to)
	if err != nil {
		return err
	}
	if src == dst {
		return nil
	}
	if strings.HasPrefix(dst, src+"/") {
		return errInside
	}
	if found, err := t.exists(dst); err != nil {
		return err
	} else if found {
		return errExists
	}
	return t.c.Rename(src, dst)
}

func (t tree) remove(rel string) error {
	p, err := t.entry(rel)
	if err != nil {
		return err
	}
	return t.c.RemoveAll(p) // does not follow symlinks
}

// writeOptions controls what happens when the destination exists.
type writeOptions struct {
	overwrite bool
	// ifMtime, when set, is the Unix time the file must still have.
	ifMtime *int64
}

// saved describes a file that was just written.
type saved struct {
	fs.FileInfo
	// newOwner is set when the replaced file belonged to another user or group
	// and the server did not allow giving the new one to them.
	newOwner bool
}

func owner(fi fs.FileInfo) (uid, gid int) {
	if st, ok := fi.Sys().(*sftp.FileStat); ok {
		return int(st.UID), int(st.GID)
	}
	return -1, -1
}

func sameOwner(a, b fs.FileInfo) bool {
	u1, g1 := owner(a)
	u2, g2 := owner(b)
	return u1 == u2 && g1 == g2
}

// write stores r at rel and returns the new file's details. Data goes to a
// temporary file that is renamed into place, so a dropped connection never
// leaves a half-written file behind.
func (t tree) write(rel string, r io.Reader, size int64, o writeOptions) (saved, error) {
	// check returns the file now at p, or nil, if writing is allowed.
	check := func(p string) (fs.FileInfo, error) {
		fi, err := t.c.Stat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if o.ifMtime != nil {
				return nil, errChanged
			}
			return nil, nil
		case err != nil:
			return nil, err
		case fi.IsDir():
			return nil, errIsDir
		case !o.overwrite:
			return nil, errExists
		case o.ifMtime != nil && fi.ModTime().Unix() != *o.ifMtime:
			return nil, errChanged
		}
		return fi, nil
	}

	var dst string
	var old fs.FileInfo
	err := together(
		func() error { _, err := t.entry(rel); return err },
		func() (err error) { dst, err = t.resolve(rel); return }, // writes through a symlink, keeping the link
		func() (err error) { old, err = check(t.join(rel)); return },
	)
	if err != nil {
		return saved{}, err
	}
	if old == nil {
		if err := t.c.MkdirAll(path.Dir(dst)); err != nil {
			return saved{}, err
		}
	}

	tmp := path.Join(path.Dir(dst), ".copycat-"+rand.Text()+".part")
	f, err := t.c.Create(tmp)
	if err != nil {
		return saved{}, err
	}
	done := false
	defer func() {
		if !done {
			_ = f.Close() // harmless if already closed
			_ = t.c.Remove(tmp)
		}
	}()
	chmod := func(fi fs.FileInfo) error {
		if fi == nil {
			return nil
		}
		return t.c.Chmod(tmp, fi.Mode().Perm())
	}
	var n int64
	err = together(
		func() (err error) { n, err = f.ReadFromWithConcurrency(r, 0); return },
		func() error { return chmod(old) },
		func() error {
			if old != nil {
				uid, gid := owner(old)
				_ = t.c.Chown(tmp, uid, gid) // checked below: only root may give files away
			}
			return nil
		},
	)
	if err != nil {
		return saved{}, err
	}
	if size >= 0 && n != size {
		return saved{}, fmt.Errorf("upload was cut off after %d of %d bytes", n, size)
	}

	// Look again: a long upload leaves time for the destination to change.
	var now, written fs.FileInfo
	err = together(
		f.Close,
		func() (err error) { now, err = check(dst); return },
		func() (err error) { written, err = t.c.Stat(tmp); return }, // renaming keeps its time
	)
	if err != nil {
		return saved{}, err
	}
	result := saved{FileInfo: written}
	if now == nil {
		err = t.c.Rename(tmp, dst)
	} else {
		if !sameOwner(now, written) {
			uid, gid := owner(now)
			if t.c.Chown(tmp, uid, gid) != nil {
				result.newOwner = true
				// Keeping at least the group is often allowed.
				mine, _ := owner(written)
				_ = t.c.Chown(tmp, mine, gid)
			}
		}
		if old == nil || now.Mode().Perm() != old.Mode().Perm() {
			if err := chmod(now); err != nil {
				return saved{}, err
			}
		}
		err = t.c.PosixRename(tmp, dst)
	}
	if err != nil {
		return saved{}, err
	}
	done = true
	return result, nil
}
