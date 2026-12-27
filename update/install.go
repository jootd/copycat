package update

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	maxArchive = 64 << 20
	maxProgram = 256 << 20
)

// Install replaces the program at path with the newest release. If anything
// fails, the old program stays as it was.
func (m *Module) Install(ctx context.Context, path string, out io.Writer) error {
	if m.version == "" {
		return errors.New("this is a development build, so it can't update itself. Build it again, or install a release from " + source)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	latest, _ := newest(ctx)
	if latest == "" {
		return errors.New("could not find out the newest version. Check your internet connection and try again")
	}
	if !newer(latest, m.version) {
		fmt.Fprintf(out, "copycat %s is the newest version.\n", plain(m.version))
		return nil
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	old, err := os.Stat(path)
	if err != nil {
		return err
	}
	// Beside the old program, so that they can be swapped in one step.
	f, err := os.CreateTemp(filepath.Dir(path), ".copycat-update-")
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("you aren't allowed to change %s, so nothing was updated. Update it the way it was installed", path)
	} else if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()

	fmt.Fprintf(out, "Downloading copycat %s\n", plain(latest))
	from := source + "/releases/download/" + latest + "/"
	name := fmt.Sprintf("copycat-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	sums, err := download(ctx, from+"checksums.txt", 1<<20)
	if err != nil {
		return err
	}
	archive, err := download(ctx, from+name, maxArchive)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(archive); checksum(sums, name) != hex.EncodeToString(sum[:]) {
		return errors.New("the download does not match its checksum. Nothing was updated")
	}
	if err := unpack(archive, f); err != nil {
		return fmt.Errorf("the download is damaged. Nothing was updated: %w", err)
	}
	if err := errors.Join(f.Chmod(old.Mode().Perm()), f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := try(ctx, f.Name(), latest); err != nil {
		return fmt.Errorf("the new version does not work on this computer. Nothing was updated: %w", err)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	fmt.Fprintf(out, "Updated copycat from %s to %s. Restart any copycat that is still running.\n", plain(m.version), plain(latest))
	return nil
}

func download(ctx context.Context, url string, limit int64) ([]byte, error) {
	resp, err := get(ctx, http.DefaultClient, http.MethodGet, url)
	if err != nil {
		return nil, fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download failed: %s for %s", resp.Status, url)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download failed: %w", err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("download failed: %s is too large", url)
	}
	return b, nil
}

// checksum finds a file in the output of sha256sum.
func checksum(sums []byte, name string) string {
	for lines := bufio.NewScanner(bytes.NewReader(sums)); lines.Scan(); {
		if f := strings.Fields(lines.Text()); len(f) == 2 && f[1] == name {
			return f[0]
		}
	}
	return ""
}

// unpack copies only the program itself, whatever else is in the archive.
func unpack(archive []byte, to io.Writer) error {
	z, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return err
	}
	for files := tar.NewReader(z); ; {
		h, err := files.Next()
		if err == io.EOF {
			return errors.New("it does not contain copycat")
		} else if err != nil {
			return err
		}
		if h.Name != "copycat" || h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > maxProgram {
			return errors.New("the program is too large")
		}
		_, err = io.Copy(to, files)
		return err
	}
}

// try starts the new program once, to see that it runs and is what it should be.
func try(ctx context.Context, program, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, program, "-version").Output()
	if err != nil {
		return err
	}
	if got, want := strings.TrimSpace(string(b)), "copycat "+plain(version); got != want {
		return fmt.Errorf("it says %.60q instead of %q", got, want)
	}
	return nil
}
