package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
)

// Tunnel runtime states.
const (
	TunnelOff       = "off"     // disabled
	TunnelPending   = "pending" // enabled, listener not up yet
	TunnelListening = "listening"
	TunnelFailed    = "failed" // could not bind; retrying in the background
)

// TunnelStatus is the runtime state of one tunnel.
type TunnelStatus struct {
	ID        string `json:"id"`
	ServerID  string `json:"serverId"`
	State     string `json:"state"`
	Error     string `json:"error,omitempty"`
	Active    int32  `json:"active"`    // connections currently being forwarded
	BytesUp   int64  `json:"bytesUp"`   // local application → server
	BytesDown int64  `json:"bytesDown"` // server → local application
}

// idleAfterHalfClose bounds how long a direction keeps running after the
// other one finished. It is a variable so tests can shorten it.
var idleAfterHalfClose = time.Minute

const (
	forwardLogInterval = 5 * time.Second
	copyBufferSize     = 32 * 1024
)

// Windows socket error codes (WSAEADDRINUSE, WSAEACCES).
const (
	wsaEADDRINUSE = 10048
	wsaEACCES     = 10013
)

// Listener owns one local listening socket and forwards every accepted
// connection through its server session.
type Listener struct {
	eng      *Engine
	tun      Tunnel
	serverID string
	conn     *ServerConn
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}

	up     atomic.Int64
	down   atomic.Int64
	active atomic.Int32

	mu      sync.Mutex
	ln      net.Listener
	state   string
	errMsg  string
	lastLog time.Time
}

func newListener(eng *Engine, tun Tunnel, serverID string, conn *ServerConn) *Listener {
	return &Listener{eng: eng, tun: tun, serverID: serverID, conn: conn, done: make(chan struct{})}
}

func (l *Listener) start(parent context.Context) {
	l.ctx, l.cancel = context.WithCancel(parent)
	go l.run()
}

// stop closes the listening socket and every connection being forwarded.
func (l *Listener) stop() {
	if l.cancel == nil {
		return
	}
	l.cancel()
	l.mu.Lock()
	ln := l.ln
	l.mu.Unlock()
	if ln != nil {
		ln.Close() // unblocks Accept so run returns
	}
}

// describe names the tunnel in logs.
func (l *Listener) describe() string {
	if l.tun.Type == TunnelSocks5 {
		return "SOCKS5 " + l.tun.ListenAddress()
	}
	return l.tun.ListenAddress() + " → " + l.tun.DestAddress()
}

func (l *Listener) run() {
	defer close(l.done)
	addr := l.tun.ListenAddress()
	for {
		// The socket stays bound across SSH reconnects, so the port cannot be
		// taken by another program while the session is down.
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			l.mu.Lock()
			l.ln = ln
			l.mu.Unlock()
			if l.ctx.Err() != nil {
				ln.Close()
				return
			}
			l.setState(TunnelListening, "")
			l.eng.logf(LevelInfo, l.serverID, l.tun.ID, "正在监听 %s", l.describe())
			l.serve(ln)
			return
		}
		msg := describeBindErr(err, l.tun)
		l.setState(TunnelFailed, msg.Error())
		l.eng.logf(LevelError, l.serverID, l.tun.ID, "无法监听 %s：%s，将自动重试", addr, msg)
		select {
		case <-l.ctx.Done():
			return
		case <-time.After(l.eng.opts.bindRetry()):
		}
	}
}

func (l *Listener) serve(ln net.Listener) {
	defer ln.Close()
	for {
		c, err := ln.Accept()
		if err != nil {
			if l.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond) // transient error; do not spin
			continue
		}
		l.tune(c)
		go l.handle(c)
	}
}

// tune makes a local socket behave well under load and lets a silently
// vanished peer be detected.
func (l *Listener) tune(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		tc.SetKeepAlive(true)
		tc.SetKeepAlivePeriod(tcpKeepAlive)
		tc.SetNoDelay(true)
	}
}

func (l *Listener) handle(local net.Conn) {
	dest := l.tun.DestAddress()
	if l.tun.Type == TunnelSocks5 {
		var err error
		if dest, err = socks5Handshake(local, 10*time.Second); err != nil {
			local.Close()
			return
		}
	}
	ctx, cancel := context.WithTimeout(l.ctx, openTimeout+l.eng.opts.readyWait())
	remote, lost, err := l.conn.openChannel(ctx, dest)
	cancel()
	if err != nil {
		if l.tun.Type == TunnelSocks5 {
			socks5Reply(local, socksReplyFailure)
		}
		local.Close()
		l.noteForwardFailure(dest, err)
		return
	}
	if l.tun.Type == TunnelSocks5 {
		socks5Reply(local, socksReplySuccess)
	}
	l.active.Add(1)
	defer l.active.Add(-1)
	l.pipe(local, remote, lost)
}

