package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Entry marks one file as handled. The fingerprint (mtime+size) is what makes
// the scan incremental: a rewritten file is picked up again, an untouched one
// is skipped forever.
type Entry struct {
	MTime     int64 `json:"mtime"`
	Size      int64 `json:"size"`
	ScannedAt int64 `json:"scanned_at"`
	Hit       bool  `json:"hit"`
	Words     int   `json:"words,omitempty"`
}

type file struct {
	Files map[string]Entry `json:"files"`
}

// Store is a JSON file guarded by a mutex. Writes are atomic: temp file in the
// same directory plus rename, so a kill mid-write never leaves half a document.
type Store struct {
	mu   sync.Mutex
	path string
	data file
}

func Load(path string) (*Store, error) {
	s := &Store{path: path, data: file{Files: map[string]Entry{}}}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if len(b) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(b, &s.data); err != nil {
		// Corrupt state must not stop the scanner; start clean and let the
		// operator decide whether to reprocess.
		s.data = file{Files: map[string]Entry{}}
		return s, nil
	}
	if s.data.Files == nil {
		s.data.Files = map[string]Entry{}
	}
	return s, nil
}

// Seen reports whether the file was already processed with the same
// fingerprint. A changed mtime or size means it was rewritten and must be
// scanned again.
func (s *Store) Seen(path string, mtime, size int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.data.Files[path]
	if !ok {
		return false
	}
	return e.MTime == mtime && e.Size == size
}

// Mark records a completed file. hit and words describe the outcome so a later
// run can tell "clean scan" from "found and pushed".
func (s *Store) Mark(path string, mtime, size int64, hit bool, words int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Files[path] = Entry{
		MTime:     mtime,
		Size:      size,
		ScannedAt: time.Now().Unix(),
		Hit:       hit,
		Words:     words,
	}
}

// Save flushes to disk atomically.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(struct {
		Files map[string]Entry `json:"files"`
	}{Files: s.data.Files}, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".state-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, s.path)
}

// Len reports how many files are recorded.
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data.Files)
}
