package config

import (
	"testing"

	"github.com/Federicoand98/mani/internal/sharedfile/sharedfiletest"
)

// One request reads or saves a file while another one is using it.
func TestFilesInUse(t *testing.T) {
	for _, tc := range []struct {
		name string
		path func() string
		op   func() error
	}{
		{"save config", ConfigPath, func() error { return Save(defaults()) }},
		{"load config", ConfigPath, func() error { _, err := Load(); return err }},
		{"save auth", AuthPath, func() error { return SaveAuth(Auth{}) }},
		{"load auth", AuthPath, func() error { _, err := LoadAuth(); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("XDG_DATA_HOME", t.TempDir())
			if err := Save(defaults()); err != nil {
				t.Fatal(err)
			}
			if err := SaveAuth(Auth{}); err != nil {
				t.Fatal(err)
			}
			sharedfiletest.UnlockOnWait(t, tc.path())
			if err := tc.op(); err != nil {
				t.Error(err)
			}
		})
	}
}
