# CLI, API & Device Workflows

Reference for the `scanorama` CLI, REST API endpoints, advanced host filter syntax, and device
identification workflows. For full interactive API documentation, open `/swagger/` on any running
Scanorama instance.

---

## CLI Reference

Most CLI commands (`networks`, `discover`, `scan`, `schedule`, `hosts`, `profiles`) talk to a
running Scanorama server over its REST API and require `SCANORAMA_API_KEY` when authentication is
enabled.

### API Keys

```bash
# Create an API key (prints the secret once)
scanorama apikeys create --name "my-key"
# -> sk_live_abc123...

export SCANORAMA_API_KEY=sk_live_abc123...

scanorama apikeys list
scanorama apikeys revoke <id>
```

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

`scan` submits a scan job to the server and waits for the results.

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

---

## Device Identification & Merging

Scanorama keeps **hosts** (IP addresses seen on a network) separate from **devices** (physical or
logical machines that may change IP over time or hold multiple interfaces).

### Identify a device after discovery

At startup and every minute, Scanorama creates a separate device for each current address with a
meaningful name that has never been assigned. It tries the custom name, mDNS name, SNMP system
name, and hostname in that order. IP-based labels and placeholders such as `unknown` are skipped.
Addresses with unresolved MAC conflicts or ambiguous prefixes wait for review. Detaching a device
or deleting it leaves the address unassigned.

Two addresses named `printer` get separate device IDs. A name alone never merges devices or claims
a MAC. Later name changes leave the device name and ID intact.

The **Devices** page counts unassigned addresses separately. To identify one manually, open it in
**Hosts** and select **Identify device** (requires an account that can edit hosts).

- Create a new device once you have verified its identity, or link the address to an existing
  device. Enter a reason for the decision.
- A MAC address is optional. Multiple addresses can report the same MAC (for example via proxy
  ARP), so verify other evidence before linking them.
- Linking affects only the selected address. Earlier observations keep their original attribution,
  and host notes, tags, and scan exclusions remain on the address.
- A later local discovery can automatically link a new IP to an existing device when its known MAC
  has direct ARP replies on the same network across separate runs (see
  [CONFIGURATION.md](CONFIGURATION.md#when-local-discovery-links-a-new-ip-to-an-existing-device)).
  A missed response alone never ends an assignment.

### Merge duplicate devices

Open either device in **Devices**, select **Merge device**, and choose which ID to keep.

- Review both IDs, the addresses and known MACs that will move, and the resulting settings.
- Resolve any conflicting settings before merging. A shared MAC alone is insufficient evidence, and
  pending MAC comparisons on moving addresses will need a fresh review.
- Enter a reason and confirm the preview. The merge is permanent: the retired device remains
  readable with a link to the kept device, and the kept device displays both histories with earlier
  records attributed to their original device IDs.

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
| **Devices** | `GET/POST /api/v1/devices`, `GET/PUT/DELETE /api/v1/devices/{id}`, device merge preview/confirm |
| **Scans** | `GET/POST /api/v1/scans`, `GET/PUT/DELETE /api/v1/scans/{id}`, `/results`, `POST /start`, `POST /stop` |
| **Discovery** | `GET/POST /api/v1/discovery`, `GET /compare?run_a=&run_b=`, `GET /{id}/diff`, `POST /{id}/start`, `POST /{id}/stop` |
| **Networks** | `GET/POST /api/v1/networks`, `/stats`, `/{id}/enable`, `/{id}/disable`, `/{id}/rename`, `/{id}/discover`, `/{id}/scan`, `/{id}/exclusions` |
| **Exclusions** | `GET/POST /api/v1/exclusions`, `DELETE /api/v1/exclusions/{id}` |
| **Profiles** | `GET/POST /api/v1/profiles`, `GET/PUT/DELETE /api/v1/profiles/{id}`, `POST /api/v1/profiles/{id}/clone` |
| **Schedules** | `GET/POST /api/v1/schedules`, `GET/PUT/DELETE /api/v1/schedules/{id}`, `/enable`, `/disable`, `/next-run` |
| **Auth & Keys** | `GET/POST/DELETE /api/v1/auth/session`, `/auth/oidc/login`, `/auth/oidc/callback`, `/auth/sessions`, `GET/POST/DELETE /api/v1/apikeys` |
| **WebSockets** | `GET /api/v1/ws` (general events), `GET /api/v1/ws/scans` (scan progress), `GET /api/v1/ws/logs` (live logs) |

`/api/v1/discovery/compare` returns `new_hosts`, `gone_hosts`, `changed_hosts`, and
`unchanged_count`. Comparing a run with itself short-circuits to all-unchanged; comparing runs
from different networks returns `422`.

### Example: Submit a Scan and Fetch Results

```bash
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
  `last_seen`, `open_port`, `scan_count`
- **Operators:** `is`, `is_not`, `contains` (text), `gt`, `lt`, `between` (numeric/date)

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
