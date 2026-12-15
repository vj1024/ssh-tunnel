package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackoffDoublesAndCaps(t *testing.T) {
	b := newBackoff()
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute, time.Minute}
	for i, w := range want {
		got := b.failureDelay(0)
		if got < w*3/4 || got > w*5/4 {
			t.Errorf("attempt %d: got %v, want about %v", i+1, got, w)
		}
		if b.attempt != i+1 {
			t.Errorf("attempt counter = %d, want %d", b.attempt, i+1)
		}
	}
	// A session that lasted long enough starts the sequence over.
	if got := b.failureDelay(stableSession); got > 1250*time.Millisecond {
		t.Errorf("stable session did not reset backoff: %v", got)
	}
}

func TestBackoffKeepsCountAfterShortSession(t *testing.T) {
	b := newBackoff()
	b.failureDelay(0)
	if got := b.failureDelay(5 * time.Second); got < 1500*time.Millisecond {
		t.Errorf("short session should keep counting: %v", got)
	}
}

func TestRingLogQuery(t *testing.T) {
	r := newRingLog(4)
	for i := 1; i <= 5; i++ {
		r.add(LogEntry{Message: fmt.Sprint(i)})
	}
	got, last := r.query(0, 10)
	if !reflect.DeepEqual(seqsOf(got), []uint64{2, 3, 4, 5}) || last != 5 {
		t.Fatalf("oldest evicted wrongly: seqs=%v last=%d", seqsOf(got), last)
	}
	if got, _ = r.query(3, 10); !reflect.DeepEqual(seqsOf(got), []uint64{4, 5}) {
		t.Errorf("after=3: %v", seqsOf(got))
	}
	if got, _ = r.query(0, 2); !reflect.DeepEqual(seqsOf(got), []uint64{4, 5}) {
		t.Errorf("limit=2 should keep newest: %v", seqsOf(got))
	}
	r.clear()
	if got, last = r.query(0, 10); len(got) != 0 || last != 5 {
		t.Errorf("after clear: %d entries, last=%d", len(got), last)
	}
	if got, _ = r.query(0, 10); len(got) != 0 {
		t.Errorf("cleared entries must not reappear: %v", seqsOf(got))
	}
	r.add(LogEntry{Message: "new"})
	if got, _ = r.query(0, 10); !reflect.DeepEqual(seqsOf(got), []uint64{6}) {
		t.Errorf("sequence numbers must keep increasing: %v", seqsOf(got))
	}
}

func seqsOf(entries []LogEntry) []uint64 {
	out := make([]uint64, len(entries))
	for i, e := range entries {
		out[i] = e.Seq
	}
	return out
}

func TestValidateListenPorts(t *testing.T) {
	l := func(addr string, port int) Tunnel {
		return Tunnel{Type: TunnelLocal, ListenAddr: addr, ListenPort: port, DestHost: "127.0.0.1", DestPort: 80}
	}
	cases := []struct {
		name    string
		tunnels []Tunnel
		ok      bool
	}{
		{"same address twice", []Tunnel{l("127.0.0.1", 80), l("127.0.0.1", 80)}, false},
		{"different addresses", []Tunnel{l("127.0.0.1", 80), l("192.168.1.2", 80)}, true},
		{"wildcard overlaps specific", []Tunnel{l("127.0.0.1", 80), l("0.0.0.0", 80)}, false},
		{"wildcard listed first", []Tunnel{l("0.0.0.0", 80), l("127.0.0.1", 80)}, false},
		{"different ports", []Tunnel{l("127.0.0.1", 80), l("127.0.0.1", 81)}, true},
	}
	for _, tc := range cases {
		cfg := Config{Servers: []Server{{ID: "s", Tunnels: tc.tunnels}}}
		cfg.Normalize()
		err := cfg.validateListenPorts()
		if tc.ok != (err == nil) {
			t.Errorf("%s: ok=%v, err=%v", tc.name, tc.ok, err)
		}
	}
}

func TestSocks5Handshake(t *testing.T) {
	ipv6 := bytes.Repeat([]byte{0}, 15)
	ipv6 = append(ipv6, 1)
	cases := []struct {
		name string
		atyp byte
		addr []byte
		want string
	}{
		{"ipv4", 1, []byte{10, 0, 0, 1}, "10.0.0.1:8080"},
		{"ipv6", 4, ipv6, "[::1]:8080"},
		{"hostname", 3, append([]byte{9}, "localhost"...), "localhost:8080"},
	}
	for _, tc := range cases {
		client, server := net.Pipe()
		type result struct {
			dest string
			err  error
		}
		ch := make(chan result, 1)
		go func() {
			dest, err := socks5Handshake(server, 2*time.Second)
			ch <- result{dest, err}
		}()
		if _, err := client.Write([]byte{socksVersion, 1, socksNoAuth}); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, 2)
		if _, err := io.ReadFull(client, reply); err != nil || !bytes.Equal(reply, []byte{socksVersion, socksNoAuth}) {
			t.Fatalf("%s: greeting reply %v %v", tc.name, reply, err)
		}
		client.Write(append([]byte{socksVersion, socksCmdConnect, 0, tc.atyp}, tc.addr...))
		client.Write([]byte{0x1f, 0x90})
		got := <-ch
		if got.err != nil || got.dest != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got.dest, got.err, tc.want)
		}
		client.Close()
	}
}

