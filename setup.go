package gslb

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/core/dnsserver"
	"github.com/coredns/coredns/plugin"
	"github.com/oschwald/geoip2-golang"
	"gopkg.in/fsnotify.v1"
	"gopkg.in/yaml.v3"
)

// init registers this plugin.
func init() { plugin.Register("gslb", setup) }

// Version of the GSLB plugin, set at build time
var Version = "dev"

// setup is the function that gets called when the config parser see the token "gslb".
func setup(c *caddy.Controller) error {
	RegisterMetrics()
	SetVersionInfo(Version)

	config := dnsserver.GetConfig(c)

	g := &GSLB{
		Zones:                     make(map[string]string),
		Records:                   make(map[string]map[string]*Record),
		LocationMap:               make(map[string]string),
		MaxStaggerStart:           "60s",
		BatchSizeStart:            100,
		ResolutionIdleTimeout:     "3600s",
		UseEDNSCSubnet:            false,
		HealthcheckIdleMultiplier: 10,
		APIEnable:                 true,
		APIUIEnable:               true,
		APIListenAddr:             "0.0.0.0",
		APIListenPort:             "8080",
		RedisEnable:               false,
		RedisAddr:                 "127.0.0.1:6379",
		RedisPassword:             "",
		RedisDB:                   0,
		RedisKeyPrefix:            "gslb:",
		RedisSyncMode:             "lock",
		StatePersistEnable:        false,
		StatePersistPath:          "/var/lib/coredns-gslb/state.json",
		StatePersistInterval:      "30s",
		StateMaxAge:               "60s",
		EventsMaxSize:             defaultEventRingCapacity,
	}

	zoneFiles := make(map[string]string)

	for c.Next() {
		if c.Val() == "gslb" {
			locationMapPath := ""
			for c.NextBlock() {
				switch c.Val() {
				case "zone":
					if !c.NextArg() {
						return c.ArgErr()
					}
					zone := c.Val()
					if !c.NextArg() {
						return c.ArgErr()
					}
					file := c.Val()
					if !filepath.IsAbs(file) && config.Root != "" {
						file = filepath.Join(config.Root, file)
					}
					zoneNorm := strings.ToLower(strings.TrimSuffix(zone, ".")) + "."
					zoneFiles[zoneNorm] = file

					g.Zones[zoneNorm] = file
					go func(filePath string) {
						if err := startConfigWatcher(g, filePath); err != nil {
							log.Errorf("Config watcher failed for %s: %v", filePath, err)
						}
						log.Errorf("Config watcher stopped unexpectedly for %s", filePath)
					}(file)
				case "use_edns_csubnet":
					if c.NextArg() {
						return c.ArgErr()
					}
					g.UseEDNSCSubnet = true
				case "max_stagger_start":
					if !c.NextArg() {
						return c.ArgErr()
					}
					_, err := time.ParseDuration(c.Val())
					if err != nil {
						return fmt.Errorf("invalid value for max_stagger_start, expected duration format: %v", c.Val())
					}
					g.MaxStaggerStart = c.Val()
				case "batch_size_start":
					if !c.NextArg() {
						return c.ArgErr()
					}
					size, err := strconv.Atoi(c.Val())
					if err != nil || size <= 0 {
						return fmt.Errorf("invalid value for batch_size_start: %v", c.Val())
					}
					g.BatchSizeStart = size
				case "resolution_idle_timeout":
					if !c.NextArg() {
						return c.ArgErr()
					}
					_, err := time.ParseDuration(c.Val())
					if err != nil {
						return fmt.Errorf("invalid value for resolution_idle_timeout, expected duration format: %v", c.Val())
					}
					g.ResolutionIdleTimeout = c.Val()
				case "geoip_custom":
					if !c.NextArg() {
						return c.ArgErr()
					}
					locationMapPath = c.Val()
					if err := g.loadCustomLocationsMap(locationMapPath); err != nil {
						return fmt.Errorf("failed to load location map: %w", err)
					}
				case "geoip_maxmind":
					if c.NextArg() {
						typeArg := c.Val()
						if !c.NextArg() {
							return c.ArgErr()
						}
						pathArg := c.Val()
						switch typeArg {
						case "country_db":
							countryDB, err := geoip2.Open(pathArg)
							if err != nil {
								return fmt.Errorf("failed to open country MaxMind DB: %w", err)
							}
							g.GeoIPCountryDB = countryDB
						case "city_db":
							cityDB, err := geoip2.Open(pathArg)
							if err != nil {
								return fmt.Errorf("failed to open city MaxMind DB: %w", err)
							}
							g.GeoIPCityDB = cityDB
						case "asn_db":
							asnDB, err := geoip2.Open(pathArg)
							if err != nil {
								return fmt.Errorf("failed to open ASN MaxMind DB: %w", err)
							}
							g.GeoIPASNDB = asnDB
						default:
							return c.Errf("unknown geoip_maxmind type: %s", typeArg)
						}
					}
				case "healthcheck_idle_multiplier":
					if !c.NextArg() {
						return c.ArgErr()
					}
					mult, err := strconv.Atoi(c.Val())
					if err != nil || mult < 1 {
						return fmt.Errorf("invalid value for healthcheck_idle_multiplier: %v", c.Val())
					}
					g.HealthcheckIdleMultiplier = mult
				case "api_enable":
					if !c.NextArg() {
						return c.ArgErr()
					}
					val := c.Val()
					if val == "false" || val == "0" {
						g.APIEnable = false
					} else {
						g.APIEnable = true
					}
				case "api_ui_enable":
					if !c.NextArg() {
						return c.ArgErr()
					}
					val := c.Val()
					if val == "false" || val == "0" {
						g.APIUIEnable = false
					} else {
						g.APIUIEnable = true
					}
				case "api_tls_cert":
					if !c.NextArg() {
						return c.ArgErr()
					}
					g.APICertPath = c.Val()
				case "api_tls_key":
					if !c.NextArg() {
						return c.ArgErr()
					}
					g.APIKeyPath = c.Val()
				case "api_listen_addr":
					if !c.NextArg() {
						return c.ArgErr()
					}
					g.APIListenAddr = c.Val()
				case "api_listen_port":
					if !c.NextArg() {
						return c.ArgErr()
					}
					g.APIListenPort = c.Val()
				case "api_basic_user":
					if !c.NextArg() {
						return c.ArgErr()
					}
					g.APIBasicUser = c.Val()
				case "api_basic_pass":
					if !c.NextArg() {
						return c.ArgErr()
					}
					g.APIBasicPass = c.Val()
				case "healthcheck_profiles":
					if !c.NextArg() {
						return c.ArgErr()
					}
					globalProfilesPath := c.Val()
					data, err := os.ReadFile(globalProfilesPath)
					if err != nil {
						return fmt.Errorf("failed to read global healthcheck_profiles: %w", err)
					}
					var tmp struct {
						HealthcheckProfiles map[string]*HealthCheck `yaml:"healthcheck_profiles"`
					}
					if err := yaml.Unmarshal(data, &tmp); err != nil {
						return fmt.Errorf("failed to parse global healthcheck_profiles: %w", err)
					}
					ProfilesMutex.Lock()
					GlobalHealthcheckProfiles = tmp.HealthcheckProfiles
					ProfilesMutex.Unlock()

					// Start watcher for global healthcheck profiles
					go watchHealthcheckProfiles(g, globalProfilesPath)
				case "disable_txt":
					if c.NextArg() {
						return c.ArgErr()
					}
					g.DisableTXT = true
				case "redis_enable":
					if !c.NextArg() {
						return c.ArgErr()
					}
					val := c.Val()
					if val == "true" || val == "1" {
						g.RedisEnable = true
					} else {
						g.RedisEnable = false
					}
				case "redis_addr":
					if !c.NextArg() {
						return c.ArgErr()
					}
					g.RedisAddr = c.Val()
				case "redis_password":
					if !c.NextArg() {
						return c.ArgErr()
					}
					g.RedisPassword = c.Val()
				case "redis_db":
					if !c.NextArg() {
						return c.ArgErr()
					}
					db, err := strconv.Atoi(c.Val())
					if err != nil || db < 0 {
						return fmt.Errorf("invalid value for redis_db: %v", c.Val())
					}
					g.RedisDB = db
				case "redis_key_prefix":
					if !c.NextArg() {
						return c.ArgErr()
					}
					g.RedisKeyPrefix = c.Val()
				case "redis_sync_mode":
					if !c.NextArg() {
						return c.ArgErr()
					}
					mode := c.Val()
					if mode != "lock" && mode != "none" {
						return fmt.Errorf("invalid value for redis_sync_mode, expected 'lock' or 'none': %v", mode)
					}
					g.RedisSyncMode = mode
				case "state_persist_enable":
					if !c.NextArg() {
						return c.ArgErr()
					}
					val, err := strconv.ParseBool(c.Val())
					if err != nil {
						return fmt.Errorf("invalid boolean value for state_persist_enable: %v", c.Val())
					}
					g.StatePersistEnable = val
				case "state_persist_path":
					if !c.NextArg() {
						return c.ArgErr()
					}
					g.StatePersistPath = c.Val()
				case "state_persist_interval":
					if !c.NextArg() {
						return c.ArgErr()
					}
					_, err := time.ParseDuration(c.Val())
					if err != nil {
						return fmt.Errorf("invalid value for state_persist_interval, expected duration format: %v", c.Val())
					}
					g.StatePersistInterval = c.Val()
				case "state_max_age":
					if !c.NextArg() {
						return c.ArgErr()
					}
					_, err := time.ParseDuration(c.Val())
					if err != nil {
						return fmt.Errorf("invalid value for state_max_age, expected duration format: %v", c.Val())
					}
					g.StateMaxAge = c.Val()
				case "events_max_size":
					if !c.NextArg() {
						return c.ArgErr()
					}
					size, err := strconv.Atoi(c.Val())
					if err != nil || size < 0 {
						return fmt.Errorf("invalid value for events_max_size (must be >= 0): %v", c.Val())
					}
					g.EventsMaxSize = size
					g.eventsDisabled = size == 0
				default:
					return c.Errf("unknown option for gslb: %s", c.Val())
				}
			}
			if len(zoneFiles) == 0 {
				return c.Errf("at least one 'zone' directive is required in gslb block")
			}
			if locationMapPath != "" {
				go watchCustomLocationMap(g, locationMapPath)
			}
			if g.APIEnable {
				go g.ServeAPI()
			}
		}
	}

	// Add the Plugin to CoreDNS, so Servers can use it in their plugin chain.
	dnsserver.GetConfig(c).AddPlugin(func(next plugin.Handler) plugin.Handler {
		g.Next = next
		return g
	})

	if g.RedisEnable {
		if err := g.ConnectRedis(); err != nil {
			log.Errorf("Failed to connect to Redis: %v", err)
		} else {
			log.Infof("Connected to Redis at %s", g.RedisAddr)
		}
		c.OnShutdown(func() error {
			if g.redisCancel != nil {
				g.redisCancel()
			}
			if g.redisClient != nil {
				_ = g.redisClient.Close()
			}
			return nil
		})
	}

	// Initialize and load all records
	if err := g.initializeRecordsFromFiles(context.Background(), zoneFiles); err != nil {
		return err
	}

	c.OnShutdown(func() error {
		g.Mutex.Lock()
		defer g.Mutex.Unlock()
		for _, records := range g.Records {
			for _, record := range records {
				if record.cancelFunc != nil {
					record.cancelFunc()
				}
			}
		}
		return nil
	})

	if g.StatePersistEnable && !g.RedisEnable {
		persistCtx, cancel := context.WithCancel(context.Background())
		g.statePersistCancel = cancel
		g.StartStatePersistLoop(persistCtx)

		c.OnShutdown(func() error {
			if g.statePersistCancel != nil {
				g.statePersistCancel()
			}
			return nil
		})
	}

	// All OK, return a nil error.
	return nil
}

