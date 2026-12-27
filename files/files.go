// Package files is the file browser feature: list, transfer, edit and organise
// files below one directory on the server.
package files

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"copycat/remote"
	"copycat/server"

	"github.com/pkg/sftp"
)

type Module struct {
	conn remote.Conn
	root string
}

// New opens dir on the server. An empty dir, "~" and "~/x" are relative to the
// SSH user's home.
func New(ctx context.Context, conn remote.Conn, dir string) (*Module, error) {
	c, err := conn.Files(ctx)
	if err != nil {
		return nil, err
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		dir = strings.TrimLeft(dir[1:], "/")
	}
	if dir == "" {
		dir = "."
	}
	root, err := c.RealPath(dir)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", dir, err)
	}
	fi, err := c.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", root, err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", root)
	}
	return &Module{conn: conn, root: root}, nil
}

func (m *Module) Name() string { return "files" }

// Root is the absolute path of the shared directory.
func (m *Module) Root() string { return m.root }

// Resolve maps a browser path to an absolute one, refusing to leave the root.
func (m *Module) Resolve(ctx context.Context, rel string) (string, error) {
	c, err := m.conn.Files(ctx)
	if err != nil {
		return "", err
	}
	return tree{c, m.root}.resolve(rel)
}

func (m *Module) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/files", m.with(m.list))
	mux.HandleFunc("DELETE /api/files", m.with(m.remove))
	mux.HandleFunc("GET /api/files/content", m.with(m.download))
	mux.HandleFunc("PUT /api/files/content", m.with(m.upload))
	mux.HandleFunc("GET /api/files/zip", m.with(m.zip))
	mux.HandleFunc("POST /api/files/mkdir", m.with(m.mkdir))
	mux.HandleFunc("POST /api/files/rename", m.with(m.rename))
	mux.HandleFunc("POST /api/files/check", m.with(m.check))
}

// with supplies the directory tree and turns returned errors into responses.
// A handler must not return an error after it has started writing a body.
func (m *Module) with(h func(tree, http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := m.conn.Files(r.Context())
		if err != nil {
			server.Error(w, http.StatusBadGateway, err)
			return
		}
		if err := h(tree{c, m.root}, w, r); err != nil {
			server.Error(w, status(err), err)
		}
	}
}

func status(err error) int {
	switch {
	case errors.Is(err, errExists), errors.Is(err, errChanged):
		return http.StatusConflict
	case errors.Is(err, errOutside), errors.Is(err, errRoot), errors.Is(err, fs.ErrPermission):
		return http.StatusForbidden
	case errors.Is(err, fs.ErrNotExist):
		return http.StatusNotFound
	case errors.Is(err, errIsDir), errors.Is(err, errInside), errors.Is(err, errBadRequest):
		return http.StatusBadRequest
	case errors.Is(err, sftp.ErrSSHFxConnectionLost):
		return http.StatusBadGateway
	}
	return http.StatusInternalServerError
}

var errBadRequest = errors.New("bad request")

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(v); err != nil {
		return fmt.Errorf("%w: %v", errBadRequest, err)
	}
	return nil
}

func (m *Module) list(t tree, w http.ResponseWriter, r *http.Request) error {
	entries, err := t.list(r.FormValue("path"))
	if err != nil {
		return err
	}
	server.JSON(w, http.StatusOK, map[string]any{"root": m.root, "entries": entries})
	return nil
}

func (m *Module) remove(t tree, w http.ResponseWriter, r *http.Request) error {
	if err := t.remove(r.URL.Query().Get("path")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Module) mkdir(t tree, w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Path    string
		Parents bool
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if err := t.mkdir(in.Path, in.Parents); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Module) rename(t tree, w http.ResponseWriter, r *http.Request) error {
	var in struct{ From, To string }
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if err := t.rename(in.From, in.To); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// check reports which of the given paths exist, so the page can ask about
// replacing files before it sends any data.
func (m *Module) check(t tree, w http.ResponseWriter, r *http.Request) error {
	var in struct{ Paths []string }
	if err := decode(w, r, &in); err != nil {
		return err
	}
	found := []string{}
	for _, rel := range in.Paths {
		p, err := t.resolve(rel)
		if err != nil {
			return err
		}
		ok, err := t.exists(p)
		if err != nil {
			return err
		}
		if ok {
			found = append(found, rel)
		}
	}
	server.JSON(w, http.StatusOK, map[string]any{"existing": found})
	return nil
}

// Only these are ever shown inline. Anything else, notably HTML and SVG, could
// run script with access to the API, so it is always sent as a download.
var inlineTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif",
}

func (m *Module) download(t tree, w http.ResponseWriter, r *http.Request) error {
	rel := r.FormValue("path")
	var p string
	var fi fs.FileInfo
	err := together(
		func() (err error) { p, err = t.resolve(rel); return },
		func() (err error) { fi, err = t.c.Stat(t.join(rel)); return },
	)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return errIsDir
	}
	if !fi.Mode().IsRegular() {
		// Opening a pipe or device could block forever.
		return fmt.Errorf("%w: not a regular file", errBadRequest)
	}
	f, err := t.c.Open(p)
	if err != nil {
		return err
	}
	defer func() { go f.Close() }() // nobody needs to wait for this

	// A small file is read in one go, which saves the round trips that finding
	// its size and its end would take.
	var small []byte
	if size := fi.Size(); size > 0 && size <= 1<<20 {
		small = make([]byte, size)
		n, err := f.ReadAt(small, 0)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		small = small[:n] // files in /sys claim to be bigger than they are
	}

	h := w.Header()
	typ := inlineTypes[strings.ToLower(path.Ext(p))]
	if typ != "" && r.FormValue("inline") == "1" {
		h.Set("Content-Type", typ)
	} else {
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", attachment(path.Base(path.Clean("/"+rel))))
	}
	h.Set("X-Mtime", strconv.FormatInt(fi.ModTime().Unix(), 10))
	// /proc and similar report size 0 for files that have content.
	if fi.Size() > 0 {
		h.Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	}
	if small != nil {
		h.Set("Content-Length", strconv.Itoa(len(small)))
		_, _ = w.Write(small)
		return nil
	}
	// WriteTo issues parallel reads, which matters a lot on slow links.
	if _, err := f.WriteTo(w); err != nil {
		abort(r, "download", p, err)
	}
	return nil
}

