package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebFolder(t *testing.T) {
	for _, tc := range []struct {
		name, dir string // dir is --dir, relative to the current folder
		homeTaken bool   // a file at ~/mani
		inHome    bool   // the console opens Home, not the current folder
		wantErr   bool
	}{
		{name: "without --dir, Home", inHome: true},
		{name: "--dir . is the current folder", dir: "."},
		{name: "--dir wins over a Home that cannot be created", dir: ".", homeTaken: true},
		{name: "Home cannot be created", homeTaken: true, wantErr: true},
		{name: "--dir is not a folder", dir: "missing", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user, cwd := t.TempDir(), t.TempDir()
			t.Setenv("HOME", user)
			t.Setenv("USERPROFILE", user)
			t.Chdir(cwd)
			wantHome := filepath.Join(user, "mani")
			if tc.homeTaken {
				if err := os.WriteFile(wantHome, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			folder, home, startedIn, err := webFolder(tc.dir)
			_, statErr := os.Stat(filepath.Join(wantHome, "agents"))
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "--dir") || tc.homeTaken && !strings.Contains(err.Error(), wantHome) {
					t.Errorf("error = %v, want one that names the folder and mentions --dir", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			wantFolder, wantStarted := cwd, ""
			if tc.inHome {
				wantFolder, wantStarted = wantHome, cwd
			}
			if folder != wantFolder || home != wantHome || startedIn != wantStarted {
				t.Errorf("webFolder(%q) = %q, %q, %q; want %q, %q, %q", tc.dir, folder, home, startedIn, wantFolder, wantHome, wantStarted)
			}
			if tc.inHome && statErr != nil {
				t.Errorf("Home was not created with agents/: %v", statErr)
			}
			if !tc.inHome && !tc.homeTaken && !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("--dir created Home: %v", statErr)
			}
		})
	}
}

func TestWebAddress(t *testing.T) {
	for _, tc := range []struct {
		addr, public string
		want         string // the public origin
		wantErr      string
	}{
		{addr: "127.0.0.1:7878"},
		{addr: "0.0.0.0:7878", wantErr: "--public-url"},
		{addr: ":7878", wantErr: "--public-url"},
		{addr: "127.0.0.1:7878", public: "https://mani.example", want: "https://mani.example"},
		{addr: "0.0.0.0:7878", public: "https://mani.example/", want: "https://mani.example"},
		{addr: "0.0.0.0:7878", public: "http://mani.example", wantErr: "https"},
	} {
		got, err := webAddress(tc.addr, tc.public)
		if got != tc.want || (err == nil) != (tc.wantErr == "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("webAddress(%q, %q) = %q, %v; want %q, error with %q", tc.addr, tc.public, got, err, tc.want, tc.wantErr)
		}
	}
}
