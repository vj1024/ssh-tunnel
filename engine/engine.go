package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"sync"
	"time"
)

const (
	defaultReadyWait = 3 * time.Second
	defaultBindRetry = 5 * time.Second
	stateCoalesce    = 120 * time.Millisecond
	stateTick        = time.Second
	networkDebounce  = 500 * time.Millisecond
)

// Options tune engine behaviour. The zero value is usable.
type Options struct {
	// ReadyWait is how long a local connection waits for the SSH session
	// before it is rejected. It lets connections that arrive during a short
	// reconnect succeed transparently.
	ReadyWait time.Duration
	// BindRetry is how often a listener whose local port is taken retries.
	BindRetry time.Duration
}

func (o *Options) readyWait() time.Duration {
	if o == nil || o.ReadyWait <= 0 {
		return defaultReadyWait
	}
	return o.ReadyWait
}

func (o *Options) bindRetry() time.Duration {
	if o == nil || o.BindRetry <= 0 {
		return defaultBindRetry
	}
	return o.BindRetry
}

// State is a snapshot of every server and tunnel, sent to the UI.
type State struct {
	Now     int64          `json:"now"` // unix ms, for countdowns
	Servers []ServerStatus `json:"servers"`
	Tunnels []TunnelStatus `json:"tunnels"`
}

// Engine owns the configuration and runs whatever the configuration says:
// one session per server that has enabled tunnels, one listener per enabled
// tunnel. Shells drive it through Call, Start and the event stream.
type Engine struct {
	opts   Options
	store  BlobStore
	logs   *ringLog
	events *hub

	mu  sync.RWMutex // guards cfg
	cfg Config

	runMu     sync.Mutex // guards conns, listeners, ctx, cancel, started
	conns     map[string]*ServerConn
	listeners map[string]*Listener
	ctx       context.Context
	cancel    context.CancelFunc
	started   bool

	stateSig chan struct{}
	netSig   chan struct{}
}

// New loads the configuration from store.
func New(store BlobStore, opts *Options) (*Engine, error) {
	if store == nil {
		return nil, errors.New("engine: BlobStore is required")
	}
	e := &Engine{
		store:     store,
		logs:      newRingLog(logCapacity),
		events:    newHub(),
		conns:     map[string]*ServerConn{},
		listeners: map[string]*Listener{},
		stateSig:  make(chan struct{}, 1),
		netSig:    make(chan struct{}, 1),
	}
	if opts != nil {
		e.opts = *opts
	}
	blob, err := store.Load()
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("读取配置失败: %w", err)
	case err == nil && len(blob) > 0:
		if err := json.Unmarshal(blob, &e.cfg); err != nil {
			return nil, fmt.Errorf("配置文件无法解析: %w", err)
		}
	default:
		e.cfg = DefaultConfig()
	}
	e.cfg.Normalize()
	return e, nil
}

// Start begins serving. Enabled tunnels are connected when the
// configuration asks for it (Settings.AutoConnect).
func (e *Engine) Start(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	e.runMu.Lock()
	if e.started {
		e.runMu.Unlock()
		return
	}
	e.started = true
	e.ctx, e.cancel = context.WithCancel(parent)
	auto := func() bool {
		e.mu.RLock()
		defer e.mu.RUnlock()
		return e.cfg.Settings.AutoConnect
	}()
	e.runMu.Unlock()
	go e.stateLoop()
	go e.networkLoop()
	if auto {
		e.reconcile()
	}
	e.emitState()
}

// Close stops everything and waits for the goroutines to exit.
func (e *Engine) Close() {
	e.runMu.Lock()
	cancel := e.cancel
	conns, listeners := e.conns, e.listeners
	e.conns = map[string]*ServerConn{}
	e.listeners = map[string]*Listener{}
	e.runMu.Unlock()
	if cancel == nil {
		return
	}
	for _, l := range listeners {
		l.stop()
	}
	for _, c := range conns {
		c.stop()
	}
	cancel()
	for _, l := range listeners {
		<-l.done
	}
	for _, c := range conns {
		<-c.runDone
	}
	e.events.close()
}

