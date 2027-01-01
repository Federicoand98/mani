package session

import (
	"testing"

	"github.com/Federicoand98/mani/internal/sharedfile/sharedfiletest"
)

// One request reads, saves or deletes a session while another one is using it.
func TestFileStore_SessionInUse(t *testing.T) {
	for name, op := range map[string]func(*testing.T, *FileStore, *Session) error{
		"save": func(_ *testing.T, st *FileStore, s *Session) error { return st.Save(s) },
		"load": func(_ *testing.T, st *FileStore, s *Session) error { _, err := st.Load(s.ID); return err },
		"list": func(t *testing.T, st *FileStore, s *Session) error {
			list, err := st.List()
			if len(list) != 1 {
				t.Errorf("list has %d sessions, want 1", len(list))
			}
			return err
		},
		"delete": func(_ *testing.T, st *FileStore, s *Session) error { return st.Delete(s.ID) },
	} {
		t.Run(name, func(t *testing.T) {
			st, err := NewFileStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			s := New("m")
			if err := st.Save(s); err != nil {
				t.Fatal(err)
			}
			sharedfiletest.UnlockOnWait(t, st.path(s.ID))
			if err := op(t, st, s); err != nil {
				t.Error(err)
			}
		})
	}
}
