# Scanorama Deployment Guide

This guide covers building Scanorama from source, configuring it for your environment, and running it in production.

---

## Prerequisites

### Required

| Dependency | Minimum Version | Notes |
|------------|-----------------|-------|
| **Go** | see `go.mod` | Required to build from source |
| **Node.js** | see `.nvmrc` | Required to build from source (web UI) |
| **nmap** | 7.80+ | Must be installed on the host running the daemon; required for all scans and discovery |
| **PostgreSQL** | 14+ | Primary data store; must be accessible from the host running the daemon |

### Optional

| Dependency | Purpose |
|------------|---------|
| **Prometheus** | Scraping the `/metrics` endpoint |
| **make** | Convenience build targets (not strictly required) |

### Installing nmap

```sh
# Debian / Ubuntu
sudo apt-get install nmap

# RHEL / CentOS / Fedora
sudo dnf install nmap

# macOS (Homebrew)
brew install nmap

# Verify
nmap --version
```

> **Important:** SYN scans (`syn`, `stealth`, `aggressive`, `comprehensive` scan types) require
> nmap to run as root or with `CAP_NET_RAW` and `CAP_NET_ADMIN` Linux capabilities.
> `connect`-type scans do not need elevated privileges.

---

## Building from Source

Building needs **Go** (version from `go.mod`), **Node.js** (version from `.nvmrc`; builds the web UI),
`make` and `git`. The quickest path from a clone to a running service on a Linux host with nmap and
PostgreSQL installed:

```sh
git clone https://github.com/anstrom/scanorama.git
cd scanorama
make dist             # web UI + binary with the UI embedded -> build/scanorama
sudo make install     # deploy/install.sh: user, dirs, unit, config, nmap setcap, DB bootstrap, start
```

Run `make dist` as your normal user and only `make install` as root. To upgrade, pull and repeat:

```sh
git pull && make dist && sudo make install   # install restarts the running service
```

`make build` alone compiles without rebuilding the UI; a binary built from a fresh clone that way
answers browser requests with a "web UI is not built" page. The binary is otherwise self-contained
(migrations and UI are embedded), so `build/scanorama` can also be copied to another host.

---

## Configuration

Scanorama is configured via a YAML file (default: `./config.yaml`). Pass an alternate path with `--config /path/to/config.yaml`.

### Minimal Configuration

```yaml
database:
  host: localhost
  port: 5432
  database: scanorama
  username: scanorama
  password: changeme
  ssl_mode: require

api:
  enabled: true
  host: 127.0.0.1
  port: 8080

logging:
  level: info
  format: text
  output: stdout
```

### Full Configuration Reference

