// Package securestore protects the configuration blob at rest. On Windows it
// is sealed with DPAPI for the current user; elsewhere it relies on
// owner-only file permissions.
package securestore

import "github.com/vj1024/ssh-tunnel/engine"

// File returns a BlobStore backed by the file at path.
func File(path string) engine.BlobStore {
	return protected{engine.FileBlobStore{Path: path}}
}

// protected seals the blob before it reaches the inner store.
type protected struct {
	Inner engine.BlobStore
}

func (s protected) Load() ([]byte, error) {
	blob, err := s.Inner.Load()
	if err != nil {
		return nil, err
	}
	return unprotect(blob)
}

func (s protected) Save(blob []byte) error {
	sealed, err := protect(blob)
	if err != nil {
		return err
	}
	return s.Inner.Save(sealed)
}
