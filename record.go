package gslb

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/creasty/defaults"
	"gopkg.in/yaml.v3"
)

// FallbackPolicy represents the behavior of the record when all backends are unhealthy/disabled.
type FallbackPolicy struct {
	Mode          string   `yaml:"mode"`
	FallbackIPs   []string `yaml:"fallback_ips"`
	FallbackCNAME string   `yaml:"fallback_cname"`
	Rcode         string   `yaml:"rcode"`
}

// Record represents a GSLB record in the YAML config.
type Record struct {
	Fqdn            string
	Zone            string
	Mode            string
	Backends        []BackendInterface
	Owner           string
	Description     string
	RecordTTL       int
	ScrapeInterval  string
	ScrapeRetries   int
	ScrapeTimeout   string
	FallbackPolicy  FallbackPolicy
	Discovery       *DiscoveryConfig
	ALPN            []string
	ticker          *time.Ticker
	tickerInterval  time.Duration
	mutex           sync.RWMutex
	cancelFunc      context.CancelFunc
	onInitialScrape func()
}

func (r *Record) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var raw struct {
		Mode           string           `yaml:"mode" default:"failover"`
		Owner          string           `yaml:"owner" default:""`
		Description    string           `yaml:"description" default:""`
		Ttl            int              `yaml:"record_ttl" default:"30"`
		ScrapeInterval string           `yaml:"scrape_interval" default:"10s"`
		ScrapeRetries  int              `yaml:"scrape_retries" default:"1"`
		ScrapeTimeout  string           `yaml:"scrape_timeout" default:"5s"`
		Backends       []interface{}    `yaml:"backends"`
		FallbackPolicy FallbackPolicy   `yaml:"fallback_policy"`
		Discovery      *DiscoveryConfig `yaml:"discovery"`
		Alpn           []string         `yaml:"alpn"`
	}
	defaults.Set(&raw)

	if err := unmarshal(&raw); err != nil {
		return err
	}

	r.Mode = raw.Mode
	r.Owner = raw.Owner
	r.Description = raw.Description
	r.RecordTTL = raw.Ttl
	r.ScrapeInterval = raw.ScrapeInterval
	r.ScrapeRetries = raw.ScrapeRetries
	r.ScrapeTimeout = raw.ScrapeTimeout
	r.FallbackPolicy = raw.FallbackPolicy
	r.Discovery = raw.Discovery
	r.ALPN = raw.Alpn

	for _, backendData := range raw.Backends {
		var backend Backend
		backendYaml, err := yaml.Marshal(backendData)
		if err != nil {
			return fmt.Errorf("failed to serialize backend: %w", err)
		}

		err = yaml.Unmarshal(backendYaml, &backend)
		if err != nil {
			return fmt.Errorf("failed to decode backend: %w", err)
		}

		r.Backends = append(r.Backends, &backend)
	}
	// No direct call to SetBackendsTotal or SetRecordsTotal here; these are set globally after all records are loaded/updated.
	return nil
}

