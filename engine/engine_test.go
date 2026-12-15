package engine_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/vj1024/ssh-tunnel/engine"
	"github.com/vj1024/ssh-tunnel/internal/testsshd"
)

// hostSigner is shared by every test server so a restarted one keeps its identity.
var hostSigner ssh.Signer

func TestMain(m *testing.M) {
	signer, _, err := testsshd.GenerateKey()
	if err != nil {
		panic(err)
	}
	hostSigner = signer
	os.Exit(m.Run())
}

func creds() testsshd.Options {
	return testsshd.Options{User: "alice", Password: "secret", Signer: hostSigner}
}

// fastKeepAlive detects a dead peer in a few seconds so tests stay quick.
var fastKeepAlive = engine.KeepAlive{IntervalSec: 1, TimeoutSec: 1, MaxMissed: 2}

func newSSHd(t *testing.T, addr string, opts testsshd.Options) *testsshd.Server {
	t.Helper()
	s, err := testsshd.Listen(addr, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// setup returns an engine, a running SSH server and the port of an echo
// service behind it.
func setup(t *testing.T, opts *engine.Options) (*engine.Engine, *testsshd.Server, int) {
	t.Helper()
	sshd := newSSHd(t, "127.0.0.1:0", creds())
	echo, err := testsshd.ServeEcho("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { echo.Close() })
	eng, err := engine.New(&engine.MemStore{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.Close)
	return eng, sshd, portOf(echo.Addr().String())
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func portOf(addr string) int {
	port, _ := strconv.Atoi(addr[strings.LastIndex(addr, ":")+1:])
	return port
}

// newServer describes sshd with the given tunnels and its host key confirmed.
func newServer(sshd *testsshd.Server, tunnels ...engine.Tunnel) engine.Server {
	srv := newServerAt(sshd.Addr(), tunnels...)
	srv.HostKey = engine.HostKeyFingerprint(sshd.HostKey())
	return srv
}

// newServerAt describes an SSH endpoint whose host key was never confirmed.
func newServerAt(addr string, tunnels ...engine.Tunnel) engine.Server {
	host, _, _ := net.SplitHostPort(addr)
	c := creds()
	return engine.Server{
		Name: "lab", Host: host, Port: portOf(addr), User: c.User,
		AuthType: engine.AuthPassword, Password: c.Password,
		KeepAlive: fastKeepAlive, Tunnels: tunnels,
	}
}

func localTunnel(t *testing.T, destPort int) engine.Tunnel {
	return engine.Tunnel{Name: "echo", Type: engine.TunnelLocal, ListenAddr: "127.0.0.1", ListenPort: freePort(t), DestHost: "127.0.0.1", DestPort: destPort, Enabled: true}
}

func mustCall(t *testing.T, eng *engine.Engine, method string, params any) any {
	t.Helper()
	raw, _ := json.Marshal(params)
	res, err := eng.Call(context.Background(), method, raw)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return res
}

func saveServer(t *testing.T, eng *engine.Engine, srv engine.Server) engine.Server {
	t.Helper()
	return mustCall(t, eng, "server.save", map[string]any{"server": srv}).(engine.Server)
}

func stateOf(eng *engine.Engine) engine.State {
	res, err := eng.Call(context.Background(), "state.get", nil)
	if err != nil {
		panic(err)
	}
	return res.(engine.State)
}

func serverStatus(st engine.State, id string) engine.ServerStatus {
	for _, s := range st.Servers {
		if s.ID == id {
			return s
		}
	}
	return engine.ServerStatus{}
}

func tunnelStatus(st engine.State, id string) engine.TunnelStatus {
	for _, tn := range st.Tunnels {
		if tn.ID == id {
			return tn
		}
	}
	return engine.TunnelStatus{}
}

func connected(eng *engine.Engine, id string) func() bool {
	return func() bool { return serverStatus(stateOf(eng), id).State == engine.StateConnected }
}

func inError(kind engine.ErrorKind) func(engine.ServerStatus) bool {
	return func(s engine.ServerStatus) bool {
		return s.State == engine.StateError && s.LastError != nil && s.LastError.Kind == kind
	}
}

func waitFor(t *testing.T, eng *engine.Engine, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; state is %s", what, describe(eng.State()))
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// echo sends msg to a local port and returns what comes back.
func echo(t *testing.T, port int, msg string) string {
	t.Helper()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		t.Fatalf("dial local port %d: %v", port, err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	return string(buf)
}

// describe renders a State for failure messages.
func describe(st engine.State) string {
	var b strings.Builder
	for _, s := range st.Servers {
		fmt.Fprintf(&b, "; server %s: %s (attempt %d)", s.ID, s.State, s.Attempt)
		if s.LastError != nil {
			fmt.Fprintf(&b, " %s: %s [%s]", s.LastError.Kind, s.LastError.Message, s.LastError.Fingerprint)
		}
	}
	for _, tn := range st.Tunnels {
		fmt.Fprintf(&b, "; tunnel %s: %s %s", tn.ID, tn.State, tn.Error)
	}
	return b.String()
}

func TestLocalForwardEndToEnd(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	tun := localTunnel(t, echoPort)
	srv := saveServer(t, eng, newServer(sshd, tun))
	tun = srv.Tunnels[0] // the engine assigned the IDs
	eng.Start(context.Background())

	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))
	if got := echo(t, tun.ListenPort, "hello tunnel"); got != "hello tunnel" {
		t.Fatalf("echo = %q", got)
	}
	waitFor(t, eng, 3*time.Second, "byte counters", func() bool {
		ts := tunnelStatus(stateOf(eng), tun.ID)
		return ts.State == engine.TunnelListening && ts.BytesUp == int64(len("hello tunnel")) && ts.BytesDown == int64(len("hello tunnel"))
	})
}

func TestHostKeyConfirmedBeforeCredentialsAreSent(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	tun := localTunnel(t, echoPort)
	srv := newServer(sshd, tun)
	srv.HostKey = "" // never connected before
	srv = saveServer(t, eng, srv)
	eng.Start(context.Background())

	waitFor(t, eng, 5*time.Second, "host key prompt", func() bool {
		return inError(engine.ErrHostKey)(serverStatus(stateOf(eng), srv.ID))
	})
	status := serverStatus(stateOf(eng), srv.ID)
	if status.LastError.Fingerprint != engine.HostKeyFingerprint(sshd.HostKey()) {
		t.Errorf("presented fingerprint = %s", status.LastError.Fingerprint)
	}
	if status.LastError.KeyType != "ssh-ed25519" {
		t.Errorf("key type = %s", status.LastError.KeyType)
	}
	time.Sleep(300 * time.Millisecond)
	if n := sshd.AuthCalls.Load(); n != 0 {
		t.Fatalf("credentials were checked %d times before the host key was confirmed", n)
	}

	mustCall(t, eng, "hostkey.confirm", map[string]any{"serverId": srv.ID, "fingerprint": status.LastError.Fingerprint})
	waitFor(t, eng, 5*time.Second, "connected after confirming", connected(eng, srv.ID))
	echo(t, tun.ListenPort, "secret")

	cfg := mustCall(t, eng, "config.get", nil).(engine.Config)
	saved, _, _ := cfg.FindServer(srv.ID)
	if saved.HostKey != status.LastError.Fingerprint || saved.KeyType != "ssh-ed25519" {
		t.Errorf("host key not pinned: %+v", saved)
	}
}

func TestHostKeyMismatchStops(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	srv := newServer(sshd, localTunnel(t, echoPort))
	srv.HostKey = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" // what we pinned is not what the server shows
	srv = saveServer(t, eng, srv)
	eng.Start(context.Background())

	waitFor(t, eng, 5*time.Second, "mismatch error", func() bool {
		return inError(engine.ErrHostKeyMismatch)(serverStatus(stateOf(eng), srv.ID))
	})
	accepts := sshd.Accepts.Load()
	if accepts != 1 {
		t.Errorf("accepted %d connections, want 1", accepts)
	}
	time.Sleep(1500 * time.Millisecond)
	if sshd.Accepts.Load() != accepts {
		t.Errorf("engine kept retrying after a host key mismatch (%d connections)", sshd.Accepts.Load())
	}
	// Confirming anything other than what the server presented is refused.
	if _, err := eng.Call(context.Background(), "hostkey.confirm", mustJSON(map[string]any{"serverId": srv.ID, "fingerprint": "SHA256:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"})); err == nil {
		t.Error("confirming a fingerprint that was never presented should fail")
	}
}

func TestAuthFailureStopsUntilFixed(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	tun := localTunnel(t, echoPort)
	srv := newServer(sshd, tun)
	srv.Password = "wrong"
	srv = saveServer(t, eng, srv)
	eng.Start(context.Background())

	waitFor(t, eng, 5*time.Second, "auth error", func() bool {
		return inError(engine.ErrAuth)(serverStatus(stateOf(eng), srv.ID))
	})
	accepts := sshd.Accepts.Load()
	time.Sleep(2 * time.Second)
	if sshd.Accepts.Load() != accepts {
		t.Errorf("engine kept retrying a rejected password (%d → %d connections)", accepts, sshd.Accepts.Load())
	}

	srv.Password = creds().Password
	srv = saveServer(t, eng, srv)
	waitFor(t, eng, 5*time.Second, "connected after fixing the password", connected(eng, srv.ID))
	echo(t, tun.ListenPort, "fixed")
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func TestPrivateKeyAuth(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	opts := creds()
	opts.AuthorizedKeys = []ssh.PublicKey{signer.PublicKey()}
	sshd := newSSHd(t, "127.0.0.1:0", opts)
	eng, err := engine.New(&engine.MemStore{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.Close)

	plain, err := ssh.MarshalPrivateKey(priv, "test")
	if err != nil {
		t.Fatal(err)
	}
	locked, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "test", []byte("hunter2"))
	if err != nil {
		t.Fatal(err)
	}

	base := newServer(sshd, localTunnel(t, 9)) // the session only runs with an enabled tunnel
	base.AuthType = engine.AuthKey
	cases := []struct {
		name    string
		key     *pem.Block
		pass    string
		want    engine.ErrorKind // error kind expected before it connects
		wantMsg string
	}{
		{"plain key", plain, "", "", ""},
		{"missing passphrase", locked, "", engine.ErrConfig, "口令"},
		{"wrong passphrase", locked, "nope", engine.ErrConfig, "口令"},
		{"garbage", &pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: []byte("not a key")}, "", engine.ErrConfig, "私钥"},
	}
	for _, tc := range cases {
		srv := base
		srv.PrivateKey = string(pem.EncodeToMemory(tc.key))
		srv.KeyPassphrase = tc.pass
		srv = saveServer(t, eng, srv)
		eng.Start(context.Background())
		if tc.want == "" {
			waitFor(t, eng, 5*time.Second, tc.name+": connected", connected(eng, srv.ID))
		} else {
			waitFor(t, eng, 5*time.Second, tc.name+": config error", func() bool {
				return inError(tc.want)(serverStatus(stateOf(eng), srv.ID))
			})
			if msg := serverStatus(stateOf(eng), srv.ID).LastError.Message; !strings.Contains(msg, tc.wantMsg) {
				t.Errorf("%s: message %q should mention %q", tc.name, msg, tc.wantMsg)
			}
		}
		mustCall(t, eng, "server.delete", map[string]any{"id": srv.ID})
		waitFor(t, eng, 3*time.Second, tc.name+": session stopped", func() bool {
			return len(stateOf(eng).Servers) == 0
		})
	}
}

func TestReconnectsAfterServerDropsConnections(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	tun := localTunnel(t, echoPort)
	srv := saveServer(t, eng, newServer(sshd, tun))
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))
	echo(t, tun.ListenPort, "before")

	sshd.DisconnectAll()
	// A connection that arrives while the session is down is held until it is back.
	time.Sleep(200 * time.Millisecond)
	if got := echo(t, tun.ListenPort, "during"); got != "during" {
		t.Fatalf("connection during reconnect returned %q", got)
	}
	waitFor(t, eng, 5*time.Second, "connected again", func() bool {
		s := serverStatus(stateOf(eng), srv.ID)
		return s.State == engine.StateConnected && s.Attempt == 0
	})
	echo(t, tun.ListenPort, "after")
}

func TestSurvivesServerOutageAndKeepsLocalPort(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	tun := localTunnel(t, echoPort)
	srv := saveServer(t, eng, newServer(sshd, tun))
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))

	addr := sshd.Addr()
	sshd.Close() // the server goes away completely
	local := fmt.Sprintf("127.0.0.1:%d", tun.ListenPort)

	// The listening socket must stay ours while the session is down.
	c, err := net.DialTimeout("tcp", local, time.Second)
	if err != nil {
		t.Fatalf("local port should still accept TCP connections during an outage: %v", err)
	}
	c.SetDeadline(time.Now().Add(8 * time.Second))
	c.Write([]byte("x"))
	buf := make([]byte, 8)
	if _, err := c.Read(buf); err == nil {
		t.Fatal("connection during an outage should be closed, not answered")
	}
	c.Close()

	time.Sleep(300 * time.Millisecond)
	newSSHd(t, addr, creds())
	waitFor(t, eng, 15*time.Second, "connected after the server returns", connected(eng, srv.ID))
	if got := echo(t, tun.ListenPort, "back"); got != "back" {
		t.Fatalf("echo after outage = %q", got)
	}
}

func TestKeepaliveDetectsSilentPeer(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	tun := localTunnel(t, echoPort)
	srv := saveServer(t, eng, newServer(sshd, tun))
	tun = srv.Tunnels[0]
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))

	// The peer stops answering: a half-open connection that TCP alone would
	// not notice for a long time.
	sshd.Silent.Store(true)
	before := sshd.Accepts.Load()
	start := time.Now()
	waitFor(t, eng, 12*time.Second, "a new session after keepalive timeout", func() bool {
		s := serverStatus(stateOf(eng), srv.ID)
		return s.State == engine.StateConnected && sshd.Accepts.Load() > before
	})
	t.Logf("keepalive replaced the dead session in %s", time.Since(start).Round(time.Millisecond))

	sshd.Silent.Store(false)
	waitFor(t, eng, 5*time.Second, "healthy session", func() bool {
		return serverStatus(stateOf(eng), srv.ID).RTTMs >= 0 && tunnelStatus(stateOf(eng), tun.ID).State == engine.TunnelListening
	})
	echo(t, tun.ListenPort, "alive")
}