// isWatchedFileEvent reports whether an fsnotify event targets filename or the
// Kubernetes ConfigMap/Secret atomic symlink ("..data").
func isWatchedFileEvent(eventName, filename string) bool {
	base := filepath.Base(eventName)
	return base == filename || base == "..data"
}

// StartConfigWatcher starts watching the configuration file for changes
func startConfigWatcher(g *GSLB, filePath string) error {
	log.Debugf("Starting config watcher for %s", filePath)

	// Get the directory to watch instead of the file directly
	dir := filepath.Dir(filePath)
	filename := filepath.Base(filePath)

	// Create a new file system watcher
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("failed to create watcher: %w", err)
	}
	defer watcher.Close()

	// Watch the directory instead of the file
	if err := watcher.Add(dir); err != nil {
		return fmt.Errorf("failed to add directory to watcher: %w", err)
	}

	// Channel for delayed reloads
	var reloadTimer *time.Timer

	// Listen for file system events
	for {
		select {
		case event := <-watcher.Events:
			// Only process events for our target file (or K8s ConfigMap ..data symlink)
			if !isWatchedFileEvent(event.Name, filename) {
				continue
			}

			// Handle write, create, and rename events
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) != 0 {
				// If a timer already exists, cancel it before setting a new one
				if reloadTimer != nil {
					reloadTimer.Stop()
				}

				// Set a new timer to reload the configuration after 500ms
				reloadTimer = time.AfterFunc(500*time.Millisecond, func() {
					// Reload the configuration
					log.Infof("Configuration file modified: %s", filePath)
					zone := findZoneByFile(g, filePath)
					if zone == "" {
						log.Errorf("Zone not found for file: %s", filePath)
						return
					}
					if err := reloadConfig(g, filePath, zone); err != nil {
						log.Errorf("failed to reload config: %v", err)
					} else {
						log.Info("configuration reloaded successfully.")
					}
				})
			}
		case err := <-watcher.Errors:
			if err != nil {
				log.Errorf("Error in file watcher: %v", err)
			}
		}
	}
}

