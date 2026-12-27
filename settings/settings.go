// Package settings remembers the user's preferences on their own computer. The
// browser cannot: the page's port, and so its storage, changes on every run.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"copycat/server"
)

// Settings holds every preference. Zero values are the defaults.
type Settings struct {
	Vim bool `json:"vim"`
}

type Module struct {
	path string
	mu   sync.Mutex
}

// New stores settings in the file at path, which need not exist yet.
func New(path string) *Module { return &Module{path: path} }

// DefaultPath is copycat/settings.json in the user's configuration directory.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "copycat", "settings.json"), nil
}

func (m *Module) Name() string { return "settings" }

func (m *Module) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		server.JSON(w, http.StatusOK, m.load())
	})
	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var s Settings
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		d.DisallowUnknownFields()
		if err := d.Decode(&s); err != nil {
			server.Error(w, http.StatusBadRequest, fmt.Errorf("invalid settings: %w", err))
			return
		}
		if err := m.save(s); err != nil {
			server.Error(w, http.StatusInternalServerError, fmt.Errorf("settings could not be saved: %w", err))
			return
		}
		server.JSON(w, http.StatusOK, s)
	})
}

// load falls back to the defaults: preferences must never stop copycat working.
func (m *Module) load() Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := os.ReadFile(m.path)
	if errors.Is(err, fs.ErrNotExist) {
		return Settings{}
	}
	var s Settings
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		log.Printf("settings ignored: %v", err)
		return Settings{}
	}
	return s
}

func (m *Module) save(s Settings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Write beside the old file and swap, so a crash cannot leave half a file.
	f, err := os.CreateTemp(dir, ".settings-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), m.path)
}
