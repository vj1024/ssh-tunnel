package engine

import "sync"

// Event types.
const (
	// EventState carries a State snapshot. Emitted at most a few times per
	// second; the latest always supersedes earlier ones.
	EventState = "state"
	// EventLog carries a LogEntry.
	EventLog = "log"
	// EventConfig signals that the configuration changed; the data is nil
	// and the UI should call config.get.
	EventConfig = "config"
)

// Event is pushed to subscribers when the runtime state, the log or the
// configuration changes.
type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

const hubQueue = 512

// hub fans events out to subscribers, in order, from a single goroutine so a
// slow shell cannot block the engine.
type hub struct {
	mu   sync.Mutex
	subs map[int64]func(Event)
	next int64
	ch   chan Event
	done chan struct{}
	once sync.Once
}

func newHub() *hub {
	h := &hub{
		subs: map[int64]func(Event){},
		ch:   make(chan Event, hubQueue),
		done: make(chan struct{}),
	}
	go h.dispatch()
	return h
}

func (h *hub) dispatch() {
	for {
		select {
		case ev := <-h.ch:
			h.mu.Lock()
			subs := make([]func(Event), 0, len(h.subs))
			for _, fn := range h.subs {
				subs = append(subs, fn)
			}
			h.mu.Unlock()
			for _, fn := range subs {
				func() {
					defer func() { _ = recover() }() // a broken shell must not take the engine down
					fn(ev)
				}()
			}
		case <-h.done:
			return
		}
	}
}

// emit queues an event. If the queue is full the event is dropped rather than
// blocking the engine; state events are periodic and log entries can be
// refetched by sequence number.
func (h *hub) emit(ev Event) {
	select {
	case h.ch <- ev:
	default:
	}
}

func (h *hub) subscribe(fn func(Event)) func() {
	h.mu.Lock()
	id := h.next
	h.next++
	h.subs[id] = fn
	h.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, id)
			h.mu.Unlock()
		})
	}
}

func (h *hub) close() {
	h.once.Do(func() { close(h.done) })
}
