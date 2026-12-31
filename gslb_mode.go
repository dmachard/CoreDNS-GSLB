package gslb

import (
	"fmt"
	"hash/fnv"
	"math"
	"math/rand"
	"net"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/miekg/dns"
)

var fqdnRegex = regexp.MustCompile(`^[a-zA-Z0-9][-a-zA-Z0-9]*(\.[a-zA-Z0-9][-a-zA-Z0-9]*)+\.?$`)

// pickBackendWithFailover returns all healthy backends with the lowest priority.
func (g *GSLB) pickBackendWithFailover(record *Record, recordType uint16, explains ...*explainTrace) ([]string, error) {
	explain := activeExplain(explains)
	sortedBackends := make([]BackendInterface, len(record.Backends))
	copy(sortedBackends, record.Backends)
	sort.Slice(sortedBackends, func(i, j int) bool {
		return sortedBackends[i].GetPriority() < sortedBackends[j].GetPriority()
	})

	var minPriority int
	var healthyIPs []string
	for _, backend := range sortedBackends {
		if backend.IsHealthy() {
			ip := backend.GetAddress()
			if isAddressTypeCompatible(ip, recordType) {
				if len(healthyIPs) == 0 {
					minPriority = backend.GetPriority()
				}
				if backend.GetPriority() == minPriority {
					healthyIPs = append(healthyIPs, ip)
					explain.selectBackend(record.Fqdn, ip)
				} else {
					break // stop at first higher priority
				}
			}
		}
	}

	if len(healthyIPs) == 0 {
		explain.addStep("failover: no healthy compatible backends found")
		return nil, fmt.Errorf("no healthy backends in failover mode for type %d", recordType)
	}

	explain.addStep("failover: selected %d healthy backend(s) with lowest priority %d", len(healthyIPs), minPriority)
	return healthyIPs, nil
}

// pickBackendWithRoundRobin returns one healthy backend in round-robin order.
func (g *GSLB) pickBackendWithRoundRobin(domain string, record *Record, recordType uint16, explains ...*explainTrace) ([]string, error) {
	explain := activeExplain(explains)
	var index int
	value, exists := g.RoundRobinIndex.Load(domain)
	if exists {
		index = value.(int)
	}

	healthyBackends := []BackendInterface{}
	for _, backend := range record.Backends {
		if backend.IsHealthy() {
			ip := backend.GetAddress()
			if isAddressTypeCompatible(ip, recordType) {
				healthyBackends = append(healthyBackends, backend)
			}
		}
	}

	if len(healthyBackends) == 0 {
		explain.addStep("roundrobin: no healthy compatible backends found")
		return nil, fmt.Errorf("no healthy backends in round-robin mode for type %d", recordType)
	}

	selectedIdx := index % len(healthyBackends)
	selectedBackend := healthyBackends[selectedIdx]
	if !explain.isDryRun() {
		g.RoundRobinIndex.Store(domain, (index+1)%len(healthyBackends))
	}
	explain.selectBackend(record.Fqdn, selectedBackend.GetAddress())
	explain.addStep("roundrobin: index=%d/%d selected %s", selectedIdx, len(healthyBackends), selectedBackend.GetAddress())

	return []string{selectedBackend.GetAddress()}, nil
}

// pickBackendWithRandom returns all healthy backends in random order.
func (g *GSLB) pickBackendWithRandom(record *Record, recordType uint16, explains ...*explainTrace) ([]string, error) {
	explain := activeExplain(explains)
	healthyBackends := []BackendInterface{}
	for _, backend := range record.Backends {
		if backend.IsHealthy() {
			ip := backend.GetAddress()
			if isAddressTypeCompatible(ip, recordType) {
				healthyBackends = append(healthyBackends, backend)
			}
		}
	}

	if len(healthyBackends) == 0 {
		explain.addStep("random: no healthy compatible backends found")
		return nil, fmt.Errorf("no healthy backends in random mode for type %d", recordType)
	}

	// Shuffle healthy backends to create random order
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	r.Shuffle(len(healthyBackends), func(i, j int) {
		healthyBackends[i], healthyBackends[j] = healthyBackends[j], healthyBackends[i]
	})

	// Collect the shuffled IPs
	addresses := []string{}
	for _, backend := range healthyBackends {
		addresses = append(addresses, backend.GetAddress())
		explain.selectBackend(record.Fqdn, backend.GetAddress())
	}

	explain.addStep("random: selected %d healthy backend(s)", len(addresses))
	return addresses, nil
}

