package engine

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func testKey(t *testing.T, passphrase string) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "test key")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "test key", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block))
}

func TestCheckKeyNamesWhatIsWrong(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	const bom = string(rune(0xFEFF))
	cases := []struct {
		name, key, passphrase, code, message string
	}{
		{"plain key", testKey(t, ""), "", "", ""},
		{"a passphrase that is not needed", testKey(t, ""), "whatever", "", ""},
		{"Windows line endings and a byte order mark", bom + strings.ReplaceAll(testKey(t, ""), "\n", "\r\n"), "", "", ""},
		{"sealed key with its passphrase", testKey(t, "hunter2"), "hunter2", "", ""},
		{"sealed key without its passphrase", testKey(t, "hunter2"), "", CodeKeyNeedsPassphrase, "私钥已加密"},
		{"wrong passphrase", testKey(t, "hunter2"), "nope", CodeInvalidKey, "私钥口令错误"},
		{"empty", " \n\t", "", CodeInvalidKey, "请填写私钥"},
		{"a .pub file", string(ssh.MarshalAuthorizedKey(signer.PublicKey())), "", CodeInvalidKey, "这是公钥"},
		{"a PEM public key", "-----BEGIN PUBLIC KEY-----\nMIIB\n-----END PUBLIC KEY-----\n", "", CodeInvalidKey, "这是公钥"},
		{"a PuTTY key", "PuTTY-User-Key-File-2: ssh-ed25519\nEncryption: none\n", "", CodeInvalidKey, ".ppk"},
		{"prose", "this is not a key at all", "", CodeInvalidKey, "无法解析私钥"},
	}
	for _, c := range cases {
		keyType, err := CheckKey(c.key, c.passphrase)
		if c.code == "" {
			if err != nil || keyType != "ssh-ed25519" {
				t.Errorf("%s: got %q, %v", c.name, keyType, err)
			}
			continue
		}
		if err == nil || err.Code != c.code || !strings.Contains(err.Message, c.message) {
			t.Errorf("%s: got %q, %v; want code %q and %q in the message", c.name, keyType, err, c.code, c.message)
		}
	}
}

func TestKeyCheckAPI(t *testing.T) {
	eng, err := New(&MemStore{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	res, err := eng.Call(context.Background(), "key.check", json.RawMessage(`{"privateKey":"`+strings.ReplaceAll(testKey(t, ""), "\n", `\n`)+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := res.(map[string]any)["type"]; got != "ssh-ed25519" {
		t.Fatalf("got %v", got)
	}

	_, err = eng.Call(context.Background(), "key.check", json.RawMessage(`{"privateKey":"hello"}`))
	apiErr, ok := err.(*APIError)
	if !ok || apiErr.Code != CodeInvalidKey {
		t.Fatalf("got %v", err)
	}
	_, err = eng.Call(context.Background(), "key.check", nil)
	apiErr, ok = err.(*APIError)
	if !ok || apiErr.Code != CodeInvalidKey || apiErr.Message != "请填写私钥" {
		t.Fatalf("an empty check should say the key is missing, got %v", err)
	}
}

// A server with an unusable key stops with the same wording as key.check.
func TestUnusableKeyIsAConfigError(t *testing.T) {
	_, kerr := parseKey([]byte("not a key"), "")
	if kerr.Code != CodeInvalidKey {
		t.Fatalf("got %v", kerr)
	}
	auth, aerr := authMethods(&Server{AuthType: AuthKey, PrivateKey: "not a key"})
	if auth != nil || aerr.Kind != ErrConfig || aerr.Msg != kerr.Message {
		t.Fatalf("got %v, %v", auth, aerr)
	}
	if auth, aerr := authMethods(&Server{AuthType: AuthKey, PrivateKey: testKey(t, "secret")}); auth != nil || aerr.Msg != "私钥已加密，需要填写口令" {
		t.Fatalf("a sealed key without its passphrase should say so, got %v", aerr)
	}
}
