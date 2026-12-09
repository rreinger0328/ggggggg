package archive

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestMoveCreatesDatedDir(t *testing.T) {
	root := t.TempDir()
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "IMG_1.heic")
	write(t, src, "data")

	m := &Mover{Root: root, RetainDays: 2, Enabled: true}
	dst, err := m.Move(src)
	if err != nil {
		t.Fatalf("move: %v", err)
	}

	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("source still exists")
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("destination missing: %v", err)
	}

	// The parent must be today's date.
	day := filepath.Base(filepath.Dir(dst))
	if _, err := time.Parse("2006-01-02", day); err != nil {
		t.Fatalf("archive dir not a date: %q", day)
	}
}

// Two files with the same basename must not overwrite each other.
func TestMoveAvoidsCollision(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(t.TempDir(), "same.jpg")
	b := filepath.Join(t.TempDir(), "same.jpg")
	write(t, a, "first")
	write(t, b, "second")

	m := &Mover{Root: root, RetainDays: 2, Enabled: true}
	d1, err := m.Move(a)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := m.Move(b)
	if err != nil {
		t.Fatal(err)
	}
	if d1 == d2 {
		t.Fatalf("both moved to the same path: %s", d1)
	}

	b1, _ := os.ReadFile(d1)
	b2, _ := os.ReadFile(d2)
	if string(b1) == string(b2) {
		t.Fatal("second file overwrote the first")
	}
}

func TestMoveDisabledIsNoop(t *testing.T) {
	src := filepath.Join(t.TempDir(), "x.jpg")
	write(t, src, "data")

	m := &Mover{Root: t.TempDir(), RetainDays: 2, Enabled: false}
	dst, err := m.Move(src)
	if err != nil {
		t.Fatal(err)
	}
	if dst != "" {
		t.Fatalf("disabled mover returned %q", dst)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatal("disabled mover removed the file")
	}
}

func TestPruneRemovesOnlyExpiredDays(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	makeDay := func(d time.Time) string {
		p := filepath.Join(root, d.Format("2006-01-02"))
		os.MkdirAll(p, 0o755)
		write(t, filepath.Join(p, "a.jpg"), "x")
		return p
	}

	old := makeDay(now.AddDate(0, 0, -5))
	recent := makeDay(now.AddDate(0, 0, -1))
	today := makeDay(now)

	m := &Mover{Root: root, RetainDays: 2, Enabled: true}
	n := m.Prune(now)
	if n != 1 {
		t.Fatalf("pruned %d files, want 1", n)
	}

	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("expired day not removed")
	}
	if _, err := os.Stat(recent); err != nil {
		t.Fatal("recent day removed")
	}
	if _, err := os.Stat(today); err != nil {
		t.Fatal("today removed")
	}
}

// The cutoff day itself is kept: retention is expressed in whole days.
func TestPruneKeepsCutoffDay(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	cutoff := now.AddDate(0, 0, -2)
	dir := filepath.Join(root, cutoff.Format("2006-01-02"))
	os.MkdirAll(dir, 0o755)
	write(t, filepath.Join(dir, "a.jpg"), "x")

	m := &Mover{Root: root, RetainDays: 2, Enabled: true}
	if n := m.Prune(now); n != 0 {
		t.Fatalf("pruned %d files on the cutoff day, want 0", n)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("cutoff day removed")
	}
}

// Anything that is not a YYYY-MM-DD directory must be left alone.
func TestPruneIgnoresForeignDirs(t *testing.T) {
	root := t.TempDir()
	foreign := filepath.Join(root, "manual-keep")
	os.MkdirAll(foreign, 0o755)
	write(t, filepath.Join(foreign, "important.txt"), "keep me")

	m := &Mover{Root: root, RetainDays: 1, Enabled: true}
	m.Prune(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))

	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("prune deleted a directory it does not own")
	}
}

func TestPruneZeroRetainDisabled(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "2020-01-01")
	os.MkdirAll(old, 0o755)
	write(t, filepath.Join(old, "a.jpg"), "x")

	m := &Mover{Root: root, RetainDays: 0, Enabled: true}
	if n := m.Prune(time.Now()); n != 0 {
		t.Fatalf("retain=0 pruned %d files", n)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal("retain=0 removed files")
	}
}

func TestDaysNewestFirst(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"2026-01-01", "2026-12-10", "2026-06-15"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	os.MkdirAll(filepath.Join(root, "not-a-date"), 0o755)

	m := &Mover{Root: root, Enabled: true}
	got := m.Days()
	want := []string{"2026-12-10", "2026-06-15", "2026-01-01"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}
