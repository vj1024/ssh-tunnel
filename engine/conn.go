package engine

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

// ConnState is where one server session is in its lifecycle.
type ConnState string

const (
	StateIdle         ConnState = "idle" // no enabled tunnels
	StateConnecting   ConnState = "connecting"
	StateConnected    ConnState = "connected"
	StateReconnecting ConnState = "reconnecting" // waiting to retry after a transient failure
	StateError        ConnState = "error"        // needs the user: auth, host key or config
)

const (
	stableSession = 2 * time.Minute // sessions that lasted this long reset the backoff
	openTimeout   = 10 * time.Second
)

var errNotReady = errors.New("ssh 会话未就绪")

// StatusError describes why a session is not connected.
type StatusError struct {
	Kind        ErrorKind `json:"kind"`
	Message     string    `json:"message"`
	Fingerprint string    `json:"fingerprint,omitempty"` // for hostkey and hostkey_mismatch
	KeyType     string    `json:"keyType,omitempty"`
}

// ServerStatus is the runtime state of one server session.
type ServerStatus struct {
	ID             string       `json:"id"`
	State          ConnState    `json:"state"`
	Attempt        int          `json:"attempt"`           // consecutive failed attempts
	RetryAt        int64        `json:"retryAt,omitempty"` // unix ms of the next automatic attempt
	LastError      *StatusError `json:"lastError,omitempty"`
	RTTMs          int64        `json:"rttMs"`                    // keepalive round trip, 0 if unknown
	ConnectedSince int64        `json:"connectedSince,omitempty"` // unix ms
}

type endKind int

const (
	endStop   endKind = iota // the engine is shutting down
	endReload                // settings changed, reconnect immediately
	endDead                  // connection lost or keepalive timed out
)

type endReason struct {
	kind endKind
	msg  string // why the session ended, for endDead
}

// ServerConn owns the SSH session of one server. A single goroutine (run)
// connects, keeps the connection alive and reconnects; listeners reach the
// current session through openChannel.
type ServerConn struct {
	eng    *Engine
	id     string
	ctx    context.Context
	stopFn context.CancelFunc

	mu          sync.Mutex
	state       ConnState
	attempt     int
	retryAt     time.Time
	lastErr     *StatusError
	rtt         time.Duration
	connectedAt time.Time
	client      *ssh.Client
	ready       chan struct{} // closed while client is set
	lost        chan struct{} // closed when the current session ends

	kick    chan struct{} // (re)connect now; reloads when connected and settings changed
	probe   chan struct{} // run a keepalive check now
	applied atomic.Value  // string: signature of the settings of the current session
	// skipDelay is set when the user asked to retry now: the next session
	// end reconnects at once instead of waiting out the backoff.
	skipDelay atomic.Bool
	runDone   chan struct{}
}

func newServerConn(eng *Engine, id string) *ServerConn {
	return &ServerConn{
		eng:     eng,
		id:      id,
		ready:   make(chan struct{}),
		lost:    make(chan struct{}),
		kick:    make(chan struct{}, 1),
		probe:   make(chan struct{}, 1),
		runDone: make(chan struct{}),
	}
}

func (c *ServerConn) start(parent context.Context) {
	c.ctx, c.stopFn = context.WithCancel(parent)
	go c.run()
}

func (c *ServerConn) stop() {
	if c.stopFn != nil {
		c.stopFn()
	}
}

func (c *ServerConn) appliedSig() string {
	v, _ := c.applied.Load().(string)
	return v
}

func statusOf(de *Error) *StatusError {
	return &StatusError{Kind: de.Kind, Message: de.Msg, Fingerprint: de.Fingerprint, KeyType: de.KeyType}
}