// updateRecord updates an existing record incrementally
func (r *Record) updateRecord(newRecord *Record) {
	r.mutex.Lock()
	defer r.mutex.Unlock()

	if r.Mode != newRecord.Mode {
		log.Debugf("[%s] mode changed from %s to %s", r.Fqdn, r.Mode, newRecord.Mode)
		r.Mode = newRecord.Mode
	}

	if r.Owner != newRecord.Owner {
		log.Debugf("[%s] owner changed from %s to %s", r.Fqdn, r.Owner, newRecord.Owner)
		r.Owner = newRecord.Owner
	}

	if r.RecordTTL != newRecord.RecordTTL {
		log.Debugf("[%s] DNS TTL changed from %d to %d", r.Fqdn, r.RecordTTL, newRecord.RecordTTL)
		r.RecordTTL = newRecord.RecordTTL
	}

	if r.Description != newRecord.Description {
		log.Debugf("[%s] description changed", r.Fqdn)
		r.Description = newRecord.Description
	}

	if r.ScrapeInterval != newRecord.ScrapeInterval {
		log.Debugf("[%s] scrape interval changed from %s to %s", r.Fqdn, r.ScrapeInterval, newRecord.ScrapeInterval)
		r.ScrapeInterval = newRecord.ScrapeInterval
		r.resetTickerLocked(r.scrapeIntervalLocked())
	}

	if r.ScrapeRetries != newRecord.ScrapeRetries {
		log.Debugf("[%s] scrape retries changed from %d to %d", r.Fqdn, r.ScrapeRetries, newRecord.ScrapeRetries)
		r.ScrapeRetries = newRecord.ScrapeRetries
	}

	if r.ScrapeTimeout != newRecord.ScrapeTimeout {
		log.Debugf("[%s] scrape timeout changed from %s to %s", r.Fqdn, r.ScrapeTimeout, newRecord.ScrapeTimeout)
		r.ScrapeTimeout = newRecord.ScrapeTimeout
	}

	if r.FallbackPolicy.Mode != newRecord.FallbackPolicy.Mode ||
		r.FallbackPolicy.Rcode != newRecord.FallbackPolicy.Rcode ||
		r.FallbackPolicy.FallbackCNAME != newRecord.FallbackPolicy.FallbackCNAME ||
		len(r.FallbackPolicy.FallbackIPs) != len(newRecord.FallbackPolicy.FallbackIPs) {
		log.Debugf("[%s] fallback policy changed", r.Fqdn)
		r.FallbackPolicy = newRecord.FallbackPolicy
	}

	if !alpnEqual(r.ALPN, newRecord.ALPN) {
		log.Debugf("[%s] ALPN list changed from %v to %v", r.Fqdn, r.ALPN, newRecord.ALPN)
		r.ALPN = newRecord.ALPN
	}

	r.Discovery = newRecord.Discovery

	// Update or add backends
	for _, newBackend := range newRecord.Backends {
		newBackend.SetFqdn(r.Fqdn)

		found := false
		for _, oldBackend := range r.Backends {
			// need to update backend ?
			if oldBackend.GetAddress() == newBackend.GetAddress() {
				oldBackend.updateBackend(newBackend)
				found = true
				break
			}
		}

		// add new backend and start healthcheck
		if !found {
			log.Debugf("[%s] new backend added %s", r.Fqdn, newBackend.GetAddress())
			r.Backends = append(r.Backends, newBackend)
			if newBackend.IsEnabled() {
				go newBackend.runHealthChecks(r.ScrapeRetries, r.scrapeTimeoutLocked())
			}
		}
	}

	// Remove deleted backends
	for i := 0; i < len(r.Backends); {
		backend := r.Backends[i]
		found := false
		for _, newBackend := range newRecord.Backends {
			if backend.GetAddress() == newBackend.GetAddress() {
				found = true
				break
			}
		}
		if !found {
			backend.removeBackend()
			r.Backends = append(r.Backends[:i], r.Backends[i+1:]...)
		} else {
			i++
		}
	}
}

// The caller must hold r.mutex for reading or writing.
func (r *Record) scrapeIntervalLocked() time.Duration {
	return parseDurationWithDefault(r.ScrapeInterval, "10s")
}

// resetTickerLocked reports whether the scrape ticker was reset.
// The caller must hold r.mutex for writing.
func (r *Record) resetTickerLocked(interval time.Duration) bool {
	if r.ticker == nil || interval <= 0 {
		return false
	}
	r.ticker.Reset(interval)
	r.tickerInterval = interval
	return true
}

// The caller must hold r.mutex for reading or writing.
func (r *Record) scrapeTimeoutLocked() time.Duration {
	return parseDurationWithDefault(r.ScrapeTimeout, "5s")
}

// GetScrapeInterval returns the health check interval for HTTPHealthCheck
func (r *Record) GetScrapeInterval() time.Duration {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.scrapeIntervalLocked()
}

// GetScrapeTimeout returns the health check timeout for HTTPHealthCheck
func (r *Record) GetScrapeTimeout() time.Duration {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.scrapeTimeoutLocked()
}

