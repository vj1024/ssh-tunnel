package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vj1024/ssh-tunnel"
	"github.com/vj1024/ssh-tunnel/engine"
	"github.com/vj1024/ssh-tunnel/internal/testsshd"
)

// newServer starts the headless handler on a loopback port.
func newServer(t *testing.T, store engine.BlobStore) (*httptest.Server, *engine.Engine) {
	t.Helper()
	eng, err := engine.New(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	assets, err := sshtunnel.WebAssets()
	if err != nil {
		t.Fatal(err)
	}
	h := &handler{eng: eng, assets: assets}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h.host, h.port = splitHostPort(ln.Addr().String())
	srv := &httptest.Server{Listener: ln, Config: &http.Server{Handler: h}}
	srv.Start()
	t.Cleanup(func() {
		srv.Close()
		eng.Close()
	})
	return srv, eng
}

func post(t *testing.T, url, contentType, origin, body string) (int, callResponse) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url+"/api/call", strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out callResponse
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusBadRequest {
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
	}
	return resp.StatusCode, out
}

func TestCallRoundTrip(t *testing.T) {
	srv, _ := newServer(t, &engine.MemStore{})
	status, out := post(t, srv.URL, "application/json", "", `{"method":"config.get"}`)
	if status != http.StatusOK || !out.OK {
		t.Fatalf("status %d, response %+v", status, out)
	}
	cfg, ok := out.Result.(map[string]any)
	if !ok || cfg["servers"] == nil {
		t.Errorf("config.get returned %+v", out.Result)
	}

	status, out = post(t, srv.URL, "application/json", "", `{"method":"nope"}`)
	if status != http.StatusBadRequest || out.Error == nil || out.Error.Code != "unknown_method" {
		t.Errorf("unknown method: status %d, %+v", status, out)
	}

	status, out = post(t, srv.URL, "application/json", srv.URL, `{"method":"platform.get"}`)
	info, _ := out.Result.(map[string]any)
	if status != http.StatusOK || info["id"] != "headless" {
		t.Errorf("same-origin request with Origin header should be accepted: status %d, %+v", status, out.Result)
	}
}

// A web page open in the browser must not be able to drive the local API.
func TestCallRejectsOtherOrigins(t *testing.T) {
	srv, _ := newServer(t, &engine.MemStore{})
	base := `{"method":"server.delete","params":{"id":"x"}}`

	if status, _ := post(t, srv.URL, "text/plain", "", base); status != http.StatusUnsupportedMediaType {
		t.Errorf("non-JSON content type: got %d, want 415", status)
	}
	if status, _ := post(t, srv.URL, "application/json", "https://evil.example", base); status != http.StatusForbidden {
		t.Errorf("cross-origin request: got %d, want 403", status)
	}
	if status, _ := post(t, srv.URL, "null", "https://evil.example", base); status != http.StatusForbidden {
		t.Errorf("cross-origin request with a null origin: got %d, want 403", status)
	}
}

func TestEventsStream(t *testing.T) {
	srv, eng := newServer(t, &engine.MemStore{})
	eng.Start(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type %q", ct)
	}
	reader := bufio.NewReader(resp.Body)
	sawState := false
	for !sawState {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("stream ended before a state event: %v", err)
		}
		if strings.HasPrefix(line, "data:") {
			var ev engine.Event
			if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev); err != nil {
				t.Fatalf("bad event %q: %v", line, err)
			}
			sawState = ev.Type == engine.EventState
		}
	}
}

func TestStaticServesUI(t *testing.T) {
	srv, _ := newServer(t, &engine.MemStore{})
	for _, path := range []string{"/", "/index.html", "/some/client/route"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<html") {
			t.Errorf("GET %s: status %d, body %q", path, resp.StatusCode, body)
		}
	}
	resp, err := http.Get(srv.URL + "/missing.js")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("missing asset: got %d, want 404", resp.StatusCode)
	}
}

// The whole product without a window: SSH server, engine, HTTP API.
func TestEndToEndOverHTTP(t *testing.T) {
	signer, _, err := testsshd.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sshd, err := testsshd.Listen("127.0.0.1:0", testsshd.Options{User: "test", Password: "test", Signer: signer})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sshd.Close)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	localPort := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	srv, eng := newServer(t, &engine.MemStore{})
	eng.Start(context.Background())

	body, _ := json.Marshal(map[string]any{"method": "server.save", "params": map[string]any{"server": map[string]any{
		"name": "lab", "host": "127.0.0.1", "port": portOf(sshd.Addr()), "user": "test",
		"authType": "password", "password": "test",
		"tunnels": []map[string]any{{"name": "web", "type": "local", "listenAddr": "127.0.0.1", "listenPort": localPort, "destHost": "127.0.0.1", "destPort": 3999, "enabled": true}},
	}}})
	_, out := post(t, srv.URL, "application/json", "", string(body))
	if !out.OK {
		t.Fatalf("server.save: %+v", out.Error)
	}
	server := out.Result.(map[string]any)

	// Unknown host: the engine stops and asks before sending credentials.
	var fingerprint string
	deadline := time.Now().Add(5 * time.Second)
	for fingerprint == "" && time.Now().Before(deadline) {
		_, out := post(t, srv.URL, "application/json", "", `{"method":"state.get"}`)
		st := out.Result.(map[string]any)
		for _, s := range st["servers"].([]any) {
			status := s.(map[string]any)
			if last, ok := status["lastError"].(map[string]any); ok && last["kind"] == "hostkey" {
				fingerprint = last["fingerprint"].(string)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if fingerprint != engine.HostKeyFingerprint(sshd.HostKey()) {
		t.Fatalf("host key prompt did not show the server's fingerprint (%q)", fingerprint)
	}
	body, _ = json.Marshal(map[string]any{"method": "hostkey.confirm", "params": map[string]any{"serverId": server["id"], "fingerprint": fingerprint}})
	if _, out := post(t, srv.URL, "application/json", "", string(body)); !out.OK {
		t.Fatalf("hostkey.confirm: %+v", out.Error)
	}

	// The forwarded port answers.
	service, err := testsshd.ServeEOF(fmt.Sprintf("127.0.0.1:%d", 3999))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { service.Close() })
	var reply string
	for deadline = time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localPort), 500*time.Millisecond)
		if err == nil {
			c.SetDeadline(time.Now().Add(3 * time.Second))
			c.Write([]byte("ping"))
			c.(*net.TCPConn).CloseWrite() // the service only answers once the client is done
			data, _ := io.ReadAll(c)
			reply = string(data)
			c.Close()
			if reply != "" {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(reply, "received 4 bytes") {
		t.Fatalf("forwarded service replied %q", reply)
	}
}

func portOf(addr string) int {
	port, _ := strconv.Atoi(addr[strings.LastIndex(addr, ":")+1:])
	return port
}
