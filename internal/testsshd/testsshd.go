// Package testsshd provides an in-process SSH server for tests and local
// development. It authenticates with a password or authorized public keys and
// forwards direct-tcpip channels like a real sshd.
package testsshd

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

type Options struct {
	User           string
	Password       string
	AuthorizedKeys []ssh.PublicKey
	// Signer is used as the host key when set, so a restarted server can
	// present the same identity.
	Signer ssh.Signer
}

type Server struct {
	opts   Options
	ln     net.Listener
	signer ssh.Signer

	// Silent makes the server stop answering global requests, so client
	// keepalives go unanswered. It simulates a half-open connection.
	Silent atomic.Bool

	Accepts   atomic.Int32 // TCP connections accepted
	AuthCalls atomic.Int32 // credential checks performed

	mu    sync.Mutex
	conns map[net.Conn]struct{}
	wg    sync.WaitGroup
	once  sync.Once
}

// Listen starts a server on addr (host:port, port may be 0).
func Listen(addr string, opts Options) (*Server, error) {
	signer := opts.Signer
	if signer == nil {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		if signer, err = ssh.NewSignerFromKey(priv); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{opts: opts, ln: ln, signer: signer, conns: map[net.Conn]struct{}{}}
	go s.serve()
	return s, nil
}

func (s *Server) Addr() string           { return s.ln.Addr().String() }
func (s *Server) HostKey() ssh.PublicKey { return s.signer.PublicKey() }

// DisconnectAll closes every client connection without touching the
// listener, like an sshd restart would.
func (s *Server) DisconnectAll() {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		c.Close()
	}
}

func (s *Server) Close() {
	s.once.Do(func() {
		s.ln.Close()
		s.DisconnectAll()
		s.wg.Wait()
	})
}

func (s *Server) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.Accepts.Add(1)
		s.mu.Lock()
		s.conns[c] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleConn(c)
		}()
	}
}

func (s *Server) untrack(c net.Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
}

func (s *Server) handleConn(c net.Conn) {
	defer s.untrack(c)
	defer c.Close()
	config := &ssh.ServerConfig{
		PasswordCallback: func(cm ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			s.AuthCalls.Add(1)
			if cm.User() == s.opts.User && string(password) == s.opts.Password {
				return nil, nil
			}
			return nil, fmt.Errorf("password rejected")
		},
		PublicKeyCallback: func(cm ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			s.AuthCalls.Add(1)
			for _, k := range s.opts.AuthorizedKeys {
				if bytes.Equal(k.Marshal(), key.Marshal()) {
					return nil, nil
				}
			}
			return nil, fmt.Errorf("key rejected")
		},
	}
	config.AddHostKey(s.signer)
	sconn, chans, reqs, err := ssh.NewServerConn(c, config)
	if err != nil {
		return
	}
	defer sconn.Close()
	go s.handleRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "direct-tcpip" {
			nc.Reject(ssh.Prohibited, "unsupported")
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.forward(nc)
		}()
	}
}

func (s *Server) handleRequests(reqs <-chan *ssh.Request) {
	for req := range reqs {
		if req.WantReply && !s.Silent.Load() {
			req.Reply(true, nil)
		}
	}
}

func (s *Server) forward(nc ssh.NewChannel) {
	var msg struct {
		Addr       string
		Port       uint32
		OriginAddr string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(nc.ExtraData(), &msg); err != nil {
		nc.Reject(ssh.ConnectionFailed, "malformed request")
		return
	}
	target := net.JoinHostPort(msg.Addr, strconv.Itoa(int(msg.Port)))
	upstream, err := net.DialTimeout("tcp", target, 3*time.Second)
	if err != nil {
		nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	defer upstream.Close()
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	defer ch.Close()
	done := make(chan struct{}, 2)
	go func() {
		io.Copy(upstream, ch)
		if tc, ok := upstream.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		io.Copy(ch, upstream)
		ch.CloseWrite()
		done <- struct{}{}
	}()
	<-done
	<-done
}

// GenerateKey returns a fresh ed25519 key pair.
func GenerateKey() (ssh.Signer, ssh.PublicKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, nil, err
	}
	return signer, signer.PublicKey(), nil
}

// ServeEcho starts a TCP service that echoes everything back. Close the
// returned listener to stop it.
func ServeEcho(addr string) (net.Listener, error) { return serve(addr, echoHandler) }

// ServeEOF starts a TCP service that reads until the client half-closes,
// then answers with the number of bytes received and closes.
func ServeEOF(addr string) (net.Listener, error) { return serve(addr, eofHandler) }

func serve(addr string, handler func(net.Conn)) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				handler(c)
			}()
		}
	}()
	return ln, nil
}

func echoHandler(c net.Conn) { io.Copy(c, c) }

func eofHandler(c net.Conn) {
	n, _ := io.Copy(io.Discard, c)
	fmt.Fprintf(c, "received %d bytes\n", n)
}