```yaml
# Daemon process settings
daemon:
  pid_file: /var/run/scanorama/scanorama.pid
  work_dir: /var/lib/scanorama
  user: scanorama       # drop privileges to this user after startup (optional)
  group: scanorama      # drop privileges to this group after startup (optional)
  shutdown_timeout: 30s # graceful shutdown window

# PostgreSQL connection
database:
  host: localhost
  port: 5432
  database: scanorama
  username: scanorama
  password: changeme
  ssl_mode: require     # disable | require | verify-ca | verify-full
  max_open_conns: 25
  max_idle_conns: 5
  conn_max_lifetime: 5m
  conn_max_idle_time: 5m

# Scan execution
scanning:
  worker_pool_size: 10
  default_interval: 1h
  max_scan_timeout: 10m
  default_ports: "22,80,443,8080,8443"
  scan_mode: connect  # connect | syn | ack | udp | aggressive | comprehensive
  max_concurrent_targets: 100
  enable_service_detection: false
  enable_os_detection: false
  retry:
    max_retries: 3
    retry_delay: 30s
    backoff_multiplier: 2.0
  rate_limit:
    enabled: false
    requests_per_second: 100
    burst_size: 200

# REST API server
api:
  enabled: true
  host: 127.0.0.1    # bind address; use 0.0.0.0 to listen on all interfaces
  port: 8080
  read_timeout: 10s
  write_timeout: 10s
  idle_timeout: 60s
  max_header_bytes: 1048576  # 1 MB
  auth_enabled: false
  api_keys: []               # static API keys (plain text stored in config)
  enable_cors: true
  cors_origins:
    - "*"
  rate_limit_enabled: true
  rate_limit_requests: 100
  rate_limit_window: 1m
  request_timeout: 30s
  max_request_size: 1048576  # 1 MB
  tls:
    enabled: false
    cert_file: ""
    key_file: ""
    ca_file: ""

# Network discovery
discovery:
  auto_seed: true            # seed networks table from config on startup
  global_exclusions:
    - "10.0.0.1"             # IPs excluded from all discovery runs
  defaults:
    method: ping             # ping | tcp | arp
    timeout: 30s
    schedule: "0 */12 * * *" # cron expression (twice daily)
    ports: "22,80,443,8080,8443,3389,5432,6379"
  networks:
    - name: office-lan
      cidr: 192.168.1.0/24
      method: ping
      schedule: "0 */6 * * *"
      description: "Office LAN"
      enabled: true
      exclusions:
        - "192.168.1.1"      # gateway — skip

# Logging
logging:
  level: info                # debug | info | warn | error
  format: text               # text | json
  output: stdout             # stdout | stderr | /path/to/file.log
  structured: false
  request_logging: true
  rotation:
    enabled: false
    max_size_mb: 100
    max_backups: 5
    max_age_days: 30
    compress: true
```

### File Permissions

The config file must not be readable or writable by others, nor group-writable; Scanorama rejects anything broader than `0640`:

```sh
chmod 640 config.yaml
```

---

## Environment Variables

All configuration values can be set or overridden using environment variables prefixed with `SCANORAMA_`. The environment variables are applied on top of built-in defaults before the config file is parsed.

### Database

| Variable | Default | Description |
|----------|---------|-------------|
| `SCANORAMA_DB_HOST` | `localhost` | PostgreSQL hostname or IP |
| `SCANORAMA_DB_PORT` | `5432` | PostgreSQL port |
| `SCANORAMA_DB_NAME` | _(none)_ | Database name |
| `SCANORAMA_DB_USER` | _(none)_ | Database username |
| `SCANORAMA_DB_PASSWORD` | _(none)_ | Database password |
| `SCANORAMA_DB_SSLMODE` | `disable` | SSL mode (`disable`, `require`, `verify-ca`, `verify-full`) |
| `SCANORAMA_DB_MAX_OPEN_CONNS` | `25` | Maximum open connections in pool |
| `SCANORAMA_DB_MAX_IDLE_CONNS` | `5` | Maximum idle connections in pool |
| `SCANORAMA_DB_CONN_MAX_LIFETIME` | `5m` | Maximum connection lifetime (Go duration) |
| `SCANORAMA_DB_CONN_MAX_IDLE_TIME` | `5m` | Maximum idle connection time (Go duration) |

### Daemon

| Variable | Default | Description |
|----------|---------|-------------|
| `SCANORAMA_PID_FILE` | `/var/run/scanorama.pid` | Path to PID file |
| `SCANORAMA_WORK_DIR` | `/var/lib/scanorama` | Working directory |
| `SCANORAMA_USER` | _(none)_ | User to drop privileges to |
| `SCANORAMA_GROUP` | _(none)_ | Group to drop privileges to |

> Environment variables take the form `SCANORAMA_<SECTION>_<KEY>` in general, but the database
> variables listed above use their own flat namespace. Refer to `internal/config/config.go` for
> the full mapping.

---

## Database Setup

### Local PostgreSQL (recommended) — `scanorama setup`

The package and install script target a local PostgreSQL using **peer
authentication**: the daemon runs as the `scanorama` OS user and connects over
the Unix socket as a `scanorama` database role, so there is no password to store
or rotate. `scanorama setup` creates the role and database idempotently:

