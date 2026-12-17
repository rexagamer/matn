package storage

import (
	"os"
	"path/filepath"
)

// SaveFile atomically writes snap to path by streaming into a temporary file
// in the same directory, syncing it to disk, and renaming it over path.
func SaveFile(path string, snap *Snapshot) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".matn-*.tmp")
	if err != nil {
		return err
	}

	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := Write(tmp, snap); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}

	committed = true
	syncDir(dir)
	return nil
}

// LoadFile opens path and decodes its verified binary Snapshot.
// If the file does not exist, the underlying os.ErrNotExist is preserved.
func LoadFile(path string) (*Snapshot, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = f.Close()
	}()
	return Read(f)
}

// syncDir performs a best-effort directory fsync so the atomic rename is durable
// across power loss on POSIX filesystems.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}
