package platform

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vj1024/ssh-tunnel/engine"
)

func TestKeyDirectoryPrefersDotSsh(t *testing.T) {
	home := t.TempDir()
	if got := KeyDirectory(home); got != home {
		t.Fatalf("without .ssh the picker should open in the home directory, got %q", got)
	}
	sshDir := filepath.Join(home, ".ssh")
	if err := os.Mkdir(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := KeyDirectory(home); got != sshDir {
		t.Fatalf("with .ssh the picker should open there, got %q", got)
	}
	if got := KeyDirectory(""); got != "" {
		t.Fatalf("an unknown home should leave the choice to the picker, got %q", got)
	}
}

func TestReadKeyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "id_test")
	// The byte order mark at the start is what some Windows editors add.
	if err := os.WriteFile(path, append([]byte(string(rune(0xFEFF))), []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\r\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	key, err := ReadKeyFile(path)
	if err != nil || key.Path != path || !strings.HasPrefix(key.Content, "-----BEGIN") || !strings.HasSuffix(key.Content, "\r\n") {
		t.Fatalf("got %+v, %v", key, err)
	}

	apiErr := func(err error) *engine.APIError {
		var e *engine.APIError
		if !errors.As(err, &e) {
			t.Fatalf("got %v", err)
		}
		return e
	}
	if err := os.WriteFile(path, make([]byte, MaxKeyFileSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadKeyFile(path); apiErr(err).Code != "invalid" {
		t.Fatalf("an oversized file should be rejected, got %v", err)
	}
	if err := os.WriteFile(path, []byte{0, 1, 2, 0}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadKeyFile(path); apiErr(err).Code != "invalid" {
		t.Fatalf("a binary file should be rejected, got %v", err)
	}
	if _, err := ReadKeyFile(filepath.Join(dir, "missing")); apiErr(err).Code != "io" {
		t.Fatalf("a missing file should be an I/O error, got %v", err)
	}
}