// pickBackendWithWeighted returns one healthy backend, selected proportionally to its weight.
func (g *GSLB) pickBackendWithWeighted(record *Record, recordType uint16, explains ...*explainTrace) ([]string, error) {
	explain := activeExplain(explains)
	var weightedBackends []BackendInterface
	var totalWeight int
	for _, backend := range record.Backends {
		if backend.IsHealthy() && backend.IsEnabled() {
			ip := backend.GetAddress()
			if isAddressTypeCompatible(ip, recordType) {
				w := backend.GetWeight()
				if w > 0 {
					weightedBackends = append(weightedBackends, backend)
					totalWeight += w
				}
			}
		}
	}
	if len(weightedBackends) == 0 || totalWeight == 0 {
		explain.addStep("weighted: no healthy backends with weight > 0")
		return nil, fmt.Errorf("no healthy backends with weight > 0 for type %d", recordType)
	}
	// Roulette wheel selection
	randVal := rand.Intn(totalWeight)
	cumulative := 0
	for _, backend := range weightedBackends {
		cumulative += backend.GetWeight()
		if randVal < cumulative {
			explain.selectBackend(record.Fqdn, backend.GetAddress())
			explain.addStep("weighted: selected %s (weight %d/%d)", backend.GetAddress(), backend.GetWeight(), totalWeight)
			return []string{backend.GetAddress()}, nil
		}
	}
	// Should not reach here
	return nil, fmt.Errorf("weighted selection failed")
}

