# Scanorama

[![CI](https://github.com/anstrom/scanorama/actions/workflows/main.yml/badge.svg)](https://github.com/anstrom/scanorama/actions/workflows/main.yml)
[![Security](https://github.com/anstrom/scanorama/actions/workflows/security.yml/badge.svg)](https://github.com/anstrom/scanorama/actions/workflows/security.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/anstrom/scanorama)](https://goreportcard.com/report/github.com/anstrom/scanorama)
[![codecov](https://codecov.io/gh/anstrom/scanorama/branch/main/graph/badge.svg)](https://codecov.io/gh/anstrom/scanorama)

**Self-hosted network discovery, host inventory, and port scanning in a single binary.**

Scanorama maps your networks with `nmap` on demand or on a schedule, stores every observation in
PostgreSQL, and tracks hosts and services over time: which hosts appeared or disappeared, which IP
addresses belong to the same physical device, what OS and services are running, and which TLS
certificates are about to expire.

It ships as one Go binary with the React web UI and database migrations embedded — built to run
directly on a Linux host alongside PostgreSQL and `nmap`.

![Scanorama home page: every network as a building with one window per address](docs/images/home.png)

---

## How It Works

1. **Register networks** — add your CIDRs (with optional global or per-network IP exclusions) and
   choose a discovery method (`arp`, `ping`/`icmp`, `tcp`, or `dns` reverse lookup).
2. **Discover & track changes** — run discovery on demand or on a cron schedule. Scanorama keeps
   full history, marks missing hosts `gone` instead of deleting them, and lets you diff any two runs.
3. **Inspect & classify hosts** — each host collects MAC vendor, OS fingerprint, response
   times, open ports, service banners, HTTP titles, TLS certificates, DNS, mDNS, and SNMP details.
4. **Scan, automate & integrate** — run ad-hoc scans, reusable scan profiles, or **Smart Scans**
   that fill in missing host information automatically. Stream live progress over WebSockets, send
   webhook alerts, scrape `/metrics` with Prometheus, or query the inventory via CLI, REST API, or
   MCP.

---

## Key Capabilities

### Discovery & Change Tracking
- **Host discovery** via `nmap` (ARP, ICMP/ping, TCP probe, or DNS sweep) with optional OS
  fingerprinting
- **Discovery diffs & run comparison** — inspect new, gone, and changed hosts per run, or compare
  any two historical runs side by side
- **Status lifecycle** — tracks `up`, `down`, `unknown`, and `gone` transitions with timestamps,
  min/avg/max RTT, per-host scan duration, and timeout counts. A host missing from a discovery run
  is marked `gone` at once, or after three runs in a row when nothing in the network answers
- **Exclusions** — global and per-network IP/CIDR exclusion lists respected by every discovery and
  scan job

### Host Inventory
- **Host enrichment** — embedded IEEE OUI vendor lookup, banner grabbing, HTTP titles, TLS
  certificate inspection with expiry warnings, DNS, mDNS, and SNMP interface data
- **[UniFi device identification](docs/PRODUCT_INVENTORY.md#unifi-access-points-and-gateways)** uses a
  scoped unicast reply to recognize access points and suggest the U6-LR model
- **Automatic classification** — rule-based device-type classifier (hypervisor, virtual machine,
  switch, router, NAS, server, camera, printer, IoT, etc.) with confidence scores and manual overrides
- **Product recognition** — see which stored observations identify a product or a shared
  platform. For example, a Linkplay match alone leaves the exact model unresolved. Scanorama
  needs model-specific evidence to identify a WiiM Pro. Product matches leave
  device types and manual overrides unchanged.
- **Filtering & exploration** — compound `AND`/`OR` filter builder (with shareable `?filter=` URLs
  and saved presets), groups, tags, bulk actions, server-side sorting, keyboard navigation, and a
  `Cmd+K` / `Ctrl+K` command palette

![Scanorama Hosts Inventory](docs/images/hosts.png)

### Port Scanning & Automation
- **Six scan types** — `connect` (unprivileged), `syn`, `ack`, `udp`, `aggressive`, and
  `comprehensive`, with optional service/version detection, plus **scan diffs** to see port changes
  between scans
- **Smart Scan** — finds what is missing per host and queues targeted follow-up scans: open ports
  and services first, then the host name and the device, and the OS last. Devices with their own
  firmware, such as printers and speakers, and hosts that reported their OS themselves get no
  automatic OS scan. A check that gave no answer waits seven days before it runs again. A new open port lets
  the service scan run sooner. The Smart Scan button on a host runs every check that applies at once,
  recent or not, and opens a panel with the progress, the results, the reason for each decision and
  what changed. An ordinary scan, or a stage you choose for selected hosts, also runs at once.
  Port and service checks never detect the OS, even if the profile they use does.
  An OS you set or confirm stays known. Smart Scan renews a detection after 21 days of the default
  30-day evidence window. A default schedule
  includes missing or due OS detections even at a high knowledge score. If you set a score
  threshold, the schedule keeps your score and staleness filters.
- **Inventory refresh** — send `POST /api/v1/refresh` with an empty body for all active
  networks or with `{"network_id":"<uuid>"}` for one. The server discovers the networks, then
  runs Smart Scans on eligible hosts, including newly discovered ones. Each stage gets one
  attempt per host, even if it fails or leaves a gap. The refresh waits for existing jobs
  except automatic full TCP scans and timing samples. It counts only its own attempts.
  A rejected submission counts toward both `scans_queued` and `scans_failed`. A host deleted
  after planning is skipped without affecting either count.
  You can close the browser while the refresh runs.
  Use `GET /api/v1/refresh` for progress and `DELETE /api/v1/refresh` to stop queuing work.
  Jobs already submitted finish normally. Starting and stopping require scan permission.
  One refresh can run at a time, with a 24-hour timeout. The server keeps the current or last
  run in memory. Restarting clears that status and does not resume the refresh.
- **Remote scans and discovery** — `scanorama scan --local` and `scanorama discover --local` run
  nmap on the machine they are started on, such as a laptop in a segment the server cannot reach,
  and send the report to the server; a remote discovery brings the segment's MAC addresses
- **Profiles & schedules** — cloneable scan profiles include Linux and Windows presets for
  servers and workstations. A configurable worker pool runs cron-scheduled scans and discovery.

### Operations, Auth & Integrations
- **Real-time UI & admin panel** — live WebSocket streams for events, scan progress, and server
  logs, plus worker pool status and database health
- **Alerts & monitoring** — alert rules, webhook delivery logs, and Prometheus metrics at `/metrics`
- **Authentication & RBAC** — API keys for scripts/CLI plus optional OpenID Connect SSO (tested
  with Microsoft Entra ID) with `admin`, `operator`, and `readonly` roles
- **Multiple interfaces** — embedded web UI, management CLI, OpenAPI/Swagger REST API, and an
  **MCP server** (`scanorama mcp`) for assistant-led host identification

---

## Quick Start

Scanorama runs natively on Linux with **PostgreSQL 15+** and **nmap 7.80+**.

### Install a release package (`.deb` / `.rpm`)

Download the latest `amd64` or `arm64` package from
[GitHub Releases](https://github.com/anstrom/scanorama/releases):

```bash
# Debian / Ubuntu — bootstraps the database and starts the service
sudo apt-get install ./scanorama_<version>_linux_amd64.deb

# RHEL / Fedora
sudo dnf install ./scanorama_<version>_linux_amd64.rpm
sudo postgresql-setup --initdb && sudo systemctl enable --now postgresql
sudo -u postgres scanorama setup
sudo systemctl enable --now scanorama
```

### Or build and install from source

Requires Go (toolchain pinned in `go.mod`), Node.js (`.nvmrc`), `make`, `nmap`, and PostgreSQL:

```bash
git clone https://github.com/anstrom/scanorama.git
cd scanorama
make dist            # builds the web UI and embeds it into build/scanorama
sudo make install    # installs systemd unit, /etc/scanorama, nmap setcap, and DB
```

Open `http://127.0.0.1:8080` for the web UI and `http://127.0.0.1:8080/swagger/` for the API docs.
Database migrations run automatically on startup. For 1.0, pre-release databases
require a [fresh installation](docs/DEPLOYMENT.md#migrations) on PostgreSQL 15 or later.

> **Privileges:** Scanorama itself runs as an unprivileged `scanorama` user. Packages and
> `make install` grant the `nmap` binary `CAP_NET_RAW` and `CAP_NET_ADMIN` for SYN scans, OS
> fingerprinting, and ARP discovery, plus `CAP_NET_BIND_SERVICE` for RPC and IKE service checks. See
> [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) for remote access, TLS, authentication, and upgrades.

---

## Ways to Use Scanorama

**Using a pre-1.0 client?** The API still uses `/api/v1`, but host responses now
carry `identity` in place of `products`. Scripts that parsed the OS columns in
`scanorama hosts` or the device name in `hosts --mdns` should read
`scanorama hosts identity HOST_UUID` as JSON. See the [API, CLI and MCP changes](docs/PRODUCT_INVENTORY.md#pre-10-client-changes)
and [configuration and rule files](docs/DEPLOYMENT.md#pre-10-inventory-settings).

### Web UI

Served directly by the binary at `http://127.0.0.1:8080`:

- **Home** — a map of every address on your networks, the hosts that appeared or went away this week,
  what needs a decision (expiring TLS certificates, failed scans, hosts due for a deeper scan), recent
  scans, and device-type, OS and port breakdowns
- **Hosts** — search and filter the inventory, inspect ports, banners and certificates, and
  review scan history. Open **Products** on a host to review software by version and port,
  inspect evidence, and review or change the device and OS answers. Open **Decision history**
  to undo a saved decision. Select multiple rows and choose **Join** to
  [show several addresses as one device](docs/PRODUCT_INVENTORY.md#one-device-with-several-addresses).
  **Separate** restores the individual rows.
- **Products** — search the [catalog](docs/PRODUCTS.md) for hardware, operating systems
  and software. With authentication enabled, you can also preview [local rules](docs/LOCAL_RULES.md).
- **Scans, Services & Ports** — launch scans, compare scan diffs, browse observed services, and
  look up the built-in port database
- **Networks, Profiles, Groups, Exclusions** — manage networks, discovery runs, schedules,
  profiles, groups, and exclusions
- **Settings** — scanning, discovery, host names, and data retention
- **Admin** — system status, sessions, webhooks, and server logs

### CLI

The same binary doubles as a client against a running server (set `SCANORAMA_API_KEY` when auth is
enabled):

```bash
scanorama networks add --name office --cidr 192.168.1.0/24 --method arp
scanorama discover --network office
scanorama scan --targets 192.168.1.0/24 --ports "22,80,443" --type syn
scanorama schedule add-discovery "nightly" "0 2 * * *" office
```

See [docs/CLI.md](docs/CLI.md) for the full CLI reference, REST API examples, and advanced filter
syntax.

### MCP Server (AI Assistants)

`scanorama mcp` serves your inventory over stdio to MCP clients such as Claude Desktop or Claude
Code so an assistant can review open ports, banners, TLS names, and OUI vendors to help identify
unknown hosts. It starts read-only. Inventory edits (`--allow-writes`), scans (`--allow-scans`)
and private catalog changes (`--allow-catalog-writes`) each have a separate switch.

```bash
claude mcp add scanorama --env SCANORAMA_API_KEY_FILE="$HOME/.config/scanorama/api-key" \
  -- scanorama mcp --server https://scanorama.lan
```

### When you recognize an unknown product

Read `untrusted.identity` in `get_host` for hardware, OS and software by endpoint.
Use `list_catalog_products` and `get_catalog_product` to check the product ID. For one host,
review `list_identity_decisions` and approve a change with `decide_host_identity` (`--allow-writes`).
With authentication enabled, `lookup_local_rules` shows the host identity and matching rules. You can also
preview a reusable rule or a public contribution independently.

- **[Remember it privately](docs/MCP.md#remember-a-product-on-this-installation)** — use the
  revision from `list_local_rules` with `preview_local_rule`. Review the impact, then approve
  the exact preview with `confirm_local_rule`.
  Saving requires `--allow-catalog-writes` when starting `scanorama mcp`, and a server
  that doesn't set `api.allow_catalog_writes: false`. Private rules stay in the
  work directory and out of public exports. No GitHub account is needed.
- **[Contribute a match](docs/PRODUCT_CONTRIBUTIONS.md)** — after you confirm the public kind,
  vendor and product firsthand, `preview_product_contribution` can prepare a YAML definition and
  synthetic test cases for an exact, distinctive HTTP title. MCP reports aggregate impact. To inspect
  individual hosts, run [`scanorama contribution-impact`](docs/PRODUCT_CONTRIBUTIONS.md#inspect-affected-hosts-locally)
  with the saved patch and local database access. The walkthrough explains how to review
  and submit a scoped catalog draft through your GitHub client.

A hosted assistant can receive inventory details even if you never publish a patch.
See [MCP setup and privacy](docs/MCP.md) before connecting a client.

---

## Development

Docker is used for the local development and integration-test PostgreSQL databases only (production
deployments run natively on Linux; published container images lack raw-socket access for SYN/OS
scans — see [#554](https://github.com/anstrom/scanorama/issues/554)).

```bash
make dev-setup   # install Go tools, npm deps, and git hooks
make dev         # start dev Postgres (Docker), Go backend (:8080), and Vite UI (:5173)
make test-unit   # Go unit tests (no DB required)
make test        # full Go test suite including integration tests
make ci          # format, vet, lint, unit tests, frontend checks, swagger drift
```

**Stack:** Go backend (`gorilla/mux`, `sqlx`, PostgreSQL, `slog`, Prometheus) · React 19 + Vite 8 +
TypeScript 6 + Tailwind CSS 4 + TanStack Router & Query + Recharts.

MAC vendor names come from an embedded IEEE OUI registry snapshot, or `/usr/share/ieee-data`
(override with `SCANORAMA_IEEE_DATA_DIR`) when the system copy is newer. Refresh the embedded
snapshot with `make oui IEEE_DATA_DIR=<dir> IEEE_DATA_VERSION=<ver>`.

See [CONTRIBUTING.md](CONTRIBUTING.md) for Docker Compose stacks, frontend scripts, project
structure, commit conventions, and testing rules.

---

## Documentation

| Document | Contents |
|---|---|
| [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) | Packages, building from source, systemd, PostgreSQL setup, `nmap` privileges, TLS, monitoring, upgrades |
| [docs/CONFIGURATION.md](docs/CONFIGURATION.md) | Every config setting, environment variables, OIDC / Microsoft Entra ID SSO, validation, reloading |
| [docs/CLI.md](docs/CLI.md) | CLI commands, REST API & WebSockets, and advanced filter syntax |
| [docs/MCP.md](docs/MCP.md) | MCP server setup for Claude Desktop / Claude Code, flags, tools, and trust boundaries |
| [Supported products](docs/PRODUCTS.md) | Scoped hardware, operating system, and software catalog with aliases, models, and known support dates |
| [Product contributions](docs/PRODUCT_CONTRIBUTIONS.md) | Preview a patch, inspect local impact, and submit or review a contribution |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Local development, Docker dev/test stacks, project structure, commit format, linting, and tests |
| `/swagger/` | Interactive OpenAPI documentation served by any running Scanorama instance |

---

## License

MIT — see [LICENSE](LICENSE) for details. Apple model identifiers and names come from AppleDB under its
[MIT license](internal/productrules/LICENSE.appledb).

The embedded MAC vendor snapshot (`internal/oui/oui.tsv.gz`) is derived from the public OUI
registries (MA-L, MA-M, MA-S, IAB) published by the IEEE Registration Authority, as packaged by
Debian's `ieee-data`.