func TestSOCKS5(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	tun := engine.Tunnel{Name: "proxy", Type: engine.TunnelSocks5, ListenAddr: "127.0.0.1", ListenPort: freePort(t), Enabled: true}
	srv := saveServer(t, eng, newServer(sshd, tun))
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))

	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.ListenPort), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))

	c.Write([]byte{5, 1, 0}) // SOCKS5, one method, no authentication
	reply := make([]byte, 2)
	if _, err := io.ReadFull(c, reply); err != nil || reply[0] != 5 || reply[1] != 0 {
		t.Fatalf("method negotiation: %v %v", reply, err)
	}
	// CONNECT localhost:<echoPort>, by hostname so it is resolved on the server side.
	name := "localhost"
	req := append([]byte{5, 1, 0, 3, byte(len(name))}, name...)
	req = append(req, byte(echoPort>>8), byte(echoPort))
	c.Write(req)
	reply = make([]byte, 10)
	if _, err := io.ReadFull(c, reply); err != nil || reply[1] != 0 {
		t.Fatalf("connect reply: %v %v", reply, err)
	}
	c.Write([]byte("socks"))
	buf := make([]byte, 5)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "socks" {
		t.Fatalf("echo through SOCKS5: %q %v", buf, err)
	}
}

func TestBindConflictRecovers(t *testing.T) {
	eng, sshd, echoPort := setup(t, &engine.Options{BindRetry: 200 * time.Millisecond})
	tun := localTunnel(t, echoPort)
	blocker, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", tun.ListenPort))
	if err != nil {
		t.Fatal(err)
	}
	srv := saveServer(t, eng, newServer(sshd, tun))
	tun = srv.Tunnels[0]
	eng.Start(context.Background())

	waitFor(t, eng, 5*time.Second, "bind failure reported", func() bool {
		ts := tunnelStatus(stateOf(eng), tun.ID)
		return ts.State == engine.TunnelFailed && strings.Contains(ts.Error, "占用")
	})
	// The session itself is fine; only the listener is blocked.
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))

	blocker.Close()
	waitFor(t, eng, 5*time.Second, "listener recovers", func() bool {
		return tunnelStatus(stateOf(eng), tun.ID).State == engine.TunnelListening
	})
	echo(t, tun.ListenPort, "recovered")
}

