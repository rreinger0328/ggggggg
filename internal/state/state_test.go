package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSeenAndMark(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")

	s, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if s.Seen("/pics/a.heic", 100, 200) {
		t.Fatal("fresh store must not report seen")
	}

	s.Mark("/pics/a.heic", 100, 200, true, 12)
	if !s.Seen("/pics/a.heic", 100, 200) {
		t.Fatal("marked file must report seen")
	}
	if s.Seen("/pics/a.heic", 101, 200) {
		t.Fatal("mtime change must invalidate")
	}
	if s.Seen("/pics/a.heic", 100, 201) {
		t.Fatal("size change must invalidate")
	}

	if err := s.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !reloaded.Seen("/pics/a.heic", 100, 200) {
		t.Fatal("state did not survive reload")
	}
	if reloaded.Len() != 1 {
		t.Fatalf("want 1 entry, got %d", reloaded.Len())
	}
}

func TestCorruptStateStartsClean(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatalf("corrupt state must not error, got %v", err)
	}
	if s.Len() != 0 {
		t.Fatalf("want empty store, got %d", s.Len())
	}
}

func TestSaveIsAtomicNoStrayTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	s, _ := Load(path)
	s.Mark("/pics/b.jpg", 1, 2, false, 0)
	if err := s.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "state.json" {
			t.Fatalf("stray temp file left behind: %s", e.Name())
		}
	}
}
