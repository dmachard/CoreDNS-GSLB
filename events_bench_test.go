package gslb

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	clog "github.com/coredns/coredns/plugin/pkg/log"
	"github.com/stretchr/testify/assert"
)

func BenchmarkEventRing_Push(b *testing.B) {
	ring := newEventRing(defaultEventRingCapacity)
	ev := StateEvent{
		Timestamp: time.Now().UTC(),
		Type:      "health_change",
		Record:    "app.example.org.",
		Backend:   "10.1.0.1",
		From:      statusHealthy,
		To:        statusUnhealthy,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ring.push(ev)
	}
}

func BenchmarkEventRing_List100(b *testing.B) {
	ring := newEventRing(defaultEventRingCapacity)
	base := time.Now().UTC().Add(-time.Duration(defaultEventRingCapacity) * time.Second)
	for i := 0; i < defaultEventRingCapacity; i++ {
		ring.push(StateEvent{
			Timestamp: base.Add(time.Duration(i) * time.Second),
			Type:      "health_change",
			Record:    "app.example.org.",
			Backend:   "10.1.0.1",
			From:      statusHealthy,
			To:        statusUnhealthy,
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ring.list("app.example.org.", time.Time{}, 100)
	}
}

func BenchmarkEventRing_PushParallel(b *testing.B) {
	ring := newEventRing(defaultEventRingCapacity)
	ev := StateEvent{
		Timestamp: time.Now().UTC(),
		Type:      "health_change",
		Record:    "app.example.org.",
		Backend:   "10.1.0.1",
		From:      statusHealthy,
		To:        statusUnhealthy,
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			ring.push(ev)
		}
	})
}

func BenchmarkBackend_ApplyHealthCheckWithEventCallback(b *testing.B) {
	clog.Discard()
	g, _ := buildBenchGSLB()
	be := &Backend{Fqdn: "app.example.org.", Address: "10.1.0.1", Enable: true, Alive: true, Rise: 1, Fall: 1}
	be.setOnStateChange(g.RecordEvent)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		be.ApplyHealthCheckResult(i%2 == 0)
	}
}

func BenchmarkHandleEvents_HTTP(b *testing.B) {
	g, _ := buildBenchGSLB()
	base := time.Now().UTC().Add(-100 * time.Minute)
	for i := 0; i < 100; i++ {
		g.RecordEvent(StateEvent{
			Timestamp: base.Add(time.Duration(i) * time.Minute),
			Type:      "health_change",
			Record:    "app.example.org.",
			Backend:   "10.1.0.1",
			From:      statusHealthy,
			To:        statusUnhealthy,
		})
	}
	handler := g.handleEvents()
	req := httptest.NewRequest(http.MethodGet, "/api/events?record=app.example.org.&limit=50", nil)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}
}

// TestMemoryFootprint_EventRingAndUI proves the bounded memory cost of the
// full 5000-event ring buffer and the embedded HTML dashboard.
func TestMemoryFootprint_EventRingAndUI(t *testing.T) {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	ring := newEventRing(defaultEventRingCapacity)
	base := time.Now().UTC().Add(-time.Duration(defaultEventRingCapacity) * time.Second)
	for i := 0; i < defaultEventRingCapacity; i++ {
		ring.push(StateEvent{
			Timestamp: base.Add(time.Duration(i) * time.Second),
			Type:      "health_change",
			Record:    fmt.Sprintf("svc-%d.example.org.", i%50),
			Backend:   fmt.Sprintf("10.0.%d.%d", (i/250)%255, i%250),
			From:      statusHealthy,
			To:        statusUnhealthy,
		})
	}

	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(ring)

	var heapDelta uint64
	if after.HeapAlloc > before.HeapAlloc {
		heapDelta = after.HeapAlloc - before.HeapAlloc
	}
	uiBytes := len(embeddedUIHTML)

	t.Logf("Full %d-event ring heap delta: %d bytes (%.1f KB, %.1f B/event)",
		defaultEventRingCapacity, heapDelta, float64(heapDelta)/1024, float64(heapDelta)/float64(defaultEventRingCapacity))
	t.Logf("Embedded ui.html size: %d bytes (%.1f KB)", uiBytes, float64(uiBytes)/1024)

	// Guardrail: full 5000-event ring must stay well under 2 MB and UI under 48 KB.
	assert.Less(t, heapDelta, uint64(2*1024*1024), "full 5000-event ring should use < 2 MB")
	assert.Less(t, uiBytes, 48*1024, "embedded UI should stay < 48 KB")
}