```sh
# Run as the postgres superuser so peer auth can create the role and database.
sudo -u postgres scanorama setup
```

The package postinstall (and `deploy/install.sh`) run this for you on a fresh
install. Re-running it is a no-op. The matching config is the default in
`/etc/scanorama/config.yaml`: `host: /var/run/postgresql`, `username: scanorama`,
empty `password`.

### Remote or password-authenticated PostgreSQL

For a remote database, create the role and database manually and use password
auth instead of peer:

```sql
-- Run as a PostgreSQL superuser
CREATE USER scanorama WITH PASSWORD 'changeme';
CREATE DATABASE scanorama OWNER scanorama;
GRANT ALL PRIVILEGES ON DATABASE scanorama TO scanorama;
```

Then set `database.host` to the server address, `database.password` to the role
password, and `database.ssl_mode` to `require` in `/etc/scanorama/config.yaml`.

### Migrations

**Migrations run automatically at startup.** There is no separate migration step. When the daemon (or `scanorama api`) connects to PostgreSQL, it runs all pending SQL migrations in order before accepting requests.

Migrations are embedded in the binary and tracked in the `schema_migrations` table:

| Migration | Contents |
|-----------|----------|
| `001_initial_schema` | Core tables: `hosts`, `scan_jobs`, `port_scans`, `services`, `discovery_jobs`, `scheduled_jobs`, `scan_profiles` |
| `002_performance_improvements` | Indexes and materialized views |
| `003_networks_table` | `networks` table |
| `004_network_exclusions` | `network_exclusions` table |
| `005_fix_scan_types` | Scan type constraint updates |
| `006_api_keys_table` | `api_keys` and `api_key_roles` tables |

If a migration has already been applied (identified by name and SHA-256 checksum), it is skipped. **Do not modify migration files after they have been applied** — the checksum check will detect the change and the startup will fail.

#### Upgrading through migration 070

Back up the database and stop older Scanorama processes that share it before
starting the upgraded server. Migration 070 removes the global IP constraint.
The unique index from 065 still permits only one current host per exact
PostgreSQL `inet` value, including when that host is down. The migration
leaves all host records and history unchanged. It takes an exclusive lock on
`hosts` while checking the index and dropping the constraint.

Older writers using `ON CONFLICT (ip_address)` without `WHERE retired_at IS NULL`
will fail after this upgrade. To roll back to such a version, restore the
pre-upgrade backup with all writers stopped. Restoring that backup discards
later changes. Once two records share an address, PostgreSQL cannot
restore the old constraint without changing or removing records.

#### Reviewing legacy address prefixes after migration 076

PostgreSQL treats `192.0.2.7/24` and `192.0.2.7/32` as distinct values even
though both refer to the same IP. Migration 076 builds a partial index on
current hosts with a shorter prefix. The index build blocks writes to `hosts`
until the migration commits. It leaves all records and device links unchanged.

Open **Devices** and expand the prefix review notice to inspect the affected
addresses. Each IP appears once with links to its current host records and
any linked devices. The notice disappears when no addresses need review.
The read-only endpoint `GET /api/v1/devices/reviews/address-prefixes` also
groups records by IP. To inspect individual records directly, run this query.

```sql
SELECT address, stored_ip, host_id, device_id, current_records
FROM host_address_review
ORDER BY address, stored_ip;
```

Each row shows the IP without its prefix and the original stored value.
A count of one flags a single record that an exact IP lookup would miss.
A higher count means several current records share that IP. Review their
IDs and histories before deciding which device owns it. The view excludes
retired records and updates as records change. It never selects an owner.

While an IP appears in this view, discovery skips reachability changes and
declines new observations for that IP. MAC enrichment also declines new
reports. Previously recorded reports keep their original outcomes on retry.
After retiring a conflicting record, use a fresh discovery run so that
observations from before retirement cannot be attributed to a later owner.

#### Reviewing shared MAC addresses after migration 079