// pickBackendWithGeoIP implements advanced GeoIP routing: country, city, ASN, custom location, with fallback to failover.
func (g *GSLB) pickBackendWithGeoIP(record *Record, recordType uint16, clientIP net.IP, explains ...*explainTrace) ([]string, error) {
	explain := activeExplain(explains)
	// 1. Geo hierarchy with city DB (city -> subdivision -> country -> continent)
	if g.GeoIPCityDB != nil {
		recordCity, err := g.GeoIPCityDB.City(clientIP)
		if err == nil && recordCity != nil {
			clientLatitude := recordCity.Location.Latitude
			clientLongitude := recordCity.Location.Longitude
			if nearestIPs, ok := g.pickNearestBackendByCoordinates(record, recordType, clientLatitude, clientLongitude); ok {
				for _, ip := range nearestIPs {
					explain.selectBackend(record.Fqdn, ip)
				}
				explain.addStep("geoip: city_db nearest coordinates -> %v", nearestIPs)
				return nearestIPs, nil
			}

			cityName := ""
			if recordCity.City.Names != nil {
				cityName = recordCity.City.Names["en"]
			}
			subdivisionCode := ""
			if len(recordCity.Subdivisions) > 0 {
				subdivisionCode = strings.ToUpper(recordCity.Subdivisions[0].IsoCode)
			}
			continentCode := recordCity.Continent.Code
			countryCode := strings.ToUpper(recordCity.Country.IsoCode)

			// 1.a city
			if cityName != "" {
				var cityCountrySubdivisionIPs []string
				var cityCountryIPs []string
				var cityOnlyIPs []string
				for _, backend := range record.Backends {
					if !backend.IsHealthy() || !backend.IsEnabled() || !isAddressTypeCompatible(backend.GetAddress(), recordType) {
						continue
					}

					if !strings.EqualFold(backend.GetCity(), cityName) {
						continue
					}

					backendContinent := backend.GetContinent()
					backendCountry := strings.ToUpper(backend.GetCountry())
					backendSubdivision := strings.ToUpper(backend.GetSubdivision())

					// If backend provides a continent hint, it must match client geo.
					if backendContinent != "" && backendContinent != continentCode {
						continue
					}

					// If backend provides country/subdivision hints, they must match client geo.
					if backendCountry != "" && backendCountry != countryCode {
						continue
					}
					if backendSubdivision != "" && backendSubdivision != subdivisionCode {
						continue
					}

					switch {
					case backendCountry != "" && backendSubdivision != "":
						cityCountrySubdivisionIPs = append(cityCountrySubdivisionIPs, backend.GetAddress())
					case backendCountry != "":
						cityCountryIPs = append(cityCountryIPs, backend.GetAddress())
					default:
						cityOnlyIPs = append(cityOnlyIPs, backend.GetAddress())
					}
				}

				switch {
				case len(cityCountrySubdivisionIPs) > 0:
					for _, ip := range cityCountrySubdivisionIPs {
						explain.selectBackend(record.Fqdn, ip)
					}
					explain.addStep("geoip: city_db matched city=%s subdivision=%s country=%s -> %v", cityName, subdivisionCode, countryCode, cityCountrySubdivisionIPs)
					return cityCountrySubdivisionIPs, nil
				case len(cityCountryIPs) > 0:
					for _, ip := range cityCountryIPs {
						explain.selectBackend(record.Fqdn, ip)
					}
					explain.addStep("geoip: city_db matched city=%s country=%s -> %v", cityName, countryCode, cityCountryIPs)
					return cityCountryIPs, nil
				case len(cityOnlyIPs) > 0:
					for _, ip := range cityOnlyIPs {
						explain.selectBackend(record.Fqdn, ip)
					}
					explain.addStep("geoip: city_db matched city=%s -> %v", cityName, cityOnlyIPs)
					return cityOnlyIPs, nil
				}
			}

			// 1.b subdivision
			if subdivisionCode != "" {
				var subdivisionMatchedIPs []string
				for _, backend := range record.Backends {
					if !backend.IsHealthy() || !backend.IsEnabled() || !isAddressTypeCompatible(backend.GetAddress(), recordType) {
						continue
					}
					backendContinent := backend.GetContinent()
					if backendContinent != "" && backendContinent != continentCode {
						continue
					}
					if strings.ToUpper(backend.GetSubdivision()) != subdivisionCode {
						continue
					}
					// If backend declares a country, it must match client country.
					if backend.GetCountry() != "" && !strings.EqualFold(backend.GetCountry(), countryCode) {
						continue
					}
					subdivisionMatchedIPs = append(subdivisionMatchedIPs, backend.GetAddress())
				}
				if len(subdivisionMatchedIPs) > 0 {
					for _, ip := range subdivisionMatchedIPs {
						explain.selectBackend(record.Fqdn, ip)
					}
					explain.addStep("geoip: city_db matched subdivision=%s -> %v", subdivisionCode, subdivisionMatchedIPs)
					return subdivisionMatchedIPs, nil
				}
			}

			// 1.c country
			if countryCode != "" {
				var countryMatchedIPs []string
				for _, backend := range record.Backends {
					if !backend.IsHealthy() || !backend.IsEnabled() || !isAddressTypeCompatible(backend.GetAddress(), recordType) {
						continue
					}
					backendContinent := backend.GetContinent()
					if backendContinent != "" && backendContinent != continentCode {
						continue
					}
					if strings.EqualFold(backend.GetCountry(), countryCode) {
						countryMatchedIPs = append(countryMatchedIPs, backend.GetAddress())
					}
				}
				if len(countryMatchedIPs) > 0 {
					for _, ip := range countryMatchedIPs {
						explain.selectBackend(record.Fqdn, ip)
					}
					explain.addStep("geoip: city_db matched country=%s -> %v", countryCode, countryMatchedIPs)
					return countryMatchedIPs, nil
				}
			}

			// 1.d continent
			if continentCode != "" {
				var continentMatchedIPs []string
				for _, backend := range record.Backends {
					if !backend.IsHealthy() || !backend.IsEnabled() || !isAddressTypeCompatible(backend.GetAddress(), recordType) {
						continue
					}
					if backend.GetContinent() == continentCode {
						continentMatchedIPs = append(continentMatchedIPs, backend.GetAddress())
					}
				}
				if len(continentMatchedIPs) > 0 {
					for _, ip := range continentMatchedIPs {
						explain.selectBackend(record.Fqdn, ip)
					}
					explain.addStep("geoip: city_db matched continent=%s -> %v", continentCode, continentMatchedIPs)
					return continentMatchedIPs, nil
				}
			}
			explain.addStep("geoip: city_db no healthy match (city=%s subdivision=%s country=%s continent=%s)", cityName, subdivisionCode, countryCode, continentCode)
		}
	}

	// 2. Country-based routing with country DB (for country-only setups)
	if g.GeoIPCountryDB != nil {
		recordCountry, err := g.GeoIPCountryDB.Country(clientIP)
		if err == nil && recordCountry != nil {
			countryCode := strings.ToUpper(recordCountry.Country.IsoCode)
			continentCode := recordCountry.Continent.Code
			var matchedIPs []string
			if countryCode != "" {
				for _, backend := range record.Backends {
					if backend.IsHealthy() && backend.IsEnabled() && isAddressTypeCompatible(backend.GetAddress(), recordType) {
						backendContinent := backend.GetContinent()
						if backendContinent != "" && backendContinent != continentCode {
							continue
						}
						if strings.EqualFold(backend.GetCountry(), countryCode) {
							matchedIPs = append(matchedIPs, backend.GetAddress())
						}
					}
				}
			}
			if len(matchedIPs) > 0 {
				for _, ip := range matchedIPs {
					explain.selectBackend(record.Fqdn, ip)
				}
				explain.addStep("geoip: country_db matched country=%s -> %v", countryCode, matchedIPs)
				return matchedIPs, nil
			}

			// 2.b continent (country DB also provides continent metadata)
			if continentCode != "" {
				for _, backend := range record.Backends {
					if backend.IsHealthy() && backend.IsEnabled() && isAddressTypeCompatible(backend.GetAddress(), recordType) {
						if backend.GetContinent() == continentCode {
							matchedIPs = append(matchedIPs, backend.GetAddress())
						}
					}
				}
			}
			if len(matchedIPs) > 0 {
				for _, ip := range matchedIPs {
					explain.selectBackend(record.Fqdn, ip)
				}
				explain.addStep("geoip: country_db matched continent=%s -> %v", continentCode, matchedIPs)
				return matchedIPs, nil
			}
			explain.addStep("geoip: country_db no healthy match (country=%s continent=%s)", countryCode, continentCode)
		}
	}

	// 3. ASN-based routing (if ASN DB loaded)
	if g.GeoIPASNDB != nil {
		recordASN, err := g.GeoIPASNDB.ASN(clientIP)
		if err == nil && recordASN != nil && recordASN.AutonomousSystemNumber != 0 {
			asn := fmt.Sprint(recordASN.AutonomousSystemNumber)
			var matchedIPs []string
			for _, backend := range record.Backends {
				if backend.IsHealthy() && backend.IsEnabled() && isAddressTypeCompatible(backend.GetAddress(), recordType) {
					if backend.GetASN() == asn {
						matchedIPs = append(matchedIPs, backend.GetAddress())
						explain.selectBackend(record.Fqdn, backend.GetAddress())
						break
					}
				}
			}
			if len(matchedIPs) > 0 {
				explain.addStep("geoip: asn_db matched asn=%s -> %v", asn, matchedIPs)
				return matchedIPs, nil
			}
			explain.addStep("geoip: asn_db no healthy match (asn=%s)", asn)
		}
	}

	// 4. Custom location map (subnet to location string)
	g.LocationMapMutex.Lock()
	if len(g.LocationMap) != len(g.LocationMapIPNet) {
		g.rebuildLocationMapIPNet()
	}
	locationMapIPNet := g.LocationMapIPNet
	g.LocationMapMutex.Unlock()

	if len(locationMapIPNet) > 0 {
		var matchedIPs []string
		var matchedLocation string
		for _, backend := range record.Backends {
			if backend.IsHealthy() && backend.IsEnabled() && isAddressTypeCompatible(backend.GetAddress(), recordType) {
				loc := backend.GetLocation()
				for _, entry := range locationMapIPNet {
					if entry.IPNet.Contains(clientIP) {
						matchedLocation = entry.Location
						if loc == entry.Location {
							matchedIPs = append(matchedIPs, backend.GetAddress())
							explain.selectBackend(record.Fqdn, backend.GetAddress())
							break
						}
						break
					}
				}
			}
		}
		if len(matchedIPs) > 0 {
			explain.addStep("geoip: custom location_map matched location=%s -> %v", matchedLocation, matchedIPs)
			return matchedIPs, nil
		}
		explain.addStep("geoip: custom location_map no healthy match")
	}

	// 5. Fallback: failover (priority order)
	explain.addStep("geoip: falling back to failover")
	return g.pickBackendWithFailover(record, recordType, explain)
}