func TestDuplicateLocalPortRejected(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	first := localTunnel(t, echoPort)
	first.Enabled = false
	saveServer(t, eng, newServer(sshd, first))

	second := newServerAt("127.0.0.1:1", engine.Tunnel{Name: "clash", Type: engine.TunnelLocal, ListenAddr: "127.0.0.1", ListenPort: first.ListenPort, DestHost: "127.0.0.1", DestPort: echoPort, Enabled: true})
	_, err := eng.Call(context.Background(), "server.save", mustJSON(map[string]any{"server": second}))
	apiErr, ok := err.(*engine.APIError)
	if !ok || apiErr.Code != "invalid" {
		t.Fatalf("expected invalid APIError, got %#v", err)
	}
	cfg := mustCall(t, eng, "config.get", nil).(engine.Config)
	if len(cfg.Servers) != 1 {
		t.Errorf("rejected server must not be saved: %d servers", len(cfg.Servers))
	}
}

func TestNetworkChangedReconnectsImmediately(t *testing.T) {
	signer, _, err := testsshd.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	opts := creds()
	opts.Signer = signer
	addr := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	first, err := testsshd.Listen(addr, opts)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := engine.HostKeyFingerprint(first.HostKey())
	first.Close() // nothing is listening on addr any more
	eng, _, echoPort := setup(t, nil)
	tun := localTunnel(t, echoPort)
	srv := newServerAt(addr, tun)
	srv.HostKey = fingerprint
	srv = saveServer(t, eng, srv)
	eng.Start(context.Background())

	// Let the backoff grow to several seconds.
	waitFor(t, eng, 20*time.Second, "backoff to grow", func() bool {
		return serverStatus(stateOf(eng), srv.ID).Attempt >= 4
	})
	st := serverStatus(stateOf(eng), srv.ID)
	if st.State != engine.StateReconnecting || st.RetryAt <= time.Now().UnixMilli()+3000 {
		t.Fatalf("expected a retry several seconds away, got %+v", st)
	}

	newSSHd(t, addr, opts)
	eng.NetworkChanged()
	start := time.Now()
	waitFor(t, eng, 2500*time.Millisecond, "reconnect right after NetworkChanged", connected(eng, srv.ID))
	t.Logf("reconnected %s after NetworkChanged", time.Since(start).Round(time.Millisecond))
}