One MAC can answer for several IPs in the same discovery run, for example
when a router uses proxy ARP. To see which reports make a MAC ambiguous, run

```sql
SELECT observed_mac, run_id, address_count
FROM shared_discovery_macs
ORDER BY address_count DESC, observed_mac, run_id;
```

The view counts distinct IPs per MAC and discovery run across accepted
observations and reports held for review. A merged report counts once.
A MAC seen at different IPs in separate runs alone does not appear.
Deleting a job keeps the reports. Deleting a host removes its reports
and can change the result.

While a MAC appears in the view, the database rejects new automatic link
evidence for that MAC across the inventory. Existing links and manual
decisions stay intact. An empty result alone cannot establish ownership.
The migration builds indexes on `host_observations` and
`host_address_candidates`. Writes to these tables can wait until it commits.

#### Device settings after migration 080

Existing device IDs, names and notes stay intact. Devices start with an empty
tag list and no manual device type or operating system. The migration adds
storage only. Existing clients can continue to update names and notes.

A host tag or manual classification may describe one address or interface.
For example, a laptop's wired address might have the tag `office` and its
wireless address the tag `home`. Both tags stay on the addresses where they
were set. The same rule applies when all addresses agree or the device has
only one address. Only an explicit device edit should make a value apply
to the whole device. Scan exclusions and timing labels stay address-specific.

The migration checks constraints while holding a lock on `devices`. Reads
and writes to that table can wait until the migration commits.

#### Looking up device observations after migration 081

Migration 081 indexes retained observations by the device ID recorded at
the time. It leaves unknown IDs empty. Linking an address later has no
effect on earlier sightings. Writes to `host_observations` can wait while
the index builds, so allow time for this step on large inventories.

In `psql`, set `device_id` to the device UUID with `\set device_id <uuid>`,
then run the following query to see its latest sightings across addresses.

```sql
SELECT observed_at, host(observed_ip) AS ip, observed_mac,
       observation_kind, observer_name, run_id, host_id
FROM host_observations
WHERE device_id_at_observation = :'device_id'::uuid
ORDER BY observed_at DESC, run_id DESC, observation_kind, host_id
LIMIT 20;
```

One run can report several addresses for the same device. Each appears
separately. Retiring a host keeps its observations. Deleting a host
removes them, while its assignment history remains available.

---

## Running Scanorama

### Foreground (Development / Testing)

Both commands run the API server, the scan queue and the scheduler in the foreground. `api` is the
plain variant; `daemon start` adds a PID file, configuration reload on SIGHUP and database health
checks, and is what the systemd unit runs:

```sh
./scanorama api --config config.yaml
./scanorama daemon start --config config.yaml
```

### Running in the Background

The daemon always runs in the foreground. To keep it running in the background, run it under
systemd (see below) or another supervisor. For a running daemon:

```sh
# Check status
./scanorama daemon status

# Stop (sends SIGTERM; waits up to 30 s before SIGKILL)
./scanorama daemon stop
```

The daemon writes a PID file (default `/var/run/scanorama.pid`, overridden by `daemon.pid_file` in config or `--pid-file` flag).
`--background` and `daemon.daemonize: true` from earlier releases are no longer supported: the flag is
rejected, and the config key is ignored with a warning on `daemon start`. A setup that relied on the
daemon forking needs changing: a script that expected `daemon start` to return will now block, and a
systemd unit with `Type=forking` must become `Type=simple` (drop `PIDFile=`).

### API Server Only

`scanorama api` runs without the daemon's PID file, reload signals and database health checks. Stop
it with Ctrl-C or SIGTERM:

```sh
./scanorama api [--host 0.0.0.0] [--port 8080]
```

### Installing as a systemd Service (Recommended for Production)

