package gslb

import (
	"net"
	"sync"
	"testing"
	"time"

	"github.com/coredns/caddy"
	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEventRing_PushWrapAndFilter(t *testing.T) {
	ring := newEventRing(3)
	base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

	ring.push(StateEvent{Timestamp: base.Add(1 * time.Minute), Type: "health_change", Record: "a.example.org.", Backend: "10.0.0.1", From: "healthy", To: "unhealthy"})
	ring.push(StateEvent{Timestamp: base.Add(2 * time.Minute), Type: "health_change", Record: "b.example.org.", Backend: "10.0.0.2", From: "healthy", To: "unhealthy"})
	ring.push(StateEvent{Timestamp: base.Add(3 * time.Minute), Type: "health_change", Record: "a.example.org.", Backend: "10.0.0.1", From: "unhealthy", To: "healthy"})
	// 4th push overwrites the 1st entry
	ring.push(StateEvent{Timestamp: base.Add(4 * time.Minute), Type: "enable_change", Record: "a.example.org.", Backend: "10.0.0.1", From: "enabled", To: "disabled"})

	all := ring.list("", time.Time{}, 0)
	require.Len(t, all, 3)
	assert.Equal(t, "enable_change", all[0].Type)
	assert.Equal(t, base.Add(4*time.Minute), all[0].Timestamp)
	assert.Equal(t, base.Add(2*time.Minute), all[2].Timestamp)

	filtered := ring.list("a.example.org", time.Time{}, 0)
	require.Len(t, filtered, 2)
	assert.Equal(t, "enable_change", filtered[0].Type)
	assert.Equal(t, "health_change", filtered[1].Type)

	since := ring.list("", base.Add(3*time.Minute), 0)
	require.Len(t, since, 2)

	limited := ring.list("", time.Time{}, 1)
	require.Len(t, limited, 1)
}

func TestBackendStateCallbacksEmitEvents(t *testing.T) {
	b := &Backend{Fqdn: "app.example.org.", Address: "10.0.0.1", Enable: true, Alive: false, Rise: 1, Fall: 1}
	rec := &Record{Fqdn: "app.example.org.", Mode: "failover", Backends: []BackendInterface{b}}
	g := &GSLB{
		Records: map[string]map[string]*Record{
			"example.org.": {"app.example.org.": rec},
		},
	}
	g.attachEventCallbacks(rec)

	b.ApplyHealthCheckResult(true)
	b.ApplyHealthCheckResult(false)
	b.updateBackend(&Backend{Fqdn: "app.example.org.", Address: "10.0.0.1", Enable: false, Rise: 1, Fall: 1})

	events := g.GetEvents("app.example.org.", time.Time{}, 10)
	require.Len(t, events, 3)
	assert.Equal(t, "enable_change", events[0].Type)
	assert.Equal(t, "enabled", events[0].From)
	assert.Equal(t, "disabled", events[0].To)
	assert.Equal(t, "health_change", events[1].Type)
	assert.Equal(t, "healthy", events[1].From)
	assert.Equal(t, "unhealthy", events[1].To)
	assert.Equal(t, "health_change", events[2].Type)
	assert.Equal(t, "unhealthy", events[2].From)
	assert.Equal(t, "healthy", events[2].To)
}

func TestExplainAt_TimeMachineRewind(t *testing.T) {
	// Live state at t3: both backends are healthy & enabled, b1 (priority 1) wins.
	b1 := &Backend{Fqdn: "app.example.org.", Address: "10.0.0.1", Priority: 1, Enable: true, Alive: true}
	b2 := &Backend{Fqdn: "app.example.org.", Address: "10.0.0.2", Priority: 2, Enable: true, Alive: true}
	rec := &Record{
		Fqdn:      "app.example.org.",
		Mode:      "failover",
		RecordTTL: 30,
		Backends:  []BackendInterface{b1, b2},
	}
	g := &GSLB{
		Records: map[string]map[string]*Record{
			"example.org.": {"app.example.org.": rec},
		},
	}

	t0 := time.Date(2026, 12, 31, 3, 0, 0, 0, time.UTC)
	t1 := t0.Add(10 * time.Minute) // b1 goes unhealthy
	t2 := t0.Add(20 * time.Minute) // b1 recovers

	g.RecordEvent(StateEvent{Timestamp: t1, Type: "health_change", Record: "app.example.org.", Backend: "10.0.0.1", From: "healthy", To: "unhealthy"})
	g.RecordEvent(StateEvent{Timestamp: t2, Type: "health_change", Record: "app.example.org.", Backend: "10.0.0.1", From: "unhealthy", To: "healthy"})

	// Live explain -> 10.0.0.1
	live, err := g.Explain("app.example.org.", dns.TypeA, net.ParseIP("192.0.2.1"))
	require.NoError(t, err)
	assert.Equal(t, []string{"10.0.0.1"}, live.Result.Answers)
	assert.Nil(t, live.Query.AsOf)

	// Rewind to t1+5m (during outage) -> 10.0.0.2
	duringOutage, err := g.ExplainAt("app.example.org.", dns.TypeA, net.ParseIP("192.0.2.1"), t1.Add(5*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []string{"10.0.0.2"}, duringOutage.Result.Answers)
	require.NotNil(t, duringOutage.Query.AsOf)
	assert.Equal(t, t1.Add(5*time.Minute), *duringOutage.Query.AsOf)
	assert.Contains(t, duringOutage.Steps[0], "rewound 1 state event(s)")

	// Rewind to t0+5m (before outage) -> 10.0.0.1 again
	beforeOutage, err := g.ExplainAt("app.example.org.", dns.TypeA, net.ParseIP("192.0.2.1"), t0.Add(5*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []string{"10.0.0.1"}, beforeOutage.Result.Answers)
	assert.Contains(t, beforeOutage.Steps[0], "rewound 2 state event(s)")

	// Live backend must remain completely untouched.
	assert.True(t, b1.IsAlive())
	assert.True(t, b1.IsEnabled())
}

func TestEventsMaxSize_ConfigAndDisable(t *testing.T) {
	t.Run("disabled-zero-alloc", func(t *testing.T) {
		g := &GSLB{EventsMaxSize: 0, eventsDisabled: true}
		g.RecordEvent(StateEvent{Type: "health_change", Record: "app.example.org.", Backend: "10.0.0.1", From: "healthy", To: "unhealthy"})
		assert.Nil(t, g.events.Load())
		assert.Empty(t, g.GetEvents("", time.Time{}, 10))
	})

	t.Run("custom-capacity", func(t *testing.T) {
		g := &GSLB{EventsMaxSize: 2}
		for i := 0; i < 5; i++ {
			g.RecordEvent(StateEvent{Type: "health_change", Record: "app.example.org.", Backend: "10.0.0.1"})
		}
		assert.Len(t, g.GetEvents("", time.Time{}, 10), 2)
	})

	t.Run("setup-rejects-negative", func(t *testing.T) {
		c := caddy.NewTestController("dns", `gslb {
			events_max_size -10
		}`)
		err := setup(c)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid value for events_max_size")
	})
}

func TestEventsAndExplain_ConcurrentRace(t *testing.T) {
	b1 := &Backend{Fqdn: "app.example.org.", Address: "10.0.0.1", Priority: 1, Enable: true, Alive: true, Rise: 1, Fall: 1}
	b2 := &Backend{Fqdn: "app.example.org.", Address: "10.0.0.2", Priority: 2, Enable: true, Alive: true, Rise: 1, Fall: 1}
	rec := &Record{
		Fqdn:      "app.example.org.",
		Zone:      "example.org.",
		Mode:      "failover",
		RecordTTL: 30,
		Backends:  []BackendInterface{b1, b2},
	}
	g := &GSLB{
		Records: map[string]map[string]*Record{
			"example.org.": {"app.example.org.": rec},
		},
	}
	g.attachEventCallbacks(rec)

	var wg sync.WaitGroup
	wg.Add(4)

	// 1. Concurrent health flips emitting events
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			b1.ApplyHealthCheckResult(i%2 == 0)
		}
	}()

	// 2. Concurrent callback attachment & record backend slice reads/updates
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			g.attachEventCallbacks(rec)
			rec.updateRecord(&Record{
				Fqdn:      "app.example.org.",
				Mode:      "failover",
				RecordTTL: 30,
				Backends: []BackendInterface{
					&Backend{Address: "10.0.0.1", Priority: 1, Enable: i%2 == 0, Rise: 1, Fall: 1},
					&Backend{Address: "10.0.0.2", Priority: 2, Enable: true, Rise: 1, Fall: 1},
				},
			})
		}
	}()

	// 3. Concurrent Explain + ExplainAt time-machine queries
	go func() {
		defer wg.Done()
		ip := net.ParseIP("192.0.2.1")
		for i := 0; i < 100; i++ {
			_, _ = g.Explain("app.example.org.", dns.TypeA, ip)
			_, _ = g.ExplainAt("app.example.org.", dns.TypeA, ip, time.Now().UTC().Add(-1*time.Millisecond))
		}
	}()

	// 4. Concurrent GetEvents reads
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			_ = g.GetEvents("app.example.org.", time.Time{}, 20)
		}
	}()

	wg.Wait()
}