func isAddressTypeCompatible(ip string, recordType uint16) bool {
	if ip == "" {
		return false
	}
	parsedIP := net.ParseIP(ip)
	if parsedIP == nil {
		if !fqdnRegex.MatchString(ip) {
			return false
		}
		return recordType == dns.TypeA || recordType == dns.TypeAAAA || recordType == dns.TypeCNAME || recordType == dns.TypeSRV
	}
	if recordType == dns.TypeSRV {
		return true
	}
	if recordType == dns.TypeA {
		return parsedIP.To4() != nil
	}
	if recordType == dns.TypeAAAA {
		return parsedIP.To16() != nil && parsedIP.To4() == nil
	}
	return false
}

func (g *GSLB) pickNearestBackendFromSubset(backends []BackendInterface, recordType uint16, clientLatitude, clientLongitude float64) ([]string, bool) {
	clientLatitudeRad := clientLatitude * math.Pi / 180
	clientLongitudeRad := clientLongitude * math.Pi / 180

	var bestAddresses []string
	bestDistance := 0.0
	bestPriority := 0
	found := false

	for _, backend := range backends {
		if !backend.IsHealthy() || !backend.IsEnabled() || !backend.HasGeoCoordinates() {
			continue
		}
		address := backend.GetAddress()
		if !isAddressTypeCompatible(address, recordType) {
			continue
		}

		distance := haversineDistanceRad(clientLatitudeRad, clientLongitudeRad, backend.GetLatitudeRad(), backend.GetLongitudeRad())
		priority := backend.GetPriority()
		if !found {
			bestAddresses = []string{address}
			bestDistance = distance
			bestPriority = priority
			found = true
			continue
		}
		if distance < bestDistance {
			bestAddresses = []string{address}
			bestDistance = distance
			bestPriority = priority
		} else if distance == bestDistance {
			if priority < bestPriority {
				bestAddresses = []string{address}
				bestPriority = priority
			} else if priority == bestPriority {
				bestAddresses = append(bestAddresses, address)
			}
		}
	}
	return bestAddresses, found
}