func (c *ServerConn) run() {
	defer close(c.runDone)
	ctx := c.ctx
	bo := newBackoff()
	for {
		if ctx.Err() != nil {
			return
		}
		c.set(StateConnecting, nil, 0, bo.attempt)
		srv, ok := c.eng.server(c.id)
		if !ok {
			c.set(StateIdle, nil, 0, 0)
			return
		}
		// Remember which settings this attempt uses, so a later kick can tell
		// whether they changed in the meantime.
		c.applied.Store(connSig(srv))
		client, info, err := dial(ctx, &srv)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			de := toError(err)
			if de.Kind == ErrNetwork {
				delay := bo.failureDelay(0)
				c.eng.logf(LevelWarn, c.id, "", "连接失败：%s；%s 后重试（第 %d 次）", de.Msg, formatDelay(delay), bo.attempt)
				c.set(StateReconnecting, statusOf(de), delay, bo.attempt)
				if !c.sleep(ctx, delay) {
					return
				}
				continue
			}
			c.eng.logf(LevelError, c.id, "", "连接失败：%s，已停止自动重连", de.Msg)
			bo.reset()
			c.set(StateError, statusOf(de), 0, 0)
			if !c.waitKick(ctx) {
				return
			}
			continue
		}
		bo.reset()
		c.eng.hostKeySeen(c.id, info.KeyType)
		c.eng.logf(LevelInfo, c.id, "", "已连接 %s", srv.Address())
		c.setClient(client)
		c.set(StateConnected, nil, 0, 0)
		since := time.Now()
		reason := c.maintain(ctx, client, srv.KeepAlive)
		upFor := time.Since(since)
		c.setClient(nil)
		client.Close()
		if ctx.Err() != nil {
			return
		}
		delay := time.Duration(0)
		if reason.kind == endReload {
			c.eng.logf(LevelInfo, c.id, "", "配置已变更，重新连接")
		} else if c.skipDelay.CompareAndSwap(true, false) {
			// The user asked to retry now; do not make them wait out the backoff.
			c.eng.logf(LevelWarn, c.id, "", "%s；立即重试", reason.msg)
		} else {
			delay = bo.failureDelay(upFor)
			c.eng.logf(LevelWarn, c.id, "", "%s；%s 后重试", reason.msg, formatDelay(delay))
		}
		c.set(StateReconnecting, &StatusError{Kind: ErrNetwork, Message: reason.msg}, delay, bo.attempt)
		if !c.sleep(ctx, delay) {
			return
		}
	}
}

// maintain keeps an established session healthy until it ends.
func (c *ServerConn) maintain(ctx context.Context, client *ssh.Client, ka KeepAlive) endReason {
	dead := make(chan error, 1)
	go func() { dead <- client.Wait() }()
	// A first probe goes out at once: it confirms the session works and gives
	// a latency reading without waiting a whole interval. A miss here is left
	// to the loop, which watches for the session ending anyway.
	if ok, rtt, _ := ping(client, ka.timeout()); ok {
		c.setRTT(rtt)
	}
	ticker := time.NewTicker(ka.interval())
	defer ticker.Stop()
	missed := 0
	for {
		afterNetworkChange := false
		select {
		case <-ctx.Done():
			return endReason{kind: endStop}
		case err := <-dead:
			return endReason{kind: endDead, msg: "连接已断开：" + describeNetErr(err)}
		case <-c.kick:
			// A kick means "settings may have changed". Only reconnect if they did.
			if srv, ok := c.eng.server(c.id); ok && connSig(srv) != c.appliedSig() {
				return endReason{kind: endReload}
			}
			continue
		case <-ticker.C:
		case <-c.probe:
			afterNetworkChange = true
		}
		ok, rtt, err := ping(client, ka.timeout())
		if ok {
			missed = 0
			c.setRTT(rtt)
			continue
		}
		missed++
		if afterNetworkChange {
			// Right after a network change an unanswered probe is enough:
			// the old path is almost certainly gone and reconnecting is cheap.
			return endReason{kind: endDead, msg: "网络已变化且服务端无响应"}
		}
		c.eng.logf(LevelWarn, c.id, "", "保活无响应（%d/%d）：%v", missed, ka.MaxMissed, err)
		if missed >= ka.MaxMissed {
			return endReason{kind: endDead, msg: "保活超时，连接已失效"}
		}
	}
}

var errKeepAliveTimeout = errors.New("等待应答超时")

// ping sends an OpenSSH style keepalive and waits for the reply. Servers that
// do not know the request still answer (with a failure), which proves liveness.
func ping(client *ssh.Client, timeout time.Duration) (bool, time.Duration, error) {
	type result struct {
		ok  bool
		err error
	}
	start := time.Now()
	ch := make(chan result, 1)
	go func() {
		ok, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
		ch <- result{ok, err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		if r.err != nil {
			return false, 0, r.err
		}
		return true, time.Since(start), nil
	case <-timer.C:
		return false, 0, errKeepAliveTimeout
	}
}

// sleep waits for d, or returns early when kicked. False means stop.
func (c *ServerConn) sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-c.kick:
		return true
	case <-timer.C:
		return true
	}
}

// waitKick blocks until kicked. False means stop.
func (c *ServerConn) waitKick(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-c.kick:
		return true
	}
}

// kickNow asks for an immediate (re)connect attempt. Safe to call any time.
func (c *ServerConn) kickNow() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// retryNow answers the user's "retry now". A live session is probed right
// away, which doubles as a latency reading; a session that no longer works
// is dropped and reconnected without waiting out the backoff. A session that
// is not up gets the usual nudge. Probing runs here so the caller learns the
// outcome before the call returns; the reconnect itself stays with the run
// loop.
func (c *ServerConn) retryNow() {
	c.mu.Lock()
	state, client := c.state, c.client
	c.mu.Unlock()

	if state != StateConnected || client == nil {
		// Connecting, reconnecting, error, idle: nudge the loop. A backoff
		// sleep ends early and dials at once; an error state waits for it.
		c.kickNow()
		return
	}
	ok, rtt, err := ping(client, c.probeTimeout())
	if ok {
		c.setRTT(rtt) // the session works; the fresh reading is the answer
		return
	}
	// The session is gone: end it now and skip the backoff that would
	// otherwise delay the reconnect.
	c.eng.logf(LevelWarn, c.id, "", "探测无响应（%v），立即重连", err)
	c.skipDelay.Store(true)
	client.Close()
}

