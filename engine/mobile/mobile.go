// Package mobile exposes the engine to the Android app through gomobile.
// Everything crossing the boundary is a type gomobile can translate: strings,
// byte slices and simple interfaces.
package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/vj1024/ssh-tunnel/engine"
)

// BlobStore is implemented by the app: it protects the configuration with the
// Android Keystore.
type BlobStore interface {
	// Load returns the stored blob. Return an empty slice rather than an
	// error when nothing has been stored yet.
	Load() ([]byte, error)
	// Save atomically persists the blob.
	Save(blob []byte) error
}

// EventListener receives engine events as JSON. OnEvent is called on a Go
// goroutine.
type EventListener interface {
	OnEvent(eventJSON string)
}

// Engine is the tunnel engine. Create it with NewEngine, call Start once and
// Close when the process is done with it.
type Engine struct {
	eng *engine.Engine

	mu       sync.Mutex
	ctx      context.Context
	cancel   context.CancelFunc
	listener EventListener
	started  bool
}

// NewEngine loads the configuration from store.
func NewEngine(store BlobStore) (*Engine, error) {
	eng, err := engine.New(store, nil)
	if err != nil {
		return nil, boundaryError{err}
	}
	return &Engine{eng: eng}, nil
}

// SetEventListener delivers events to l until it is replaced. Pass nil to
// stop receiving events.
func (e *Engine) SetEventListener(l EventListener) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.listener = l
}

// Call invokes an API method and returns the result as JSON.
func (e *Engine) Call(method, params string) (string, error) {
	res, err := e.eng.Call(context.Background(), method, json.RawMessage(params))
	if err != nil {
		return "", boundaryError{err}
	}
	out, err := json.Marshal(res)
	if err != nil {
		return "", boundaryError{err}
	}
	return string(out), nil
}

// Log adds an entry to the engine log, for problems the app itself runs into.
// Level is "info", "warn" or "error".
func (e *Engine) Log(level, message string) { e.eng.Log(level, message) }

// Start begins serving, connecting the enabled tunnels when the
// configuration asks for it. Calling it again has no effect.
func (e *Engine) Start() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.started {
		return
	}
	e.started = true
	e.ctx, e.cancel = context.WithCancel(context.Background())
	e.eng.Subscribe(func(ev engine.Event) {
		e.mu.Lock()
		l := e.listener
		e.mu.Unlock()
		if l == nil {
			return
		}
		if data, err := json.Marshal(ev); err == nil {
			l.OnEvent(string(data))
		}
	})
	e.eng.Start(e.ctx)
}

// NetworkChanged reports that connectivity changed (Wi-Fi ↔ cellular, back
// online). The app forwards ConnectivityManager callbacks here.
func (e *Engine) NetworkChanged() { e.eng.NetworkChanged() }

// Close stops everything. The engine cannot be restarted afterwards.
func (e *Engine) Close() {
	e.mu.Lock()
	cancel := e.cancel
	e.cancel = nil
	e.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	e.eng.Close()
}

// boundaryError is how an error leaves for Java. gomobile turns it into an
// exception that carries nothing but its message, so the message is the
// error's code and text as JSON, which the UI can act on (an invalid request
// is not shown the same way as a network failure).
type boundaryError struct{ err error }

func (b boundaryError) Error() string {
	code := "internal"
	var apiErr *engine.APIError
	if errors.As(b.err, &apiErr) {
		code = apiErr.Code
	}
	out, _ := json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{code, b.err.Error()})
	return string(out)
}
