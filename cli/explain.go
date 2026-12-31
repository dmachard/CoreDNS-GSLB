package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"text/tabwriter"
)

func runExplainCmd(args []string, api string, cfg Config, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("explain", flag.ContinueOnError)
	fs.SetOutput(stderr)
	clientIP := fs.String("client-ip", "", "Client IP address to simulate")
	recordType := fs.String("type", "A", "DNS record type (A, AAAA, CNAME, SRV, HTTPS, SVCB)")
	at := fs.String("at", "", "Historical timestamp (RFC3339 or relative duration like -15m)")
	asJSON := fs.Bool("json", false, "Output raw JSON response")

	// Allow flags either before or after positional <fqdn> argument.
	var flagArgs []string
	var posArgs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			flagArgs = append(flagArgs, arg)
			if !strings.Contains(arg, "=") && arg != "--json" && arg != "-json" && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		} else {
			posArgs = append(posArgs, arg)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	posArgs = append(posArgs, fs.Args()...)
	if len(posArgs) < 1 {
		fmt.Fprintln(stderr, "Error: missing fqdn argument")
		fmt.Fprintln(stderr, "Usage: gslbctl explain <fqdn> [--client-ip ip] [--type A] [--at RFC3339|-15m] [--json]")
		return 2
	}

	params := url.Values{}
	params.Set("fqdn", posArgs[0])
	if *clientIP != "" {
		params.Set("client_ip", *clientIP)
	}
	if *recordType != "" {
		params.Set("type", *recordType)
	}
	if *at != "" {
		params.Set("at", *at)
	}

	req, err := http.NewRequest("GET", api+"/api/explain?"+params.Encode(), nil)
	if err != nil {
		fmt.Fprintf(stderr, "API error: %v\n", err)
		return 2
	}
	addAuth(req, cfg)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		fmt.Fprintf(stderr, "API error: %v\n", err)
		return 2
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		var errResp struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &errResp) == nil && errResp.Error != "" {
			fmt.Fprintf(stderr, "Error: %s\n", errResp.Error)
		} else {
			fmt.Fprintf(stderr, "API error (%d): %s\n", resp.StatusCode, strings.TrimSpace(string(data)))
		}
		return 1
	}

	if *asJSON {
		var pretty bytes.Buffer
		if json.Indent(&pretty, data, "", "  ") == nil {
			fmt.Fprintln(stdout, pretty.String())
		} else {
			fmt.Fprintln(stdout, string(data))
		}
		return 0
	}

	var res struct {
		Query struct {
			Fqdn     string `json:"fqdn"`
			Type     string `json:"type"`
			ClientIP string `json:"client_ip"`
		} `json:"query"`
		Match struct {
			Zone     string `json:"zone"`
			Record   string `json:"record"`
			Wildcard bool   `json:"wildcard"`
			Mode     string `json:"mode"`
		} `json:"match"`
		Geo *struct {
			CustomLocation string   `json:"custom_location"`
			Continent      string   `json:"continent"`
			Country        string   `json:"country"`
			Subdivision    string   `json:"subdivision"`
			City           string   `json:"city"`
			ASN            string   `json:"asn"`
			Latitude       *float64 `json:"latitude"`
			Longitude      *float64 `json:"longitude"`
		} `json:"geo"`
		Steps    []string `json:"steps"`
		Backends []struct {
			Address  string `json:"address"`
			Enabled  bool   `json:"enabled"`
			Healthy  bool   `json:"healthy"`
			Priority int    `json:"priority"`
			Selected bool   `json:"selected"`
			Reason   string `json:"reason"`
		} `json:"backends"`
		Fallback struct {
			Triggered bool   `json:"triggered"`
			Policy    string `json:"policy"`
		} `json:"fallback"`
		Result struct {
			Rcode    string   `json:"rcode"`
			Answers  []string `json:"answers"`
			TTL      int      `json:"ttl"`
			ECSScope uint8    `json:"ecs_scope"`
		} `json:"result"`
	}

	if err := json.Unmarshal(data, &res); err != nil {
		fmt.Fprintln(stdout, string(data))
		return 0
	}

	fmt.Fprintf(stdout, "Query:    %s (%s) from %s\n", res.Query.Fqdn, res.Query.Type, res.Query.ClientIP)
	wildcardTag := ""
	if res.Match.Wildcard {
		wildcardTag = " (wildcard)"
	}
	fmt.Fprintf(stdout, "Match:    zone=%s record=%s%s mode=%s\n", res.Match.Zone, res.Match.Record, wildcardTag, res.Match.Mode)
	if res.Geo != nil {
		var parts []string
		if res.Geo.CustomLocation != "" {
			parts = append(parts, "location="+res.Geo.CustomLocation)
		}
		if res.Geo.Country != "" {
			parts = append(parts, "country="+res.Geo.Country)
		}
		if res.Geo.Subdivision != "" {
			parts = append(parts, "subdivision="+res.Geo.Subdivision)
		}
		if res.Geo.City != "" {
			parts = append(parts, "city="+res.Geo.City)
		}
		if res.Geo.Continent != "" {
			parts = append(parts, "continent="+res.Geo.Continent)
		}
		if res.Geo.ASN != "" {
			parts = append(parts, "asn="+res.Geo.ASN)
		}
		if res.Geo.Latitude != nil && res.Geo.Longitude != nil {
			parts = append(parts, fmt.Sprintf("coords=%.4f,%.4f", *res.Geo.Latitude, *res.Geo.Longitude))
		}
		if len(parts) > 0 {
			fmt.Fprintf(stdout, "GeoIP:    %s\n", strings.Join(parts, " "))
		}
	}

	if len(res.Steps) > 0 {
		fmt.Fprintln(stdout, "\nDecision:")
		for i, step := range res.Steps {
			fmt.Fprintf(stdout, "  %d. %s\n", i+1, step)
		}
	}

	if len(res.Backends) > 0 {
		fmt.Fprintln(stdout, "\nBackends:")
		w := tabwriter.NewWriter(stdout, 2, 4, 2, ' ', 0)
		fmt.Fprintln(w, "  ADDRESS\tENABLED\tHEALTHY\tPRIORITY\tSTATUS")
		for _, b := range res.Backends {
			fmt.Fprintf(w, "  %s\t%v\t%v\t%d\t%s\n", b.Address, b.Enabled, b.Healthy, b.Priority, b.Reason)
		}
		w.Flush()
	}

	fmt.Fprintf(stdout, "\nResult:   %s  TTL=%d  ECS=/%d  -> %v\n", res.Result.Rcode, res.Result.TTL, res.Result.ECSScope, res.Result.Answers)
	return 0
}