func (l *Listener) noteForwardFailure(dest string, err error) {
	now := time.Now()
	l.mu.Lock()
	quiet := now.Sub(l.lastLog) < forwardLogInterval
	if !quiet {
		l.lastLog = now
	}
	l.mu.Unlock()
	if quiet {
		return
	}
	l.eng.logf(LevelWarn, l.serverID, l.tun.ID, "转发到 %s 失败：%s", dest, describeOpenErr(err))
}

// pipe copies data in both directions until both are done. It also tears the
// pair down when the SSH session behind it ends or the tunnel is stopped, so
// applications see a reset and reconnect instead of waiting on a dead socket.
func (l *Listener) pipe(local, remote net.Conn, sessionLost <-chan struct{}) {
	upDone := make(chan struct{})
	downDone := make(chan struct{})
	allDone := make(chan struct{})
	go func() {
		<-upDone
		<-downDone
		close(allDone)
	}()
	go func() {
		select {
		case <-sessionLost:
		case <-l.ctx.Done():
		case <-allDone:
		}
		local.Close()
		remote.Close()
	}()
	go func() {
		defer close(upDone)
		copyStream(remote, local, &l.up, downDone)
	}()
	go func() {
		defer close(downDone)
		copyStream(local, remote, &l.down, upDone)
	}()
	<-allDone
}

// copyStream copies src to dst until src is exhausted, then half-closes dst.
// Once the opposite direction has finished it gives up after
// idleAfterHalfClose without data: the peer that half-closed is not coming
// back. Idle connections in normal operation are never cut.
func copyStream(dst, src net.Conn, counter *atomic.Int64, oppositeDone <-chan struct{}) {
	buf := make([]byte, copyBufferSize)
	idle := false
	for {
		if !idle {
			select {
			case <-oppositeDone:
				idle = true
				src.SetReadDeadline(time.Now().Add(idleAfterHalfClose))
			default:
			}
		}
		n, err := src.Read(buf)
		if n > 0 {
			counter.Add(int64(n))
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			// This direction is over. Tell the other side that no more data
			// is coming (like sshd does with shutdown()): protocols that end
			// on EOF would otherwise wait forever, and so would we.
			if cw, ok := dst.(interface{ CloseWrite() error }); ok {
				cw.CloseWrite()
			}
			return
		}
	}
}

func (l *Listener) setState(state, errMsg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state, l.errMsg = state, errMsg
	l.eng.emitState()
}

func (l *Listener) status() TunnelStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	return TunnelStatus{
		ID:        l.tun.ID,
		ServerID:  l.serverID,
		State:     l.state,
		Error:     l.errMsg,
		Active:    l.active.Load(),
		BytesUp:   l.up.Load(),
		BytesDown: l.down.Load(),
	}
}

// describeOpenErr explains why a channel could not be opened.
func describeOpenErr(err error) string {
	var oce *ssh.OpenChannelError
	if errors.As(err, &oce) {
		switch oce.Reason {
		case ssh.Prohibited:
			return "服务器禁止了端口转发（AllowTcpForwarding）"
		case ssh.ConnectionFailed:
			return "目标不可达：" + oce.Message
		}
		if oce.Message != "" {
			return oce.Message
		}
	}
	switch {
	case errors.Is(err, errNotReady):
		return "SSH 连接未就绪"
	case errors.Is(err, context.DeadlineExceeded):
		return "打开通道超时"
	}
	return describeNetErr(err)
}

// describeBindErr turns a listen failure into something actionable. The
// Windows codes are checked numerically because the syscall package does not
// export them on every platform the engine builds for.
func describeBindErr(err error, tun Tunnel) error {
	errno := errnoOf(err)
	switch {
	case errors.Is(err, syscall.EADDRINUSE) || errno == wsaEADDRINUSE:
		return fmt.Errorf("本地端口 %d 已被其他程序占用", tun.ListenPort)
	case errors.Is(err, syscall.EACCES) || errno == wsaEACCES:
		return fmt.Errorf("没有权限监听 %s（端口已被系统保留，或小于 1024）", tun.ListenAddress())
	}
	return err
}

func errnoOf(err error) int {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return int(errno)
	}
	return 0
}