// ReloadConfig updates the GSLB configuration dynamically
func reloadConfig(g *GSLB, filePath string, zone string) error {
	log.Infof("Reloading config from %s", filePath)

	// Ensure the Records map is initialized
	if g.Records == nil {
		g.Records = make(map[string]map[string]*Record)
	}

	g.Mutex.Lock()
	defer g.Mutex.Unlock()

	// Read YAML configuration
	newGSLB := &GSLB{}
	if err := loadConfigFile(newGSLB, filePath, zone); err != nil {
		IncConfigReloads("failure")
		return err
	}

	// Update GSLB
	g.updateRecords(context.Background(), newGSLB)
	IncConfigReloads("success")
	return nil
}

// Add a dedicated watcher for the custom location map
func watchCustomLocationMap(g *GSLB, locationMapPath string) {
	log.Debugf("Starting watcher for custom location map: %s", locationMapPath)

	// Get the directory to watch instead of the file directly
	dir := filepath.Dir(locationMapPath)
	filename := filepath.Base(locationMapPath)

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Errorf("failed to create watcher for custom location map: %v", err)
		return
	}
	defer watcher.Close()

	// Watch the directory instead of the file
	if err := watcher.Add(dir); err != nil {
		log.Errorf("failed to add directory to watcher for custom location map: %v", err)
		return
	}

	var reloadTimer *time.Timer

	for {
		select {
		case event := <-watcher.Events:
			// Only process events for our target file (or K8s ConfigMap ..data symlink)
			if !isWatchedFileEvent(event.Name, filename) {
				continue
			}

			// Handle write, create, and rename events
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) != 0 {
				if reloadTimer != nil {
					reloadTimer.Stop()
				}
				reloadTimer = time.AfterFunc(500*time.Millisecond, func() {
					log.Infof("Custom location map file modified: %s", locationMapPath)
					if err := g.loadCustomLocationsMap(locationMapPath); err != nil {
						log.Errorf("failed to reload custom location map: %v", err)
					} else {
						log.Info("custom location map reloaded successfully.")
					}
				})
			}
		case err := <-watcher.Errors:
			if err != nil {
				log.Errorf("Error in custom location map watcher: %v", err)
			}
		}
	}
}

