package scanner

import (
	"io/fs"
	"path/filepath"
	"strings"
)

// ImageExts is the extension whitelist. HEIC/HEIF cover iPhone natives; the rest
// cover screenshots, exports and anything a user dropped in the same folder.
var ImageExts = map[string]bool{
	".heic": true,
	".heif": true,
	".hif":  true,
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".webp": true,
	".bmp":  true,
	".tif":  true,
	".tiff": true,
}

// File is one image candidate found on disk.
type File struct {
	Path  string
	Name  string
	Size  int64
	MTime int64 // unix seconds
}

// Walk collects every image under root. Hidden directories are skipped: cache
// dirs and .Trash produce noise and unreadable symlink loops.
func Walk(root string) ([]File, error) {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	var out []File
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Unreadable subtree: record nothing, keep walking siblings.
			if d != nil && d.IsDir() && path != root {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != root && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if !ImageExts[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		out = append(out, File{
			Path:  path,
			Name:  d.Name(),
			Size:  info.Size(),
			MTime: info.ModTime().Unix(),
		})
		return nil
	})
	return out, err
}