func (g *GSLB) pickNearestBackendByCoordinates(record *Record, recordType uint16, clientLatitude, clientLongitude float64) ([]string, bool) {
	return g.pickNearestBackendFromSubset(record.Backends, recordType, clientLatitude, clientLongitude)
}

type clientGeoInfo struct {
	City        string
	Subdivision string
	Country     string
	Continent   string
	Latitude    *float64
	Longitude   *float64
}

func (g *GSLB) getClientGeoInfo(clientIP net.IP) (*clientGeoInfo, error) {
	if g.GeoIPCityDB != nil {
		recordCity, err := g.GeoIPCityDB.City(clientIP)
		if err == nil && recordCity != nil {
			info := &clientGeoInfo{
				Continent: recordCity.Continent.Code,
				Country:   strings.ToUpper(recordCity.Country.IsoCode),
			}
			if recordCity.City.Names != nil {
				info.City = recordCity.City.Names["en"]
			}
			if len(recordCity.Subdivisions) > 0 {
				info.Subdivision = strings.ToUpper(recordCity.Subdivisions[0].IsoCode)
			}
			if recordCity.Location.Latitude != 0 || recordCity.Location.Longitude != 0 {
				lat := recordCity.Location.Latitude
				lon := recordCity.Location.Longitude
				info.Latitude = &lat
				info.Longitude = &lon
			}
			return info, nil
		}
	}
	if g.GeoIPCountryDB != nil {
		recordCountry, err := g.GeoIPCountryDB.Country(clientIP)
		if err == nil && recordCountry != nil {
			info := &clientGeoInfo{
				Continent: recordCountry.Continent.Code,
				Country:   strings.ToUpper(recordCountry.Country.IsoCode),
			}
			return info, nil
		}
	}
	return nil, fmt.Errorf("no geoip database or no match")
}

