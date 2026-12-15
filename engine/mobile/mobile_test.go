package mobile

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

type memStore struct {
	blob []byte
	err  error // returned by Load
}

func (m *memStore) Load() ([]byte, error)  { return m.blob, m.err }
func (m *memStore) Save(blob []byte) error { m.blob = blob; return nil }

type listener struct{ events chan string }

func (l *listener) OnEvent(eventJSON string) { l.events <- eventJSON }

func errorCode(t *testing.T, err error) (code, message string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	var got struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if e := json.Unmarshal([]byte(err.Error()), &got); e != nil {
		t.Fatalf("the message is not JSON with a code: %q", err)
	}
	return got.Code, got.Message
}

// gomobile hands an error to Java as an exception that only keeps its
// message, so the message has to carry the code.
func TestErrorsCarryTheirCodeInTheMessage(t *testing.T) {
	eng, err := NewEngine(&memStore{})
	if err != nil {
		t.Fatal(err)
	}
	if code, message := errorCode(t, callErr(eng, "no.such.method", "{}")); code != "unknown_method" || message == "" {
		t.Fatalf("unknown method: got %q %q", code, message)
	}
	if code, _ := errorCode(t, callErr(eng, "server.save", `{"server":{"host":""}}`)); code != "invalid" {
		t.Fatalf("invalid server: got %q", code)
	}
	if code, _ := errorCode(t, callErr(eng, "hostkey.confirm", `{"serverId":"nope","fingerprint":"SHA256:x"}`)); code == "internal" {
		t.Fatal("a known error kind was reported as internal")
	}
}

func TestEngineThatCannotLoadItsConfigReportsWhy(t *testing.T) {
	_, err := NewEngine(&memStore{err: errors.New("keystore locked")})
	if code, message := errorCode(t, err); code != "internal" || message == "" {
		t.Fatalf("got %q %q", code, message)
	}
}

func TestResultsAndEventsAreJSON(t *testing.T) {
	eng, err := NewEngine(&memStore{})
	if err != nil {
		t.Fatal(err)
	}
	l := &listener{events: make(chan string, 16)}
	eng.SetEventListener(l)
	eng.Start()
	defer eng.Close()

	var cfg struct {
		Servers []struct{} `json:"servers"`
	}
	if e := json.Unmarshal([]byte(mustCall(t, eng, "config.get", "{}")), &cfg); e != nil || cfg.Servers == nil {
		t.Fatalf("config.get: %v, servers %v", e, cfg.Servers)
	}
	eng.Log("warn", "a note from the app")
	var page struct {
		Entries []struct {
			Level, Message string
		} `json:"entries"`
	}
	if e := json.Unmarshal([]byte(mustCall(t, eng, "logs.get", `{"limit":10}`)), &page); e != nil {
		t.Fatal(e)
	}
	if len(page.Entries) != 1 || page.Entries[0].Level != "warn" || page.Entries[0].Message != "a note from the app" {
		t.Fatalf("Log did not reach the log: %+v", page.Entries)
	}
	// Events travel through the engine's dispatch goroutine.
	seen := map[string]bool{}
	deadline := time.After(3 * time.Second)
	for !seen["state"] || !seen["log"] {
		select {
		case raw := <-l.events:
			var ev struct {
				Type string `json:"type"`
			}
			if e := json.Unmarshal([]byte(raw), &ev); e != nil {
				t.Fatalf("event %q is not JSON: %v", raw, e)
			}
			seen[ev.Type] = true
		case <-deadline:
			t.Fatalf("only these event types arrived: %v", seen)
		}
	}
}

func callErr(eng *Engine, method, params string) error {
	_, err := eng.Call(method, params)
	return err
}

func mustCall(t *testing.T, eng *Engine, method, params string) string {
	t.Helper()
	out, err := eng.Call(method, params)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return out
}