// watchHealthcheckProfiles watches the global healthcheck profiles file for changes
func watchHealthcheckProfiles(g *GSLB, profilesPath string) {
	log.Debugf("Starting watcher for healthcheck profiles: %s", profilesPath)

	// Get the directory to watch instead of the file directly
	dir := filepath.Dir(profilesPath)
	filename := filepath.Base(profilesPath)

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Errorf("failed to create watcher for healthcheck profiles: %v", err)
		return
	}
	defer watcher.Close()

	// Watch the directory instead of the file
	if err := watcher.Add(dir); err != nil {
		log.Errorf("failed to add directory to watcher for healthcheck profiles: %v", err)
		return
	}

	var reloadTimer *time.Timer

	for {
		select {
		case event := <-watcher.Events:
			// Only process events for our target file (or K8s ConfigMap ..data symlink)
			if !isWatchedFileEvent(event.Name, filename) {
				continue
			}

			// Handle write, create, and rename events
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) != 0 {
				if reloadTimer != nil {
					reloadTimer.Stop()
				}
				reloadTimer = time.AfterFunc(500*time.Millisecond, func() {
					log.Infof("Healthcheck profiles file modified: %s", profilesPath)
					if err := reloadHealthcheckProfilesAndZones(g, profilesPath); err != nil {
						log.Errorf("failed to reload healthcheck profiles: %v", err)
					} else {
						log.Info("Healthcheck profiles and zones reloaded successfully.")
					}
				})
			}
		case err := <-watcher.Errors:
			if err != nil {
				log.Errorf("Error in healthcheck profiles watcher: %v", err)
			}
		}
	}
}

