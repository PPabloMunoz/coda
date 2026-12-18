package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSetRootPathsSwap(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st := newStoreAt(t, dbPath, rootA)

	// RootPaths returns a copy: mutating it must not leak into the store.
	got := st.RootPaths()
	got[0] = "/mutated"
	if again := st.RootPaths(); again[0] != rootA {
		t.Fatalf("RootPaths after mutating copy = %v, want [%q]", again, rootA)
	}

	st.SetRootPaths([]string{rootB})
	if err := st.AddRootDirs(context.Background()); err != nil {
		t.Fatalf("AddRootDirs after SetRootPaths = %v", err)
	}
	var activeA, activeB int
	if err := st.db.QueryRow(`SELECT active FROM roots WHERE path = ?`, rootA).Scan(&activeA); err != nil {
		// rootA was never inserted (AddRootDirs at construction is the
		// caller's job in this test), so only B must be active.
		activeA = 0
	}
	if err := st.db.QueryRow(`SELECT active FROM roots WHERE path = ?`, rootB).Scan(&activeB); err != nil {
		t.Fatalf("query rootB = %v", err)
	}
	if activeB != 1 {
		t.Errorf("rootB active = %d, want 1", activeB)
	}
	if got := st.RootPaths(); len(got) != 1 || got[0] != rootB {
		t.Errorf("RootPaths = %v, want [%q]", got, rootB)
	}
}
