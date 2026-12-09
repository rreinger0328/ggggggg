package archive

import (
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Mover relocates scanned files out of the scan directory into a dated archive
// and deletes archives older than the retention window.
//
// At ten thousand images a day the scan directory fills a disk in days; moving
// the file out after it has been processed is what keeps the service running.
type Mover struct {
	// Root is the archive parent, e.g. /data/archive.
	Root string
	// Retain is how many days of archives to keep. Zero disables deletion.
	RetainDays int
	// Enabled=false makes every method a no-op.
	Enabled bool
}

// Move relocates src into Root/<YYYY-MM-DD>/<basename>. A name collision gets a
// numeric suffix rather than overwriting: two photos can share a basename.
func (m *Mover) Move(src string) (string, error) {
	if !m.Enabled {
		return "", nil
	}
	day := time.Now().Format("2006-01-02")
	dir := filepath.Join(m.Root, day)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("mkdir archive: %w", err)
	}

	base := filepath.Base(src)
	dst := filepath.Join(dir, base)
	if _, err := os.Stat(dst); err == nil {
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		for i := 1; i < 10000; i++ {
			cand := filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, i, ext))
			if _, err := os.Stat(cand); os.IsNotExist(err) {
				dst = cand
				break
			}
		}
	}

	// Rename is atomic within a filesystem; fall back to copy across devices.
	if err := os.Rename(src, dst); err != nil {
		if cerr := copyThenRemove(src, dst); cerr != nil {
			return "", fmt.Errorf("move %s: %w", src, cerr)
		}
	}
	return dst, nil
}

func copyThenRemove(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := out.ReadFrom(in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(dst)
		return err
	}
	return os.Remove(src)
}

// Prune deletes archive day-directories older than RetainDays. Returns the
// number of files removed.
//
// Only directories named YYYY-MM-DD are considered, so nothing outside the
// archive's own layout is ever touched.
func (m *Mover) Prune(now time.Time) int {
	if !m.Enabled || m.RetainDays <= 0 {
		return 0
	}
	entries, err := os.ReadDir(m.Root)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		log.Printf("archive prune: read %s: %v", m.Root, err)
		return 0
	}

	cutoff := now.AddDate(0, 0, -m.RetainDays)
	removed := 0

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		day, perr := time.Parse("2006-01-02", e.Name())
		if perr != nil {
			continue // not one of ours
		}
		// Keep the whole day the cutoff falls on: retention is expressed in
		// days, and a partial day would surprise the operator.
		if !day.Before(cutoff.Truncate(24 * time.Hour)) {
			continue
		}

		full := filepath.Join(m.Root, e.Name())
		n := 0
		filepath.WalkDir(full, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() {
				n++
			}
			return nil
		})
		if err := os.RemoveAll(full); err != nil {
			log.Printf("archive prune: remove %s: %v", full, err)
			continue
		}
		removed += n
		log.Printf("archive prune: removed %s (%d files)", e.Name(), n)
	}
	return removed
}

// Days lists the archive days present, newest first. Used by the status log.
func (m *Mover) Days() []string {
	if !m.Enabled {
		return nil
	}
	entries, err := os.ReadDir(m.Root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			if _, perr := time.Parse("2006-01-02", e.Name()); perr == nil {
				out = append(out, e.Name())
			}
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out
}
