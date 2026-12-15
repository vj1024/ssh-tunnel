package engine

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	connectTimeout = 15 * time.Second
	tcpKeepAlive   = 30 * time.Second
)

// ErrorKind decides what happens after a failed connect.
type ErrorKind string

const (
	// ErrNetwork covers transient failures (offline, timeout, reset). They are retried.
	ErrNetwork ErrorKind = "network"
	// ErrAuth means the server rejected the credentials. Never retried automatically.
	ErrAuth ErrorKind = "auth"
	// ErrConfig means the saved settings cannot work (unparseable key, no shared algorithms).
	ErrConfig ErrorKind = "config"
	// ErrHostKey means the host key has never been confirmed. Waits for the user.
	ErrHostKey ErrorKind = "hostkey"
	// ErrHostKeyMismatch means the host key differs from the confirmed one.
	ErrHostKeyMismatch ErrorKind = "hostkey_mismatch"
)

// Error is a failed connect. Kind decides between retrying, waiting for the
// user and asking the user to confirm a host key.
type Error struct {
	Kind        ErrorKind
	Msg         string
	Fingerprint string // host key presented by the server, when relevant
	KeyType     string
	Err         error
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.Err }

// HostKeyFingerprint formats a public key the way OpenSSH prints it.
func HostKeyFingerprint(key ssh.PublicKey) string {
	sum := sha256.Sum256(key.Marshal())
	return "SHA256:" + base64.RawURLEncoding.EncodeToString(sum[:])
}

var errHostKeyUnconfirmed = errors.New("host key not confirmed")

// dialResult is what a successful dial learned about the server.
type dialResult struct {
	KeyType string // algorithm of the host key
}

// dial opens an authenticated session. Unknown or changed host keys abort
// the handshake before any credentials are sent.
func dial(ctx context.Context, srv *Server) (*ssh.Client, dialResult, error) {
	addr := srv.Address()
	d := net.Dialer{Timeout: connectTimeout, KeepAlive: tcpKeepAlive}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, dialResult{}, &Error{Kind: ErrNetwork, Msg: "连接失败：" + describeNetErr(err), Err: err}
	}
	client, info, derr := handshake(conn, addr, srv)
	if derr != nil {
		conn.Close()
		return nil, dialResult{}, derr
	}
	return client, info, nil
}

func handshake(conn net.Conn, addr string, srv *Server) (*ssh.Client, dialResult, *Error) {
	var (
		info       dialResult
		hostKeyErr *Error
	)
	cfg := &ssh.ClientConfig{
		User:    srv.User,
		Timeout: connectTimeout,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp := HostKeyFingerprint(key)
			info.KeyType = key.Type()
			switch {
			case srv.HostKey == "":
				hostKeyErr = &Error{Kind: ErrHostKey, Msg: "首次连接，需要确认主机指纹", Fingerprint: fp, KeyType: info.KeyType, Err: errHostKeyUnconfirmed}
			case srv.HostKey != fp:
				hostKeyErr = &Error{Kind: ErrHostKeyMismatch, Msg: "主机指纹与之前确认的不一致，可能遭到中间人攻击", Fingerprint: fp, KeyType: info.KeyType, Err: errHostKeyUnconfirmed}
			default:
				return nil
			}
			return hostKeyErr.Err
		},
	}
	auth, aerr := authMethods(srv)
	if aerr != nil {
		return nil, info, aerr
	}
	cfg.Auth = auth
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		if hostKeyErr != nil {
			return nil, info, hostKeyErr
		}
		return nil, info, classify(err)
	}
	return ssh.NewClient(c, chans, reqs), info, nil
}

func authMethods(srv *Server) ([]ssh.AuthMethod, *Error) {
	switch srv.AuthType {
	case AuthKey:
		block := []byte(srv.PrivateKey)
		var signer ssh.Signer
		var err error
		if srv.KeyPassphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(block, []byte(srv.KeyPassphrase))
			if errors.Is(err, x509.IncorrectPasswordError) {
				return nil, &Error{Kind: ErrConfig, Msg: "私钥口令错误", Err: err}
			}
		} else {
			signer, err = ssh.ParsePrivateKey(block)
			var missing *ssh.PassphraseMissingError
			if errors.As(err, &missing) {
				return nil, &Error{Kind: ErrConfig, Msg: "私钥已加密，需要填写口令", Err: err}
			}
		}
		if err != nil {
			return nil, &Error{Kind: ErrConfig, Msg: "无法解析私钥：" + err.Error(), Err: err}
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	default:
		pw := srv.Password
		// Many servers only offer keyboard-interactive; answering it with the
		// password makes those work too.
		return []ssh.AuthMethod{
			ssh.Password(pw),
			ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range questions {
					answers[i] = pw
				}
				return answers, nil
			}),
		}, nil
	}
}

func toError(err error) *Error {
	var de *Error
	if errors.As(err, &de) {
		return de
	}
	return &Error{Kind: ErrNetwork, Msg: err.Error(), Err: err}
}

// classify turns a handshake failure into an Error.
func classify(err error) *Error {
	msg := err.Error()
	var opErr *net.OpError
	var netErr net.Error
	transient := errors.As(err, &opErr) || errors.As(err, &netErr) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)
	if transient {
		return &Error{Kind: ErrNetwork, Msg: "连接中断：" + describeNetErr(err), Err: err}
	}
	switch {
	case strings.Contains(msg, "unable to authenticate"), strings.Contains(msg, "no supported methods remain"):
		hint := "用户名或密码错误"
		switch {
		case strings.Contains(msg, "publickey"):
			hint = "服务器拒绝了该私钥（或用户名）"
		case strings.Contains(msg, "keyboard-interactive") && !strings.Contains(msg, "password"):
			hint = "服务器要求的认证方式不受支持"
		}
		return &Error{Kind: ErrAuth, Msg: "认证失败：" + hint, Err: err}
	case strings.Contains(msg, "no common algorithm"), strings.Contains(msg, "host key"):
		return &Error{Kind: ErrConfig, Msg: "无法与服务器协商加密算法：" + msg, Err: err}
	}
	// Anything else during the handshake (banner errors, version strings,
	// disconnect messages) is treated as transient: the address may be wrong
	// or the server restarting, and retrying is harmless.
	return &Error{Kind: ErrNetwork, Msg: "握手失败：" + msg, Err: err}
}

// describeNetErr translates the errors Go's net package produces into
// something a user can act on.
func describeNetErr(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	var netErr net.Error
	isTimeout := errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
	switch {
	case isTimeout:
		return "连接超时"
	case errors.Is(err, context.Canceled):
		return "已取消"
	case strings.Contains(s, "refused"):
		return "连接被拒绝（端口未开放或不是 SSH 服务）"
	case strings.Contains(s, "no such host"), strings.Contains(s, "DNS"), strings.Contains(s, "server misbehaving"):
		return "域名解析失败"
	case strings.Contains(s, "unreachable"), strings.Contains(s, "not known"):
		return "网络不可达（本机可能未联网）"
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "连接被对方关闭"
	case strings.Contains(s, "reset"):
		return "连接被重置"
	}
	return s
}
