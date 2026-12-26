# CLI & API Reference

Reference for the `scanorama` CLI, REST API endpoints, and advanced host filter syntax. For full
interactive API documentation, open `/swagger/` on any running Scanorama instance.

---

## CLI Reference

Most CLI commands (`networks`, `discover`, `scan`, `schedule`, `hosts`, `profiles`) talk to a
running Scanorama server over its REST API and require `SCANORAMA_API_KEY` when authentication is
enabled. They use the API address in the config file unless `SCANORAMA_SERVER_URL` is set. For an HTTPS
server with a certificate from a private CA, set `SCANORAMA_CA_FILE`; see [TLS](DEPLOYMENT.md#tls).

### Output and logs

A command prints its result on stdout and its log lines, including those `-v` adds, on stderr, so
`-o json` output can be piped. Only the commands that run the server, `api` and `daemon start`, log
to `logging.output`; no other command opens or creates that file. To keep the log of another command,
redirect its stderr.

### API Keys

```bash
# Create an API key (prints the secret once)
scanorama apikeys create --name "my-key"

# Keep the key in a file only you can read
mkdir -p ~/.config/scanorama
touch ~/.config/scanorama/api-key
chmod 600 ~/.config/scanorama/api-key
"${EDITOR:-nano}" ~/.config/scanorama/api-key   # paste the key, save
export SCANORAMA_API_KEY_FILE="$HOME/.config/scanorama/api-key"

scanorama apikeys list
scanorama apikeys revoke <id>   # <id>: full ID, short ID as listed, or unique key prefix
```

`SCANORAMA_API_KEY` and `SCANORAMA_CLI_API_KEY` take precedence over `SCANORAMA_API_KEY_FILE`
when they are set.

### Networks & Exclusions

```bash
scanorama networks list [--show-inactive]
scanorama networks add --name office --cidr 192.168.1.0/24 [--method ping|tcp|arp|icmp|dns]
scanorama networks show office
scanorama networks enable office      # also: disable, rename <old> <new>, remove
scanorama networks exclusions add --cidr 192.168.1.9 --network office --reason "printer"
scanorama networks exclusions add --cidr 10.9.9.9 --global
scanorama networks exclusions list [--network office | --global]
scanorama networks exclusions remove <exclusion-id>
scanorama networks stats
```

### Discovery

`discover` starts a discovery job on the server and waits for it to finish.

```bash
# Discover a CIDR
scanorama discover 192.168.1.0/24

# Save the network and run discovery
scanorama discover 192.168.1.0/24 --add --name "home-lan"

# Discover all configured networks
scanorama discover --configured-networks

# Auto-detect and discover all local interfaces
scanorama discover --all-networks

# Choose discovery method (default: ping; icmp uses the same probe as ping)
scanorama discover 10.0.0.0/24 --method tcp    # TCP probe
scanorama discover 10.0.0.0/24 --method arp    # ARP (local segment only)
scanorama discover 10.0.0.0/24 --method dns    # Reverse DNS sweep

# Discover a registered network by name (uses that network's configured method)
scanorama discover --network office
```

### Scanning

`scan` submits a scan job to the server and waits for the results. One scan job takes up to 100
targets; with more live hosts, `--live-hosts` starts one job per 100 hosts.

```bash
# Scan a specific target
scanorama scan --targets 192.168.1.1

# Scan with explicit ports
scanorama scan --targets "192.168.1.1,192.168.1.10" --ports "22,80,443"

# Scan all known live hosts
scanorama scan --live-hosts

# Filter live hosts by OS family
scanorama scan --live-hosts --os-family windows

# Use a saved scan profile
scanorama scan --targets 192.168.1.1 --profile linux-server

# Scan types
scanorama scan --targets 192.168.1.1 --type connect       # TCP connect (default, no raw sockets)
scanorama scan --targets 192.168.1.1 --type syn           # SYN stealth (requires nmap raw-socket rights)
scanorama scan --targets 192.168.1.1 --type ack           # TCP ACK firewall mapping (requires raw sockets)
scanorama scan --targets 192.168.1.1 --type udp           # UDP port scan (requires raw sockets)
scanorama scan --targets 192.168.1.1 --type aggressive    # OS + version + scripts
scanorama scan --targets 192.168.1.1 --type comprehensive # Full 65535-port range
```

### Scheduling

Scheduled jobs run against a registered network, given by name or CIDR.

```bash
scanorama schedule list

# Weekly discovery of "office" (Sundays at 02:00)
scanorama schedule add-discovery "weekly-sweep" "0 2 * * 0" office

# Scan live hosts of "office" every 6 hours
scanorama schedule add-scan "frequent-scan" "0 */6 * * *" --network office --live-hosts

scanorama schedule remove weekly-sweep
```

### Running the Server

```bash
scanorama api              # API server in the foreground
scanorama daemon start     # Daemon with API server, PID file, SIGHUP reload, and DB health checks
scanorama daemon status    # Check daemon status
scanorama daemon stop      # Stop daemon
```

The daemon commands read `./config.yaml` unless `--config` names another file. `status` and `stop`
find the daemon through the PID file: `--pid-file`, else `daemon.pid_file` from the config. For the
packaged service, use `sudo scanorama daemon status --config /etc/scanorama/config.yaml`. They exit
with status 1 if the config or the PID file cannot be read, and never signal a process that is not a
scanorama daemon.

---

## REST API & WebSockets

All endpoints (except `/api/v1/health`, `/api/v1/liveness`, and `/api/v1/version`) require
authentication via `X-API-Key: <key>` (or a web UI session cookie) when `api.auth_enabled` is
`true`. Browse and test every route interactively at `/swagger/`.

### Core Endpoints

| Area | Endpoints |
|------|-----------|
| **System** | `GET /api/v1/health`, `/liveness`, `/status`, `/version`, `/metrics`, `/admin/status`, `/admin/workers`, `/admin/logs` |
| **Hosts** | `GET/POST/DELETE /api/v1/hosts`, `GET/PUT/DELETE /api/v1/hosts/{id}`, `GET /api/v1/hosts/{id}/scans` |
| **Devices** | `GET/POST /api/v1/devices`, `GET/PUT/DELETE /api/v1/devices/{id}` |
| **Scans** | `GET/POST /api/v1/scans`, `GET/PUT/DELETE /api/v1/scans/{id}`, `/results`, `POST /start`, `POST /stop` |
| **Discovery** | `GET/POST /api/v1/discovery`, `GET /compare?run_a=&run_b=`, `GET /{id}/diff`, `POST /{id}/start`, `POST /{id}/stop` |
| **Networks** | `GET/POST /api/v1/networks`, `/stats`, `/{id}/enable`, `/{id}/disable`, `/{id}/rename`, `/{id}/discover`, `/{id}/scan`, `/{id}/exclusions` |
| **Exclusions** | `GET/POST /api/v1/exclusions`, `DELETE /api/v1/exclusions/{id}` |
| **Profiles** | `GET/POST /api/v1/profiles`, `GET/PUT/DELETE /api/v1/profiles/{id}`, `POST /api/v1/profiles/{id}/clone` |
| **Schedules** | `GET/POST /api/v1/schedules`, `GET/PUT/DELETE /api/v1/schedules/{id}`, `/enable`, `/disable`, `/next-run` |
| **Auth** | `GET/POST/DELETE /api/v1/auth/session`, `/auth/oidc/login`, `/auth/oidc/callback`, `/auth/sessions` |
| **WebSockets** | `GET /api/v1/ws` (general events), `GET /api/v1/ws/scans` (scan progress), `GET /api/v1/ws/logs` (live logs) |

API keys have no REST endpoint. Manage them on the server host with
[`scanorama apikeys`](#api-keys), which uses the database directly.

`/api/v1/discovery/compare` returns `new_hosts`, `gone_hosts`, `changed_hosts`, and
`unchanged_count`. Comparing a run with itself short-circuits to all-unchanged; comparing runs
from different networks returns `422`.

### Example: Submit a Scan and Fetch Results

```bash
# With a key file (see API Keys); skip this line if SCANORAMA_API_KEY is already set
SCANORAMA_API_KEY=$(cat "$SCANORAMA_API_KEY_FILE")

# Create a scan
SCAN_ID=$(curl -s -X POST http://localhost:8080/api/v1/scans \
  -H "X-API-Key: $SCANORAMA_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "quick-check",
    "targets": ["192.168.1.0/24"],
    "scan_type": "connect",
    "ports": "22,80,443"
  }' | jq -r .id)

# Start it
curl -s -X POST "http://localhost:8080/api/v1/scans/$SCAN_ID/start" \
  -H "X-API-Key: $SCANORAMA_API_KEY"

# Poll status and read per-host port results
curl -s "http://localhost:8080/api/v1/scans/$SCAN_ID" \
  -H "X-API-Key: $SCANORAMA_API_KEY" | jq .status

curl -s "http://localhost:8080/api/v1/scans/$SCAN_ID/results?limit=50" \
  -H "X-API-Key: $SCANORAMA_API_KEY" | jq .
```

### Advanced Host Filter Expressions

`GET /api/v1/hosts` accepts standard query parameters (`page`, `page_size`, `sort_by`, `sort_order`,
`status`, `os`, `vendor`, `search`) as well as a JSON-encoded `filter` parameter supporting nested
`AND`/`OR` groups (up to 3 levels deep, 20 conditions per group). In the web UI, active filters
serialize as base64url in `?filter=` for shareable links, and up to 20 named presets can be saved
in `localStorage`.

- **Fields:** `status`, `os_family`, `vendor`, `hostname`, `response_time_ms`, `first_seen`,
  `last_seen`, `open_port`, `scan_count`, `knowledge_score`, and `missing` (`name`, `os`, `device_type` or `mac`)
- **Operators:** `is`, `is_not`, `contains` (text), `gt`, `lt`, `between` (numeric/date)
- **Dates:** a date without a time (`2026-12-20`) means the whole UTC day; an RFC 3339 timestamp is exact

```bash
# Up Linux hosts with SSH open on port 22 or 2222
FILTER='{
  "op": "AND",
  "conditions": [
    { "field": "status", "cmp": "is", "value": "up" },
    { "field": "os_family", "cmp": "is", "value": "Linux" },
    {
      "op": "OR",
      "conditions": [
        { "field": "open_port", "cmp": "is", "value": "22" },
        { "field": "open_port", "cmp": "is", "value": "2222" }
      ]
    }
  ]
}'

curl -s "http://localhost:8080/api/v1/hosts?filter=$(python3 -c 'import urllib.parse,sys; print(urllib.parse.quote(sys.argv[1]))' "$FILTER")" \
  -H "X-API-Key: $SCANORAMA_API_KEY" | jq '.data | length'
```
