//go:build ignore

// Builds build/mani like "make build", on any system and without make. The web
// console is rebuilt only when its sources changed, so most builds take seconds.
//
//	go run build.go          build what changed
//	go run build.go -force   reinstall the npm packages and rebuild the console too
package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func main() {
	force := flag.Bool("force", false, "reinstall the npm packages and rebuild the console")
	flag.Parse()
	if err := build(*force); err != nil {
		fmt.Fprintln(os.Stderr, "build:", err)
		os.Exit(1)
	}
}

func build(force bool) error {
	if _, err := os.Stat("cmd/mani"); err != nil {
		return fmt.Errorf("run it from the root of the repository")
	}
	npm, bin := "npm", "build/mani"
	if runtime.GOOS == "windows" {
		npm, bin = "npm.cmd", "build/mani.exe"
	}

	if force || stale("web/node_modules/.package-lock.json", "web/package-lock.json") {
		if err := run("npm packages", "web", nil, npm, "ci"); err != nil {
			return err
		}
	}

	// WHATSNEW.md is compiled into the console.
	sources := []string{"web/src", "web/static", "web/package.json", "web/package-lock.json",
		"web/vite.config.ts", "web/tsconfig.json", "WHATSNEW.md"}
	if force || stale("web/build/index.html", sources...) {
		if err := run("web console", "web", nil, npm, "run", "build"); err != nil {
			return err
		}
	} else {
		fmt.Println("== web console: unchanged")
	}

	if err := run("mani", ".", []string{"CGO_ENABLED=0"}, "go", "build", "-o", bin, "./cmd/mani"); err != nil {
		return err
	}
	fmt.Println("Done:", filepath.FromSlash(bin))
	return nil
}

func run(title, dir string, env []string, name string, args ...string) error {
	fmt.Println("==", title)
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", title, err)
	}
	return nil
}

// stale reports whether target is missing or older than any source, a file or
// a folder. Folders count too: deleting a file changes only its folder.
func stale(target string, sources ...string) bool {
	info, err := os.Stat(target)
	if err != nil {
		return true
	}
	built, newer := info.ModTime(), false
	for _, source := range sources {
		_ = filepath.WalkDir(source, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // a source that is not there cannot be newer
			}
			if i, err := d.Info(); err == nil && i.ModTime().After(built) {
				newer = true
				return filepath.SkipAll
			}
			return nil
		})
	}
	return newer
}