`sudo make install` from a source checkout (see [Building from Source](#building-from-source)) runs
the install script described in Option B. All three install methods below use the same committed unit
([`deploy/scanorama.service`](../deploy/scanorama.service)) and the same production layout. Pick one.

#### Option A — Distribution package (`.deb` / `.rpm`)

Each release publishes Debian and RPM packages that install the binary to `/usr/bin/scanorama`, drop in
the systemd unit and a default `/etc/scanorama/config.yaml`, create the `scanorama` system user, and grant
the nmap binary raw-socket capability. The package depends on `nmap` and PostgreSQL (`postgresql` on
Debian, `postgresql-server` on RHEL) and pulls them in automatically.

```sh
# Debian / Ubuntu
sudo apt-get install ./scanorama_<version>_linux_amd64.deb

# RHEL / Fedora (arm64 packages are also published)
sudo dnf install ./scanorama_<version>_linux_amd64.rpm
```

On Debian/Ubuntu the postinstall bootstraps the database (`scanorama setup`) and
enables and starts the service, so a fresh install comes up working with no
further steps. On RHEL/Fedora the PostgreSQL cluster is not initialized by the
package; run `sudo postgresql-setup --initdb && sudo systemctl enable --now
postgresql`, then `sudo -u postgres scanorama setup` and `sudo systemctl enable
--now scanorama`.

#### Option B — Install script (release tarball or `sudo make install`)

If you installed from the `.tar.gz`, run the bundled installer as root. It is idempotent and performs the
same steps as the package: creates the service user, lays out `/etc/scanorama` and `/var/lib/scanorama`,
installs the binary and unit, installs a default config, sets the nmap capability, and — when a local
PostgreSQL is running — bootstraps the database and starts the service.

```sh
sudo ./deploy/install.sh ./scanorama
```

#### Option C — Manual

Copy the binary to `/usr/bin/scanorama`, install [`deploy/scanorama.service`](../deploy/scanorama.service)
to `/etc/systemd/system/`, and create the `scanorama` user, directories, and nmap capability yourself —
`deploy/install.sh` documents the exact commands.

#### Start it

The package (Option A on Debian/Ubuntu) and the install script (Option B) bootstrap the database and start
the service for you. You only need this for Option C, or after a manual `scanorama setup`:

```sh
sudo systemctl daemon-reload          # only needed for Option C
sudo systemctl enable --now scanorama
sudo systemctl status scanorama
```

The default config uses local peer authentication, so there is no password to set before the first start
(see [Database Setup](#database-setup)). For a remote database, set `database.host`/`password`/`ssl_mode`
in `/etc/scanorama/config.yaml` before starting.

> **Privilege drop:** the unit runs scanorama directly as the `scanorama` user via systemd's
> `User=`/`Group=` directives. Prefer this over the `daemon.user`/`daemon.group` config fields — let
> systemd perform the privilege drop at `exec` time and leave those config fields unset. (The in-process
> drop is being hardened separately; see issue #554.)
>
> SYN/ACK/UDP scans need raw sockets: the package and install script `setcap` the **nmap** binary for you
> (see [nmap Privileges](#nmap-privileges)). The unit also ships a commented `AmbientCapabilities`
> alternative if you prefer to grant the capability to the service instead.

---

## Using the CLI

The `scanorama` binary doubles as a management CLI. All commands accept `--config` to point at a config file and `--verbose` / `-v` for extra output.

```sh
# These commands talk to the running server: they need SCANORAMA_API_KEY

# Ad-hoc scan: runs on the server, the command waits and prints the result
./scanorama scan --targets 192.168.1.10-20 --ports 22,80,443 --type connect

./scanorama hosts --status up
./scanorama hosts ignore 192.168.1.50
./scanorama profiles list
./scanorama networks list
./scanorama networks add --name office --cidr 192.168.1.0/24
./scanorama networks enable office

# Schedule management (also talks to the running server)
./scanorama schedule list
./scanorama schedule add-discovery weekly-sweep "0 2 * * 0" office

# API key management
./scanorama apikeys create --name "ci-system"
./scanorama apikeys list
./scanorama apikeys revoke <id>

# Ad-hoc discovery
./scanorama discover --network 192.168.1.0/24 --method ping
```

---

## Security Considerations

### nmap Privileges

nmap requires root or Linux capabilities for raw-socket scan types:

| Scan type | Requires privilege? |
|-----------|-------------------|
| `connect` | No |
| `syn` | Yes (root or `CAP_NET_RAW`/`CAP_NET_ADMIN`) |
| `stealth` | Yes |
| `aggressive` | Yes |
| `version` | No |
| `comprehensive` | Yes |

Host discovery needs raw sockets too: with them a `ping`, `icmp` or `arp` discovery sends ICMP and ARP
probes and records the MAC address and vendor of hosts on the scanner's own segment. scanorama checks
at runtime whether nmap has `CAP_NET_RAW` (root, ambient capabilities, or the nmap file capability
below) and passes `--privileged` when it does. Without it, discovery runs nmap `--unprivileged`: only
TCP connect probes, no MAC addresses. It logs a warning and marks the discovery job `unprivileged`.
The check runs once per process, so restart scanorama after changing nmap's capabilities.

**Recommended approach:** Run the daemon as a dedicated non-root user (`scanorama`) and grant the
**nmap** binary the capabilities. scanorama never needs elevated privileges itself — it executes `nmap`
as a child process, and only that child requires raw-socket access:

```sh
sudo setcap cap_net_raw,cap_net_admin+eip "$(command -v nmap)"
```

> **Do not** `setcap` the `scanorama` binary. File capabilities on `scanorama` are *not* ambient, so
> they are not inherited by the `nmap` child process — and they are cleared if the daemon switches to
> an unprivileged user. Grant the capability to `nmap` as above, **or** use
> `AmbientCapabilities=CAP_NET_RAW CAP_NET_ADMIN` in the systemd unit (shown above); ambient
> capabilities *are* preserved across `exec` and inherited by the nmap child. Either way the
> `scanorama` process stays unprivileged. Do not run the daemon as root in production.

### API Authentication

By default, `api.auth_enabled` is `false` and the API is unauthenticated. Enable authentication before exposing the API outside localhost:

```yaml
api:
  auth_enabled: true
  api_keys:
    - "sk_yourapikey"
```

API keys can also be managed at runtime via the CLI and are stored in the database as bcrypt hashes. With `auth_enabled` on, the server accepts these database keys as well as the `api_keys` listed in the config. A fresh install has no keys in the database, so create the first one on the host before turning `auth_enabled` on. The key is printed once:

```sh
sudo -u scanorama scanorama --config /etc/scanorama/config.yaml apikeys create --name "admin"
```

Clients must send the key in the `X-API-Key` request header.

> Older installs had an "Initial Admin Key (CHANGE IMMEDIATELY)" seeded by the first migration. Migration 035 deletes it. If it had ever been used, it is deactivated instead and still appears in `scanorama apikeys list --show-inactive`; it can no longer authenticate, but its recorded use means someone held the key, so review what it accessed.

### TLS

For production deployments exposed to untrusted networks, enable TLS:

```yaml
api:
  tls:
    enabled: true
    cert_file: /etc/scanorama/tls/server.crt
    key_file: /etc/scanorama/tls/server.key
```

Alternatively, terminate TLS at a reverse proxy (nginx, Caddy, etc.) and keep Scanorama bound to `127.0.0.1`. Add the
proxy to `api.trusted_proxies` (for example `["127.0.0.1", "::1"]`) so the rate limiter and the logs see each
client's own address instead of the proxy's; see [Trusted Proxies](CONFIGURATION.md#trusted-proxies).

### Database Credentials

Never store database passwords in world-readable files. Use:

- Config file with `chmod 640` owned by the `scanorama` user, or
- Environment variables via a root-owned `EnvironmentFile` in the systemd unit.

### Rate Limiting

The API has built-in per-IP rate limiting (default: 100 requests/minute). Adjust in config:

```yaml
api:
  rate_limit_enabled: true
  rate_limit_requests: 100
  rate_limit_window: 1m
```

### CORS

The default CORS policy allows all origins (`*`). Restrict this in production:

```yaml
api:
  enable_cors: true
  cors_origins:
    - "https://your-frontend.example.com"
```

---

## Monitoring

### Health Endpoints

| Endpoint | Purpose |
|----------|---------|
| `GET /api/v1/liveness` | Liveness probe — returns 200 if the process is alive |
| `GET /api/v1/health` | Readiness probe — checks database connectivity |
| `GET /api/v1/status` | Extended status including uptime, version, component state |
| `GET /api/v1/version` | Build version information |

### Prometheus Metrics

Scanorama exposes Prometheus metrics at `GET /metrics` (also available at `GET /api/v1/metrics`). Add a scrape target to your `prometheus.yml`:

```yaml
scrape_configs:
  - job_name: scanorama
    static_configs:
      - targets: ["localhost:8080"]
    metrics_path: /metrics
```

Key metric families include scan durations, job counts, worker pool utilization, and database query counts.

### Logging

Set `logging.level: debug` to see detailed per-request and per-scan traces. For production, `info` is recommended. Use `logging.format: json` and a log aggregator (Loki, Elasticsearch, etc.) for structured log ingestion.

---

## Troubleshooting

### Daemon fails to start: "database connection failed"

- Verify PostgreSQL is running and reachable from the daemon host.
- Check `SCANORAMA_DB_*` environment variables or `database:` section in config.
- Confirm the database user has `CONNECT` and `CREATE TABLE` privileges (needed for migrations).
- Try connecting manually: `psql -h <host> -U <user> -d <database>`.

### Daemon fails to start: "migration failed"

- A migration SQL file may have been modified after it was applied. The SHA-256 checksum no longer matches. Restore the original file or reset the database.
- Check that the database user has `CREATE TABLE`, `CREATE INDEX`, and `CREATE VIEW` privileges.

### API returns 401 Unauthorized

- `api.auth_enabled` is `true`. Supply the key via `X-API-Key: <key>` header.
- Verify the key is listed in `api.api_keys` in the config, or was created via `scanorama apikeys create` and is active in the database.

### nmap scans fail with "permission denied"

- The scan type requires raw socket access. Either:
  - Switch to `scan_mode: connect` in config, or
  - Grant capabilities to the **nmap** binary: `sudo setcap cap_net_raw,cap_net_admin+eip "$(command -v nmap)"`
    (not the `scanorama` binary — see [nmap Privileges](#nmap-privileges))

### nmap not found

- Ensure nmap is installed and on `$PATH` for the user running the daemon.
- Verify with: `which nmap && nmap --version`

### Config file rejected: "insecure config file permissions"

- The config file is too permissive. Fix with: `chmod 640 config.yaml`

### High memory usage

- Reduce `scanning.worker_pool_size` and `scanning.max_concurrent_targets`.
- For large networks, lower `discovery.defaults.timeout` and reduce the number of concurrent scheduled jobs.

### Daemon does not stop gracefully

The `daemon stop` command sends `SIGTERM` and waits up to 30 seconds. If the daemon does not exit in time, it sends `SIGKILL`. If you need a longer shutdown window, increase `daemon.shutdown_timeout` in config.

---

## Directory Layout (Recommended Production)

```
/etc/scanorama/
  config.yaml          # main configuration (chmod 640, owned by scanorama)
  env                  # optional EnvironmentFile for secrets (chmod 600, owned by root)
  tls/
    server.crt
    server.key

/var/lib/scanorama/    # working directory (daemon.work_dir; systemd StateDirectory)
/run/scanorama/        # PID file directory (systemd RuntimeDirectory)
/var/log/scanorama/    # log files (only if logging.output points here; default is journald)

/usr/bin/scanorama     # binary (package and install.sh location)
```