func (r *Record) scrapeBackends(ctx context.Context, g *GSLB) {
	r.mutex.Lock()
	scrapeInterval := r.scrapeIntervalLocked()
	// Initialize ticker if it does not exist
	if r.ticker == nil {
		r.ticker = time.NewTicker(scrapeInterval)
		r.tickerInterval = scrapeInterval
		defer r.ticker.Stop()
	}

	// for tracing only
	for _, backend := range r.Backends {
		backend.SetFqdn(r.Fqdn)
	}
	r.mutex.Unlock()

	log.Debugf("[%s] Scraper loop started with interval %s", r.Fqdn, scrapeInterval)

	// Initial scrape run on startup (t=0)
	r.performScrapeIteration(ctx, g, &scrapeInterval)
	if r.onInitialScrape != nil {
		r.onInitialScrape()
	}

	for {
		select {
		case <-r.ticker.C:
			r.performScrapeIteration(ctx, g, &scrapeInterval)
		case <-ctx.Done():
			log.Debugf("[%s] stopping health checks", r.Fqdn)
			return
		}
	}
}

func (r *Record) performScrapeIteration(ctx context.Context, g *GSLB, scrapeInterval *time.Duration) {
	log.Debugf("[%s] Scraper ticker fired", r.Fqdn)
	now := time.Now()

	// Check if scraping should be slowed down
	shouldSlowDown := false
	value, exists := g.LastResolution.Load(r.Fqdn)
	if exists {
		lastResolution := value.(time.Time)
		if now.Sub(lastResolution) > g.GetResolutionIdleTimeout() {
			shouldSlowDown = true
		}
	}

	multiplier := 1
	if shouldSlowDown {
		multiplier = g.GetHealthcheckIdleMultiplier()
	}

	// Keep the settings snapshot and ticker reset synchronized with updateRecord.
	r.mutex.Lock()
	baseInterval := r.scrapeIntervalLocked()
	retries := r.ScrapeRetries
	timeout := r.scrapeTimeoutLocked()
	discovery := r.Discovery

	// Adjust the scraping interval based on activity
	newInterval := baseInterval * time.Duration(multiplier)
	if newInterval <= 0 {
		newInterval = baseInterval
	}

	*scrapeInterval = newInterval
	// Reload may have reset the ticker without changing the loop's interval.
	var tickerReset bool
	if newInterval != r.tickerInterval {
		tickerReset = r.resetTickerLocked(newInterval)
	}
	r.mutex.Unlock()
	if tickerReset {
		if shouldSlowDown {
			log.Infof("[%s] Slow down scrape interval to %s", r.Fqdn, newInterval)
		} else {
			log.Infof("[%s] Resume normal scrape interval to %s", r.Fqdn, newInterval)
		}
	}

	// Run service discovery if configured
	if discovery != nil {
		log.Debugf("[%s] Fetching endpoints from discovery type: %s", r.Fqdn, discovery.Type)
		endpoints, err := discovery.FetchEndpoints()
		if err == nil {
			log.Infof("[%s] Discovered endpoints: %+v", r.Fqdn, endpoints)
			r.updateBackendsFromDiscovery(endpoints)
		} else {
			log.Errorf("[%s] service discovery failed: %v", r.Fqdn, err)
		}
	}

	// Run health checks for backends
	r.mutex.RLock()
	backendsCopy := make([]BackendInterface, len(r.Backends))
	copy(backendsCopy, r.Backends)
	r.mutex.RUnlock()

	for _, backend := range backendsCopy {
		if !backend.IsEnabled() {
			continue
		}

		if backend.IsPassive() {
			if g.RedisEnable {
				rawAlive, err := g.GetRedisHealth(ctx, r.Zone, r.Fqdn, backend.GetAddress())
				if err == nil {
					backend.ApplyHealthCheckResult(rawAlive)
				} else {
					log.Warningf("[%s] passive backend %s: Redis unreachable, cannot retrieve health: %v", r.Fqdn, backend.GetAddress(), err)
				}
			} else {
				log.Warningf("[%s] passive backend %s: Redis is disabled, passive checks will not function", r.Fqdn, backend.GetAddress())
			}
			continue
		}

		if g.RedisEnable {
			if g.RedisSyncMode == "lock" {
				lockTTL := *scrapeInterval / 2
				if lockTTL < 2*time.Second {
					lockTTL = 2 * time.Second
				}
				acquired, err := g.AcquireRedisLock(ctx, r.Zone, r.Fqdn, backend.GetAddress(), lockTTL)
				if err != nil {
					// fallback to local check
					acquired = true
				}
				if acquired {
					rawAlive := backend.runHealthChecks(retries, timeout)
					_ = g.SetRedisHealth(ctx, r.Zone, r.Fqdn, backend.GetAddress(), rawAlive, 2**scrapeInterval)
				} else {
					// read health from Redis
					rawAlive, err := g.GetRedisHealth(ctx, r.Zone, r.Fqdn, backend.GetAddress())
					if err == nil {
						backend.ApplyHealthCheckResult(rawAlive)
					} else {
						// fallback to local check if Redis is down or key is missing
						rawAlive := backend.runHealthChecks(retries, timeout)
						_ = g.SetRedisHealth(ctx, r.Zone, r.Fqdn, backend.GetAddress(), rawAlive, 2**scrapeInterval)
					}
				}
			} else {
				// none mode: check locally, write to Redis
				rawAlive := backend.runHealthChecks(retries, timeout)
				_ = g.SetRedisHealth(ctx, r.Zone, r.Fqdn, backend.GetAddress(), rawAlive, 2**scrapeInterval)
			}
		} else {
			backend.runHealthChecks(retries, timeout)
		}
	}

	// Update Prometheus gauge for active backends
	healthyCount := 0
	for _, backend := range backendsCopy {
		if backend.IsHealthy() {
			healthyCount++
		}
	}
	SetActiveBackends(r.Fqdn, float64(healthyCount))

	// Update record health status
	r.updateRecordHealthStatus()
}