func (g *GSLB) pickBackendWithFailoverFromSubset(backends []BackendInterface, recordType uint16, fqdn string, explains ...*explainTrace) ([]string, error) {
	explain := activeExplain(explains)
	sortedBackends := make([]BackendInterface, len(backends))
	copy(sortedBackends, backends)
	sort.Slice(sortedBackends, func(i, j int) bool {
		return sortedBackends[i].GetPriority() < sortedBackends[j].GetPriority()
	})

	var minPriority int
	var healthyIPs []string
	for _, backend := range sortedBackends {
		if backend.IsHealthy() && backend.IsEnabled() {
			ip := backend.GetAddress()
			if isAddressTypeCompatible(ip, recordType) {
				if len(healthyIPs) == 0 {
					minPriority = backend.GetPriority()
				}
				if backend.GetPriority() == minPriority {
					healthyIPs = append(healthyIPs, ip)
					explain.selectBackend(fqdn, ip)
				} else {
					break // stop at first higher priority
				}
			}
		}
	}

	if len(healthyIPs) == 0 {
		return nil, fmt.Errorf("no healthy backends in subset for type %d", recordType)
	}

	explain.addStep("subset_failover: selected %d healthy backend(s) with priority %d", len(healthyIPs), minPriority)
	return healthyIPs, nil
}