// Subscribe delivers events to fn until the returned function is called.
func (e *Engine) Subscribe(fn func(Event)) func() { return e.events.subscribe(fn) }

// NetworkChanged tells the engine that the device's connectivity changed
// (Wi-Fi ↔ cellular, back online, resume from sleep). Bursts are debounced.
func (e *Engine) NetworkChanged() {
	select {
	case e.netSig <- struct{}{}:
	default:
	}
}

// State returns a snapshot of every server and tunnel.
func (e *Engine) State() State {
	cfg := e.config()
	e.runMu.Lock()
	conns, listeners := maps.Clone(e.conns), maps.Clone(e.listeners)
	e.runMu.Unlock()

	st := State{Now: time.Now().UnixMilli(), Servers: []ServerStatus{}, Tunnels: []TunnelStatus{}}
	for _, s := range cfg.Servers {
		if c := conns[s.ID]; c != nil {
			st.Servers = append(st.Servers, c.status())
		} else {
			st.Servers = append(st.Servers, ServerStatus{ID: s.ID, State: StateIdle})
		}
		for _, t := range s.Tunnels {
			if l := listeners[t.ID]; l != nil {
				st.Tunnels = append(st.Tunnels, l.status())
				continue
			}
			state := TunnelOff
			if t.Enabled {
				state = TunnelPending
			}
			st.Tunnels = append(st.Tunnels, TunnelStatus{ID: t.ID, ServerID: s.ID, State: state})
		}
	}
	return st
}

// reconcile brings the running sessions and listeners in line with the
// configuration.
func (e *Engine) reconcile() {
	e.mu.RLock()
	cfg := e.cfg.Clone()
	e.mu.RUnlock()

	wantServers := map[string]bool{}
	wantTunnels := map[string]tunnelRef{}
	for _, s := range cfg.Servers {
		need := false
		for _, t := range s.Tunnels {
			if t.Enabled {
				wantTunnels[t.ID] = tunnelRef{tunnel: t, serverID: s.ID}
				need = true
			}
		}
		if need {
			wantServers[s.ID] = true
		}
	}

	e.runMu.Lock()
	defer e.runMu.Unlock()
	if e.ctx == nil {
		return
	}
	for id, c := range e.conns {
		if !wantServers[id] {
			c.stop()
			delete(e.conns, id)
			continue
		}
		// A kick re-evaluates the settings: changed ones reload the session,
		// unchanged ones are left alone.
		if srv, _, ok := cfg.FindServer(id); ok && connSig(srv) != c.appliedSig() {
			c.kickNow()
		}
	}
	for id := range wantServers {
		if e.conns[id] == nil {
			c := newServerConn(e, id)
			e.conns[id] = c
			c.start(e.ctx)
		}
	}
	for id, l := range e.listeners {
		if ref, ok := wantTunnels[id]; !ok || !sameTunnel(ref.tunnel, l.tun) {
			l.stop()
			delete(e.listeners, id)
		}
	}
	for id, ref := range wantTunnels {
		if e.listeners[id] == nil {
			l := newListener(e, ref.tunnel, ref.serverID, e.conns[ref.serverID])
			e.listeners[id] = l
			l.start(e.ctx)
		}
	}
	e.emitState()
}

type tunnelRef struct {
	tunnel   Tunnel
	serverID string
}

func sameTunnel(a, b Tunnel) bool {
	return a.Type == b.Type && a.ListenAddr == b.ListenAddr && a.ListenPort == b.ListenPort &&
		a.DestHost == b.DestHost && a.DestPort == b.DestPort
}

