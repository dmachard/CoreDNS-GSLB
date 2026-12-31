package gslb

import (
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func buildBenchGSLB() (*GSLB, *Record) {
	b1 := &Backend{Fqdn: "app.example.org.", Address: "10.1.0.1", Location: "eu-west", Priority: 1, Weight: 10, Enable: true, Alive: true}
	b2 := &Backend{Fqdn: "app.example.org.", Address: "10.1.0.2", Location: "eu-west", Priority: 2, Weight: 10, Enable: true, Alive: true}
	b3 := &Backend{Fqdn: "app.example.org.", Address: "10.2.0.1", Location: "us-east", Priority: 3, Weight: 10, Enable: true, Alive: true}
	rec := &Record{
		Fqdn:      "app.example.org.",
		Zone:      "example.org.",
		Mode:      "failover",
		RecordTTL: 30,
		Backends:  []BackendInterface{b1, b2, b3},
	}
	g := &GSLB{
		UseEDNSCSubnet: true,
		LocationMap: map[string]string{
			"198.51.100.0/24": "eu-west",
			"203.0.113.0/24":  "us-east",
		},
		Records: map[string]map[string]*Record{
			"example.org.": {"app.example.org.": rec},
		},
	}
	return g, rec
}

func BenchmarkHotPath_Failover(b *testing.B) {
	g, rec := buildBenchGSLB()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.pickBackendWithFailover(rec, dns.TypeA); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHotPath_RoundRobin(b *testing.B) {
	g, rec := buildBenchGSLB()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.pickBackendWithRoundRobin(rec.Fqdn, rec, dns.TypeA); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHotPath_GeoIPAffinity(b *testing.B) {
	g, rec := buildBenchGSLB()
	rec.Mode = "geoip_affinity"
	clientIP := net.ParseIP("198.51.100.42")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.pickBackendWithGeoIPAffinity(rec, dns.TypeA, clientIP); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHotPath_IPHash(b *testing.B) {
	g, rec := buildBenchGSLB()
	clientIP := net.ParseIP("198.51.100.42")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.pickBackendWithHash(rec, dns.TypeA, clientIP); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkExplain_Failover(b *testing.B) {
	g, _ := buildBenchGSLB()
	clientIP := net.ParseIP("198.51.100.42")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.Explain("app.example.org.", dns.TypeA, clientIP); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkExplain_GeoIPAffinity(b *testing.B) {
	g, rec := buildBenchGSLB()
	rec.Mode = "geoip_affinity"
	clientIP := net.ParseIP("198.51.100.42")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.Explain("app.example.org.", dns.TypeA, clientIP); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkExplainAt_Rewind100Events(b *testing.B) {
	g, _ := buildBenchGSLB()
	clientIP := net.ParseIP("198.51.100.42")
	base := time.Now().UTC().Add(-200 * time.Minute)
	for i := 0; i < 100; i++ {
		from, to := statusHealthy, statusUnhealthy
		if i%2 == 1 {
			from, to = statusUnhealthy, statusHealthy
		}
		g.RecordEvent(StateEvent{
			Timestamp: base.Add(time.Duration(i) * time.Minute),
			Type:      "health_change",
			Record:    "app.example.org.",
			Backend:   "10.1.0.1",
			From:      from,
			To:        to,
		})
	}
	targetTime := base.Add(-1 * time.Minute)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.ExplainAt("app.example.org.", dns.TypeA, clientIP, targetTime); err != nil {
			b.Fatal(err)
		}
	}
}
