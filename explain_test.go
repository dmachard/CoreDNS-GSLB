package gslb

import (
	"net"
	"testing"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExplain_FailoverAndBackendReasons(t *testing.T) {
	b1 := &Backend{Address: "10.0.0.1", Priority: 1, Enable: true, Alive: false}
	b2 := &Backend{Address: "10.0.0.2", Priority: 2, Enable: true, Alive: true}
	b3 := &Backend{Address: "10.0.0.3", Priority: 3, Enable: true, Alive: true}
	b4 := &Backend{Address: "10.0.0.4", Priority: 1, Enable: false, Alive: true}
	b5 := &Backend{Address: "2001:db8::1", Priority: 1, Enable: true, Alive: true}

	rec := &Record{
		Fqdn:      "app.example.org.",
		Mode:      "failover",
		RecordTTL: 30,
		Backends:  []BackendInterface{b1, b2, b3, b4, b5},
	}
	g := &GSLB{
		Records: map[string]map[string]*Record{
			"example.org.": {"app.example.org.": rec},
		},
	}

	res, err := g.Explain("app.example.org", dns.TypeA, net.ParseIP("192.0.2.10"))
	require.NoError(t, err)
	assert.Equal(t, "app.example.org.", res.Query.Fqdn)
	assert.Equal(t, "A", res.Query.Type)
	assert.Equal(t, "example.org.", res.Match.Zone)
	assert.False(t, res.Match.Wildcard)
	assert.False(t, res.Fallback.Triggered)
	assert.Equal(t, "NOERROR", res.Result.Rcode)
	assert.Equal(t, []string{"10.0.0.2"}, res.Result.Answers)
	assert.Equal(t, 30, res.Result.TTL)
	assert.NotEmpty(t, res.Steps)

	reasons := make(map[string]string)
	for _, b := range res.Backends {
		reasons[b.Address] = b.Reason
	}
	assert.Equal(t, "unhealthy", reasons["10.0.0.1"])
	assert.Equal(t, "selected", reasons["10.0.0.2"])
	assert.Equal(t, "not_selected", reasons["10.0.0.3"])
	assert.Equal(t, "disabled", reasons["10.0.0.4"])
	assert.Equal(t, "incompatible_type", reasons["2001:db8::1"])
}

func TestExplain_RoundRobinDryRunDoesNotMutateIndex(t *testing.T) {
	b1 := &Backend{Address: "10.0.0.1", Enable: true, Alive: true}
	b2 := &Backend{Address: "10.0.0.2", Enable: true, Alive: true}
	rec := &Record{
		Fqdn:      "rr.example.org.",
		Mode:      "roundrobin",
		RecordTTL: 30,
		Backends:  []BackendInterface{b1, b2},
	}
	g := &GSLB{
		Records: map[string]map[string]*Record{
			"example.org.": {"rr.example.org.": rec},
		},
	}

	g.RoundRobinIndex.Store("rr.example.org.", 0)

	res1, err := g.Explain("rr.example.org.", dns.TypeA, net.ParseIP("192.0.2.1"))
	require.NoError(t, err)
	res2, err := g.Explain("rr.example.org.", dns.TypeA, net.ParseIP("192.0.2.1"))
	require.NoError(t, err)

	assert.Equal(t, []string{"10.0.0.1"}, res1.Result.Answers)
	assert.Equal(t, []string{"10.0.0.1"}, res2.Result.Answers)

	val, ok := g.RoundRobinIndex.Load("rr.example.org.")
	require.True(t, ok)
	assert.Equal(t, 0, val.(int))
}

func TestExplain_WildcardAndCustomLocationAndECS(t *testing.T) {
	bEU := &Backend{Address: "10.1.0.1", Location: "eu-west", Priority: 1, Enable: true, Alive: true}
	bUS := &Backend{Address: "10.2.0.1", Location: "us-east", Priority: 2, Enable: true, Alive: true}
	rec := &Record{
		Fqdn:      "*.example.org.",
		Mode:      "geoip_affinity",
		RecordTTL: 60,
		Backends:  []BackendInterface{bEU, bUS},
	}
	g := &GSLB{
		UseEDNSCSubnet: true,
		LocationMap: map[string]string{
			"198.51.100.0/24": "eu-west",
		},
		Records: map[string]map[string]*Record{
			"example.org.": {"*.example.org.": rec},
		},
	}

	res, err := g.Explain("sub.example.org.", dns.TypeA, net.ParseIP("198.51.100.42"))
	require.NoError(t, err)
	assert.True(t, res.Match.Wildcard)
	assert.Equal(t, "*.example.org.", res.Match.Record)
	require.NotNil(t, res.Geo)
	assert.Equal(t, "eu-west", res.Geo.CustomLocation)
	assert.Equal(t, []string{"10.1.0.1"}, res.Result.Answers)
	assert.Equal(t, uint8(24), res.Result.ECSScope)
}

func TestExplain_FallbackPoliciesAndNoData(t *testing.T) {
	bDown := &Backend{Address: "10.0.0.1", Enable: true, Alive: false}

	t.Run("fail-closed", func(t *testing.T) {
		rec := &Record{
			Fqdn:           "closed.example.org.",
			Mode:           "failover",
			RecordTTL:      30,
			FallbackPolicy: FallbackPolicy{Mode: "fail-closed", Rcode: "NXDOMAIN"},
			Backends:       []BackendInterface{bDown},
		}
		g := &GSLB{
			UseEDNSCSubnet: true,
			Records:        map[string]map[string]*Record{"example.org.": {"closed.example.org.": rec}},
		}
		res, err := g.Explain("closed.example.org.", dns.TypeA, net.ParseIP("192.0.2.1"))
		require.NoError(t, err)
		assert.True(t, res.Fallback.Triggered)
		assert.Equal(t, "fail-closed", res.Fallback.Policy)
		assert.Equal(t, "NXDOMAIN", res.Result.Rcode)
		assert.Empty(t, res.Result.Answers)
		assert.Equal(t, uint8(0), res.Result.ECSScope)
	})

	t.Run("fail-specific-ips", func(t *testing.T) {
		rec := &Record{
			Fqdn:           "spec.example.org.",
			Mode:           "failover",
			RecordTTL:      30,
			FallbackPolicy: FallbackPolicy{Mode: "fail-specific", FallbackIPs: []string{"203.0.113.9"}},
			Backends:       []BackendInterface{bDown},
		}
		g := &GSLB{Records: map[string]map[string]*Record{"example.org.": {"spec.example.org.": rec}}}
		res, err := g.Explain("spec.example.org.", dns.TypeA, net.ParseIP("192.0.2.1"))
		require.NoError(t, err)
		assert.True(t, res.Fallback.Triggered)
		assert.Equal(t, []string{"203.0.113.9"}, res.Result.Answers)
	})

	t.Run("fail-open", func(t *testing.T) {
		rec := &Record{
			Fqdn:      "open.example.org.",
			Mode:      "failover",
			RecordTTL: 30,
			Backends:  []BackendInterface{bDown},
		}
		g := &GSLB{Records: map[string]map[string]*Record{"example.org.": {"open.example.org.": rec}}}
		res, err := g.Explain("open.example.org.", dns.TypeA, net.ParseIP("192.0.2.1"))
		require.NoError(t, err)
		assert.True(t, res.Fallback.Triggered)
		assert.Equal(t, "fail-open", res.Fallback.Policy)
		assert.Equal(t, []string{"10.0.0.1"}, res.Result.Answers)
	})

	t.Run("nodata-aaaa-on-ipv4-only", func(t *testing.T) {
		bUp := &Backend{Address: "10.0.0.1", Enable: true, Alive: true}
		rec := &Record{
			Fqdn:      "v4only.example.org.",
			Mode:      "failover",
			RecordTTL: 30,
			Backends:  []BackendInterface{bUp},
		}
		g := &GSLB{
			UseEDNSCSubnet: true,
			Records:        map[string]map[string]*Record{"example.org.": {"v4only.example.org.": rec}},
		}
		res, err := g.Explain("v4only.example.org.", dns.TypeAAAA, net.ParseIP("192.0.2.1"))
		require.NoError(t, err)
		assert.Equal(t, "NOERROR", res.Result.Rcode)
		assert.Empty(t, res.Result.Answers)
		assert.Equal(t, uint8(0), res.Result.ECSScope)
	})
}

func TestExplain_FormattedSRVAndHTTPS(t *testing.T) {
	b1 := &Backend{Address: "10.0.0.1", Port: 443, Priority: 1, Weight: 10, Enable: true, Alive: true}
	b2 := &Backend{Address: "2001:db8::1", Port: 443, Priority: 1, Weight: 10, Enable: true, Alive: true}
	rec := &Record{
		Fqdn:      "svc.example.org.",
		Mode:      "failover",
		RecordTTL: 30,
		ALPN:      []string{"h3", "h2"},
		Backends:  []BackendInterface{b1, b2},
	}
	g := &GSLB{
		Records: map[string]map[string]*Record{
			"example.org.": {"svc.example.org.": rec},
		},
	}

	srvRes, err := g.Explain("svc.example.org.", dns.TypeSRV, net.ParseIP("192.0.2.1"))
	require.NoError(t, err)
	assert.Equal(t, []string{"1 10 443 10.0.0.1.", "1 10 443 2001:db8::1."}, srvRes.Result.Answers)
	assert.True(t, srvRes.Backends[0].Selected)

	httpsRes, err := g.Explain("svc.example.org.", dns.TypeHTTPS, net.ParseIP("192.0.2.1"))
	require.NoError(t, err)
	assert.Equal(t, []string{`1 . alpn="h3,h2" port=443 ipv4hint=10.0.0.1 ipv6hint=2001:db8::1`}, httpsRes.Result.Answers)
	assert.True(t, httpsRes.Backends[0].Selected)
	assert.True(t, httpsRes.Backends[1].Selected)
}