func TestPersistence(t *testing.T) {
	store := &engine.MemStore{}
	eng, err := engine.New(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := newServerAt("example.com:2222", localTunnel(t, 3000))
	srv = saveServer(t, eng, srv)
	mustCall(t, eng, "settings.save", map[string]any{"settings": engine.Settings{AutoConnect: true, Lang: "en", Theme: "dark"}})
	eng.Close()

	reloaded, err := engine.New(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	cfg := mustCall(t, reloaded, "config.get", nil).(engine.Config)
	got, _, ok := cfg.FindServer(srv.ID)
	if !ok || len(got.Tunnels) != 1 || cfg.Settings.Lang != "en" {
		t.Errorf("configuration not restored: %+v", cfg)
	}
	if _, err := engine.New(engine.FileBlobStore{Path: t.TempDir() + "/nested/config.json"}, nil); err != nil {
		t.Errorf("fresh FileBlobStore should start empty: %v", err)
	}
}

func TestToggleTunnelStopsAndRestartsListener(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	tun := localTunnel(t, echoPort)
	srv := saveServer(t, eng, newServer(sshd, tun))
	tun = srv.Tunnels[0]
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))

	mustCall(t, eng, "tunnel.setEnabled", map[string]any{"id": tun.ID, "enabled": false})
	waitFor(t, eng, 3*time.Second, "listener stopped", func() bool {
		return tunnelStatus(stateOf(eng), tun.ID).State == engine.TunnelOff
	})
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.ListenPort), time.Second); err == nil {
		c.Close()
		t.Fatal("port should be released when the tunnel is off")
	}
	// With no enabled tunnels the session is closed too.
	waitFor(t, eng, 3*time.Second, "session idle", func() bool {
		return serverStatus(stateOf(eng), srv.ID).State == engine.StateIdle
	})

	mustCall(t, eng, "tunnel.setEnabled", map[string]any{"id": tun.ID, "enabled": true})
	waitFor(t, eng, 5*time.Second, "back after enabling", func() bool {
		return connected(eng, srv.ID)() && tunnelStatus(stateOf(eng), tun.ID).State == engine.TunnelListening
	})
	echo(t, tun.ListenPort, "again")
}

