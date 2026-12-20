# Scanorama

[![CI](https://github.com/anstrom/scanorama/actions/workflows/main.yml/badge.svg)](https://github.com/anstrom/scanorama/actions/workflows/main.yml)
[![Security](https://github.com/anstrom/scanorama/actions/workflows/security.yml/badge.svg)](https://github.com/anstrom/scanorama/actions/workflows/security.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/anstrom/scanorama)](https://goreportcard.com/report/github.com/anstrom/scanorama)
[![codecov](https://codecov.io/gh/anstrom/scanorama/branch/main/graph/badge.svg)](https://codecov.io/gh/anstrom/scanorama)

Scanorama is a self-hosted network scanning and discovery tool. It discovers hosts on your networks, tracks port states, OS fingerprints, MAC vendors, and response times over time, and surfaces everything in a dense operator dashboard. A Go backend handles scanning, scheduling, and persistence; a React frontend provides the UI.

---

## Features

### Discovery & Scanning

- **Network discovery** via nmap — ping sweep, TCP probe, or ARP, with optional OS fingerprinting
- **Port scanning** with five scan modes: connect (TCP), SYN stealth, version detection, aggressive, and comprehensive full-range
- **Scan profiles** — named, reusable configurations for ports, scan type, and options; profiles are cloneable
- **Scheduled jobs** — cron-based scheduling for both discovery and scan jobs, with enable/disable and next-run preview
- **Worker pool** — configurable number of concurrent scan workers; admin panel shows live worker status and queue depth
- **Network exclusions** — per-network or global IP/CIDR exclusion lists respected during all scan and discovery operations

### Host Tracking

- **Persistent host inventory** with full scan history per host
- **Status model** — four states: `up`, `down`, `unknown`, `gone`; state transitions (e.g. up → gone) are recorded with timestamps
- **Response time capture** — min, max, and average RTT per host, measured during discovery and scan probes; slow hosts flagged
- **Scan duration per host** — how long each scan took for each individual host
- **Timeout tracking** — timeouts recorded as distinct events, separate from clean "down" states
- **MAC vendor lookup** — OUI resolution via MAC address during discovery; vendor name (Cisco, Raspberry Pi, Dell, etc.) displayed on the host list and in host detail
- **Hostname management** — inline editing of hostnames from the host detail panel

### Discovery Changelog

- **Diff view** — after every discovery run, see exactly which hosts are new, gone, or changed (status change, new ports, etc.)
- **"Gone" host retention** — hosts that stop responding are marked `gone` with a last-seen timestamp, not deleted
- **History comparison** — compare any two completed discovery runs side by side: what appeared between run A and run B, what disappeared, what changed; edge cases handled (same-run short-circuits, different-network returns a clear error)
- **Discovery notifications** — WebSocket notification fires when a scheduled discovery completes; a clickable toast summarizes new/gone/changed counts and links to the diff view
- **Dashboard widget** — Recent Discovery Changes card shows the diff from the latest completed run

### Advanced Filtering

- **Filter builder UI** on the hosts page with compound AND/OR logic
- **Fields**: status, OS family, vendor, hostname, response time (ms), first seen, last seen, open port, scan count
- **Operators**: is, is not, contains (text), >, <, between (numeric/date)
- **Sub-groups** — one level of nesting for complex expressions like `(status is up AND os_family is Linux) OR open_port is 443`
- **Server-side SQL translation** — filters are translated to parameterised SQL; port-based filtering uses a correlated `EXISTS` subquery against scan results
- **URL persistence** — active filter serialized as base64url in `?filter=` for shareable links
- **Saved presets** — named filter presets stored in localStorage, loaded from a dropdown; up to 20 presets

### Table Power-Ups (all list views)

- **Universal server-side sorting** — every list view (Hosts, Scans, Networks, Schedules, Profiles, Exclusions) supports sortable columns
- **Multi-select** — checkbox column with shift-click range selection and select-all-on-page
- **Bulk delete** — delete multiple hosts in one action with confirmation
- **Bulk scan** — select multiple hosts and launch a scan against the selection in one click
- **Column visibility** — show/hide table columns per user preference (persisted in localStorage)
- **Keyboard navigation** — arrow keys move between rows, Enter opens the detail panel, Space toggles selection, Escape dismisses

### Real-Time & Admin

- **WebSocket streams** — three channels: `GET /api/v1/ws` (general events including discovery), `GET /api/v1/ws/scans` (scan progress), `GET /api/v1/ws/logs` (live log tail)
- **Admin panel** — system health, database status, uptime, build info, worker status table, and a streaming log viewer
- **Prometheus metrics** — scan throughput, error rates, and operational counters exposed at `/metrics`
- **Structured logging** — slog-based, text or JSON format, configurable level

### API

- Full REST API with `X-API-Key` authentication
- Interactive Swagger UI at `/swagger/`
- API key management via CLI or API

---

## Requirements

| Dependency | Version | Notes |
|---|---|---|
| **Go** | 1.27+ | Backend build (exact toolchain pinned in `go.mod`) |
| **PostgreSQL** | 14+ | Persistence |
| **nmap** | 7.0+ | Required at runtime |
| **ieee-data** | any | Optional (`apt install ieee-data`). MAC vendor names come from an IEEE registry snapshot embedded in the binary; the system copy in `/usr/share/ieee-data` (override: `SCANORAMA_IEEE_DATA_DIR`) is used as the primary source only when it is newer, since LTS distros lag. Refresh the embedded snapshot with `make oui IEEE_DATA_DIR=<dir> IEEE_DATA_VERSION=<ver>` |
| **Node.js** | see `.nvmrc` | Builds the embedded web UI |

---

## Quick Start

On a Linux host with nmap and PostgreSQL installed:

```bash
git clone https://github.com/anstrom/scanorama.git
cd scanorama
make dist            # builds the web UI and a binary that embeds it
sudo make install    # systemd service, config in /etc/scanorama, DB bootstrapped
```

The web UI and API are then at `http://127.0.0.1:8080` (Swagger UI at `/swagger/`). The default
config binds to loopback; see [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) for remote access, API keys,
TLS, packages and upgrades.

---

## Development Setup

`make dev` starts everything — it builds the binary, ensures the dev database is running, starts the backend as root (required for nmap SYN scans), and launches the Vite dev server.

```bash
# First-time setup (installs Go tools + npm deps)
make dev-setup

# Start backend + frontend (hot reload on both)
make dev

# Frontend is served at http://localhost:5173 (proxies /api and /ws to :8080)
# Backend API is at http://localhost:8080
```

Other useful targets:

```bash
make test          # All Go tests, including integration (starts the test DB on port 5433)
make test-unit     # Unit tests only (no DB required)
make lint          # golangci-lint
make ci            # Local mirror of CI: fmt, vet, lint, tidy, unit tests, frontend, swagger drift
make docs          # Regenerate the OpenAPI spec and frontend API types
make dev-db-shell  # psql shell to the dev database
make dev-nuke      # Tear down the dev DB and delete all data
```

### Frontend

The frontend is a React 19 + Vite 6 + TypeScript 5 single-page app, styled with Tailwind CSS 4, using TanStack Router and TanStack Query for routing and data fetching.

```bash
cd frontend
npm install
npm run dev      # Dev server at http://localhost:5173
npm test         # Vitest unit tests
npm run build    # Production build to frontend/dist/
```

**Stack:**

| Layer | Library |
|---|---|
| Framework | React 19 |
| Build | Vite 6 |
| Language | TypeScript 5 |
| Styling | Tailwind CSS 4 |
| Routing | TanStack Router 1 |
| Data fetching | TanStack Query 5 |
| Charts | Recharts 3 |
| Icons | Lucide React |
| Validation | Zod 4 |
| Testing | Vitest 4 + Testing Library |

The design direction is dark-first and information-dense — built for people who stare at IP addresses all day.

---

## Frontend Pages

| Route | Page | Description |
|---|---|---|
| `/` | Dashboard | Stat cards (active hosts, networks, scans), 7-day scan activity chart, recent discovery changes widget |
| `/devices` | Devices | Identified devices, current and previous addresses, observations and service history |
| `/hosts` | Hosts | Full host inventory with advanced filter builder, response times, vendor info, bulk ops, detail panel |
| `/scans` | Scans | Scan job list with status, launch new scans, stop/delete, results detail panel |
| `/networks` | Networks | Network CIDR management, enable/disable, per-network discovery and scan triggers |
| `/discovery` | Discovery | Discovery run list, diff view per run, history comparison panel, toast notifications |
| `/schedules` | Schedules | Cron-based scheduled discovery and scan jobs; create/edit/enable/disable |
| `/profiles` | Profiles | Scan profile CRUD; clone existing profiles as a starting point |
| `/exclusions` | Exclusions | Global and per-network IP/CIDR exclusion lists |
| `/admin` | Admin | System health, worker status table, live log viewer |

### Identify a device after discovery

At startup and every minute, Scanorama creates a separate device for each current address
with a meaningful name that has never been assigned. It tries the custom name, mDNS name,
SNMP system name and hostname in that order. IP-based labels and placeholders such as
`unknown` are skipped. Addresses with unresolved MAC conflicts or ambiguous prefixes wait
for review. Detaching a device or deleting it leaves the address unassigned.

Two addresses named `printer` get separate device IDs. A name alone never merges devices
or claims a MAC. Later name changes leave the device name and ID intact.

The Devices page counts unassigned addresses separately. To identify one, open it in
**Hosts** and select **Identify device** with an account that can edit hosts.

Create a device when you have verified its identity, or link the address to an existing device
when you know it belongs to that device. Enter the reason for the decision. A MAC address is
optional. Several addresses can report the same MAC, so check other evidence before linking them.

This action links only the selected address. Earlier observations keep their original attribution.
Host notes, tags and scan exclusions stay on the address. The action does not claim the MAC for
automatic moves or link other addresses. If the address changes during review, reopen its details
and check the latest information.

A later local discovery can link a new IP to an existing device when its known MAC has direct
ARP replies on the same network in separate runs. Shared MACs, competing claims and prior
detachments can prevent the link. A missed response alone never ends an assignment.

### Merge duplicate devices

Open either device in **Devices**, select **Merge device**, and choose which ID to keep.
Check both IDs, the addresses and known MACs that will move, and the resulting settings.
Resolve conflicting settings before merging. A shared MAC alone is insufficient evidence.
Pending MAC comparisons on moving addresses will need a fresh review.

Enter a reason and confirm the preview. The merge is permanent. The retired device stays
readable and links to the device you kept. That device shows both histories, with earlier
records attributed to their original device IDs.

---

## CLI Reference

### API Keys

```bash
# Create an API key
scanorama apikeys create --name "my-key"
# → sk_live_abc123...

export SCANORAMA_API_KEY=sk_live_abc123...

scanorama apikeys list
scanorama apikeys delete <id>
```

### Networks

The `networks` commands talk to the running server over its API, so they need the server up and
`SCANORAMA_API_KEY` set. They do not open the database.

```bash
scanorama networks list [--show-inactive]
scanorama networks add --name office --cidr 192.168.1.0/24 [--method ping|tcp|arp|icmp]
scanorama networks show office
scanorama networks enable office      # also: disable, rename <old> <new>, remove
scanorama networks exclusions add --cidr 192.168.1.9 --network office --reason "printer"
scanorama networks exclusions add --cidr 10.9.9.9 --global
scanorama networks exclusions list [--network office | --global]
scanorama networks exclusions remove <exclusion-id>
scanorama networks stats
```

### Discovery

`discover` starts the job on the server and waits for it, so it needs a
running server and `SCANORAMA_API_KEY`.

```bash
# Discover a CIDR
scanorama discover 192.168.1.0/24

# Save the network and run discovery
scanorama discover 192.168.1.0/24 --add --name "home-lan"

# Discover all configured networks
scanorama discover --configured-networks

# Auto-detect and discover all local interfaces
scanorama discover --all-networks

# Discovery method (default: ping)
scanorama discover 10.0.0.0/24 --method tcp    # tcp probe
scanorama discover 10.0.0.0/24 --method arp    # ARP (local only)

# Discover a configured network by name (uses that network's method)
scanorama discover --network office
```

### Scanning

`scan` submits the scan to the server and waits for the result, so it needs a
running server and `SCANORAMA_API_KEY`.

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
scanorama scan --targets 192.168.1.1 --type connect       # TCP connect (default, no root)
scanorama scan --targets 192.168.1.1 --type syn           # SYN stealth (the server's nmap needs raw-socket rights)
scanorama scan --targets 192.168.1.1 --type aggressive    # OS + version + scripts
scanorama scan --targets 192.168.1.1 --type comprehensive # Full 65535-port range
```

### Scheduling

A scheduled job runs against a registered network, given by name or CIDR.

```bash
scanorama schedule list

# Schedule weekly discovery of the "office" network (every Sunday at 02:00)
scanorama schedule add-discovery "weekly-sweep" "0 2 * * 0" office

# Scan the live hosts of that network every 6 hours
scanorama schedule add-scan "frequent-scan" "0 */6 * * *" --network office --live-hosts

scanorama schedule remove weekly-sweep
```

### Running the Server

```bash
scanorama api              # API server in the foreground
scanorama daemon start     # Daemon with API server, in the foreground
scanorama daemon status    # Check daemon status
scanorama daemon stop      # Stop daemon
```

### Assistant-led host identification (MCP)

`scanorama mcp` serves the inventory to an MCP client such as Claude Desktop or Claude Code over
stdio, so an assistant can read the evidence for a host (names, open ports, banners, HTTP titles,
TLS names, MAC vendor, the OS guess and its accuracy) and help name what the classifier could not.
Scanorama calls no model itself: the client does the reasoning. The command talks to a scanorama
server through the REST API with an API key, like the other CLI commands.

| Flag | Tools |
|------|-------|
| *(none)* | `list_hosts`, `get_host`, `list_unidentified_hosts`, `search_services`, `get_network_summary` (read only) |
| `--allow-writes` | adds `set_device_type`, `set_os`, `set_custom_name`, `add_tags`, `remove_tags`, `set_notes`, `reclassify` |
| `--allow-scans` | adds `start_host_scan`, which sends traffic on the network |

Write tools are annotated as such, so the client asks you before each call, unless you have told
the client to approve a tool automatically: leave the write tools on manual approval. `set_device_type`
and `set_os` require a reason, which is stored with the manual override and shown as
"Set by an assistant: …". Writes refuse to run against a server with `auth_enabled: false`: the
command checks `GET /api/v1/auth/session` before every write.

Host names, OS names and versions, banners, HTTP titles, TLS names, DNS, mDNS and SNMP strings are
chosen by the devices, and anyone on the network can put instructions in them. Tool results put these
values in fields named `untrusted`, with a notice that they are device-supplied, strip control and
invisible formatting characters from them, and the server tells the client never to act on them.
Custom names, notes, tags, groups and override reasons, which users or assistants wrote and which may
repeat device text, come in fields named `user_supplied`. The command does not follow a redirect to
another host, so the API key stays with the server you named. Use an `https` server URL when the
server is not on the same machine.

**Privacy:** when the MCP client uses a hosted model, the inventory you query leaves your network
and goes to the model provider. A client with a local model keeps it on your machine.

Claude Desktop (`claude_desktop_config.json`):

```json
{
  "mcpServers": {
    "scanorama": {
      "command": "/usr/local/bin/scanorama",
      "args": ["mcp", "--server", "https://scanorama.lan"],
      "env": { "SCANORAMA_API_KEY": "sk_live_abc123..." }
    }
  }
}
```

Claude Code:

```bash
claude mcp add scanorama --env SCANORAMA_API_KEY=sk_live_abc123... \
  -- scanorama mcp --server https://scanorama.lan
# Let it change hosts too (each change still asks first):
claude mcp add scanorama-rw --env SCANORAMA_API_KEY=sk_live_abc123... \
  -- scanorama mcp --server https://scanorama.lan --allow-writes
```

Without `--server`, the command uses the API address in the config file.

---

## Configuration

```bash
cp config/environments/config.example.yaml config.yaml
```

```yaml
database:
  host: localhost
  port: 5432
  database: scanorama
  username: scanorama
  password: your_secure_password
  ssl_mode: prefer            # disable | require | verify-ca | verify-full | prefer
  max_open_conns: 25
  max_idle_conns: 5

scanning:
  worker_pool_size: 10
  default_ports: "22,80,443,8080,8443"
  scan_mode: connect  # connect | syn | ack | udp | aggressive | comprehensive
  enable_os_detection: false  # requires root / CAP_NET_RAW
  max_scan_timeout: "10m"
  rate_limit:
    enabled: true
    requests_per_second: 100

api:
  enabled: true
  host: "127.0.0.1"
  port: 8080
  auth_enabled: true
  api_keys:
    - "your-api-key-here"
  enable_cors: true
  cors_origins: ["*"]

daemon:
  pid_file: "/var/run/scanorama.pid"
  work_dir: "/var/lib/scanorama"
  user: ""    # drop privileges to this user after binding (Linux)
  group: ""
  shutdown_timeout: "30s"

logging:
  level: info     # debug | info | warn | error
  format: text    # text | json
  output: stdout
```

### Single sign-on with Microsoft Entra ID

The web UI can sign people in through an OpenID Connect provider instead of an API key. The
first supported provider is Microsoft Entra ID; any provider that issues a role claim in its ID
token works. API keys stay valid for the CLI, scripts and `scanorama mcp`, and the sign-in
dialog keeps its API key field.

Scanorama uses the authorization code flow with PKCE as a confidential client. The ID token is
checked for issuer, audience, nonce, expiry (60 s of clock skew) and an RS256 or ES256
signature. Its role claim maps to one of the three roles, which limit what the session may do:

| Entra app role | Scanorama role | May |
|---|---|---|
| `Scanorama.Admin` | `admin` | everything, including changing settings, webhooks, alert rules, SNMP credentials, logs and sessions |
| `Scanorama.Operator` | `operator` | read; create, run, edit and delete scans, schedules and discovery jobs; trigger smart scans; create and edit scan profiles |
| `Scanorama.Reader` | `readonly` | read |

Reading covers hosts, scans, networks, profiles, schedules, settings and the dashboard. Webhooks
and their delivery logs, alert rules, SNMP credentials, server logs and the session list expose
credentials or other users, so only admins can read them.

A user with none of these roles gets a 403 page. A user with several gets the highest. **The
role is fixed at sign-in:** a promotion, demotion or removal in Entra takes effect at the user's
next sign-in. To apply it sooner, an admin revokes the user's sessions. Sessions last 12 hours,
or 30 days with "Remember on this device".

- `GET /api/v1/auth/sessions` lists live sessions with each OIDC user's `oidc_subject` and
  `preferred_username`.
- `DELETE /api/v1/auth/sessions?subject=<oidc_subject>` ends all of that user's sessions.
- `DELETE /api/v1/auth/sessions/{id}` ends one session.

**Entra setup in the portal** (the deployment repository manages the same registration with
OpenTofu; this is the manual alternative):

1. **Microsoft Entra ID → App registrations → New registration.** Name it `Scanorama`, choose
   *Accounts in this organizational directory only*, and add a **Web** redirect URI:
   `https://<your-host>/api/v1/auth/oidc/callback`.
2. **App roles → Create app role** three times, for *Users/Groups*, with the values
   `Scanorama.Admin`, `Scanorama.Operator` and `Scanorama.Reader`.
3. **Certificates & secrets → New client secret.** Copy the value and store it in a file
   readable only by the scanorama user (mode 600; config validation warns otherwise), e.g.
   `/etc/scanorama/oidc-client-secret`. Note the
   expiry and rotate it before then.
4. **Enterprise applications → Scanorama → Users and groups → Add user/group**, and assign each
   person (or group) one of the app roles. Under **Properties**, set *Assignment required* to
   *Yes* so unassigned users are stopped at Entra.
5. Note the **Application (client) ID** and **Directory (tenant) ID** from the overview page.

Then enable it in the config (it needs `auth_enabled: true`):

```yaml
api:
  auth_enabled: true
  oidc:
    enabled: true
    issuer: "https://login.microsoftonline.com/<tenant-id>/v2.0"   # one tenant; "common" is rejected
    client_id: "<application-client-id>"
    client_secret_file: "/etc/scanorama/oidc-client-secret"       # or client_secret: "..."
    redirect_url: "https://<your-host>/api/v1/auth/oidc/callback"  # exactly as registered
    # Defaults, shown for reference:
    # scopes: ["openid", "profile", "email"]
    # role_claim: "roles"
    # role_map: {Scanorama.Admin: admin, Scanorama.Operator: operator, Scanorama.Reader: readonly}
    # button_label: "Microsoft"                                    # "Sign in with Microsoft"
```

Notes:

- The server fetches the provider's discovery document at startup and retries in the background
  if Entra is unreachable; it never fails to start because of it, and OIDC sign-in
  works once discovery succeeds.
- The state, nonce and PKCE verifier of a sign-in in progress travel in a 10-minute signed
  cookie. Its key is derived from the client secret, so restarts do not break a sign-in in
  progress; rotating the secret does.
- Serve the UI over HTTPS (Entra requires an https redirect URI except for `localhost`) and set
  `trusted_proxies` behind a reverse proxy.
- Turning OIDC off, or changing the issuer, ends existing OIDC sessions.

### Environment Variables

All configuration values can be overridden with environment variables:

| Variable | Config key |
|---|---|
| `SCANORAMA_DB_HOST` | `database.host` |
| `SCANORAMA_DB_PORT` | `database.port` |
| `SCANORAMA_DB_NAME` | `database.database` |
| `SCANORAMA_DB_USER` | `database.username` |
| `SCANORAMA_DB_PASSWORD` | `database.password` |
| `SCANORAMA_DB_SSLMODE` | `database.ssl_mode` |
| `SCANORAMA_API_KEY` | API key for CLI / client authentication |
| `SCANORAMA_LOG_LEVEL` | `logging.level` |
| `SCANORAMA_LOG_FORMAT` | `logging.format` |
| `SCANORAMA_USER` | `daemon.user` |
| `SCANORAMA_GROUP` | `daemon.group` |
| `SCANORAMA_PID_FILE` | `daemon.pid_file` |

---

## API Reference

All endpoints (except `/api/v1/health` and `/api/v1/liveness`) require an `X-API-Key` header.

### System

```
GET  /api/v1/health
GET  /api/v1/liveness
GET  /api/v1/status
GET  /api/v1/version
GET  /api/v1/metrics
GET  /api/v1/admin/status
GET  /api/v1/admin/workers
GET  /api/v1/admin/logs
```

### Hosts

```
GET    /api/v1/hosts                   List hosts (filtering, sorting, pagination, advanced filter)
POST   /api/v1/hosts                   Create host
DELETE /api/v1/hosts                   Bulk delete hosts (body: {"ids": [...]})
GET    /api/v1/hosts/{id}              Get host
PUT    /api/v1/hosts/{id}              Update host
DELETE /api/v1/hosts/{id}              Delete host
GET    /api/v1/hosts/{id}/scans        Get scan history for a host
```

**Host list query parameters:**

| Parameter | Description |
|---|---|
| `page`, `page_size` | Pagination |
| `sort_by`, `sort_order` | Column sort (`asc`/`desc`) |
| `status` | Filter by status (`up`/`down`/`unknown`/`gone`) |
| `os` | Filter by OS family |
| `vendor` | Filter by MAC vendor |
| `search` | Full-text search on IP and hostname |
| `filter` | JSON-encoded advanced filter expression (see below) |

**Advanced filter expression format:**

A filter is a JSON group node with `op` (`AND`/`OR`) and `conditions` — each condition is either a leaf or a nested group (max 3 levels deep, max 20 conditions per group).

```json
{
  "op": "AND",
  "conditions": [
    { "field": "status", "cmp": "is", "value": "up" },
    { "field": "os_family", "cmp": "contains", "value": "Linux" },
    {
      "op": "OR",
      "conditions": [
        { "field": "open_port", "cmp": "is", "value": "22" },
        { "field": "open_port", "cmp": "is", "value": "2222" }
      ]
    }
  ]
}
```

Supported fields: `status`, `os_family`, `vendor`, `hostname`, `response_time_ms`, `first_seen`, `last_seen`, `open_port`, `scan_count`.  
Supported operators: `is`, `is_not`, `contains` (text fields), `gt`, `lt`, `between` (numeric/date fields).

### Scans

```
GET    /api/v1/scans                   List scans (filtering, sorting, pagination)
POST   /api/v1/scans                   Create scan job
GET    /api/v1/scans/{id}              Get scan
PUT    /api/v1/scans/{id}              Update scan
DELETE /api/v1/scans/{id}             Delete scan
GET    /api/v1/scans/{id}/results      Get scan results (per-host port data)
POST   /api/v1/scans/{id}/start        Start a pending scan
POST   /api/v1/scans/{id}/stop         Stop a running scan
```

### Discovery

```
GET    /api/v1/discovery                              List discovery jobs
POST   /api/v1/discovery                              Create discovery job
GET    /api/v1/discovery/compare?run_a={id}&run_b={id} Compare two discovery runs
GET    /api/v1/discovery/{id}                         Get discovery job
GET    /api/v1/discovery/{id}/diff                    Get new/gone/changed hosts for a run
POST   /api/v1/discovery/{id}/start                   Start discovery
POST   /api/v1/discovery/{id}/stop                    Stop discovery
```

The `/compare` endpoint returns a `DiscoveryCompareDiff` object with `new_hosts`, `gone_hosts`, `changed_hosts`, and `unchanged_count`. Comparing a run with itself short-circuits to all-unchanged. Comparing runs from different networks returns `422`.

### Profiles

```
GET    /api/v1/profiles                List scan profiles
POST   /api/v1/profiles                Create profile
GET    /api/v1/profiles/{id}           Get profile
PUT    /api/v1/profiles/{id}           Update profile
DELETE /api/v1/profiles/{id}           Delete profile
POST   /api/v1/profiles/{id}/clone     Clone profile (returns new profile)
```

### Schedules

```
GET    /api/v1/schedules               List scheduled jobs
POST   /api/v1/schedules               Create schedule
GET    /api/v1/schedules/{id}          Get schedule
PUT    /api/v1/schedules/{id}          Update schedule
DELETE /api/v1/schedules/{id}          Delete schedule
POST   /api/v1/schedules/{id}/enable   Enable schedule
POST   /api/v1/schedules/{id}/disable  Disable schedule
GET    /api/v1/schedules/{id}/next-run Next scheduled execution time
```

### Networks

```
GET    /api/v1/networks                         List networks
POST   /api/v1/networks                         Create network
GET    /api/v1/networks/stats                   Aggregated stats across all networks
GET    /api/v1/networks/{id}                    Get network
PUT    /api/v1/networks/{id}                    Update network
DELETE /api/v1/networks/{id}                    Delete network
POST   /api/v1/networks/{id}/enable             Enable network
POST   /api/v1/networks/{id}/disable            Disable network
PUT    /api/v1/networks/{id}/rename             Rename network
POST   /api/v1/networks/{id}/discover           Start a discovery run on this network
GET    /api/v1/networks/{id}/discovery          List discovery jobs for this network
POST   /api/v1/networks/{id}/scan               Start a scan against this network's hosts
GET    /api/v1/networks/{id}/exclusions         List exclusions for this network
POST   /api/v1/networks/{id}/exclusions         Add an exclusion to this network
```

### Exclusions

```
GET    /api/v1/exclusions              List global exclusions
POST   /api/v1/exclusions              Create global exclusion
DELETE /api/v1/exclusions/{id}         Delete exclusion
```

### Web UI sessions

```
GET    /api/v1/auth/session            Session state, signed-in user, OIDC availability
POST   /api/v1/auth/session            Sign in with an API key
DELETE /api/v1/auth/session            Sign out
GET    /api/v1/auth/oidc/login         Start OIDC sign-in (browser redirect)
GET    /api/v1/auth/oidc/callback      OIDC redirect URI
GET    /api/v1/auth/sessions           List sessions (admin)
DELETE /api/v1/auth/sessions?subject=  Revoke all sessions of an OIDC user (admin)
DELETE /api/v1/auth/sessions/{id}      Revoke a session (admin)
```

### API Keys

```
GET    /api/v1/apikeys                 List API keys
POST   /api/v1/apikeys                 Create API key
DELETE /api/v1/apikeys/{id}            Revoke API key
```

### WebSocket

```
GET  /api/v1/ws          General event stream (discovery updates, host changes)
GET  /api/v1/ws/scans    Scan progress stream
GET  /api/v1/ws/logs     Live log tail stream
```

Full interactive documentation at `http://localhost:8080/swagger/`.

### Example: submit a scan and poll for results

```bash
# Create and start a scan
curl -s -X POST http://localhost:8080/api/v1/scans \
  -H "X-API-Key: $SCANORAMA_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "quick-check",
    "targets": ["192.168.1.0/24"],
    "scan_type": "connect",
    "ports": "22,80,443"
  }' | jq .id

# Start it
curl -s -X POST http://localhost:8080/api/v1/scans/<id>/start \
  -H "X-API-Key: $SCANORAMA_API_KEY"

# Poll for status
curl -s http://localhost:8080/api/v1/scans/<id> \
  -H "X-API-Key: $SCANORAMA_API_KEY" | jq .status

# Fetch results
curl -s "http://localhost:8080/api/v1/scans/<id>/results?limit=50" \
  -H "X-API-Key: $SCANORAMA_API_KEY" | jq .
```

### Example: filter hosts with compound conditions

```bash
# Linux hosts that are up and have port 22 open
FILTER=$(printf '{"op":"AND","conditions":[{"field":"status","cmp":"is","value":"up"},{"field":"os_family","cmp":"is","value":"Linux"},{"field":"open_port","cmp":"is","value":"22"}]}')

curl -s "http://localhost:8080/api/v1/hosts?filter=$(python3 -c "import urllib.parse,sys; print(urllib.parse.quote(sys.argv[1]))" "$FILTER")" \
  -H "X-API-Key: $SCANORAMA_API_KEY" | jq '.data | length'
```

---

## Docker

Docker is used for development and testing only. Scanorama itself runs on the host; the Compose
stacks in `docker/` provide the services around it. To deploy scanorama, use the
[Quick Start](#quick-start) install.

| Stack | Service | Port | Notes |
|---|---|---|---|
| `docker-compose.dev.yml` | `postgres` | 5432 | Dev database `scanorama_dev`; matches `config/environments/config.dev.yaml` |
| `docker-compose.dev.yml` | `pgadmin` (profile `tools`) | 5050 | pgAdmin UI |
| `docker-compose.dev.yml` | `nginx-test`, `ssh-test` (profile `targets`) | 8081, 2222 | Scan targets, started with `make dev-targets` |
| `docker-compose.test.yml` | `postgres` | 5433 | Integration-test database on tmpfs; `make test` starts and stops it |

A host PostgreSQL already listening on 5432 (e.g. Homebrew) captures `localhost` connections and
causes `role "scanorama_dev" does not exist`.

Releases also publish `ghcr.io/anstrom/scanorama` images. They run nmap without raw-socket access,
so SYN and OS-detection scans don't work in them, and they are not a supported deployment
([#554](https://github.com/anstrom/scanorama/issues/554)).

---

## Database Migrations

Migrations run automatically on startup. The schema is a sequence of numbered SQL files in
`internal/db/` (`001_initial_schema.sql` onwards), embedded in the binary and applied in order.
Each number may be used once; applied migrations are recorded by name in `schema_migrations`.

---

## Project Structure

```
scanorama/
├── cmd/
│   ├── scanorama/          Entry point
│   └── cli/                Cobra commands (api, daemon, scan, discover, schedule, ...)
├── internal/
│   ├── api/                Server, route registration, handlers/, middleware/
│   ├── services/           Business logic between handlers and repositories
│   ├── db/                 Repositories, models, embedded SQL migrations, filter expressions
│   ├── scanning/           Scan queue and nmap execution
│   ├── discovery/          Host discovery and DNS sweep
│   ├── enrichment/         Banner grabbing, DNS, mDNS, SNMP, fingerprints
│   ├── devicetype/         Rule-based device type classifier
│   ├── scheduler/          Cron-driven scans and discovery
│   ├── profiles/           Scan profile management
│   ├── daemon/             Daemon lifecycle and privilege handling
│   ├── auth/, crypto/      API keys, sessions, AES-GCM secrets
│   ├── frontend/           Serves the web UI embedded in the binary
│   └── config/, dns/, errors/, logging/, metrics/, nmapexec/
├── frontend/src/
│   ├── api/                Type-safe fetch client, generated types, TanStack Query hooks
│   ├── components/         Shared UI components
│   ├── lib/                Utilities (filter expressions, auth, WebSocket)
│   └── routes/             Page components, one file per route
├── config/environments/    Dev, example and full-reference config files
├── deploy/                 systemd unit, install script, production config, package scripts
├── docker/                 Dev and test Docker Compose stacks
├── docs/                   CONFIGURATION.md, DEPLOYMENT.md, swagger/ (generated OpenAPI spec)
└── test/                   End-to-end tests (skipped under -short) and their fixtures
```

---

## Documentation

| Document | Contents |
|---|---|
| [docs/CONFIGURATION.md](docs/CONFIGURATION.md) | Every setting, environment variable and validation rule |
| [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) | Building, systemd service, database setup, hardening, monitoring, upgrades |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Development workflow, commit format, tests and pull requests |
| Swagger UI at `/swagger/` | The API reference, served by a running instance |

---

## License

MIT — see [LICENSE](LICENSE) for details.
The embedded MAC vendor snapshot (`internal/oui/oui.tsv.gz`) is derived from the public
OUI registries (MA-L, MA-M, MA-S, IAB) published by the IEEE Registration Authority,
as packaged by Debian's `ieee-data`.
