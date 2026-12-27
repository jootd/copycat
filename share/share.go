// Package share makes copycat reachable from the internet for a limited time,
// with the server itself as the relay:
//
//	visitor -> server:443 -> systemd's forwarder -> SSH -> copycat
//
// TLS ends in copycat, so the server only carries encrypted data. Everything
// set up on the server is temporary and is removed again.
package share

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"copycat/remote"
)

var (
	//go:embed check.sh
	checkScript string
	//go:embed hold.sh
	holdScript string
)

const (
	beat    = 10 * time.Second // the server gives up after 45 seconds of silence
	restore = time.Minute      // how long to try after losing the connection
	slack   = 2 * time.Minute  // the server's own timer runs this much longer
)

type Options struct {
	For      time.Duration
	Dir      string                                // where certificates are kept
	Say      func(string)                          // progress, for the user
	Accept   func(terms string) bool               // asks about the certificate service's terms
	Password func(context.Context) (string, error) // asks for the sudo password
}

// Share is a link that is, or was, open.
type Share struct {
	Host string // the address visitors use
	Ends time.Time

	o      Options
	conn   *remote.SSH
	server map[string]string // what check.sh found
	id     string
	certs  *certs
	http   *http.Server

	mu      sync.Mutex
	handler http.Handler
	hold    *hold
	ln      net.Listener

	life context.Context
	stop context.CancelCauseFunc
	done chan struct{}
}

// Open sets everything up and returns once visitors can connect. They get an
// error until Serve is called. The time limit starts now.
func Open(ctx context.Context, conn *remote.SSH, o Options) (*Share, error) {
	s := &Share{o: o, conn: conn, id: strings.ToLower(rand.Text()[:10]), done: make(chan struct{})}
	if err := s.check(ctx); err != nil {
		return nil, err
	}
	s.life, s.stop = context.WithCancelCause(context.WithoutCancel(ctx))
	s.http = &http.Server{
		Handler:           http.HandlerFunc(s.serve),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          log.New(io.Discard, "", 0), // the internet is full of scanners
		BaseContext:       func(net.Listener) context.Context { return s.life },
		TLSConfig:         &tls.Config{GetCertificate: s.certs.get, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1", "acme-tls/1"}},
	}
	if err := s.open(ctx); err != nil {
		s.close(err)
		return nil, err
	}
	s.Ends = time.Now().Round(0).Add(o.For)
	go s.watch()
	return s, nil
}

func (s *Share) check(ctx context.Context) error {
	limited, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := s.conn.Exec(limited, checkScript)
	if err != nil {
		return err
	}
	s.server = map[string]string{}
	for line := range strings.Lines(string(out)) {
		if line, ok := strings.CutPrefix(strings.TrimSpace(line), "@@"); ok {
			key, value, _ := strings.Cut(line, "=")
			s.server[key] = value
		}
	}
	switch v := s.server; {
	case v["proxy"] == "":
		return errors.New("sharing needs a server that runs systemd, including its systemd-socket-proxyd program")
	case v["missing"] != "":
		return fmt.Errorf("sharing needs the %q command on the server", v["missing"])
	case v["busy"] != "":
		return errors.New("port 443 on the server is already in use, probably by a web server, and sharing needs it")
	case v["admin"] == "":
		return errors.New("sharing needs root access or sudo on the server")
	}
	if s.Host, err = s.conn.Address(ctx, s.server["address"]); err != nil {
		return err
	}
	s.certs, err = newCerts(s.Host, s.o.Dir, s.o.Accept)
	return err
}

// open connects visitors to copycat, and is called again after a lost
// connection.
func (s *Share) open(ctx context.Context) error {
	left := s.o.For
	if !s.Ends.IsZero() {
		left = time.Until(s.Ends)
	}
	if !s.certs.load(time.Now().Add(left + slack)) {
		if err := s.certs.placeholder(); err != nil {
			return err
		}
	}
	ln, port, err := s.conn.Listen(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()
	go func() { _ = s.http.ServeTLS(ln, "", "") }()

	h, err := s.start(ctx, port, left+slack)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.hold = h
	s.mu.Unlock()
	if err := s.reachable(ctx); err != nil {
		return err
	}
	if !s.certs.load(time.Now().Add(left + slack)) {
		s.o.Say("Getting an HTTPS certificate for " + s.Host + "…")
		limited, cancel := context.WithTimeout(ctx, 3*time.Minute) // includes reading the terms
		defer cancel()
		if err := s.certs.issue(limited); err != nil {
			return fmt.Errorf("no HTTPS certificate: %w", err)
		}
	}
	return nil
}

// reachable connects the way a visitor would and expects our own certificate.
func (s *Share) reachable(ctx context.Context) error {
	want, _ := s.certs.get(&tls.ClientHelloInfo{})
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: &tls.Config{
		InsecureSkipVerify: true, // replaced by the stricter comparison below
		VerifyConnection: func(cs tls.ConnectionState) error {
			if !bytes.Equal(cs.PeerCertificates[0].Raw, want.Certificate[0]) {
				return errors.New("something else answers there")
			}
			return nil
		},
	}}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(s.Host, "443"))
	if err != nil {
		return fmt.Errorf("port 443 of %s can't be reached from here, so visitors couldn't open the link. Check the firewall of the server and of your hosting provider: %w", s.Host, err)
	}
	return c.Close()
}

