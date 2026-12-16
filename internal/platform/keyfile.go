package platform

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/vj1024/ssh-tunnel/engine"
)

// MaxKeyFileSize is the largest file an import accepts. Private keys are a
// few kilobytes; anything bigger is the wrong file.
const MaxKeyFileSize = 256 << 10

// KeyDirectory is where the private key picker opens: the user's .ssh
// directory when there is one, the home directory otherwise. An empty home
// (it could not be determined) leaves the choice to the picker.
func KeyDirectory(home string) string {
	if home == "" {
		return ""
	}
	if st, err := os.Stat(filepath.Join(home, ".ssh")); err == nil && st.IsDir() {
		return filepath.Join(home, ".ssh")
	}
	return home
}

// KeyFile is what platform.importPrivateKey hands to the UI.
type KeyFile struct {
	Path    string `json:"path"`    // where it came from, shown to the user
	Content string `json:"content"` // the key's text
}

// ReadKeyFile reads the private key file the user picked. It only checks that
// it is a reasonably sized text file: the UI runs key.check next, which
// explains what is wrong while leaving the text on screen for the user.
func ReadKeyFile(path string) (*KeyFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &engine.APIError{Code: "io", Message: "无法读取所选文件：" + err.Error()}
	}
	if len(data) > MaxKeyFileSize {
		return nil, &engine.APIError{Code: "invalid", Message: "所选文件太大，不是私钥文件"}
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, &engine.APIError{Code: "invalid", Message: "所选文件不是文本文件"}
	}
	// Windows editors sometimes start files with a byte order mark (U+FEFF).
	const bom = string(rune(0xFEFF))
	return &KeyFile{Path: path, Content: strings.TrimPrefix(string(data), bom)}, nil
}
