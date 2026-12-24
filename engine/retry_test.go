package engine_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vj1024/ssh-tunnel/engine"
)

// "Retry now" on a live session probes it and keeps it: the call returns,
// the latency reading is fresh and the server stays connected.
func TestRetryNowProbesALiveSession(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	srv := saveServer(t, eng, newServer(sshd, localTunnel(t, echoPort)))
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))

	mustCall(t, eng, "server.retry", map[string]any{"id": srv.ID})
	st := serverStatus(stateOf(eng), srv.ID)
	if st.State != engine.StateConnected {
		t.Fatalf("state after the probe is %s, want connected", st.State)
	}
	if st.RTTMs < 1 {
		t.Fatalf("no latency reading after the probe")
	}
}

// "Retry now" on a session that is waiting out its reconnect backoff dials
// at once instead of waiting.
func TestRetryNowSkipsTheBackoff(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	srv := saveServer(t, eng, newServer(sshd, localTunnel(t, echoPort)))
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))

	// Dropping every session sends the engine into its reconnect backoff.
	sshd.DisconnectAll()
	waitFor(t, eng, 5*time.Second, "reconnecting", func() bool {
		return serverStatus(stateOf(eng), srv.ID).State == engine.StateReconnecting
	})
	if wait := time.Until(time.UnixMilli(serverStatus(stateOf(eng), srv.ID).RetryAt)); wait < 400*time.Millisecond {
		t.Fatalf("the next attempt is scheduled in %v, want a visible wait", wait)
	}

	start := time.Now()
	mustCall(t, eng, "server.retry", map[string]any{"id": srv.ID})
	waitFor(t, eng, 5*time.Second, "connected again", connected(eng, srv.ID))
	if took := time.Since(start); took > 700*time.Millisecond {
		t.Fatalf("the retry took %v; it should not have waited out the backoff", took)
	}
}

// "Retry now" on a session whose peer stopped answering discovers the dead
// session right away and reconnects without the backoff.
func TestRetryNowRetiresASilentSession(t *testing.T) {
	eng, sshd, echoPort := setup(t, nil)
	srv := saveServer(t, eng, newServer(sshd, localTunnel(t, echoPort)))
	eng.Start(context.Background())
	waitFor(t, eng, 5*time.Second, "connected", connected(eng, srv.ID))

	sshd.Silent.Store(true) // keepalives go unanswered from now on
	mustCall(t, eng, "server.retry", map[string]any{"id": srv.ID})

	// The probe times out (1 s keepalive in these tests) and the log names
	// what happened; the fresh session comes up without the backoff.
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		logs := mustCall(t, eng, "logs.get", map[string]any{"limit": 30}).(engine.LogsPage)
		for _, entry := range logs.Entries {
			if strings.Contains(entry.Message, "探测无响应") {
				waitFor(t, eng, 6*time.Second, "the fresh session", connected(eng, srv.ID))
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the silent session was not retired")
}