// Serve starts answering visitors.
func (s *Share) Serve(h http.Handler) {
	s.mu.Lock()
	s.handler = h
	s.mu.Unlock()
}

func (s *Share) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	h := s.handler
	s.mu.Unlock()
	if h == nil {
		http.Error(w, "not ready yet", http.StatusServiceUnavailable)
		return
	}
	h.ServeHTTP(w, r)
}

// Life ends when the sharing does.
func (s *Share) Life() context.Context { return s.life }

// Done is closed when everything has been removed. Reason then says why.
func (s *Share) Done() <-chan struct{} { return s.done }
func (s *Share) Reason() error         { return context.Cause(s.life) }

var ErrTime = errors.New("the time is up")

// Close removes the link and waits until that is done.
func (s *Share) Close(why error) {
	s.stop(why)
	<-s.done
}

func (s *Share) close(why error) (clean bool) {
	s.stop(why)
	_ = s.http.Close() // also ends requests that are running
	s.mu.Lock()
	h, ln := s.hold, s.ln
	s.mu.Unlock()
	if ln != nil {
		ln.Close()
	}
	return h == nil || h.end()
}

// watch keeps the link up until it is time to end it.
func (s *Share) watch() {
	defer close(s.done)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.life.Done():
		case <-tick.C:
			// Not a timer: those stop while the computer sleeps.
			if !time.Now().Round(0).Before(s.Ends) {
				s.stop(ErrTime)
				break
			}
			select {
			case <-s.hold.gone:
				s.restore()
			default:
			}
			continue
		}
		if !s.close(nil) {
			s.o.Say("The server didn't confirm that the link was removed. It removes it by itself within a minute, and at the latest shortly after " + s.Ends.Format("15:04") + ".")
		}
		return
	}
}

func (s *Share) restore() {
	s.o.Say("The connection was lost. Restoring the shared link…")
	ctx, cancel := context.WithTimeout(s.life, restore)
	defer cancel()
	for {
		s.mu.Lock()
		h, ln := s.hold, s.ln
		s.mu.Unlock()
		ln.Close()
		h.end()
		err := s.open(ctx)
		if err == nil {
			s.o.Say("The shared link works again.")
			return
		}
		select {
		case <-ctx.Done():
			s.stop(fmt.Errorf("the connection could not be restored: %w", err))
			return
		case <-time.After(3 * time.Second):
		}
	}
}

// hold is the script on the server that keeps port 443 open.
type hold struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	gone chan struct{} // closed when the script has ended
	once sync.Once
	ok   bool // it confirmed that everything is removed
}

func (s *Share) start(ctx context.Context, port int, limit time.Duration) (*hold, error) {
	prefix := ""
	if s.server["admin"] != "root" {
		prefix = "sudo -S -p @@password@@"
	}
	cmd := s.conn.Command(context.WithoutCancel(ctx), prefix, holdScript, s.id, s.server["proxy"], fmt.Sprint(port), fmt.Sprint(int(limit.Seconds())))
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	r, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, w // sudo asks on stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h := &hold{cmd: cmd, in: in, gone: make(chan struct{})}
	go func() { w.CloseWithError(cmd.Wait()) }()

	const prompt = "@@password@@"
	words := make(chan string)
	go func() {
		defer close(h.gone)
		defer close(words)
		sc := bufio.NewScanner(r)
		sc.Split(func(b []byte, end bool) (int, []byte, error) {
			// The prompt has no newline after it.
			if i := bytes.Index(b, []byte(prompt)); i >= 0 {
				return i + len(prompt), []byte(prompt), nil
			}
			return bufio.ScanLines(b, end)
		})
		for sc.Scan() {
			if sc.Text() == "@@gone" {
				h.ok = true
				continue
			}
			select {
			case words <- sc.Text():
			case <-time.After(5 * time.Second): // nobody is interested any more
			}
		}
	}()

	said := ""
	timeout := time.NewTimer(30 * time.Second)
	for {
		select {
		case <-ctx.Done():
			h.end()
			return nil, ctx.Err()
		case <-timeout.C:
			h.end()
			return nil, errors.New("the server took too long to open port 443")
		case line, open := <-words:
			switch {
			case !open:
				h.end()
				if strings.Contains(said, "Address already in use") {
					said = "port 443 is already in use"
				}
				return nil, fmt.Errorf("the server could not open port 443: %s", strings.TrimSpace(said))
			case line == prompt:
				password, err := s.o.Password(ctx)
				if err != nil {
					h.end()
					return nil, err
				}
				if _, err := io.WriteString(in, password+"\n"); err != nil {
					h.end()
					return nil, err
				}
				timeout.Reset(30 * time.Second)
			case line == "@@ready":
				go h.beat()
				return h, nil
			default:
				said += strings.TrimPrefix(line, "@@failed ") + " "
			}
		}
	}
}

func (h *hold) beat() {
	for {
		if _, err := io.WriteString(h.in, ".\n"); err != nil {
			return
		}
		select {
		case <-h.gone:
			return
		case <-time.After(beat):
		}
	}
}

// end tells the script to clean up and reports whether it confirmed that.
func (h *hold) end() bool {
	h.once.Do(func() {
		_ = h.in.Close()
		select {
		case <-h.gone:
		case <-time.After(10 * time.Second):
			_ = h.cmd.Process.Kill()
			<-h.gone
		}
	})
	return h.ok
}