func attachment(name string) string {
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": name}); v != "" {
		return v
	}
	return "attachment"
}

// abort cuts the connection so the browser reports a failed download instead of
// keeping a truncated file.
func abort(r *http.Request, what, p string, err error) {
	if r.Context().Err() == nil {
		log.Printf("%s %s: %v", what, p, err)
	}
	panic(http.ErrAbortHandler)
}

func (m *Module) upload(t tree, w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	o := writeOptions{overwrite: q.Get("overwrite") == "1"}
	if s := q.Get("mtime"); s != "" {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return fmt.Errorf("%w: mtime", errBadRequest)
		}
		o.ifMtime = &v
	}
	file, err := t.write(q.Get("path"), r.Body, r.ContentLength, o)
	if err != nil {
		return err
	}
	server.JSON(w, http.StatusOK, map[string]any{"mtime": file.ModTime().Unix(), "size": file.Size(), "newOwner": file.newOwner})
	return nil
}

// zip streams one folder, or several files and folders when path is repeated.
// Symlinks and special files inside folders are left out.
func (m *Module) zip(t tree, w http.ResponseWriter, r *http.Request) error {
	type source struct{ path, prefix string }
	var sources []source
	paths := r.URL.Query()["path"]
	if len(paths) == 0 {
		paths = []string{""}
	}
	for _, rel := range paths {
		p, err := t.resolve(rel)
		if err != nil {
			return err
		}
		fi, err := t.c.Stat(p)
		if err != nil {
			return err
		}
		if len(paths) == 1 && !fi.IsDir() {
			return fmt.Errorf("%w: not a folder", errBadRequest)
		}
		prefix := ""
		if len(paths) > 1 {
			prefix = path.Base(path.Clean("/" + rel))
		}
		sources = append(sources, source{p, prefix})
	}
	name := path.Base(path.Join(m.root, path.Clean("/"+paths[0])))
	if len(paths) > 1 {
		name = path.Base(path.Join(m.root, path.Dir(path.Clean("/"+paths[0]))))
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", attachment(name+".zip"))
	z := zip.NewWriter(w)
	for _, src := range sources {
		for walk := t.c.Walk(src.path); walk.Step(); {
			if err := walk.Err(); err != nil {
				abort(r, "zip", walk.Path(), err)
			}
			if err := r.Context().Err(); err != nil {
				abort(r, "zip", src.path, err)
			}
			inside := path.Join(src.prefix, strings.TrimPrefix(walk.Path(), src.path))
			inside = strings.TrimPrefix(inside, "/")
			if inside == "" {
				continue
			}
			if err := addToZip(z, t.c, inside, walk.Path(), walk.Stat()); err != nil {
				abort(r, "zip", walk.Path(), err)
			}
		}
	}
	if err := z.Close(); err != nil {
		abort(r, "zip", name, err)
	}
	return nil
}

func addToZip(z *zip.Writer, c *sftp.Client, name, p string, fi fs.FileInfo) error {
	if !fi.IsDir() && !fi.Mode().IsRegular() {
		return nil
	}
	h, err := zip.FileInfoHeader(fi)
	if err != nil {
		return err
	}
	h.Name = name
	if fi.IsDir() {
		h.Name += "/"
		_, err = z.CreateHeader(h)
		return err
	}
	h.Method = zip.Deflate
	dst, err := z.CreateHeader(h)
	if err != nil {
		return err
	}
	f, err := c.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(dst, f)
	return err
}