// connSig identifies everything that requires a new session if changed.
func connSig(s Server) string {
	type key struct {
		Host, User, Password, PrivateKey, KeyPassphrase, HostKey string
		Port                                                     int
		AuthType                                                 AuthType
		KeepAlive                                                KeepAlive
	}
	b, _ := json.Marshal(key{s.Host, s.User, s.Password, s.PrivateKey, s.KeyPassphrase, s.HostKey, s.Port, s.AuthType, s.KeepAlive})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// update applies fn to a copy of the configuration, persists it and, when
// asked, reconciles the runtime with it.
func (e *Engine) update(reconcile bool, fn func(cfg *Config) error) error {
	e.mu.Lock()
	next := e.cfg.Clone()
	err := fn(&next)
	if err == nil {
		if err = e.persist(&next); err == nil {
			e.cfg = next
		}
	}
	e.mu.Unlock()
	if err != nil {
		return err
	}
	if reconcile {
		e.reconcile()
	}
	e.events.emit(Event{Type: EventConfig})
	return nil
}

// persist writes the configuration. Callers hold e.mu.
func (e *Engine) persist(cfg *Config) error {
	blob, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := e.store.Save(blob); err != nil {
		return fmt.Errorf("保存配置失败: %w", err)
	}
	return nil
}

func (e *Engine) config() Config {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cfg.Clone()
}

func (e *Engine) server(id string) (Server, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	s, _, ok := e.cfg.FindServer(id)
	return s, ok
}

// hostKeySeen remembers the algorithm of the confirmed host key.
func (e *Engine) hostKeySeen(id, keyType string) {
	if keyType == "" {
		return
	}
	s, ok := e.server(id)
	if !ok || s.KeyType == keyType {
		return
	}
	_ = e.update(false, func(cfg *Config) error {
		if s, i, ok := cfg.FindServer(id); ok {
			s.KeyType = keyType
			cfg.Servers[i] = s
		}
		return nil
	})
}

func (e *Engine) logf(level, serverID, tunnelID, format string, args ...any) {
	entry := e.logs.add(LogEntry{
		Time:     time.Now().UnixMilli(),
		Level:    level,
		ServerID: serverID,
		TunnelID: tunnelID,
		Message:  fmt.Sprintf(format, args...),
	})
	e.events.emit(Event{Type: EventLog, Data: entry})
}

// emitState schedules a state event. Bursts collapse into one event.
func (e *Engine) emitState() {
	select {
	case e.stateSig <- struct{}{}:
	default:
	}
}

// stateLoop broadcasts state snapshots. Signals are coalesced; byte counters
// and active connections change without a signal, so the snapshot is also
// compared every second and sent when it differs from the last one.
func (e *Engine) stateLoop() {
	ctx := e.ctx
	ticker := time.NewTicker(stateTick)
	defer ticker.Stop()
	last := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.stateSig:
			last = e.broadcastState()
		case <-ticker.C:
			if key := stateKey(e.State()); key != last {
				last = e.broadcastState()
			}
		}
	}
}

// broadcastState lets a burst of signals settle, sends one snapshot and
// returns the key of what was sent.
func (e *Engine) broadcastState() string {
	time.Sleep(stateCoalesce)
	select {
	case <-e.stateSig:
	default:
	}
	st := e.State()
	e.events.emit(Event{Type: EventState, Data: st})
	return stateKey(st)
}

// stateKey identifies the content of a snapshot; the clock is not part of it.
func stateKey(st State) string {
	st.Now = 0
	b, _ := json.Marshal(st)
	return string(b)
}

func (e *Engine) networkLoop() {
	ctx := e.ctx
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.netSig:
		}
		time.Sleep(networkDebounce)
		select {
		case <-e.netSig:
		default:
		}
		e.runMu.Lock()
		conns := maps.Clone(e.conns)
		e.runMu.Unlock()
		e.logf(LevelInfo, "", "", "网络已变化，检查各连接")
		for _, c := range conns {
			c.networkChanged()
		}
	}
}
