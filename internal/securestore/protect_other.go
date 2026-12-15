//go:build !windows

package securestore

// protect and unprotect are the identity: the file is already owner-only.
// On Android the shell supplies a Keystore backed BlobStore instead.

func protect(in []byte) ([]byte, error) { return in, nil }

func unprotect(in []byte) ([]byte, error) { return in, nil }
