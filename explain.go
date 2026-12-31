package gslb

import (
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// explainTrace collects dry-run routing steps without mutating live GSLB state or metrics.
// A nil *explainTrace means live DNS serving (zero overhead on the hot path).
type explainTrace struct {
	steps []string
}

func activeExplain(explains []*explainTrace) *explainTrace {
	if len(explains) > 0 {
		return explains[0]
	}
	return nil
}

func (t *explainTrace) addStep(format string, args ...any) {
	if t == nil {
		return
	}
	t.steps = append(t.steps, fmt.Sprintf(format, args...))
}

func (t *explainTrace) isDryRun() bool {
	return t != nil
}

func (t *explainTrace) selectBackend(fqdn, ip string) {
	if t == nil {
		IncBackendSelected(fqdn, ip)
	}
}

// ExplainQuery describes the simulated DNS query inputs.
type ExplainQuery struct {
	Fqdn     string     `json:"fqdn"`
	Type     string     `json:"type"`
	ClientIP string     `json:"client_ip"`
	AsOf     *time.Time `json:"as_of,omitempty"`
}

// ExplainMatch describes the matched zone and record configuration.
type ExplainMatch struct {
	Zone     string `json:"zone"`
	Record   string `json:"record"`
	Wildcard bool   `json:"wildcard"`
	Mode     string `json:"mode"`
}

// ExplainGeo describes resolved geographical metadata for the client IP.
type ExplainGeo struct {
	CustomLocation string   `json:"custom_location,omitempty"`
	Continent      string   `json:"continent,omitempty"`
	Country        string   `json:"country,omitempty"`
	Subdivision    string   `json:"subdivision,omitempty"`
	City           string   `json:"city,omitempty"`
	ASN            string   `json:"asn,omitempty"`
	Latitude       *float64 `json:"latitude,omitempty"`
	Longitude      *float64 `json:"longitude,omitempty"`
}

// ExplainBackend describes a backend's state and why it was selected or skipped.
type ExplainBackend struct {
	Address    string `json:"address"`
	Enabled    bool   `json:"enabled"`
	Healthy    bool   `json:"healthy"`
	Compatible bool   `json:"compatible"`
	Priority   int    `json:"priority"`
	Weight     int    `json:"weight"`
	Location   string `json:"location,omitempty"`
	Country    string `json:"country,omitempty"`
	Selected   bool   `json:"selected"`
	Reason     string `json:"reason"`
}

// ExplainFallback describes fallback policy evaluation when no healthy backend was selected.
type ExplainFallback struct {
	Triggered bool   `json:"triggered"`
	Policy    string `json:"policy"`
}

// ExplainOutput describes the final simulated DNS answer.
type ExplainOutput struct {
	Rcode    string   `json:"rcode"`
	Answers  []string `json:"answers"`
	TTL      int      `json:"ttl"`
	ECSScope uint8    `json:"ecs_scope"`
}

// ExplainResult is the full JSON payload returned by GET /api/explain.
type ExplainResult struct {
	Query    ExplainQuery     `json:"query"`
	Match    ExplainMatch     `json:"match"`
	Geo      *ExplainGeo      `json:"geo,omitempty"`
	Steps    []string         `json:"steps"`
	Backends []ExplainBackend `json:"backends"`
	Fallback ExplainFallback  `json:"fallback"`
	Result   ExplainOutput    `json:"result"`
}

func parseExplainRecordType(raw string) (uint16, string, error) {
	t := strings.ToUpper(strings.TrimSpace(raw))
	if t == "" {
		t = "A"
	}
	switch t {
	case "A":
		return dns.TypeA, "A", nil
	case "AAAA":
		return dns.TypeAAAA, "AAAA", nil
	case "CNAME":
		return dns.TypeCNAME, "CNAME", nil
	case "SRV":
		return dns.TypeSRV, "SRV", nil
	case "HTTPS":
		return dns.TypeHTTPS, "HTTPS", nil
	case "SVCB":
		return dns.TypeSVCB, "SVCB", nil
	default:
		return 0, "", fmt.Errorf("unsupported record type %q (supported: A, AAAA, CNAME, SRV, HTTPS, SVCB)", raw)
	}
}

func (g *GSLB) lookupExplainGeo(clientIP net.IP) *ExplainGeo {
	if clientIP == nil {
		return nil
	}
	geo := &ExplainGeo{}
	hasAny := false

	g.LocationMapMutex.Lock()
	if len(g.LocationMap) != len(g.LocationMapIPNet) {
		g.rebuildLocationMapIPNet()
	}
	locationMapIPNet := g.LocationMapIPNet
	g.LocationMapMutex.Unlock()

	for _, entry := range locationMapIPNet {
		if entry.IPNet.Contains(clientIP) {
			geo.CustomLocation = entry.Location
			hasAny = true
			break
		}
	}

	if info, err := g.getClientGeoInfo(clientIP); err == nil && info != nil {
		geo.Continent = info.Continent
		geo.Country = info.Country
		geo.Subdivision = info.Subdivision
		geo.City = info.City
		geo.Latitude = info.Latitude
		geo.Longitude = info.Longitude
		if geo.Continent != "" || geo.Country != "" || geo.Subdivision != "" || geo.City != "" || geo.Latitude != nil {
			hasAny = true
		}
	}

	if g.GeoIPASNDB != nil {
		if asnRec, err := g.GeoIPASNDB.ASN(clientIP); err == nil && asnRec != nil && asnRec.AutonomousSystemNumber != 0 {
			geo.ASN = fmt.Sprint(asnRec.AutonomousSystemNumber)
			hasAny = true
		}
	}

	if !hasAny {
		return nil
	}
	return geo
}

func (g *GSLB) computeExplainECSScope(record *Record, clientIP net.IP, forceGlobal bool) uint8 {
	if !g.UseEDNSCSubnet || forceGlobal || clientIP == nil {
		return 0
	}
	isGeoOrHash := record.Mode == "geoip" || record.Mode == "geoip_affinity" || record.Mode == "ip-hash" || len(g.LocationMap) > 0
	if !isGeoOrHash {
		return 0
	}
	if clientIP.To4() != nil {
		return 24
	}
	return 48
}

// backendSnapshot wraps a BackendInterface with rewound alive/enabled state for time-machine explain.
type backendSnapshot struct {
	BackendInterface
	alive   bool
	enabled bool
}

func (s *backendSnapshot) IsAlive() bool   { return s.alive }
func (s *backendSnapshot) IsEnabled() bool { return s.enabled }
func (s *backendSnapshot) IsHealthy() bool {
	return (s.alive || s.GetAssumeHealthy()) && s.enabled
}

// Explain simulates DNS routing for fqdn/recordType/clientIP in dry-run mode without
// mutating metrics, RoundRobinIndex, or LastResolution.
func (g *GSLB) Explain(fqdn string, recordType uint16, clientIP net.IP) (*ExplainResult, error) {
	return g.ExplainAt(fqdn, recordType, clientIP, time.Time{})
}

// ExplainAt simulates DNS routing at a specific historical timestamp by rewinding
// recorded state transition events on a temporary snapshot of the record's backends.
// If at is zero, it evaluates the current live state.
func (g *GSLB) ExplainAt(fqdn string, recordType uint16, clientIP net.IP, at time.Time) (*ExplainResult, error) {
	domain := dns.Fqdn(strings.ToLower(strings.TrimSpace(fqdn)))

	g.Mutex.RLock()
	record, zone := g.findRecord(domain)
	if record == nil {
		g.Mutex.RUnlock()
		return nil, fmt.Errorf("record not found: %s", domain)
	}
	record.mutex.RLock()
	defer record.mutex.RUnlock()
	defer g.Mutex.RUnlock()

	if at.IsZero() {
		return g.explainRecord(domain, zone, record, recordType, clientIP, time.Time{}, 0), nil
	}

	// Build a temporary rewound snapshot of the record's backends without mutating live state.
	snaps := make([]*backendSnapshot, len(record.Backends))
	byAddr := make(map[string]*backendSnapshot, len(record.Backends))
	snapInterfaces := make([]BackendInterface, len(record.Backends))
	for i, b := range record.Backends {
		s := &backendSnapshot{
			BackendInterface: b,
			alive:            b.IsAlive(),
			enabled:          b.IsEnabled(),
		}
		snaps[i] = s
		byAddr[b.GetAddress()] = s
		snapInterfaces[i] = s
	}

	// Walk events after `at` newest-first and invert each transition back to its `From` state.
	events := g.GetEvents(record.Fqdn, at, 0)
	rewound := 0
	for _, ev := range events {
		if !ev.Timestamp.After(at) {
			continue
		}
		snap, ok := byAddr[ev.Backend]
		if !ok {
			continue
		}
		switch ev.Type {
		case "health_change":
			snap.alive = ev.From == statusHealthy
			rewound++
		case "enable_change":
			snap.enabled = ev.From == "enabled"
			rewound++
		}
	}

	cloned := &Record{
		Fqdn:           record.Fqdn,
		Zone:           record.Zone,
		Mode:           record.Mode,
		RecordTTL:      record.RecordTTL,
		FallbackPolicy: record.FallbackPolicy,
		ALPN:           record.ALPN,
		Backends:       snapInterfaces,
	}
	return g.explainRecord(domain, zone, cloned, recordType, clientIP, at, rewound), nil
}

// explainRecord runs dry-run selection against an already-locked or snapshot Record.
func (g *GSLB) explainRecord(domain, zone string, record *Record, recordType uint16, clientIP net.IP, asOf time.Time, rewound int) *ExplainResult {
	explain := &explainTrace{}
	if !asOf.IsZero() {
		explain.addStep("time_machine: rewound %d state event(s) back to %s", rewound, asOf.UTC().Format(time.RFC3339))
	}
	typeName := dns.TypeToString[recordType]
	clientIPStr := ""
	if clientIP != nil {
		clientIPStr = clientIP.String()
	}

	policyMode := strings.ToLower(record.FallbackPolicy.Mode)
	if policyMode == "" {
		policyMode = "fail-open"
	}

	var asOfPtr *time.Time
	if !asOf.IsZero() {
		utc := asOf.UTC()
		asOfPtr = &utc
	}

	res := &ExplainResult{
		Query: ExplainQuery{
			Fqdn:     domain,
			Type:     typeName,
			ClientIP: clientIPStr,
			AsOf:     asOfPtr,
		},
		Match: ExplainMatch{
			Zone:     zone,
			Record:   record.Fqdn,
			Wildcard: strings.HasPrefix(record.Fqdn, "*."),
			Mode:     record.Mode,
		},
		Geo: g.lookupExplainGeo(clientIP),
		Fallback: ExplainFallback{
			Triggered: false,
			Policy:    policyMode,
		},
		Result: ExplainOutput{
			Rcode:   "NOERROR",
			Answers: []string{},
			TTL:     record.RecordTTL,
		},
	}

	// Check whether this record has any backends/fallback compatible with the requested type.
	if recordType != dns.TypeHTTPS && recordType != dns.TypeSVCB && !g.hasRecordTypeConfigured(record, recordType) {
		explain.addStep("no backends or fallback configured for type %s -> NODATA", typeName)
		res.Steps = explain.steps
		res.Backends = buildExplainBackends(record.Backends, recordType, nil)
		res.Result.ECSScope = 0
		return res
	}

	// For HTTPS/SVCB queries, mirror handleSVCBRecord by resolving both A and AAAA pools.
	var selected []string
	var pickErr error
	if recordType == dns.TypeHTTPS || recordType == dns.TypeSVCB {
		v4, err4 := g.pickResponseForRecord(domain, record, dns.TypeA, clientIP, explain)
		v6, err6 := g.pickResponseForRecord(domain, record, dns.TypeAAAA, clientIP, explain)
		if err4 == nil {
			selected = append(selected, v4...)
		}
		if err6 == nil {
			selected = append(selected, v6...)
		}
		if len(selected) == 0 {
			pickErr = fmt.Errorf("no healthy backends for %s", typeName)
		}
	} else {
		selected, pickErr = g.pickResponseForRecord(domain, record, recordType, clientIP, explain)
	}

	if pickErr != nil {
		res.Fallback.Triggered = true
		explain.addStep("fallback: no healthy backends (%v), applying policy %s", pickErr, policyMode)
		switch policyMode {
		case "fail-closed":
			rcode := strings.ToUpper(record.FallbackPolicy.Rcode)
			if rcode == "" {
				rcode = "SERVFAIL"
			}
			res.Result.Rcode = rcode
			res.Result.ECSScope = 0
			explain.addStep("fallback: fail-closed -> rcode=%s", rcode)
		case "fail-specific":
			if record.FallbackPolicy.FallbackCNAME != "" {
				res.Result.Answers = []string{record.FallbackPolicy.FallbackCNAME}
				explain.addStep("fallback: fail-specific -> CNAME %s", record.FallbackPolicy.FallbackCNAME)
			} else {
				fbIPs, err := g.pickFallbackAddresses(record, recordType)
				if err != nil {
					res.Result.Rcode = "SERVFAIL"
					explain.addStep("fallback: fail-specific has no compatible fallback_ips -> SERVFAIL")
				} else {
					res.Result.Answers = fbIPs
					explain.addStep("fallback: fail-specific -> %v", fbIPs)
				}
			}
			res.Result.ECSScope = g.computeExplainECSScope(record, clientIP, false)
		default: // fail-open
			allIPs, err := g.pickAllAddressesForRecord(record, recordType)
			if err != nil {
				res.Result.Rcode = "SERVFAIL"
				explain.addStep("fallback: fail-open found no enabled backends -> SERVFAIL")
			} else {
				res.Result.Answers = allIPs
				explain.addStep("fallback: fail-open -> all enabled backends %v", allIPs)
			}
			res.Result.ECSScope = g.computeExplainECSScope(record, clientIP, false)
		}
	} else {
		res.Result.Answers = selected
		res.Result.ECSScope = g.computeExplainECSScope(record, clientIP, false)
	}

	selectedSet := make(map[string]bool, len(res.Result.Answers))
	for _, ans := range res.Result.Answers {
		selectedSet[ans] = true
	}
	res.Result.Answers = formatExplainAnswers(record, recordType, res.Result.Answers)
	res.Steps = explain.steps
	res.Backends = buildExplainBackends(record.Backends, recordType, selectedSet)
	return res
}

func formatExplainAnswers(record *Record, recordType uint16, rawAnswers []string) []string {
	if len(rawAnswers) == 0 {
		return rawAnswers
	}
	switch recordType {
	case dns.TypeSRV:
		out := make([]string, 0, len(rawAnswers))
		for _, addr := range rawAnswers {
			port, priority, weight := 0, 0, 1
			for _, b := range record.Backends {
				if b.GetAddress() == addr {
					port = b.GetPort()
					priority = b.GetPriority()
					weight = b.GetWeight()
					if weight <= 0 {
						weight = 1
					}
					break
				}
			}
			out = append(out, fmt.Sprintf("%d %d %d %s", priority, weight, port, dns.Fqdn(addr)))
		}
		return out
	case dns.TypeHTTPS, dns.TypeSVCB:
		alpn := record.ALPN
		if len(alpn) == 0 {
			alpn = []string{"h3", "h2"}
		}
		var v4, v6 []string
		port := 0
		for _, addr := range rawAnswers {
			if ip := net.ParseIP(addr); ip != nil {
				if ip.To4() != nil {
					v4 = append(v4, addr)
				} else {
					v6 = append(v6, addr)
				}
			}
			if port == 0 {
				for _, b := range record.Backends {
					if b.GetAddress() == addr && b.GetPort() > 0 {
						port = b.GetPort()
						break
					}
				}
			}
		}
		parts := []string{"1", ".", fmt.Sprintf("alpn=%q", strings.Join(alpn, ","))}
		if port > 0 {
			parts = append(parts, fmt.Sprintf("port=%d", port))
		}
		if len(v4) > 0 {
			parts = append(parts, "ipv4hint="+strings.Join(v4, ","))
		}
		if len(v6) > 0 {
			parts = append(parts, "ipv6hint="+strings.Join(v6, ","))
		}
		return []string{strings.Join(parts, " ")}
	default:
		return rawAnswers
	}
}

func buildExplainBackends(backends []BackendInterface, recordType uint16, selectedSet map[string]bool) []ExplainBackend {
	out := make([]ExplainBackend, 0, len(backends))
	for _, b := range backends {
		addr := b.GetAddress()
		enabled := b.IsEnabled()
		healthy := b.IsHealthy()
		var compatible bool
		if recordType == dns.TypeHTTPS || recordType == dns.TypeSVCB {
			compatible = isAddressTypeCompatible(addr, dns.TypeA) || isAddressTypeCompatible(addr, dns.TypeAAAA)
		} else {
			compatible = isAddressTypeCompatible(addr, recordType)
		}
		selected := selectedSet[addr]
		reason := "not_selected"
		switch {
		case selected:
			reason = "selected"
		case !enabled:
			reason = "disabled"
		case !healthy:
			reason = "unhealthy"
		case !compatible:
			reason = "incompatible_type"
		}
		out = append(out, ExplainBackend{
			Address:    addr,
			Enabled:    enabled,
			Healthy:    healthy,
			Compatible: compatible,
			Priority:   b.GetPriority(),
			Weight:     b.GetWeight(),
			Location:   b.GetLocation(),
			Country:    b.GetCountry(),
			Selected:   selected,
			Reason:     reason,
		})
	}
	return out
}