func TestHalfCloseReachesTheServer(t *testing.T) {
	eng, sshd, _ := setup(t, nil)
	eof, err := testsshd.ServeEOF("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eof.Close() })
	tun := localTunnel(t, portOf(eof.Addr().String()))
	srv := saveServer(t, eng, newServer(sshd, tun))
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))

	// The service only answers once the client signals EOF.
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.ListenPort), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	c.Write([]byte("hello"))
	c.(*net.TCPConn).CloseWrite()
	out, err := io.ReadAll(c)
	if err != nil || string(out) != "received 5 bytes\n" {
		t.Fatalf("half-close not propagated: %q %v", out, err)
	}
}

func TestForwardedConnectionsResetWhenSessionEnds(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	tun := localTunnel(t, echoPort)
	srv := saveServer(t, eng, newServer(sshd, tun))
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))

	// An idle application connection through the tunnel.
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.ListenPort), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	c.Write([]byte("warm"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatal(err)
	}

	sshd.DisconnectAll()
	if _, err := c.Read(buf); err == nil {
		t.Fatal("the application connection should be reset when the SSH session ends")
	}
	waitFor(t, eng, 5*time.Second, "connected again", connected(eng, srv.ID))
	echo(t, tun.ListenPort, "fresh connection")
}

func TestEmptyCollectionsAreArraysNotNull(t *testing.T) {
	eng, _, _ := setup(t, nil)
	state, _ := json.Marshal(stateOf(eng))
	for _, want := range []string{`"servers":[]`, `"tunnels":[]`} {
		if !strings.Contains(string(state), want) {
			t.Errorf("state JSON lacks %s: %s", want, state)
		}
	}
	logs, _ := json.Marshal(mustCall(t, eng, "logs.get", map[string]any{"limit": 10}))
	if !strings.Contains(string(logs), `"entries":[]`) {
		t.Errorf("logs JSON lacks an empty array: %s", logs)
	}
}

