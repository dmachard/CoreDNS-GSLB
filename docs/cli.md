# gslbctl CLI

The `gslbctl` command-line tool allows you to interact with the CoreDNS-GSLB.

The CLI can be used:

- as a **standalone binary**
- or **embedded in a Docker image** alongside CoreDNS

## Installation

### Standalone binary

A prebuilt binary is available in the project **GitHub releases**.
Download the appropriate `gslbctl_<version>_<os>_<arch>.tar.gz` archive for your platform, extract it and run it.

### From the Docker image

The CLI is also included in the Docker image that embeds CoreDNS with the GSLB plugin.

You can execute gslbctl directly from the container:

```bash
docker run --rm <image> gslbctl <command> [options]
```

## Usage

```
gslbctl <command> [options]
```

## Commands

- `backends enable [--tags tag1,tag2] [--address addr] [--location loc]`  
  Enable backends by tags, address prefix, or location.
- `backends disable [--tags tag1,tag2] [--address addr] [--location loc]`  
  Disable backends by tags, address prefix, or location.
- `status`  
  Show the current GSLB status (all records and backends).
- `explain <fqdn> [--client-ip ip] [--type A] [--at RFC3339|-15m] [--json]`  
  Simulate DNS routing in dry-run mode and display the decision trace (GeoIP lookup, backend filtering, fallback policy, and final answer). Use `--at` to rewind state transition events to a past timestamp.
- `events [--record fqdn] [--since 1h] [--limit 50] [--json]`  
  Display recent backend health, enable/disable, and config reload transitions.
- `validate <config.yml> [--strict]`  
  Offline validation of a zone configuration file. If `--strict` is enabled, any warnings will cause validation to fail (returning exit code 1).

## Examples

Validate a configuration file:
```bash
gslbctl validate db.app-x.gslb.example.com.yml
```
Example output on success:
```
Validating db.app-x.gslb.example.com.yml...
✓ 7 records parsed
✓ 5 healthcheck profiles loaded

0 errors, 0 warnings — validation succeeded
```

Example output on validation error (non-zero exit code):
```
Validating db.app-x.gslb.example.com.yml...
✓ 7 records parsed
✓ 5 healthcheck profiles loaded

✗ ERROR  duplicate backend address '1.2.3.4' in record 'test.example.com.'

1 error, 3 warnings — validation failed
```

Enable all backends with tag `prod`:
```
gslbctl backends enable --tags prod
```
Enable all backends in location `eu-west-1`:
```
gslbctl backends enable --location eu-west-1
```
Example output (if backends are affected):
```
ZONE                    RECORD                        BACKEND
app-x.gslb.example.com. webapp.app-x.gslb.example.com. 172.16.0.10
app-x.gslb.example.com. webapp.app-x.gslb.example.com. 172.16.0.11
```
Or, if no backends are affected:
```
Backends updated successfully.
```

Disable all backends with tag `test` or `hdd`:
```
gslbctl backends disable --tags test,hdd
```
Disable all backends in location `eu-west-1`:
```
gslbctl backends disable --location eu-west-1
```
Example output (if backends are affected):
```
ZONE                    RECORD                        BACKEND
app-x.gslb.example.com. webapp.app-x.gslb.example.com. 172.16.0.10
```

Explain a routing decision for a client IP:
```bash
gslbctl explain webapp.app-x.gslb.example.com. --client-ip 192.0.2.10 --type A
```
Example output:
```text
Query:    webapp.app-x.gslb.example.com. (A) from 192.0.2.10
Match:    zone=app-x.gslb.example.com. record=webapp.app-x.gslb.example.com. mode=failover

Decision:
  1. failover: selected 1 healthy backend(s) with lowest priority 1

Backends:
  ADDRESS      ENABLED  HEALTHY  PRIORITY  STATUS
  172.16.0.10  true     true     1         selected
  172.16.0.11  true     true     2         not_selected

Result:   NOERROR  TTL=30  ECS=/0  -> [172.16.0.10]
```

Explain what GSLB would have returned 15 minutes ago:
```bash
gslbctl explain webapp.app-x.gslb.example.com. --client-ip 192.0.2.10 --at -15m
```
Example output:
```text
Query:    webapp.app-x.gslb.example.com. (A) from 192.0.2.10
Match:    zone=app-x.gslb.example.com. record=webapp.app-x.gslb.example.com. mode=failover

Decision:
  1. time_machine: rewound 1 state event(s) back to 2026-12-31T12:15:00Z
  2. failover: selected 1 healthy backend(s) with lowest priority 2

Backends:
  ADDRESS      ENABLED  HEALTHY  PRIORITY  STATUS
  172.16.0.10  true     false    1         unhealthy
  172.16.0.11  true     true     2         selected

Result:   NOERROR  TTL=30  ECS=/0  -> [172.16.0.11]
```

List recent state transitions for a record:
```bash
gslbctl events --record webapp.app-x.gslb.example.com. --since 1h
```
Example output:
```text
TIMESTAMP                     TYPE           RECORD                          BACKEND      TRANSITION
2026-12-31T12:20:04Z          health_change  webapp.app-x.gslb.example.com.  172.16.0.10  unhealthy -> healthy
2026-12-31T12:12:31Z          health_change  webapp.app-x.gslb.example.com.  172.16.0.10  healthy -> unhealthy
```