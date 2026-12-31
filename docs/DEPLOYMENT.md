# Scanorama Deployment Guide

This guide covers building Scanorama from source, configuring it for your environment, and running it in production.

---

## Prerequisites

### Required

| Dependency | Minimum Version | Notes |
|------------|-----------------|-------|
| **Go** | see `go.mod` | Required to build from source |
| **Node.js** | see `.nvmrc` | Required to build from source (web UI) |
| **nmap** | 7.80+ (7.95+ recommended) | Must be installed on the host running the daemon; required for all scans and discovery |
| **PostgreSQL** | 15+ | Primary data store; must be accessible from the host running the daemon |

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
> `connect`-type scans do not need elevated privileges. Some service checks also use
> `CAP_NET_BIND_SERVICE` to bind source ports below 1024.

### Getting a current nmap

nmap names services and operating systems by matching replies against two databases that ship
with the binary, `nmap-service-probes` and `nmap-os-db`. An older nmap means older fingerprints,
and more hosts that come back unidentified or misidentified.

Debian and Ubuntu LTS releases freeze nmap for their whole support life. Ubuntu 24.04, for
example, ships `7.94SVN`, a snapshot from August 2023. `nmap --version` shows the version, and the
package version (`apt-cache policy nmap`) shows the snapshot date.

Scanorama logs the nmap path and version at startup and shows them on the admin status page. It
warns when the version is older than `scanning.nmap_min_version` (7.95 unless configured) but
still runs it. Each scan records the nmap version that ran it, shown in the scan's details.