// probeTimeout is how long a retryNow probe waits for its reply.
func (c *ServerConn) probeTimeout() time.Duration {
	if srv, ok := c.eng.server(c.id); ok {
		if t := srv.KeepAlive.timeout(); t > 0 {
			return t
		}
	}
	return 5 * time.Second
}

// networkChanged is called when the device's network changed: sessions that
// are waiting to retry try now, established sessions are checked.
func (c *ServerConn) networkChanged() {
	c.mu.Lock()
	state := c.state
	c.mu.Unlock()
	switch state {
	case StateReconnecting:
		c.kickNow()
	case StateConnected:
		select {
		case c.probe <- struct{}{}:
		default:
		}
	}
}

func (c *ServerConn) set(state ConnState, stErr *StatusError, delay time.Duration, attempt int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state = state
	c.attempt = attempt
	if stErr != nil {
		c.lastErr = stErr
	} else if state == StateConnected {
		c.lastErr = nil
	}
	c.retryAt = time.Time{}
	if state == StateReconnecting && delay > 0 {
		c.retryAt = time.Now().Add(delay)
	}
	c.eng.emitState()
}

func (c *ServerConn) setRTT(sample time.Duration) {
	// Loopback round trips can finish within one clock tick (Windows' ticks
	// are coarse), which reads as zero. Latency is shown in whole
	// milliseconds anyway, so a measurement is never shorter than one.
	if sample < time.Millisecond {
		sample = time.Millisecond
	}
	c.mu.Lock()
	if c.rtt == 0 {
		c.rtt = sample
	} else {
		c.rtt = (3*c.rtt + sample) / 4 // smooth spikes out of the displayed latency
	}
	c.mu.Unlock()
	c.eng.emitState()
}

func (c *ServerConn) setClient(client *ssh.Client) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.client = client
	if client != nil {
		c.connectedAt = time.Now()
		close(c.ready)
	} else {
		c.ready = make(chan struct{})
		close(c.lost) // resets every connection forwarded through this session
		c.lost = make(chan struct{})
	}
}

func (c *ServerConn) status() ServerStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := ServerStatus{ID: c.id, State: c.state, Attempt: c.attempt}
	if c.rtt > 0 {
		st.RTTMs = max(c.rtt.Milliseconds(), 1) // loopback round trips take microseconds
	}
	if c.lastErr != nil {
		e := *c.lastErr
		st.LastError = &e
	}
	if c.state == StateReconnecting && !c.retryAt.IsZero() {
		st.RetryAt = c.retryAt.UnixMilli()
	}
	if c.state == StateConnected {
		st.ConnectedSince = c.connectedAt.UnixMilli()
	}
	return st
}

// presentedHostKey is the fingerprint the server last showed while unconfirmed.
func (c *ServerConn) presentedHostKey() (fingerprint, keyType string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastErr != nil && (c.lastErr.Kind == ErrHostKey || c.lastErr.Kind == ErrHostKeyMismatch) {
		return c.lastErr.Fingerprint, c.lastErr.KeyType
	}
	return "", ""
}

// waitReady returns the current session, waiting up to max for one to be
// established. Fails fast when the session is in a state that will not
// recover on its own.
func (c *ServerConn) waitReady(ctx context.Context, max time.Duration) (*ssh.Client, <-chan struct{}, error) {
	deadline := time.Now().Add(max)
	for {
		c.mu.Lock()
		client, ready, lost, state := c.client, c.ready, c.lost, c.state
		c.mu.Unlock()
		if client != nil {
			return client, lost, nil
		}
		if state == StateError || state == StateIdle {
			return nil, nil, errNotReady
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, nil, errNotReady
		}
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, nil, ctx.Err()
		case <-ready:
			timer.Stop()
		case <-timer.C:
			return nil, nil, errNotReady
		}
	}
}

// openChannel opens a direct-tcpip channel through the current session. If
// the session is down it waits briefly, so connections that arrive during a
// short reconnect succeed instead of failing. The returned channel is closed
// when that session ends.
func (c *ServerConn) openChannel(ctx context.Context, addr string) (net.Conn, <-chan struct{}, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	client, lost, err := c.waitReady(ctx, c.eng.opts.readyWait())
	if err != nil {
		return nil, nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	conn, err := client.DialContext(dctx, "tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	return conn, lost, nil
}