func TestSavingWithoutHostKeyKeepsTheConfirmedOne(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	srv := saveServer(t, eng, newServer(sshd, localTunnel(t, echoPort)))
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))
	pinned := engine.HostKeyFingerprint(sshd.HostKey())
	before := sshd.Accepts.Load()

	// A client that leaves the key out must not unpin it, nor interrupt the session.
	srv.HostKey, srv.KeyType = "", ""
	srv = saveServer(t, eng, srv)
	if srv.HostKey != pinned || srv.KeyType != "ssh-ed25519" {
		t.Fatalf("confirmed key lost: %q %q", srv.HostKey, srv.KeyType)
	}
	time.Sleep(300 * time.Millisecond)
	if sshd.Accepts.Load() != before {
		t.Errorf("saving without the key reconnected the session (%d → %d connections)", before, sshd.Accepts.Load())
	}

	// A different endpoint has to be confirmed again.
	srv.Port++
	srv = saveServer(t, eng, srv)
	if srv.HostKey != "" {
		t.Errorf("changing the endpoint must clear the key, got %q", srv.HostKey)
	}
}

func TestLatencyShowsOnLoopback(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	srv := saveServer(t, eng, newServer(sshd, localTunnel(t, echoPort)))
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "a measured latency", func() bool {
		return serverStatus(stateOf(eng), srv.ID).RTTMs >= 1
	})
}

func TestTrafficCountersReachSubscribers(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	srv := saveServer(t, eng, newServer(sshd, localTunnel(t, echoPort)))
	events := make(chan engine.Event, 64)
	eng.Subscribe(func(ev engine.Event) {
		if ev.Type == engine.EventState {
			select {
			case events <- ev:
			default: // keep the newest
			}
		}
	})
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))
	tunID := srv.Tunnels[0].ID
	echo(t, srv.Tunnels[0].ListenPort, "counter check")

	// Traffic raises no signal, so only the periodic comparison can publish it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case ev := <-events:
			for _, ts := range ev.Data.(engine.State).Tunnels {
				if ts.ID == tunID && ts.BytesUp > 0 && ts.BytesDown > 0 {
					return
				}
			}
		case <-time.After(time.Until(deadline)):
			t.Fatalf("no state event carried the byte counters")
		}
	}
}
