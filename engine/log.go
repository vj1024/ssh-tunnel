package engine

import "sync"

// Log levels.
const (
	LevelDebug = "debug"
	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelError = "error"
)

const logCapacity = 2000

// LogEntry is one line of the in-app log.
type LogEntry struct {
	Seq      uint64 `json:"seq"`  // strictly increasing, never reused
	Time     int64  `json:"time"` // unix milliseconds
	Level    string `json:"level"`
	ServerID string `json:"serverId,omitempty"`
	TunnelID string `json:"tunnelId,omitempty"`
	Message  string `json:"message"`
}

// LogsPage is the result of a logs.get call. Entries are ordered oldest
// first; pass LastSeq back as afterSeq to fetch only what is new.
type LogsPage struct {
	Entries []LogEntry `json:"entries"`
	LastSeq uint64     `json:"lastSeq"`
}

// Log adds a message to the in-app log. Shells use it to report platform
// problems (autostart, notifications) next to the engine's own messages.
func (e *Engine) Log(level, message string) {
	e.logf(level, "", "", "%s", message)
}

// ringLog is a fixed size log. Sequence numbers never repeat, so readers can
// ask for everything after the last entry they have seen.
type ringLog struct {
	mu       sync.Mutex
	buf      []LogEntry
	firstSeq uint64 // sequence of the oldest retained entry
	nextSeq  uint64 // sequence of the next entry
}

func newRingLog(capacity int) *ringLog {
	return &ringLog{buf: make([]LogEntry, capacity), firstSeq: 1, nextSeq: 1}
}

func (r *ringLog) add(e LogEntry) LogEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	e.Seq = r.nextSeq
	r.buf[e.Seq%uint64(len(r.buf))] = e
	r.nextSeq++
	if r.nextSeq-r.firstSeq > uint64(len(r.buf)) {
		r.firstSeq++
	}
	return e
}

// query returns up to limit entries newer than after. If more than limit
// entries are available the newest are returned, leaving a gap in Seq that
// tells the reader something was skipped.
func (r *ringLog) query(after uint64, limit int) ([]LogEntry, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if after+1 < r.firstSeq {
		after = r.firstSeq - 1
	}
	var out []LogEntry
	for seq := after + 1; seq < r.nextSeq; seq++ {
		out = append(out, r.buf[seq%uint64(len(r.buf))])
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, r.nextSeq - 1
}

// clear drops all entries. Sequence numbers keep increasing so stale readers
// do not see resurrected history.
func (r *ringLog) clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = make([]LogEntry, len(r.buf))
	r.firstSeq = r.nextSeq
}