nmap publishes no `.deb` packages. To get a current release on Debian or Ubuntu, build it from
the source tarball on [nmap.org/download](https://nmap.org/download):

```sh
sudo apt-get install build-essential libssl-dev
curl -LO https://nmap.org/dist/nmap-<version>.tar.bz2   # check the signature as nmap.org describes
tar xjf nmap-<version>.tar.bz2 && cd nmap-<version>
./configure --without-zenmap --without-ndiff
make && sudo make install                               # installs /usr/local/bin/nmap
```

nmap builds its bundled copies of libpcap, libpcre, liblua and libdnet when the system has none.
Then make sure the service finds the new binary and that it has the required capabilities.

- `/usr/local/bin` comes before `/usr/bin` in systemd's default `PATH`, so the new nmap wins. You
  can also remove the distro package (`sudo apt-get remove nmap`).
- File capabilities belong to a binary, so grant them to the new one:
  `sudo setcap cap_net_raw,cap_net_admin,cap_net_bind_service+eip /usr/local/bin/nmap` (see
  [nmap Privileges](#nmap-privileges)).
- Restart scanorama. The startup log line `Using nmap` shows the path and version it found.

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

### Pre-1.0 inventory settings

- Remove `api.lifecycle.reporting_interval`. Support checks run at startup and
  hourly. There is no replacement interval setting. Use [lifecycle settings](CONFIGURATION.md#product-lifecycle)
  to control evidence age, schedule age and optional online refresh.
- Move `catalog.json` out of `products.d` under the daemon work directory
  and out of `/etc/scanorama/products.d` if present. Keep a backup.
  Scanorama leaves these files untouched and
  ignores their contents. Recreate private rules through preview and confirmation,
  or write administrator rules in format 2 in `rules.json`.
  [Old rule fields and replacements](LOCAL_RULES.md#files-of-the-previous-format)
  and [client changes](PRODUCT_INVENTORY.md#pre-10-client-changes) cover both workflows.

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
  shutdown_timeout: 30s # limit for finishing open requests on shutdown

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
  scan_mode: connect  # connect | syn | ack | udp | aggressive | comprehensive
  max_concurrent_targets: 100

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
  rate_limit_requests: 300
  rate_limit_window: 1m
  max_request_size: 10485760  # 10 MB
  tls:
    enabled: false
    cert_file: ""
    key_file: ""

# Network discovery
discovery:
  auto_seed: true            # register the networks below on startup
  global_exclusions:
    - "10.0.0.1"             # IPs and CIDRs no discovery or scan probes
  defaults:
    method: ping             # ping | tcp | arp
  networks:
    - name: office-lan
      cidr: 192.168.1.0/24
      method: ping
      description: "Office LAN"
      enabled: true
      exclusions:
        - "192.168.1.1"      # gateway — skip

# Logging
logging:
  level: info                # debug | info | warn | error
  format: text               # text | json
  output: stdout             # stdout | stderr | /path/to/file.log
```

### File Permissions

The config file must not be readable or writable by others, nor group-writable; Scanorama rejects anything broader than `0640`:

```sh
chmod 640 config.yaml
```

---

## Environment Variables

Settings can be given as environment variables named `SCANORAMA_<SECTION>_<KEY>`, for example `SCANORAMA_API_PORT` for `api.port`. They replace the built-in defaults, and a value in the config file wins over them: remove the key from the file to use the variable. An empty string or list in the file counts as not set, except for `api.trusted_proxies`. See [CONFIGURATION.md](CONFIGURATION.md#environment-variables) for the details. The database and some daemon variables have shorter names:

### Database

| Variable | Default | Description |
|----------|---------|-------------|
| `SCANORAMA_DB_HOST` | `localhost` | PostgreSQL hostname or IP |
| `SCANORAMA_DB_PORT` | `5432` | PostgreSQL port |
| `SCANORAMA_DB_NAME` | _(none)_ | Database name |
| `SCANORAMA_DB_USER` | _(none)_ | Database username |
| `SCANORAMA_DB_PASSWORD` | _(none)_ | Database password |
| `SCANORAMA_DB_PASSWORD_FILE` | _(none)_ | File holding the database password, see [Password from a file](#password-from-a-file) |
| `SCANORAMA_DB_SSLMODE` | `disable` | SSL mode (`disable`, `require`, `verify-ca`, `verify-full`) |
| `SCANORAMA_DB_MAX_OPEN_CONNS` | `25` | Maximum open connections in pool |
| `SCANORAMA_DB_MAX_IDLE_CONNS` | `5` | Maximum idle connections in pool |
| `SCANORAMA_DB_CONN_MAX_LIFETIME` | `5m` | Maximum connection lifetime (Go duration) |
| `SCANORAMA_DB_CONN_MAX_IDLE_TIME` | `5m` | Maximum idle connection time (Go duration) |

#### Password from a file

`SCANORAMA_DB_PASSWORD_FILE` keeps the password out of the process environment and the config file. The server reads
the file when it loads its configuration and drops trailing whitespace, including the final newline.

- Set either `SCANORAMA_DB_PASSWORD` or `SCANORAMA_DB_PASSWORD_FILE`. With both set, loading fails.
- A non-empty `database.password` in the config file wins over either variable and a warning is logged. Remove the key,
  or leave it `""`, to use the file.
- A missing, unreadable or empty file fails the load, even when the config file has a password.

With systemd, `LoadCredential=` hands the service a private copy of a root-owned file (systemd 247 or later). Create
the source file, readable by root only:

```sh
sudo sh -c 'umask 077 && set -C && : > /etc/scanorama/db-password'
sudoedit /etc/scanorama/db-password   # the password, nothing else
```

Run `sudo systemctl edit scanorama` and add:

```ini
[Service]
LoadCredential=db-password:/etc/scanorama/db-password
Environment=SCANORAMA_DB_PASSWORD_FILE=%d/db-password
```

`%d` is the unit's credentials directory. If your systemd does not know it, use
`/run/credentials/scanorama.service/db-password`. Then restart with `sudo systemctl restart scanorama`.

Only the service gets this variable. A `scanorama` command that you run yourself and that connects to the database,
such as `scanorama apikeys`, needs a password variable of its own. The source file is readable by root only, so run
such a command as root:

```sh
sudo env SCANORAMA_DB_PASSWORD_FILE=/etc/scanorama/db-password \
  scanorama --config /etc/scanorama/config.yaml apikeys create --name "admin"
```

### Daemon

| Variable | Default | Description |
|----------|---------|-------------|
| `SCANORAMA_PID_FILE` | `/var/run/scanorama.pid` | Path to PID file |
| `SCANORAMA_WORK_DIR` | `/var/lib/scanorama` | Working directory |
| `SCANORAMA_USER` | _(none)_ | User to drop privileges to |
| `SCANORAMA_GROUP` | _(none)_ | Group to drop privileges to |

### Client Commands

Set `SCANORAMA_SERVER_URL` to choose the server for client commands and `SCANORAMA_CA_FILE` to specify a trusted CA. See [TLS](#tls).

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

The package postinstall (and `deploy/install.sh`) attempt this on a fresh
install when PostgreSQL is running. Setup checks the server version before
creating anything and is safe to rerun. The matching config is the default in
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

#### Fresh installation

Use a dedicated empty database owned by the Scanorama role on **PostgreSQL 15
or later** (startup refuses older servers before changing anything). Make the
`uuid-ossp` and `btree_gist` extensions available on the server so the baseline
migration can run (migration `015` removes all runtime dependencies on both
extensions and drops them when permissions allow). A database that contains
only extension-owned objects counts as empty.

After [database setup](#database-setup), start the service or run `scanorama api`.
The first start installs the schema and built-in defaults and records
`001_baseline` in `schema_migrations` in one transaction. No API key is seeded.
Subsequent starts check the PostgreSQL version, migration names, checksums and
migration-owned relations before applying pending migrations in order.
Administrator-added extensions, views or tables do not block startup.

#### Breaking change for pre-release installations

There is no in-place upgrade from the pre-release history (through migration
106). Stop the old service before replacing the package or binary.
Scanorama refuses to start against a pre-release database, leaving the old
database unchanged so it can be kept for the old binary. Create a new empty
database owned by the Scanorama role — for example,
`sudo -u postgres createdb -O scanorama scanorama_v1` — and set
`database.database` (or `SCANORAMA_DB_NAME`) to `scanorama_v1` before starting
the service. Running `scanorama setup` again does not empty an existing
database.

Recreate the inventory, access keys, private rules and operator decisions.
Scanorama does not convert them. Never copy migration rows or restore
pre-release tables into the new database.

#### Upgrades after 1.0

Stop the old service before installing the new release, then start the service
and check its logs. Each pending migration commits with its history record. If
an upgrade fails, preserve the database and diagnose the failure before
retrying. An older binary refuses to start against a database migrated by a
newer release, leaving it unchanged. See
[Database changes](../CONTRIBUTING.md#database-changes) for authors.

The installer and both package formats reapply nmap's file capabilities on upgrade
when `setcap` and `nmap` are available. If your systemd unit or a drop-in sets a custom
`CapabilityBoundingSet`, include `CAP_NET_BIND_SERVICE` alongside `CAP_NET_RAW` and
`CAP_NET_ADMIN`. Otherwise Linux can refuse to start nmap with the new file capabilities.
When systemd reports that the unit excludes `CAP_NET_BIND_SERVICE`, the installer keeps the
previous two capabilities and prints a warning. Scans continue with the same limitations.

After changing the unit, run `sudo systemctl daemon-reload`. To apply the new capability
after that change, a manual upgrade, or an nmap replacement, run the following command
before restarting Scanorama.

```sh
sudo setcap cap_net_raw,cap_net_admin,cap_net_bind_service+eip "$(command -v nmap)"
```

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

# Stop (sends SIGTERM; SIGKILL 5 s after daemon.shutdown_timeout, at least 35 s)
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
the nmap binary access to raw sockets and low source ports. Scanorama requires
PostgreSQL 15 or later.

**Distro PostgreSQL.** Debian 12+ and Ubuntu 24.04+ ship supported versions.
Ubuntu 22.04 ships PostgreSQL 14. Use PGDG or a remote server on that release.
RHEL-family 9 defaults to PostgreSQL 13. Select the 15 stream on a fresh host.

```sh
# Debian 12+ / Ubuntu 24.04+
sudo apt-get install ./scanorama_<version>_linux_amd64.deb

# Rocky Linux 9 / AlmaLinux 9 / RHEL 9 only
sudo dnf module enable postgresql:15

# RHEL family 9 or 10 / Fedora (arm64 packages are also published)
sudo dnf install ./scanorama_<version>_linux_amd64.rpm
```

On a fresh Debian or Ubuntu host with a supported distro PostgreSQL, the
single install command installs PostgreSQL, creates the Scanorama database, and
enables and starts Scanorama. The RPM recommends the distro PostgreSQL packages
and needs the initialization steps below for a new cluster.

**PGDG PostgreSQL.** Configure the [APT repository](https://www.postgresql.org/download/linux/debian/)
or the [RPM repository](https://www.postgresql.org/download/linux/redhat/) for your distro.
For example, to use PostgreSQL 17:

```sh
# Debian / Ubuntu (the package normally creates the main cluster)
sudo apt-get install postgresql-17 postgresql-client
sudo systemctl enable --now postgresql@17-main
sudo apt-get install ./scanorama_<version>_linux_amd64.deb

# RHEL-family 9 only, on a fresh host with the PGDG repo configured
sudo dnf module disable postgresql
# RHEL family using PGDG
sudo dnf install postgresql17-server postgresql17-contrib
sudo /usr/pgsql-17/bin/postgresql-17-setup initdb   # new cluster only
sudo systemctl enable --now postgresql-17
sudo dnf --setopt=install_weak_deps=False install ./scanorama_<version>_linux_amd64.rpm
```

For PGDG RPMs, add `After=postgresql-17.service` under `[Unit]` in
`sudo systemctl edit scanorama` so Scanorama starts after PostgreSQL on boot.
Local setup expects peer authentication on the Unix socket at
`/var/run/postgresql`. If PostgreSQL uses a different socket, pass
`--host /path/to/socket` to `scanorama setup` and set `database.host` to that
directory in `/etc/scanorama/config.yaml`.

**Finish local setup.** For a new distro PostgreSQL cluster on RHEL/Fedora,
initialize and start it:

```sh
sudo postgresql-setup --initdb
sudo systemctl enable --now postgresql
```

If the package installs but Scanorama is stopped, make sure PostgreSQL is
running with local peer authentication. Run `sudo systemctl start postgresql`
for distro PostgreSQL or use the versioned service above for PGDG. Then run:

```sh
sudo -u postgres scanorama setup
sudo systemctl enable --now scanorama
sudo systemctl status scanorama
```

**Remote PostgreSQL.** On Debian/Ubuntu, install the `postgresql-client`
metapackage before installing Scanorama to satisfy the package dependency. On RHEL/Fedora,
use the Scanorama install command with `--setopt=install_weak_deps=False`.
Create the database and set the connection details as described in
[Remote or password-authenticated PostgreSQL](#remote-or-password-authenticated-postgresql).
Then run `sudo systemctl enable --now scanorama` and `sudo systemctl status scanorama`.

Use `sudo apt-get remove scanorama` or `sudo dnf remove --noautoremove scanorama` to stop and
uninstall the service. Both keep the database, the service account,
`/var/lib/scanorama`, and `/etc/scanorama/env`. A Debian removal keeps
`/etc/scanorama/config.yaml` (purging removes it). An RPM removal saves an
edited config as `/etc/scanorama/config.yaml.rpmsave` and drops an unedited
config.

#### Option B — Install script (release tarball or `sudo make install`)

If you installed from the `.tar.gz`, run the bundled installer as root. It is idempotent and performs the
same steps as the package: creates the service user, lays out `/etc/scanorama` and `/var/lib/scanorama`,
installs the binary and unit, installs a default config, sets the nmap capabilities, and — when a local
PostgreSQL is running — bootstraps the database and starts the service.

```sh
sudo ./deploy/install.sh ./scanorama
```

#### Option C — Manual

Copy the binary to `/usr/bin/scanorama`, install [`deploy/scanorama.service`](../deploy/scanorama.service)
to `/etc/systemd/system/`, and create the `scanorama` user, directories, and nmap capabilities yourself —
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
> alternative if you prefer to grant the capabilities to the service instead.

---

### Linux connection tracking

On a server with a stateful firewall, scans share the kernel's connection
table with the API and other applications. A full table can drop packets
and make the web interface unreachable. The packages and `deploy/install.sh`
raise `net.netfilter.nf_conntrack_max` to **at least 1,572,864** at installation,
before service startup and when udev sees the module load. The helper
leaves a higher value alone and does nothing if the setting is unavailable.
It leaves the bucket count and global TCP timeouts alone. Shortening a
timeout could expire unrelated connections while they are still opening.

With the [default SYN_SENT timeout](https://docs.kernel.org/networking/nf_conntrack-sysctl.html)
of 120 seconds, 547 distinct unanswered probes per second can fill 65,536
entries before the first expires. Ten default workers can issue 655,350
initial probes in one wave of single-host full TCP scans. Smart Scan allows
one retry per port. Budgeting for every retry to use a distinct connection
gives 1,310,700 entries, plus about 20% for other traffic. Full TCP has no
fixed rate cap. [Nmap adapts its rate](https://nmap.org/book/man-performance.html),
so multiple waves, larger jobs and other applications can exceed this estimate.
Reduce `scanning.worker_pool_size` if the warning recurs.

Memory is used as entries accumulate. At an [example object size of 320 bytes](https://arthurchiao.art/blog/conntrack-design-and-implementation/),
a full table would use about 480 MiB before extensions and allocator overhead.
Check the `nf_conntrack` object size in `/proc/slabinfo` on your kernel.
Leaving 65,536 buckets also means longer lookups under heavy load. To manage
the limit yourself, create `/etc/scanorama/disable-conntrack-tuning` before
installation. The helper checks this file on every invocation.

**Manual installation** from a source checkout or release archive uses the
same four files. The sysctl drop-in lives in a private directory because
automatic [sysctl.d](https://man7.org/linux/man-pages/man5/sysctl.d.5.html)
assignments would overwrite a higher setting. Run these before starting the service.

```sh
sudo install -D -m 0644 deploy/sysctl.d/40-scanorama.conf /usr/lib/scanorama/sysctl.d/40-scanorama.conf
sudo install -D -m 0644 deploy/apply-conntrack.sh /usr/lib/scanorama/apply-conntrack.sh
sudo install -D -m 0644 deploy/scanorama-conntrack.service /usr/lib/systemd/system/scanorama-conntrack.service
sudo install -D -m 0644 deploy/40-scanorama-conntrack.rules /usr/lib/udev/rules.d/40-scanorama-conntrack.rules
sudo udevadm control --reload-rules
sudo sh /usr/lib/scanorama/apply-conntrack.sh
sudo systemctl daemon-reload
```

**Containers** should leave kernel tuning to the host administrator. Check
the limits in the network namespace that tracks traffic and on the host if
it performs NAT. The container image does not install the helper. Keep
`/proc/sys` read-only in the container.

**Removal** of the package removes all four files. For a manual or script
installation, remove the four destination files above and reload udev and
systemd as shown. Removal leaves the live limit in place to protect existing
traffic. Your usual system settings apply again after reboot.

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

Service detection uses `CAP_NET_BIND_SERVICE` for the RPC check (source ports 512–1023) and
the IKE check (source port 500). Without it, scans still run and raw-socket detection is unchanged.
On hosts that restrict these ports, the RPC check can fail and some VPN gateways may ignore
the IKE check from a different port.

**Recommended approach:** Run the daemon as a dedicated non-root user (`scanorama`) and grant the
**nmap** binary the capabilities. scanorama never needs elevated privileges itself — it executes `nmap`
as a child process, and only that child requires raw-socket access:

```sh
sudo setcap cap_net_raw,cap_net_admin,cap_net_bind_service+eip "$(command -v nmap)"
```

> **Do not** `setcap` the `scanorama` binary. File capabilities on `scanorama` are *not* ambient, so
> they are not inherited by the `nmap` child process — and they are cleared if the daemon switches to
> an unprivileged user. File capabilities apply to anyone who can execute that copy of `nmap`.
> Alternatively, the commented `AmbientCapabilities` and `CapabilityBoundingSet` lines in
> [the systemd unit](../deploy/scanorama.service) grant `CAP_NET_RAW CAP_NET_ADMIN CAP_NET_BIND_SERVICE`
> to the service itself and its children. Do not run the daemon as root in production.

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

### TLS

Serve HTTPS from Scanorama itself, or terminate TLS at a reverse proxy.

#### HTTPS from Scanorama

```yaml
api:
  host: 0.0.0.0
  port: 8443
  auth_enabled: true
  tls:
    enabled: true
    cert_file: /etc/scanorama/tls/server.crt   # server certificate, then any intermediates
    key_file: /etc/scanorama/tls/server.key    # unencrypted private key
```

The server then accepts only HTTPS on that port, with TLS 1.2 or later. It does not redirect HTTP to HTTPS: a plain
HTTP request gets a 400 response. If the certificate or key cannot be loaded, Scanorama does not start; the error names the
files and the reason. A certificate that has expired or is not valid yet does not stop it: Scanorama starts and logs a
warning, and clients refuse the connection. It also warns when users other than the owner and group can read or write
the key file.

The user Scanorama runs as must be able to read both files:

```sh
sudo install -d -o root -g scanorama -m 0750 /etc/scanorama/tls
sudo install -o root -g scanorama -m 0644 server.crt /etc/scanorama/tls/server.crt
sudo install -o root -g scanorama -m 0640 server.key /etc/scanorama/tls/server.key
```

**Renewal:** replace both files with the same owner and mode, then reload the daemon:

```sh
sudo install -o root -g scanorama -m 0644 renewed.crt /etc/scanorama/tls/server.crt
sudo install -o root -g scanorama -m 0640 renewed.key /etc/scanorama/tls/server.key
sudo kill -HUP "$(systemctl show --property=MainPID --value scanorama)"
```

It uses the new certificate for new connections without stopping scans. If the new files cannot be loaded, or the new
certificate is outside its validity period while the current one is valid, it logs the error and keeps the current
certificate. `scanorama api` has no reload and needs a restart.

**Clients:** `scanorama` client commands and `scanorama mcp` verify the server's certificate against the system's CA
certificates. Two environment variables adjust the connection:

| Variable | Description |
|----------|-------------|
| `SCANORAMA_CA_FILE` | PEM file of CA certificates to trust in addition to the system's. Use it for a certificate from a private CA, or point it at a self-signed certificate. Setting it for an `http://` server is an error. |
| `SCANORAMA_SERVER_URL` | `http` or `https` URL of the server, without user name, query or fragment, instead of `api.host` and `api.port` from the config file. Set it when the certificate is not valid for the address the commands connect to: `api.host`, or `127.0.0.1` for `host: 0.0.0.0` and `::1` for `host: "::"`. For `scanorama mcp`, `--server` takes precedence. |

```sh
export SCANORAMA_SERVER_URL=https://scanorama.example.com:8443
export SCANORAMA_CA_FILE=/etc/ssl/private-ca.pem
scanorama hosts
```

Certificate verification cannot be turned off. Client commands do not follow redirects, so use the server's final URL.
Other clients need the same change: `https` in health check URLs, `scheme: https` with `tls_config.ca_file` in a
Prometheus scrape job, and an `https://` upstream in a reverse proxy.

#### Reverse proxy

Alternatively, terminate TLS at a reverse proxy (nginx, Caddy, etc.) and keep Scanorama bound to
`127.0.0.1` with `api.tls` disabled. Add the proxy to `api.trusted_proxies` (for example `["127.0.0.1", "::1"]`) so the rate limiter and the logs see each
client's own address instead of the proxy's; see [Trusted Proxies](CONFIGURATION.md#trusted-proxies).

The proxy must pass the host name and port the browser asked for, in `Host` or `X-Forwarded-Host`. The web UI's live
updates and log stream are WebSockets, which Scanorama accepts only from its own pages, and it compares the page's
origin with these headers. nginx replaces `Host` by default, so set it, along with the WebSocket upgrade headers:

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $http_host;    # $host would drop a non-default port
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
}
```

Caddy does all of this by default. If the page loads but live updates stay offline, look for `WebSocket from another
origin refused` in the server log.

### Database Credentials

Never store database passwords in world-readable files. Use:

- Config file with `chmod 640` owned by the `scanorama` user,
- A file named by `SCANORAMA_DB_PASSWORD_FILE`, such as a systemd credential
  ([Password from a file](#password-from-a-file)), or
- Environment variables via a root-owned `EnvironmentFile` in the systemd unit.

### Rate Limiting

The API has built-in per-IP rate limiting (default: 300 requests/minute). Adjust in config:

```yaml
api:
  rate_limit_enabled: true
  rate_limit_requests: 300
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

On Linux, when at least 80% of the connection tracking table is in use,
`GET /api/v1/health` includes a warning in `checks.conntrack`. Database
readiness and the HTTP status stay unchanged. During scans the server also
logs the warning at most once per minute. If the kernel counters are
unavailable, Scanorama omits the check. See [Linux connection tracking](#linux-connection-tracking).

### Prometheus Metrics

Scanorama exposes Prometheus metrics at `GET /metrics` (also available at `GET /api/v1/metrics`). Add a scrape target to your `prometheus.yml`:

```yaml
scrape_configs:
  - job_name: scanorama
    static_configs:
      - targets: ["localhost:8080"]
    metrics_path: /metrics
```

Key metric families include scan and discovery durations, job counts, worker pool utilization, and active database connections.
Scan host and port counters group results by state, including ports summarized by the scanner.
The discovery host counter groups results by method and network family (`ipv4` or `ipv6`) to keep target addresses out of metrics.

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

- For an incompatible migration history, verify the database name and binary version.
  Follow the [pre-release instructions](#breaking-change-for-pre-release-installations)
  for a fresh start. Do not edit the migration history.
- Check that the database user has `CREATE TABLE`, `CREATE INDEX`, and `CREATE VIEW` privileges.

### API returns 401 Unauthorized

- `api.auth_enabled` is `true`. Supply the key via `X-API-Key: <key>` header.
- Verify the key is listed in `api.api_keys` in the config, or was created via `scanorama apikeys create` and is active in the database.

### API returns 503 "Credentials could not be checked"

- PostgreSQL is not reachable, so the server cannot tell whether a key or session is valid. The web UI stays signed in
  and recovers when the database is back.
- Keys in `api.api_keys` keep authenticating as long as connections to PostgreSQL fail. If it accepts connections but does
  not answer, requests wait for it, also with these keys.

### nmap scans fail with "permission denied"

- For raw socket errors, switch to `scan_mode: connect` or restore nmap's file capabilities.
- For a service detection warning about binding a port below 1024, check whether nmap has
  `CAP_NET_BIND_SERVICE`. See [nmap Privileges](#nmap-privileges) for the full command.

### nmap not found

- Ensure nmap is installed and on `$PATH` for the user running the daemon.
- Verify with: `which nmap && nmap --version`

### Config file rejected: "insecure config file permissions"

- The config file is too permissive. Fix with: `chmod 640 config.yaml`

### High memory usage

- Reduce `scanning.worker_pool_size` and `scanning.max_concurrent_targets`.
- For large networks, lower `discovery.defaults.timeout` and reduce the number of concurrent scheduled jobs.

### Daemon does not stop gracefully

On `SIGTERM`, the daemon waits up to `daemon.shutdown_timeout` (default 30 seconds) for open requests and running work, then cuts them off. Lower it if shutdowns take too long. The `daemon stop` command returns as soon as the daemon has exited. It sends `SIGKILL` if the daemon is still running 5 seconds after that limit, but not before 35 seconds, because the daemon may have been started with a higher limit than the config file has now. Check the daemon log for the step it is waiting on.

---

## Directory Layout (Recommended Production)

```
/etc/scanorama/
  config.yaml          # main configuration (chmod 640, owned by scanorama)
  env                  # systemd EnvironmentFile with SCANORAMA_SECRET_KEY (root, mode 0600)
  tls/
    server.crt
    server.key

/var/lib/scanorama/    # working directory (daemon.work_dir; systemd StateDirectory)
/run/scanorama/        # PID file directory (systemd RuntimeDirectory)
/var/log/scanorama/    # log files (only if logging.output points here; default is journald)

/usr/bin/scanorama     # binary (package and install.sh location)
```
