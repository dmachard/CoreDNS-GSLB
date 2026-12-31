package gslb

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// this file contains the implementation of the GSLB event
// recording and retrieval system, which tracks backend
// health and configuration changes over time.

// defaultEventRingCapacity is the default number of events to retain in memory when events_max_size is not configured.
const defaultEventRingCapacity = 5000

// StateEvent records a backend health, enable/disable, or config reload transition.
type StateEvent struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"` // "health_change", "enable_change", "config_reload"
	Record    string    `json:"record,omitempty"`
	Backend   string    `json:"backend,omitempty"`
	From      string    `json:"from,omitempty"`
	To        string    `json:"to,omitempty"`
}

// eventRing is a bounded, thread-safe circular buffer of StateEvents.
type eventRing struct {
	mu       sync.RWMutex
	buf      []StateEvent
	capacity int
	head     int
	count    int
}

func newEventRing(capacity int) *eventRing {
	if capacity <= 0 {
		capacity = defaultEventRingCapacity
	}
	return &eventRing{
		buf:      make([]StateEvent, capacity),
		capacity: capacity,
	}
}

func (r *eventRing) push(ev StateEvent) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	r.mu.Lock()
	r.buf[r.head] = ev
	r.head = (r.head + 1) % r.capacity
	if r.count < r.capacity {
		r.count++
	}
	r.mu.Unlock()
}

// list returns matching events ordered newest-first.
func (r *eventRing) list(recordFilter string, since time.Time, limit int) []StateEvent {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.count == 0 {
		return []StateEvent{}
	}

	filterNorm := strings.ToLower(strings.TrimSpace(recordFilter))
	if filterNorm != "" && !strings.HasSuffix(filterNorm, ".") {
		filterNorm += "."
	}

	capHint := r.count
	if limit > 0 && limit < capHint {
		capHint = limit
	}
	out := make([]StateEvent, 0, capHint)
	for i := 0; i < r.count; i++ {
		idx := (r.head - 1 - i + r.capacity) % r.capacity
		ev := r.buf[idx]
		if !since.IsZero() && ev.Timestamp.Before(since) {
			break // buffer is chronological, so older entries will also be before since
		}
		if filterNorm != "" && strings.ToLower(ev.Record) != filterNorm {
			continue
		}
		out = append(out, ev)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// RecordEvent appends a state transition event to the GSLB ring buffer.
// When events_max_size is set to 0 (disabled), this is a no-op with zero allocation.
func (g *GSLB) RecordEvent(ev StateEvent) {
	if g.eventsDisabled {
		return
	}
	g.eventsOnce.Do(func() {
		if g.events.Load() == nil {
			capSize := g.EventsMaxSize
			if capSize <= 0 {
				capSize = defaultEventRingCapacity
			}
			g.events.Store(newEventRing(capSize))
		}
	})
	g.events.Load().push(ev)
}

// GetEvents returns recorded state transition events ordered newest-first.
func (g *GSLB) GetEvents(recordFilter string, since time.Time, limit int) []StateEvent {
	ring := g.events.Load()
	if ring == nil {
		return []StateEvent{}
	}
	return ring.list(recordFilter, since, limit)
}

// attachEventCallbacks wires each backend's state-change hook into g.RecordEvent
// so Backend stays decoupled from GSLB while still recording health/enable transitions.
func (g *GSLB) attachEventCallbacks(record *Record) {
	if record == nil {
		return
	}
	record.mutex.RLock()
	defer record.mutex.RUnlock()
	for _, bi := range record.Backends {
		if b, ok := bi.(*Backend); ok {
			b.setOnStateChange(g.RecordEvent)
		}
	}
}

// parseExplainTime parses either an RFC3339 timestamp or a relative duration (e.g. "-15m" or "15m" ago).
func parseExplainTime(raw string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, nil
	}
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return ts.UTC(), nil
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.UTC(), nil
	}
	d, err := time.ParseDuration(s)
	if err == nil {
		if d > 0 {
			d = -d
		}
		return now.UTC().Add(d), nil
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q (expected RFC3339 or duration like -15m)", raw)
}
