package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"copycat/files"
	"copycat/processes"
	"copycat/remote"
	"copycat/server"
	"copycat/services"
	"copycat/share"
	"copycat/web"

	"golang.org/x/term"
)

func checkShare(limit time.Duration, dir string) error {
	switch {
	case limit == 0:
		return nil
	case limit < time.Minute || limit > 24*time.Hour:
		return errors.New("-share takes a time from 1m to 24h")
	case dir == "":
		return errors.New("choose the folder to share, such as user@host:/var/www. Without one, your whole home folder would be shared, including SSH keys")
	}
	return nil
}

// shared is an open link.
type shared struct {
	*share.Share
	url string
}

func openShare(ctx context.Context, conn *remote.SSH, browser *files.Module, limit time.Duration, dir string) (*shared, error) {
	fmt.Println("Setting up the shared link…")
	open, err := share.Open(ctx, conn, share.Options{
		For: limit,
		Dir: dir,
		Say: func(s string) { fmt.Println(s) },
		Accept: func(terms string) bool {
			return confirm(ctx, "The certificate comes from Let's Encrypt, a free public service. Its terms:\n  "+terms+
				"\nCertificates are listed publicly, so this server's address will be too.\nAccept?")
		},
		Password: func(ctx context.Context) (string, error) {
			return askPassword(ctx, "Password for sudo on the server: ")
		},
	})
	if err != nil {
		return nil, err
	}
	// Visitors only look: no terminal, no Docker, nothing that needs sudo, and
	// not the user's own settings.
	svc := services.New(conn, false)
	svc.NoSudo = true
	entrance := server.NewShared(server.Access{Host: open.Host, Target: conn.Target(), Ends: open.Ends, Life: open.Life(),
		Visit: func() { fmt.Printf("%s  Someone opened the shared link.\n", time.Now().Format("15:04:05")) },
	}, web.Static(), browser, processes.New(conn, false), svc)
	open.Serve(entrance)
	go func() {
		<-open.Done()
		if ctx.Err() == nil {
			fmt.Printf("%s  The shared link was removed: %v. You are still connected.\n", time.Now().Format("15:04:05"), open.Reason())
		}
	}()
	return &shared{open, "https://" + open.Host + entrance.Path()}, nil
}

func (s *shared) print() {
	fmt.Printf("\nShared link, for anyone:\n\n  %s\n\n", s.url)
	fmt.Println("View only. Visitors can read every file in this folder, the commands of running\nprocesses and service logs, including any passwords in them.")
	fmt.Printf("It ends at %s, or when copycat closes.\n", s.Ends.Format("15:04"))
}

// answer runs a blocking read from the user's terminal so Ctrl-C can end it.
func answer[T any](ctx context.Context, read func() (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	c := make(chan result, 1)
	go func() { v, err := read(); c <- result{v, err} }()
	select {
	case r := <-c:
		return r.v, r.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

func confirm(ctx context.Context, question string) bool {
	fmt.Print("\n", question, " [y/N] ")
	line, err := answer(ctx, func() (string, error) { return bufio.NewReader(os.Stdin).ReadString('\n') })
	fmt.Println()
	line = strings.ToLower(strings.TrimSpace(line))
	return err == nil && (line == "y" || line == "yes")
}

func askPassword(ctx context.Context, prompt string) (string, error) {
	in := int(os.Stdin.Fd())
	before, err := term.GetState(in)
	if err != nil {
		return "", errors.New("sudo on the server needs a password, and there is no terminal to ask for it")
	}
	fmt.Print(prompt)
	b, err := answer(ctx, func() ([]byte, error) { return term.ReadPassword(in) })
	_ = term.Restore(in, before)
	fmt.Println()
	return string(b), err
}