func (g *GSLB) pickBackendWithGeoIPAffinity(record *Record, recordType uint16, clientIP net.IP, explains ...*explainTrace) ([]string, error) {
	explain := activeExplain(explains)
	var candidates []BackendInterface

	// Step 1: Subnet Pinning
	g.LocationMapMutex.Lock()
	if len(g.LocationMap) != len(g.LocationMapIPNet) {
		g.rebuildLocationMapIPNet()
	}
	locationMapIPNet := g.LocationMapIPNet
	g.LocationMapMutex.Unlock()

	var matchedLocation string
	if len(locationMapIPNet) > 0 {
		for _, entry := range locationMapIPNet {
			if entry.IPNet.Contains(clientIP) {
				matchedLocation = entry.Location
				break
			}
		}
	}

	if matchedLocation != "" {
		for _, backend := range record.Backends {
			if backend.IsHealthy() && backend.IsEnabled() && isAddressTypeCompatible(backend.GetAddress(), recordType) {
				if backend.GetLocation() == matchedLocation {
					candidates = append(candidates, backend)
				}
			}
		}
		if len(candidates) > 0 {
			explain.addStep("subnet_pinning: matched location=%s (%d healthy candidate(s))", matchedLocation, len(candidates))
		} else {
			explain.addStep("subnet_pinning: matched location=%s (0 healthy candidates)", matchedLocation)
		}
	} else if len(locationMapIPNet) > 0 {
		explain.addStep("subnet_pinning: no match")
	}

	// Step 2: Geo Hierarchy Narrowing
	var geo *clientGeoInfo
	var geoErr error
	if len(candidates) == 0 {
		geo, geoErr = g.getClientGeoInfo(clientIP)
		if geoErr == nil && geo != nil {
			// City level
			if geo.City != "" {
				for _, backend := range record.Backends {
					if backend.IsHealthy() && backend.IsEnabled() && isAddressTypeCompatible(backend.GetAddress(), recordType) {
						if strings.EqualFold(backend.GetCity(), geo.City) {
							if backend.GetContinent() != "" && backend.GetContinent() != geo.Continent {
								continue
							}
							if backend.GetCountry() != "" && !strings.EqualFold(backend.GetCountry(), geo.Country) {
								continue
							}
							if backend.GetSubdivision() != "" && !strings.EqualFold(backend.GetSubdivision(), geo.Subdivision) {
								continue
							}
							candidates = append(candidates, backend)
						}
					}
				}
				if len(candidates) > 0 {
					explain.addStep("geo_narrowing: matched city=%s (%d healthy candidate(s))", geo.City, len(candidates))
				}
			}

			// Subdivision level
			if len(candidates) == 0 && geo.Subdivision != "" && geo.Country != "" {
				for _, backend := range record.Backends {
					if backend.IsHealthy() && backend.IsEnabled() && isAddressTypeCompatible(backend.GetAddress(), recordType) {
						if strings.EqualFold(backend.GetSubdivision(), geo.Subdivision) && strings.EqualFold(backend.GetCountry(), geo.Country) {
							if backend.GetContinent() != "" && backend.GetContinent() != geo.Continent {
								continue
							}
							candidates = append(candidates, backend)
						}
					}
				}
				if len(candidates) > 0 {
					explain.addStep("geo_narrowing: matched subdivision=%s (%d healthy candidate(s))", geo.Subdivision, len(candidates))
				}
			}

			// Country level
			if len(candidates) == 0 && geo.Country != "" {
				for _, backend := range record.Backends {
					if backend.IsHealthy() && backend.IsEnabled() && isAddressTypeCompatible(backend.GetAddress(), recordType) {
						if strings.EqualFold(backend.GetCountry(), geo.Country) {
							if backend.GetContinent() != "" && backend.GetContinent() != geo.Continent {
								continue
							}
							candidates = append(candidates, backend)
						}
					}
				}
				if len(candidates) > 0 {
					explain.addStep("geo_narrowing: matched country=%s (%d healthy candidate(s))", geo.Country, len(candidates))
				}
			}

			// Continent level
			if len(candidates) == 0 && geo.Continent != "" {
				for _, backend := range record.Backends {
					if backend.IsHealthy() && backend.IsEnabled() && isAddressTypeCompatible(backend.GetAddress(), recordType) {
						if strings.EqualFold(backend.GetContinent(), geo.Continent) {
							candidates = append(candidates, backend)
						}
					}
				}
				if len(candidates) > 0 {
					explain.addStep("geo_narrowing: matched continent=%s (%d healthy candidate(s))", geo.Continent, len(candidates))
				}
			}

			if len(candidates) == 0 {
				explain.addStep("geo_narrowing: no healthy match (city=%s subdivision=%s country=%s continent=%s)", geo.City, geo.Subdivision, geo.Country, geo.Continent)
			}
		}
	}

	// Step 3: Pick from candidate set using coordinate distance
	if len(candidates) > 0 {
		if geo == nil {
			geo, _ = g.getClientGeoInfo(clientIP)
		}
		if geo != nil && geo.Latitude != nil && geo.Longitude != nil {
			if nearestIPs, ok := g.pickNearestBackendFromSubset(candidates, recordType, *geo.Latitude, *geo.Longitude); ok {
				for _, ip := range nearestIPs {
					explain.selectBackend(record.Fqdn, ip)
				}
				explain.addStep("distance_pick: selected nearest in affinity subset -> %v", nearestIPs)
				return nearestIPs, nil
			}
		}
		ips, err := g.pickBackendWithFailoverFromSubset(candidates, recordType, record.Fqdn, explain)
		if err == nil && len(ips) > 0 {
			return ips, nil
		}
	}

	// Step 4: Global Fallback
	if geo == nil {
		geo, _ = g.getClientGeoInfo(clientIP)
	}
	if geo != nil && geo.Latitude != nil && geo.Longitude != nil {
		if nearestIPs, ok := g.pickNearestBackendByCoordinates(record, recordType, *geo.Latitude, *geo.Longitude); ok {
			for _, ip := range nearestIPs {
				explain.selectBackend(record.Fqdn, ip)
			}
			explain.addStep("global_fallback: selected nearest by coordinates -> %v", nearestIPs)
			return nearestIPs, nil
		}
	}

	explain.addStep("global_fallback: falling back to failover")
	return g.pickBackendWithFailover(record, recordType, explain)
}