func parseDurationWithDefault(durationStr string, defaultStr string) time.Duration {
	d, err := time.ParseDuration(durationStr)
	if err != nil {
		d, _ = time.ParseDuration(defaultStr)
	}
	return d
}

func (r *Record) UpdateRecord() {
	// Update record health status
	r.updateRecordHealthStatus()
}

func (r *Record) updateRecordHealthStatus() {
	r.mutex.RLock()
	backendsCopy := make([]BackendInterface, len(r.Backends))
	copy(backendsCopy, r.Backends)
	r.mutex.RUnlock()

	// Check if any backend is healthy
	hasHealthyBackend := false
	for _, backend := range backendsCopy {
		if backend.IsHealthy() {
			hasHealthyBackend = true
			break
		}
	}

	// Set health status: 1 if any backend is healthy, 0 otherwise
	if hasHealthyBackend {
		SetRecordHealthStatus(r.Fqdn, 1)
	} else {
		SetRecordHealthStatus(r.Fqdn, 0)
	}

	// Update individual backend health status
	for _, backend := range backendsCopy {
		switch {
		case !backend.IsEnabled():
			SetBackendHealthStatus(r.Fqdn, backend.GetAddress(), 2)
		case backend.IsHealthy():
			SetBackendHealthStatus(r.Fqdn, backend.GetAddress(), 1)
		default:
			SetBackendHealthStatus(r.Fqdn, backend.GetAddress(), 0)
		}

		// Update healthcheck status for each type
		for _, healthcheck := range backend.GetHealthChecks() {
			healthcheckType := healthcheck.GetType()
			if backend.IsHealthy() {
				SetBackendHealthcheckStatus(r.Fqdn, backend.GetAddress(), healthcheckType, 1)
			} else {
				SetBackendHealthcheckStatus(r.Fqdn, backend.GetAddress(), healthcheckType, 0)
			}
		}
	}
}

func (r *Record) updateBackendsFromDiscovery(discovered []DiscoveredEndpoint) {
	r.mutex.Lock()
	defer r.mutex.Unlock()

	var newBackends []BackendInterface
	for _, dep := range discovered {
		var found BackendInterface
		for _, b := range r.Backends {
			if b.GetAddress() == dep.Address && b.GetPort() == dep.Port {
				found = b
				break
			}
		}

		if found != nil {
			newBackends = append(newBackends, found)
		} else {
			b := &Backend{
				Fqdn:          r.Fqdn,
				Address:       dep.Address,
				Port:          dep.Port,
				Enable:        true,
				Weight:        1,
				Priority:      0,
				AssumeHealthy: false,
			}
			newBackends = append(newBackends, b)
		}
	}
	r.Backends = newBackends
}

func alpnEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
