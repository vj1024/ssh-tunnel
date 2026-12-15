package engine

import (
	"os"
	"path/filepath"
	"sync"
)

// BlobStore persists the configuration as an opaque blob. Implementations
// are expected to protect it at rest (DPAPI on Windows, Keystore on Android).
type BlobStore interface {
	// Load returns the stored blob, or an error wrapping fs.ErrNotExist when
	// nothing has been stored yet.
	Load() ([]byte, error)
	// Save atomically persists the blob.
	Save(blob []byte) error
}

// FileBlobStore stores the blob in a plain file with owner-only permissions.
// On platforms that offer one, wrap it with a protecting store.
type FileBlobStore struct{ Path string }

func (s FileBlobStore) Load() ([]byte, error) { return os.ReadFile(s.Path) }

func (s FileBlobStore) Save(blob []byte) error {
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op once the file has been renamed
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(blob); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, s.Path)
}

// MemStore keeps the blob in memory. Useful for tests.
type MemStore struct {
	mu   sync.Mutex
	blob []byte
}

func (s *MemStore) Load() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blob == nil {
		return nil, os.ErrNotExist
	}
	return append([]byte(nil), s.blob...), nil
}

func (s *MemStore) Save(blob []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blob = append(s.blob[:0], blob...)
	return nil
}