func haversineDistanceRad(lat1Rad, lon1Rad, lat2Rad, lon2Rad float64) float64 {
	const earthRadiusKm = 6371.0

	deltaLat := lat2Rad - lat1Rad
	deltaLon := lon2Rad - lon1Rad

	a := math.Sin(deltaLat/2)*math.Sin(deltaLat/2) +
		math.Cos(lat1Rad)*math.Cos(lat2Rad)*math.Sin(deltaLon/2)*math.Sin(deltaLon/2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))

	return earthRadiusKm * c
}

// pickBackendWithHash returns one healthy backend consistently based on the client's IP.
func (g *GSLB) pickBackendWithHash(record *Record, recordType uint16, clientIP net.IP, explains ...*explainTrace) ([]string, error) {
	explain := activeExplain(explains)
	if len(clientIP) == 0 {
		explain.addStep("ip-hash: no client IP provided")
		return nil, fmt.Errorf("no client IP provided for hash mode")
	}

	healthyBackends := []BackendInterface{}
	for _, backend := range record.Backends {
		if backend.IsHealthy() {
			ip := backend.GetAddress()
			if isAddressTypeCompatible(ip, recordType) {
				healthyBackends = append(healthyBackends, backend)
			}
		}
	}

	if len(healthyBackends) == 0 {
		explain.addStep("ip-hash: no healthy compatible backends found")
		return nil, fmt.Errorf("no healthy backends in hash mode for type %d", recordType)
	}

	// Sort backends to ensure consistent index mapping even if order in slice changes
	sort.Slice(healthyBackends, func(i, j int) bool {
		return healthyBackends[i].GetAddress() < healthyBackends[j].GetAddress()
	})

	h := fnv.New32a()
	h.Write([]byte(clientIP.String()))
	hashVal := h.Sum32()
	index := int(hashVal) % len(healthyBackends)

	selectedBackend := healthyBackends[index]
	explain.selectBackend(record.Fqdn, selectedBackend.GetAddress())
	explain.addStep("ip-hash: client=%s index=%d/%d selected %s", clientIP.String(), index, len(healthyBackends), selectedBackend.GetAddress())

	return []string{selectedBackend.GetAddress()}, nil
}
