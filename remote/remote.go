// Package remote defines what copycat needs from a server. Features depend on
// this package only, so another transport can replace SSH without touching them.
package remote

import (
	"context"
	"io"

	"github.com/pkg/sftp"
)

// Conn is a connection to one server.
type Conn interface {
	// Target is the human-readable name of the server, e.g. "me@host".
	Target() string
	// Files returns a live SFTP client, reconnecting if the last one died.
	Files(ctx context.Context) (*sftp.Client, error)
	// Shell starts an interactive login shell in dir (empty means home).
	Shell(dir string, cols, rows uint16) (Terminal, error)
	// Exec runs a POSIX shell script and returns what it prints. args become
	// $1, $2 and so on, and are never interpreted by a shell. The caller sets
	// the time limit through ctx.
	Exec(ctx context.Context, script string, args ...string) ([]byte, error)
}

// Terminal is a running interactive shell. Close ends it.
type Terminal interface {
	io.ReadWriteCloser
	Resize(cols, rows uint16) error
}
