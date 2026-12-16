package engine

import (
	"crypto/x509"
	"errors"
	"regexp"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Error codes of key.check.
const (
	// CodeKeyNeedsPassphrase: the key is encrypted and its passphrase is missing.
	CodeKeyNeedsPassphrase = "key_needs_passphrase"
	// CodeInvalidKey: the text is not a private key the engine can use.
	CodeInvalidKey = "invalid_key"
)

// authorizedKeysLine matches a public key in the one-line OpenSSH format,
// which is what a .pub file or an authorized_keys entry contains.
var authorizedKeysLine = regexp.MustCompile(`(?m)^(?:sk-)?(?:ssh|ecdsa)-[A-Za-z0-9@.\-]+\s+[A-Za-z0-9+/]{20,}`)

// CheckKey tells whether a private key can be used before it is ever needed
// for a connection, so that a pasted or imported key is flagged right away.
// It returns the key's algorithm ("ssh-ed25519", "rsa-sha2-512", ...) or an
// *APIError whose code is one of those above.
func CheckKey(privateKey, passphrase string) (string, *APIError) {
	signer, err := parseKey([]byte(privateKey), passphrase)
	if err != nil {
		return "", err
	}
	return signer.PublicKey().Type(), nil
}

// parseKey decodes a private key with an optional passphrase. The errors name
// the common mistakes instead of the parser's wording.
func parseKey(block []byte, passphrase string) (ssh.Signer, *APIError) {
	// Windows editors sometimes start files with a byte order mark (U+FEFF).
	const bom = string(rune(0xFEFF))
	text := strings.TrimSpace(strings.TrimPrefix(string(block), bom))
	switch {
	case text == "":
		return nil, &APIError{Code: CodeInvalidKey, Message: "请填写私钥"}
	case strings.Contains(text, "PuTTY-User-Key-File"):
		return nil, &APIError{Code: CodeInvalidKey, Message: "不支持 PuTTY 的 .ppk 格式，请先用 PuTTYgen 导出为 OpenSSH 格式"}
	case strings.Contains(text, "PUBLIC KEY") || authorizedKeysLine.MatchString(text):
		return nil, &APIError{
			Code:    CodeInvalidKey,
			Message: "这是公钥，不是私钥。私钥文件以 -----BEGIN OPENSSH PRIVATE KEY----- 这样的行开头",
		}
	}
	block = []byte(text)
	var (
		signer ssh.Signer
		err    error
	)
	if passphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(block, []byte(passphrase))
		if errors.Is(err, x509.IncorrectPasswordError) {
			return nil, &APIError{Code: CodeInvalidKey, Message: "私钥口令错误"}
		}
		if err != nil {
			// The passphrase may simply not be needed for this key; the
			// library rejects that combination instead of ignoring it.
			signer, err = ssh.ParsePrivateKey(block)
		}
	} else {
		signer, err = ssh.ParsePrivateKey(block)
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			return nil, &APIError{Code: CodeKeyNeedsPassphrase, Message: "私钥已加密，需要填写口令"}
		}
	}
	if err != nil {
		return nil, &APIError{Code: CodeInvalidKey, Message: "无法解析私钥：" + err.Error()}
	}
	return signer, nil
}
