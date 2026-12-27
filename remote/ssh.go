package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/pkg/sftp"
)

// SSH drives the system ssh command. One authenticated master connection is
// shared by the file browser and every terminal (OpenSSH ControlMaster), so the
// user's keys, agent, ~/.ssh/config, known_hosts and 2FA all work unchanged.
type SSH struct {
	host string
	args []string // extra ssh options, e.g. -p 2222
	dir  string   // private directory holding the control socket

	mu     sync.Mutex
	client *sftp.Client
	closed bool
}

// NewSSH prepares a connection. Call Connect before using it.
func NewSSH(host string, args []string) (*SSH, error) {
	if host == "" || strings.HasPrefix(host, "-") {
		return nil, fmt.Errorf("invalid host %q", host)
	}
	// Unix socket paths are limited to about 100 bytes and macOS's own temp
	// directory is long, so use /tmp. MkdirTemp makes the directory mode 0700.
	dir, err := os.MkdirTemp("/tmp", "copycat-")
	if err != nil {
		return nil, err
	}
	return &SSH{host: host, args: args, dir: dir}, nil
}

func (s *SSH) Target() string { return s.host }

func (s *SSH) options(extra ...string) []string {
	out := []string{
		"-S", filepath.Join(s.dir, "s"),
		// Config meant for interactive logins must not leak into ours.
		"-o", "RemoteCommand=none",
		"-o", "ClearAllForwardings=yes",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
	}
	out = append(out, s.args...)
	return append(out, extra...)
}

// Connect authenticates. ssh asks for passwords, codes and host key
// confirmation in the user's own terminal; copycat never sees them.
func (s *SSH) Connect(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "ssh", s.options("-M", "-o", "ControlPersist=no", "-N", "-f", "--", s.host)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ssh could not connect to %s: %w", s.host, err)
	}
	return nil
}

func (s *SSH) masterAlive(ctx context.Context) bool {
	return exec.CommandContext(ctx, "ssh", s.options("-O", "check", "--", s.host)...).Run() == nil
}

// reconnect restores a dropped master without prompting, which works for keys
// and agents. Passwords cannot be asked for here.
func (s *SSH) reconnect(ctx context.Context) error {
	// The backgrounded master keeps stderr open, so a pipe would never reach
	// EOF. A file does not have that problem.
	log, err := os.CreateTemp(s.dir, "log-")
	if err != nil {
		return err
	}
	defer os.Remove(log.Name())
	defer log.Close()
	_ = os.Remove(filepath.Join(s.dir, "s"))
	cmd := exec.CommandContext(ctx, "ssh", s.options("-M", "-o", "ControlPersist=no",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-N", "-f", "--", s.host)...)
	cmd.Stderr = log
	if err := cmd.Run(); err != nil {
		msg, _ := os.ReadFile(log.Name())
		return fmt.Errorf("connection lost and could not be restored, restart copycat to log in again: %s",
			strings.TrimSpace(string(msg)))
	}
	return nil
}

// ready makes sure the shared connection is up. The caller holds s.mu.
func (s *SSH) ready(ctx context.Context) error {
	if s.closed {
		return errors.New("copycat is shutting down")
	}
	// The connection outlives the request that happened to open it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if s.masterAlive(ctx) {
		return nil
	}
	return s.reconnect(ctx)
}

const maxOutput = 16 << 20

func (s *SSH) Exec(ctx context.Context, script string, args ...string) ([]byte, error) {
	s.mu.Lock()
	err := s.ready(ctx)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	// Going through sh means the user's login shell can be anything. The braces
	// make sh read the whole script first, so no command can swallow the rest.
	command := "sh -s --"
	for _, a := range args {
		command += " " + quote(a)
	}
	cmd := exec.CommandContext(ctx, "ssh", s.options("-T", "-o", "BatchMode=yes", "--", s.host, command)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader("{\n" + script + "\n} </dev/null\n")
	out, stderr := &limited{max: maxOutput}, &limited{max: 4 << 10}
	cmd.Stdout, cmd.Stderr = out, stderr
	err = cmd.Run()
	switch {
	case ctx.Err() != nil:
		return nil, fmt.Errorf("the server took too long to answer: %w", ctx.Err())
	case err != nil:
		return nil, fmt.Errorf("command on the server failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	case out.over:
		return nil, errors.New("the server sent too much data")
	}
	return out.Bytes(), nil
}

// limited keeps the first max bytes and discards the rest.
type limited struct {
	bytes.Buffer
	max  int
	over bool
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.max - l.Len(); len(p) > room {
		l.over = true
		l.Buffer.Write(p[:room])
	} else {
		l.Buffer.Write(p)
	}
	return len(p), nil
}

func (s *SSH) Files(ctx context.Context) (*sftp.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		return s.client, nil
	}
	if err := s.ready(ctx); err != nil {
		return nil, err
	}

	cmd := exec.Command("ssh", s.options("-o", "BatchMode=yes", "-s", "--", s.host, "sftp")...)
	// Own process group: Ctrl-C reaches copycat only, which then cleans up.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stop := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
	client, err := sftp.NewClientPipe(out, in, sftp.UseConcurrentWrites(true))
	stop.Stop()
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("the server did not start SFTP: %w", err)
	}
	s.client = client
	go func() {
		_ = client.Wait()
		s.mu.Lock()
		if s.client == client {
			s.client = nil
		}
		s.mu.Unlock()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	return client, nil
}

func (s *SSH) Shell(dir string, cols, rows uint16) (Terminal, error) {
	args := s.options("-tt", "--", s.host)
	if dir != "" {
		args = append(args, "cd "+quote(dir)+`; exec "$SHELL" -l`)
	}
	cmd := exec.Command("ssh", args...)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return nil, err
	}
	return &shell{File: f, cmd: cmd}, nil
}

// Close ends the shared connection and everything running over it.
func (s *SSH) Close() error {
	s.mu.Lock()
	s.closed = true
	client := s.client
	s.client = nil
	s.mu.Unlock()
	if client != nil {
		_ = client.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "ssh", s.options("-O", "exit", "--", s.host)...).Run()
	return os.RemoveAll(s.dir)
}

type shell struct {
	*os.File
	cmd  *exec.Cmd
	once sync.Once
}

func (t *shell) Resize(cols, rows uint16) error {
	return pty.Setsize(t.File, &pty.Winsize{Cols: cols, Rows: rows})
}

func (t *shell) Close() error {
	var err error
	t.once.Do(func() {
		// SIGHUP is what closing a terminal window sends.
		_ = t.cmd.Process.Signal(syscall.SIGHUP)
		err = t.File.Close()
		kill := time.AfterFunc(3*time.Second, func() { _ = t.cmd.Process.Kill() })
		go func() { _ = t.cmd.Wait(); kill.Stop() }()
	})
	return err
}

// quote makes s one literal word for a POSIX shell.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
