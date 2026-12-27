// Command copycat opens a server in the browser over SSH.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"copycat/containers"
	"copycat/files"
	"copycat/processes"
	"copycat/remote"
	"copycat/server"
	"copycat/services"
	"copycat/settings"
	"copycat/storage"
	"copycat/terminal"
	"copycat/update"
	"copycat/web"
)

// version is set for releases, such as v1.2.3.
var version string

const usage = `Usage: copycat [options] [user@]host[:directory]

Opens a file browser and terminal for a server in your web browser, over your
existing SSH setup. Nothing is installed on the server.

Without a directory, your home directory on the server is opened.

With -share, anyone with the printed link can also view it from the internet
until the time is up. This needs root or sudo on the server, and port 443 free.

Options:
`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "copycat:", err)
		os.Exit(1)
	}
}

func run() error {
	var sshArgs []string
	pass := func(name string) func(string) error {
		return func(v string) error { sshArgs = append(sshArgs, name, v); return nil }
	}
	flag.Func("p", "SSH `port`", pass("-p"))
	flag.Func("i", "SSH identity `file`", pass("-i"))
	flag.Func("J", "SSH jump `host`", pass("-J"))
	flag.Func("o", "any other SSH `option`, as in ssh -o (repeatable)", pass("-o"))
	listen := flag.Int("listen", 0, "local `port` for the web page (default: any free port)")
	noOpen := flag.Bool("no-open", false, "print the link without opening a browser")
	noTerm := flag.Bool("no-terminal", false, "leave out the terminal and anything that stops or restarts programs")
	shareFor := flag.Duration("share", 0, "also create a view-only internet link that works for this `time`, such as 30m or 2h")
	doUpdate := flag.Bool("update", false, "install the newest version of copycat and exit")
	showVersion := flag.Bool("version", false, "print the version of copycat and exit")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), usage)
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		if version == "" {
			fmt.Println("copycat, development build")
		} else {
			fmt.Println("copycat", strings.TrimPrefix(version, "v"))
		}
		return nil
	}
	if !*doUpdate && flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	settingsPath, err := settings.DefaultPath()
	if err != nil {
		return err
	}
	updates := update.New(version, filepath.Join(filepath.Dir(settingsPath), "update.json"))
	if *doUpdate {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		program, err := os.Executable()
		if err != nil {
			return err
		}
		return updates.Install(ctx, program, os.Stdout)
	}
	host, dir := splitTarget(flag.Arg(0))
	if err := checkShare(*shareFor, dir); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	conn, err := remote.NewSSH(host, sshArgs)
	if err != nil {
		return err
	}
	defer conn.Close()
	updates.Start(ctx)
	if err := conn.Connect(ctx); err != nil {
		return err
	}

	browser, err := files.New(ctx, conn, dir)
	if err != nil {
		return err
	}
	// Without a terminal, copycat only looks at what runs on the server.
	control := !*noTerm
	modules := []server.Module{browser, settings.New(settingsPath), processes.New(conn, control), services.New(conn, control), containers.New(conn, control), storage.New(conn), updates}
	if !*noTerm {
		modules = append(modules, terminal.New(conn, browser.Resolve))
	}

	// Loopback only: this page can control the server.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *listen))
	if err != nil {
		return err
	}
	srv, err := server.New(ln.Addr(), conn.Target(), web.Static(), modules...)
	if err != nil {
		return err
	}
	var link *shared
	if *shareFor > 0 {
		if link, err = openShare(ctx, conn, browser, *shareFor, filepath.Dir(settingsPath)); err != nil {
			return fmt.Errorf("could not share: %w", err)
		}
		defer link.Close(errors.New("copycat was closed"))
	}
	fmt.Printf("Connected to %s:%s\n\n  %s\n\nThis link works only on this computer and gives access to the server, so keep it private.\n",
		host, browser.Root(), srv.URL())
	if link != nil {
		link.print()
	}
	fmt.Println("Press Ctrl-C to disconnect.")
	go func() {
		if text := updates.Message(ctx); text != "" {
			fmt.Printf("\n%s To update: copycat -update\n", text)
		}
	}()
	if !*noOpen {
		openBrowser(srv.URL())
	}

	hs := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); _ = hs.Close() }()
	if err := hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	fmt.Println("\nDisconnected.")
	return nil
}

// splitTarget splits [user@]host[:dir], allowing [::1]:dir for IPv6.
func splitTarget(s string) (host, dir string) {
	if open := strings.Index(s, "["); open >= 0 {
		if end := strings.Index(s, "]"); end > open {
			return s[:open] + s[open+1:end], strings.TrimPrefix(s[end+1:], ":")
		}
	}
	host, dir, _ = strings.Cut(s, ":")
	return host, dir
}

func openBrowser(url string) {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	cmd := exec.Command(name, url)
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}