func runEventsCmd(args []string, api string, cfg Config, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("events", flag.ContinueOnError)
	fs.SetOutput(stderr)
	record := fs.String("record", "", "Filter by record FQDN")
	since := fs.String("since", "", "Filter events since timestamp (RFC3339 or duration like 1h)")
	limit := fs.Int("limit", 50, "Maximum number of events to display")
	asJSON := fs.Bool("json", false, "Output raw JSON response")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	params := url.Values{}
	if *record != "" {
		params.Set("record", *record)
	}
	if *since != "" {
		params.Set("since", *since)
	}
	if *limit > 0 {
		params.Set("limit", fmt.Sprint(*limit))
	}

	endpoint := api + "/api/events"
	if encoded := params.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		fmt.Fprintf(stderr, "API error: %v\n", err)
		return 2
	}
	addAuth(req, cfg)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		fmt.Fprintf(stderr, "API error: %v\n", err)
		return 2
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		var errResp struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &errResp) == nil && errResp.Error != "" {
			fmt.Fprintf(stderr, "Error: %s\n", errResp.Error)
		} else {
			fmt.Fprintf(stderr, "API error (%d): %s\n", resp.StatusCode, strings.TrimSpace(string(data)))
		}
		return 1
	}

	if *asJSON {
		var pretty bytes.Buffer
		if json.Indent(&pretty, data, "", "  ") == nil {
			fmt.Fprintln(stdout, pretty.String())
		} else {
			fmt.Fprintln(stdout, string(data))
		}
		return 0
	}

	var out struct {
		Count  int `json:"count"`
		Events []struct {
			Timestamp string `json:"timestamp"`
			Type      string `json:"type"`
			Record    string `json:"record"`
			Backend   string `json:"backend"`
			From      string `json:"from"`
			To        string `json:"to"`
		} `json:"events"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		fmt.Fprintln(stdout, string(data))
		return 0
	}

	if len(out.Events) == 0 {
		fmt.Fprintln(stdout, "No state transition events recorded.")
		return 0
	}

	w := tabwriter.NewWriter(stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, "TIMESTAMP\tTYPE\tRECORD\tBACKEND\tTRANSITION")
	for _, ev := range out.Events {
		transition := ""
		if ev.From != "" || ev.To != "" {
			transition = fmt.Sprintf("%s -> %s", ev.From, ev.To)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", ev.Timestamp, ev.Type, ev.Record, ev.Backend, transition)
	}
	w.Flush()
	return 0
}