// reloadHealthcheckProfiles reloads the global healthcheck profiles from file
func reloadHealthcheckProfiles(profilesPath string) error {
	log.Infof("Reloading healthcheck profiles from %s", profilesPath)

	data, err := os.ReadFile(profilesPath)
	if err != nil {
		return fmt.Errorf("failed to read healthcheck profiles: %w", err)
	}

	var tmp struct {
		HealthcheckProfiles map[string]*HealthCheck `yaml:"healthcheck_profiles"`
	}

	if err := yaml.Unmarshal(data, &tmp); err != nil {
		return fmt.Errorf("failed to parse healthcheck profiles: %w", err)
	}

	// Update global healthcheck profiles atomically
	ProfilesMutex.Lock()
	GlobalHealthcheckProfiles = tmp.HealthcheckProfiles
	ProfilesMutex.Unlock()

	log.Infof("Loaded %d healthcheck profiles", len(tmp.HealthcheckProfiles))

	return nil
}

// reloadHealthcheckProfilesAndZones reloads profiles and triggers zone reloads
func reloadHealthcheckProfilesAndZones(g *GSLB, profilesPath string) error {
	// First reload the healthcheck profiles
	if err := reloadHealthcheckProfiles(profilesPath); err != nil {
		return err
	}

	// Then reload all zones to apply the new profiles to backends
	log.Info("Reloading all zones to apply new healthcheck profiles...")

	g.Mutex.RLock()
	zones := make(map[string]string)
	for zone, filePath := range g.Zones {
		zones[zone] = filePath
	}
	g.Mutex.RUnlock()

	// Reload each zone
	successCount := 0
	errorCount := 0
	for zone, filePath := range zones {
		log.Debugf("Reloading zone %s from %s", zone, filePath)
		if err := reloadConfig(g, filePath, zone); err != nil {
			log.Errorf("Failed to reload zone %s: %v", zone, err)
			errorCount++
		} else {
			log.Debugf("Successfully reloaded zone %s", zone)
			successCount++
		}
	}

	log.Infof("Zone reload complete: %d succeeded, %d failed", successCount, errorCount)

	if errorCount > 0 {
		return fmt.Errorf("failed to reload %d zone(s)", errorCount)
	}

	return nil
}

// Add helper to find zone by file path
func findZoneByFile(g *GSLB, filePath string) string {
	for zone, file := range g.Zones {
		if file == filePath {
			return zone
		}
	}
	return ""
}