func TestSocks5RejectsUnsupportedAuth(t *testing.T) {
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() {
		if _, err := socks5Handshake(server, time.Second); err == nil {
			t.Error("handshake should fail when only username/password auth is offered")
		}
		close(done)
	}()
	client.Write([]byte{socksVersion, 1, 2}) // only "username/password" offered
	reply := make([]byte, 2)
	if _, err := io.ReadFull(client, reply); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(reply, []byte{socksVersion, socksNoAcceptAuth}) {
		t.Errorf("expected no-acceptable-methods reply, got %v", reply)
	}
	<-done
	client.Close()
}

func TestClassify(t *testing.T) {
	cases := []struct {
		err  error
		kind ErrorKind
	}{
		{&net.OpError{Op: "read", Err: io.EOF}, ErrNetwork},
		{io.ErrUnexpectedEOF, ErrNetwork},
		{fmt.Errorf("ssh: handshake failed: %w", context.DeadlineExceeded), ErrNetwork},
		{errors.New("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none password], no supported methods remain"), ErrAuth},
		{errors.New("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey], no supported methods remain"), ErrAuth},
		{errors.New("ssh: no common algorithm for host key; we offered [ssh-ed25519], peer offered [ssh-rsa]"), ErrConfig},
		{errors.New("ssh: overflow in version string"), ErrNetwork},
	}
	for _, tc := range cases {
		if got := classify(tc.err); got.Kind != tc.kind {
			t.Errorf("%v: kind = %s, want %s", tc.err, got.Kind, tc.kind)
		}
	}
}

// closeWriteConn records a half-close.
type closeWriteConn struct {
	net.Conn
	closedWrite atomic.Bool
}

func (c *closeWriteConn) CloseWrite() error {
	c.closedWrite.Store(true)
	return nil
}

func TestCopyStreamPropagatesHalfClose(t *testing.T) {
	src, srcPeer := net.Pipe()
	defer srcPeer.Close()
	dst, dstPeer := net.Pipe()
	defer dstPeer.Close()
	rec := &closeWriteConn{Conn: dst}
	never := make(chan struct{})
	var n atomic.Int64
	done := make(chan struct{})
	go func() {
		copyStream(rec, src, &n, never)
		close(done)
	}()

	srcPeer.Write([]byte("hi"))
	srcPeer.Close() // EOF on the source side
	buf := make([]byte, 2)
	if _, err := io.ReadFull(dstPeer, buf); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("copyStream did not return after EOF")
	}
	if string(buf) != "hi" || n.Load() != 2 || !rec.closedWrite.Load() {
		t.Errorf("got %q, %d bytes, closeWrite=%v", buf, n.Load(), rec.closedWrite.Load())
	}
}

func TestCopyStreamGivesUpWhenIdleAfterHalfClose(t *testing.T) {
	old := idleAfterHalfClose
	idleAfterHalfClose = 80 * time.Millisecond
	defer func() { idleAfterHalfClose = old }()

	src, srcPeer := net.Pipe()
	defer srcPeer.Close()
	dst, dstPeer := net.Pipe()
	defer dstPeer.Close()
	finished := make(chan struct{})
	close(finished) // the opposite direction already ended
	done := make(chan struct{})
	go func() {
		copyStream(dst, src, &atomic.Int64{}, finished)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("should give up on an idle connection after a half-close")
	}
}

func TestCopyStreamNeverCutsAnIdleConnection(t *testing.T) {
	old := idleAfterHalfClose
	idleAfterHalfClose = 80 * time.Millisecond
	defer func() { idleAfterHalfClose = old }()

	src, srcPeer := net.Pipe()
	defer srcPeer.Close()
	dst, dstPeer := net.Pipe()
	defer dstPeer.Close()
	stillOpen := make(chan struct{})
	done := make(chan struct{})
	go func() {
		copyStream(dst, src, &atomic.Int64{}, stillOpen)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("an idle connection was cut")
	case <-time.After(300 * time.Millisecond):
	}
	go srcPeer.Write([]byte("x"))
	buf := make([]byte, 1)
	if _, err := io.ReadFull(dstPeer, buf); err != nil || buf[0] != 'x' {
		t.Fatalf("data after an idle period: %q %v", buf, err)
	}
}

func TestLatencyIsNeverReportedAsZero(t *testing.T) {
	eng, err := New(&MemStore{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	c := &ServerConn{eng: eng}
	c.setRTT(0) // a round trip inside one clock tick
	if c.rtt != time.Millisecond {
		t.Fatalf("a zero round trip reads as %v", c.rtt)
	}
	c.setRTT(9 * time.Millisecond)
	if want := (3*time.Millisecond + 9*time.Millisecond) / 4; c.rtt != want {
		t.Fatalf("smoothing: got %v, want %v", c.rtt, want)
	}
}
