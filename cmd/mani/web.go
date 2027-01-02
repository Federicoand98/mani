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
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/Federicoand98/mani/server/workspace"
	"github.com/Federicoand98/mani/web"
)

func runWeb(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("web", flag.ExitOnError)
	dir := fs.String("dir", "", "the folder the console manages (default ~/mani, created when missing)")
	addr := fs.String("addr", "127.0.0.1:7878", "listen address; loopback only, unless --public-url is set")
	publicURL := fs.String("public-url", "", "the https address of a proxy in front of mani; the console then answers only to that name")
	noOpen := fs.Bool("no-open", false, "print the link without opening the browser")
	_ = fs.Bool("verbose", false, "logs to stderr")
	_ = fs.Bool("debug", false, "alias for --verbose")
	_ = fs.Parse(args)

	if fs.NArg() > 0 {
		return usagef("unexpected argument %q (the folder goes in --dir)", fs.Arg(0))
	}
	public, err := webAddress(*addr, *publicURL)
	if err != nil {
		return usagef("%v", err)
	}
	folder, home, startedIn, err := webFolder(*dir)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w; is another mani web running? Use --addr to pick another port", *addr, err)
	}
	base := "http://" + ln.Addr().String()
	if public != "" {
		fmt.Fprintf(os.Stderr, "mani web: listening on %s for %s\n", base, public)
		base = public
	}
	link := func(token string) string { return base + "/?t=" + token }

	token := workspace.RandomToken()
	srv := workspace.NewConsole(workspace.Options{
		Dir:       folder,
		Home:      home,
		StartedIn: startedIn,
		Version:   webVersion(),
		Assets:    web.Assets(),
		Token:     token,
		PublicURL: public,
		OnLogin: func(next string) {
			fmt.Fprintf(os.Stderr, "mani web: browser signed in. Link for another browser:\n  %s\n", link(next))
		},
	})

	srv.StartDaemons()
	fmt.Fprintf(os.Stderr, "mani web: %s\n  %s\n", folder, link(token))
	if !*noOpen {
		if err := openBrowser(link(token)); err != nil {
			fmt.Fprintf(os.Stderr, "mani web: could not open a browser (%v); open the link above\n", err)
		}
	}

	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	err = hs.Serve(ln)
	srv.Close() // replies still being written stop and save what they have
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// webAddress checks --addr and --public-url, and returns the public URL as
// workspace.Options wants it. Only a public URL lets mani listen to other machines.
func webAddress(addr, publicURL string) (string, error) {
	if publicURL == "" {
		if !workspace.IsLoopbackHost(addr) {
			return "", fmt.Errorf("--addr %s: without --public-url, mani web listens only on this machine (127.0.0.1, localhost or ::1)", addr)
		}
		return "", nil
	}
	public, err := workspace.ParsePublicURL(publicURL)
	if err != nil {
		return "", fmt.Errorf("--public-url %s: %w", publicURL, err)
	}
	return public, nil
}

// webFolder is the folder the console starts on: the one of --dir, else Home,
// created when missing (M8.5-5). startedIn is the current folder, only without --dir.
func webFolder(dir string) (folder, home, startedIn string, err error) {
	user, homeErr := os.UserHomeDir()
	if homeErr == nil {
		home = filepath.Join(user, "mani")
	}
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", "", "", usagef("--dir %s: %v", dir, err)
		}
		if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
			return "", "", "", usagef("--dir %s: not a directory", dir)
		}
		return abs, home, "", nil
	}
	if homeErr != nil {
		return "", "", "", fmt.Errorf("cannot find your home directory: %w; use --dir PATH to pick the folder", homeErr)
	}
	if err := workspace.EnsureHome(home); err != nil {
		return "", "", "", fmt.Errorf("%w; use --dir PATH to open another folder", err)
	}
	startedIn, _ = os.Getwd() // only for a notice
	return home, home, startedIn, nil
}

// webVersion is the bare version, without the platform suffix of --version.
func webVersion() string {
	if version != "" {
		return version
	}
	bi, _ := debug.ReadBuildInfo()
	return versionFromBuildInfo(bi)
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
