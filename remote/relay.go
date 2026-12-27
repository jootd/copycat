package remote

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Listen opens a port on the server that only programs there can reach, like
// ssh -R, and returns a listener for its connections. Closing the listener
// closes the port. It does not survive a lost connection.
func (s *SSH) Listen(ctx context.Context) (net.Listener, int, error) {
	s.mu.Lock()
	err := s.ready(ctx)
	s.mu.Unlock()
	if err != nil {
		return nil, 0, err
	}
	// A socket in our private directory, so nothing else here can connect.
	f, err := os.CreateTemp(s.dir, "r")
	if err != nil {
		return nil, 0, err
	}
	f.Close()
	path := f.Name()
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, 0, err
	}
	// The user's own configuration is left out: its forwards would be opened
	// too, and ClearAllForwardings would also clear ours.
	control := func(ctx context.Context, action string) ([]byte, error) {
		return exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-S", filepath.Join(s.dir, "s"), "-O", action,
			"-R", "127.0.0.1:0:"+path, "--", s.host).CombinedOutput()
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := control(ctx, "forward")
	words := strings.Fields(string(out))
	if err != nil || len(words) == 0 {
		ln.Close()
		return nil, 0, fmt.Errorf("the server refused SSH port forwarding: %s", strings.TrimSpace(string(out)))
	}
	port, err := strconv.Atoi(words[len(words)-1])
	if err != nil {
		ln.Close()
		return nil, 0, fmt.Errorf("unexpected answer from ssh: %s", out)
	}
	return &relayed{Listener: ln, cancel: func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = control(ctx, "cancel") // also with port 0: ssh wants the original request
	}}, port, nil
}

type relayed struct {
	net.Listener
	cancel func()
}

func (r *relayed) Close() error {
	err := r.Listener.Close()
	if !errors.Is(err, net.ErrClosed) {
		r.cancel()
	}
	return err
}

// Command prepares a long-running script on the server. Unlike with Exec, its
// input and output belong to the caller. prefix is put before it, such as
// "sudo". args become $1, $2 and so on.
func (s *SSH) Command(ctx context.Context, prefix, script string, args ...string) *exec.Cmd {
	// Encoded, because every login shell reads quotes and newlines differently.
	line := strings.TrimSpace(prefix+" sh -c") + ` 'eval "$(echo ` + base64.StdEncoding.EncodeToString([]byte(script)) + ` | base64 -d)"' sh`
	for _, a := range args {
		line += " " + quote(a)
	}
	cmd := exec.CommandContext(ctx, "ssh", s.options("-T", "-o", "BatchMode=yes", "--", s.host, line)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl-C reaches copycat only
	cmd.WaitDelay = time.Second
	return cmd
}

// Address finds the public IPv4 address of the server. seen is the address the
// server itself was reached at, which is a private one behind NAT.
func (s *SSH) Address(ctx context.Context, seen string) (string, error) {
	public := func(a netip.Addr) bool {
		a = a.Unmap()
		return a.Is4() && a.IsGlobalUnicast() && !a.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(a)
	}
	if a, err := netip.ParseAddr(seen); err == nil && public(a) {
		return a.Unmap().String(), nil
	}
	out, err := exec.CommandContext(ctx, "ssh", s.options("-G", "--", s.host)...).Output()
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(out)) {
		if host, ok := strings.CutPrefix(strings.TrimSpace(line), "hostname "); ok {
			found, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
			if err != nil {
				return "", err
			}
			for _, a := range found {
				if public(a) {
					return a.Unmap().String(), nil
				}
			}
		}
	}
	return "", errors.New("the server has no public IPv4 address, so visitors could not reach it")
}
