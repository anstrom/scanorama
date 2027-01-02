# Scanorama Configuration Reference

This document is the authoritative reference for every configuration setting in Scanorama. For deployment-specific guidance (building, running, systemd, database setup), see [DEPLOYMENT.md](DEPLOYMENT.md). For CLI and REST API reference, see [CLI.md](CLI.md); for MCP setup, see [MCP.md](MCP.md).

---

## Table of Contents

- [Overview](#overview)
- [Configuration Precedence](#configuration-precedence)
- [Environment Variables](#environment-variables)
- [Full Configuration Reference](#full-configuration-reference)
  - [Daemon](#daemon)
  - [Database](#database)
  - [Scanning](#scanning)
  - [API](#api)
  - [Discovery](#discovery)
  - [Logging](#logging)
- [Validation Rules](#validation-rules)
- [Changing Settings Without a Restart](#changing-settings-without-a-restart)
- [Example Configurations](#example-configurations)
  - [Minimal](#minimal-configuration)
  - [Production](#production-configuration)
  - [Development](#development-configuration)

---

## Overview

Scanorama uses a layered configuration system. Settings are defined as Go structs in `internal/config/config.go` and loaded through multiple sources that are merged in a well-defined order. Configuration files are parsed as YAML (`.yaml`, `.yml`) or JSON (`.json`).

The configuration is loaded at startup via `config.Load(path)`, which:

1. Initializes hardcoded defaults (including environment variable overrides).
2. Reads and merges the config file on top.
3. Validates the final merged configuration.

The config file path defaults to `./config.yaml` and can be overridden with the `--config` CLI flag.

### File Security

Scanorama enforces strict file security on the configuration file:

- **Maximum file size:** 10 MB
- **Maximum content size:** 5 MB
- **Permissions:** Must not be world-readable or world-writable (permission mask `0o006`) or group-writable (mask `0o020`). Group read is allowed: use `chmod 600 config.yaml`, or `chmod 640 config.yaml` with the owning group set to the service's group (the packaged layout is `root:scanorama 0640`).
- **Path validation:** Directory traversal (`..`), null bytes, and unsupported file extensions are rejected.
- **Binary detection:** Files that appear to contain binary data are rejected.

---

## Configuration Precedence

Settings are resolved in the following order, from **lowest** to **highest** priority:

| Priority | Source | Description |
|----------|--------|-------------|
| 1 (lowest) | **Hardcoded defaults** | Values returned by `config.Default()` in `internal/config/config.go`. |
| 2 | **Environment variables** | `SCANORAMA_*` variables, see [Environment Variables](#environment-variables). They replace the defaults *before* the config file is parsed. |
| 3 | **Config file** | YAML or JSON file specified via `--config` flag (default: `./config.yaml`). Values in the file overwrite the defaults+env layer, except that an empty string or list, other than `api.trusted_proxies`, does not cancel an environment variable. |
| 4 (highest) | **CLI flags** | Command-line flags such as `--host`, `--port`, `--pid-file` override the corresponding config values. Flags of `daemon start` stay in effect after a [reload](#changing-settings-without-a-restart). |

> **Note:** Environment variables are evaluated once at startup. Changing an environment variable after the process has started has no effect unless the daemon is restarted.

---

## Environment Variables

Every setting that is a single value or a list of strings can be given as `SCANORAMA_<SECTION>_<KEY>`, with nested keys joined by underscores: `api.port` is `SCANORAMA_API_PORT` and `api.tls.cert_file` is `SCANORAMA_API_TLS_CERT_FILE`. The [database](#database) and [daemon](#daemon) variables listed below have shorter names, which replace the general form. `discovery.networks` and `api.oidc.role_map` can only be set in the file.

- **The config file wins.** To use a variable, remove the key from the file. Scanorama logs a warning for each variable that the file overrides. An empty string or list in the file (`password: ""`, `api_keys: []`) counts as not set. The exception is `api.trusted_proxies: []`, which trusts nobody even when `SCANORAMA_API_TRUSTED_PROXIES` is set.
- The same holds between `api.oidc.client_secret` and `api.oidc.client_secret_file`, of which only one may be set: the one in the file wins over the variable for the other.
- Separate list items with commas: `SCANORAMA_API_CORS_ORIGINS=https://a.example.com,https://b.example.com`.
- An empty variable counts as not set. A value of the wrong type, such as `SCANORAMA_API_PORT=http`, is an error, unless the file gives the key a value: then it has no effect, like any other value.

### Credential encryption

`SCANORAMA_SECRET_KEY` is an environment-only AES-256 key. It must contain exactly
64 hexadecimal characters (32 bytes). Scanorama uses it for DNS zone secrets,
SNMP communities and SNMPv3 passphrases. Both `scanorama api` and
`scanorama daemon start` reject a malformed value, including an explicitly empty
one. If the variable is absent, the server starts and returns HTTP 503 for writes
containing a secret. It saves none of the requested changes.

- On install or upgrade, the install script and deb/rpm packages check
  `/etc/scanorama/env` and the unit's `Environment` and `EnvironmentFile` settings
  reported by systemd. Even when systemd is offline, they check
  `systemd/system/scanorama.service.d/*.conf` under `/etc`, `/run` and `/usr/lib`
  for inline assignments and referenced environment files. If no key is found,
  they create one in `/etc/scanorama/env` (mode `0600`). They preserve existing
  assignments, even invalid ones. Use a plain `SCANORAMA_SECRET_KEY=…` line for systemd.
- For manual deployments, generate a key **once** with `openssl rand -hex 32`
  and store it securely in the service environment. Restart the service after
  changing the environment. All instances using the same database need the
  same key. Keep a secure copy separate from the database.
- `make dev` honors an exported key. Otherwise it creates and reuses a development
  key in `$XDG_CONFIG_HOME/scanorama/dev.env` (default `~/.config/scanorama/dev.env`).

If a credential has a `credential_error` in the API, restore the original key
and restart Scanorama. If the key was lost, including a temporary key from an
older release, the secret cannot be recovered. Configure a persistent key,
then edit the zone under **Networks** or replace the affected SNMP credential
with `PUT /api/v1/admin/snmp/credentials` for the same network and version.
The **Admin** page lists the affected SNMP entries; its other sections show a short notice. While a zone's credential
is unreadable, you can still rename the zone, change its sync interval, disable
it or delete it. Leave the secret blank when editing to preserve it.

### Database

| Variable | Type | Default | Description |
|----------|------|---------|-------------|
| `SCANORAMA_DB_HOST` | string | `localhost` | PostgreSQL hostname or IP address |
| `SCANORAMA_DB_PORT` | int | `5432` | PostgreSQL port |
| `SCANORAMA_DB_NAME` | string | *(empty)* | Database name (**required** — validation fails if empty) |
| `SCANORAMA_DB_USER` | string | *(empty)* | Database username (**required**) |
| `SCANORAMA_DB_PASSWORD` | string | *(empty)* | Database password |
| `SCANORAMA_DB_PASSWORD_FILE` | string | *(empty)* | File holding the database password; not together with `SCANORAMA_DB_PASSWORD`. See [DEPLOYMENT.md](DEPLOYMENT.md#password-from-a-file) |
| `SCANORAMA_DB_SSLMODE` | string | `disable` | SSL mode: `disable`, `require`, `verify-ca`, `verify-full` |
| `SCANORAMA_DB_MAX_OPEN_CONNS` | int | `25` | Maximum number of open connections in the pool |
| `SCANORAMA_DB_MAX_IDLE_CONNS` | int | `5` | Maximum number of idle connections in the pool |
| `SCANORAMA_DB_CONN_MAX_LIFETIME` | duration | `5m` | Maximum lifetime of a connection (Go duration string) |
| `SCANORAMA_DB_CONN_MAX_IDLE_TIME` | duration | `5m` | Maximum time a connection can sit idle (Go duration string) |

### Daemon

| Variable | Type | Default | Description |
|----------|------|---------|-------------|
| `SCANORAMA_PID_FILE` | string | `/var/run/scanorama.pid` | Path to the PID file |
| `SCANORAMA_WORK_DIR` | string | `/var/lib/scanorama` | Working directory for the daemon process |
| `SCANORAMA_USER` | string | *(empty)* | User to drop privileges to after startup |
| `SCANORAMA_GROUP` | string | *(empty)* | Group to drop privileges to after startup |

> **Tip:** For secrets like `SCANORAMA_DB_PASSWORD`, use a root-owned `EnvironmentFile` in your systemd unit rather than putting the password in the YAML config. See the [systemd section in DEPLOYMENT.md](DEPLOYMENT.md#installing-as-a-systemd-service-recommended-for-production).

### MAC Vendor Data

| Variable | Type | Default | Description |
|----------|------|---------|-------------|
| `SCANORAMA_IEEE_DATA_DIR` | string | `/usr/share/ieee-data` | Directory containing system `ieee-data` OUI registry files. Used as the primary vendor source only when newer than the snapshot embedded in the binary. |

---

## Full Configuration Reference

### Daemon

Top-level key: `daemon`

Controls process lifecycle settings: PID file, working directory, privilege dropping, and shutdown behavior.

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| PID File | `pid_file` | string | `/var/run/scanorama.pid` | Path to the PID file written on startup. Env: `SCANORAMA_PID_FILE`. |
| Working Directory | `work_dir` | string | `/var/lib/scanorama` | Directory the daemon `chdir`s into. Env: `SCANORAMA_WORK_DIR`. |
| User | `user` | string | *(empty)* | Drop privileges to this OS user after startup. Env: `SCANORAMA_USER`. |
| Group | `group` | string | *(empty)* | Drop privileges to this OS group after startup. Env: `SCANORAMA_GROUP`. |
| Daemonize | `daemonize` | bool | `false` | Ignored. The daemon runs in the foreground; `true` prints a warning on `daemon start`. |
| Shutdown Timeout | `shutdown_timeout` | duration | `30s` | How long a shutdown waits for open requests and running work before it cuts them off. A [reload](#changing-settings-without-a-restart) that rebuilds the API server waits as long, but cuts off no request. `daemon stop` sends `SIGKILL` if the daemon is still running 5 seconds after that, but not before 35 seconds. For a value above `30s`, also raise `TimeoutStopSec` in the systemd unit (`35s`). |

```yaml
daemon:
  pid_file: /var/run/scanorama/scanorama.pid
  work_dir: /var/lib/scanorama
  user: scanorama
  group: scanorama
  shutdown_timeout: 30s
```

---

### Database

Top-level key: `database`

PostgreSQL connection and pool settings. The struct is defined in `internal/db/database.go` as `db.Config`.

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Host | `host` | string | `localhost` | PostgreSQL server hostname or IP. |
| Port | `port` | int | `5432` | PostgreSQL server port. |
| Database | `database` | string | *(empty)* | Database name. **Required.** |
| Username | `username` | string | *(empty)* | Connection username. **Required.** |
| Password | `password` | string | *(empty)* | Connection password. Consider using env var `SCANORAMA_DB_PASSWORD` instead. |
| SSL Mode | `ssl_mode` | string | `disable` | PostgreSQL SSL mode: `disable`, `require`, `verify-ca`, `verify-full`. |
| Max Open Conns | `max_open_conns` | int | `25` | Maximum open connections in the pool. |
| Max Idle Conns | `max_idle_conns` | int | `5` | Maximum idle connections retained in the pool. |
| Conn Max Lifetime | `conn_max_lifetime` | duration | `5m` | Maximum total lifetime of a connection before it is closed and replaced. |
| Conn Max Idle Time | `conn_max_idle_time` | duration | `5m` | Maximum time a connection can remain idle before being closed. |

```yaml
database:
  host: localhost
  port: 5432
  database: scanorama
  username: scanorama
  password: changeme
  ssl_mode: require
  max_open_conns: 25
  max_idle_conns: 5
  conn_max_lifetime: 5m
  conn_max_idle_time: 5m
```

> **Security:** Use `ssl_mode: require` (or stricter) in production. See [DEPLOYMENT.md — Database Credentials](DEPLOYMENT.md#database-credentials) for best practices.

---

### Scanning

Top-level key: `scanning`

Controls the scan execution engine: worker pool, default scan type, and targets per scan. Ports, detection, timing, and rate limits come from the scan's profile.

> **Note:** `default_interval`, `max_scan_timeout`, `default_ports`, `enable_service_detection`, `enable_os_detection`, `retry`, `rate_limit` and `snmp_community` never had an effect and were removed, as were `api.request_timeout`, `logging.rotation`, `logging.structured` and `logging.request_logging`. A file that still sets one loads, with a warning in the log that says what to use instead. So does an environment variable for one, such as `SCANORAMA_API_REQUEST_TIMEOUT`.

#### Core Settings

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Worker Pool Size | `worker_pool_size` | int | `10` | Number of concurrent scanning worker goroutines. |
| Scan Mode | `scan_mode` | string | `syn` | Default nmap scan type when no profile sets one. Valid values: `connect`, `syn`, `ack`, `udp`, `aggressive`, `comprehensive`. `connect` is the only mode that needs no raw-socket privilege on the nmap binary, unless the scan also enables OS detection or includes UDP ports. |
| Max Concurrent Targets | `max_concurrent_targets` | int | `100` | Maximum number of targets scanned concurrently within a single job. |
| nmap Minimum Version | `nmap_min_version` | string | `7.95` | Oldest nmap that runs without an "outdated" warning in the startup log and on the admin status page. An older nmap still scans. See [Getting a current nmap](DEPLOYMENT.md#getting-a-current-nmap). |

```yaml
scanning:
  worker_pool_size: 10
  scan_mode: connect
  max_concurrent_targets: 100
```

---

### API

Top-level key: `api`

REST API server settings including bind address, timeouts, TLS, authentication, CORS, and rate limiting.

#### Server Settings

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Enabled | `enabled` | bool | `true` | Enable the REST API server. |
| Host | `host` | string | `127.0.0.1` | Bind address. Use `0.0.0.0` to listen on all interfaces. |
| Port | `port` | int | `8080` | TCP port to listen on. Must be 1–65535. |
| Read Timeout | `read_timeout` | duration | `10s` | Maximum duration for reading the entire request (headers + body). |
| Write Timeout | `write_timeout` | duration | `10s` | Maximum duration before timing out writes of the response. |
| Idle Timeout | `idle_timeout` | duration | `60s` | Maximum time to wait for the next request on a keep-alive connection. |
| Max Header Bytes | `max_header_bytes` | int | `1048576` (1 MB) | Maximum size of request headers in bytes. |
| Max Request Size | `max_request_size` | int | `10485760` (10 MB) | Maximum size of a request body in bytes. A larger one is refused with `413`. `0` means the default. |

#### Product lifecycle

The [product inventory](PRODUCT_INVENTORY.md) works offline by default.
Set the following keys under `api` to override the defaults.

```yaml
api:
  lifecycle:
    online_refresh: false
    observation_max_age: 720h
    snapshot_max_age: 168h
```

With `online_refresh` enabled, hourly maintenance checks for schedules at
least a day old and fetches the public GitLab and iPhone schedules from
endoflife.date. The request list is fixed regardless of local observations.
An administrator can also refresh explicitly. No inventory data is sent.

A zero maximum age selects the default of 30 days for observations or
7 days for schedules. After either limit new automatic findings are
suppressed. The resolver compares all unexpired reports from independent sources.

#### TLS Settings

Nested under `api.tls`.

With `enabled: true` the API server serves HTTPS (TLS 1.2 or later) on `port` and no plain HTTP. It refuses to
start when the certificate or key is missing, unreadable, invalid, or they do not belong together. With a certificate
outside its validity period it starts and logs a warning. See
[TLS](DEPLOYMENT.md#tls) for file permissions, renewal, and how clients trust a private CA.

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Enabled | `enabled` | bool | `false` | Serve HTTPS instead of HTTP. |
| Certificate File | `cert_file` | string | *(empty)* | Path to the PEM-encoded server certificate, followed by any intermediate certificates. Use an absolute path. **Required** when TLS is enabled. |
| Key File | `key_file` | string | *(empty)* | Path to the PEM-encoded, unencrypted private key. Use an absolute path. **Required** when TLS is enabled. |
| CA File | `ca_file` | string | *(empty)* | Not supported: client certificate authentication does not exist, so the server refuses to start when this is set and TLS is enabled. Leave it empty. To make clients trust a private CA, set `SCANORAMA_CA_FILE` for them. |

#### Authentication Settings

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Auth Enabled | `auth_enabled` | bool | `false` | Require authentication for protected API endpoints. |
| API Keys | `api_keys` | []string | `[]` | Static API keys loaded from config. Clients send keys via `X-API-Key` header. At least one key is **required** when `auth_enabled` is `true`. |

Clients send the key in `X-API-Key` or `Authorization: Bearer <key>`. Config keys always have
the admin role. Database keys use the same three roles as single sign-on. Existing keys remain
admins after upgrade. Create a read-only key for a dashboard or for inventory-only MCP access.

Admins can create, edit and revoke database keys under **Admin → API keys**. New keys
default to Read-only in the web UI. Copy a new key when it is shown and store it securely.
Changes to a database key's role or state apply on the next request, including from existing
browser sessions. Open WebSocket connections check the credential and role at each ping and
close when access ends or the role is lowered. Authentication must be enabled to change keys through the web UI or REST API.

The embedded web UI is public, but its data calls are not. With `auth_enabled: true` it asks for an API key
once and exchanges it (`POST /api/v1/auth/session`) for an `HttpOnly`, `SameSite=Strict` session cookie, so
no credential is kept in browser storage; WebSocket connections authenticate with the same cookie. Sessions
last 12 hours, or 30 days with "Remember on this device", and end when their API key is revoked or removed
from `api_keys`. The cookie is marked `Secure` when the UI is served over HTTPS (directly or behind a proxy
that sets `X-Forwarded-Proto: https`); on plain HTTP the key and the session cookie cross the network
unencrypted, so enable `api.tls` or terminate TLS in front of scanorama when it is reachable beyond a trusted host. Web UI
sessions need the database. A dedicated key for the UI (`scanorama apikeys create`) can be revoked without
affecting scripts.

#### Single Sign-On with Microsoft Entra ID (OIDC)

The web UI can sign people in through an OpenID Connect provider instead of an API key. The
first supported provider is Microsoft Entra ID; any provider that issues a role claim in its ID
token works. API keys stay valid for the CLI, scripts and `scanorama mcp`, and the sign-in
dialog keeps its API key field.

Open **Admin → Sign-in** to see which sign-in methods are available, the effective single
sign-on settings, and which provider claim values grant each Scanorama role. The page names the
environment variables in use and shows whether a client secret is set. **Test connection** fetches
the configured issuer's discovery document and the signing keys at the address it advertises. The
result shows when the test ran and why it failed, if it did. A failed test leaves any working
single sign-on in place. This page requires the admin role when sign-in is required.

Scanorama uses the authorization code flow with PKCE as a confidential client. The ID token is
checked for issuer, audience, nonce, expiry (60 s of clock skew) and an RS256 or ES256
signature. Its role claim maps to one of the three roles, which limit what the session may do:

| Entra app role | Scanorama role | May |
|---|---|---|
| `Scanorama.Admin` | `admin` | everything, including settings, webhooks, alert rules, SNMP credentials, logs, sessions and API keys |
| `Scanorama.Operator` | `operator` | read; create, run, edit and delete scans, schedules and discovery jobs; trigger smart scans; create and edit scan profiles |
| `Scanorama.Reader` | `readonly` | read |

Reading covers hosts, scans, networks, profiles, schedules, settings and the dashboard. Webhooks
and their delivery logs, alert rules, SNMP credentials, server logs, sessions and API keys are
available only to admins.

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
   `/etc/scanorama/oidc-client-secret`. Note the expiry and rotate it before then.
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
  if Entra is unreachable; it never fails to start because of it, and OIDC sign-in works once
  discovery succeeds. A sign-in waits for the provider for at most 80% of `write_timeout` (8 seconds
  by default, never more than 15) and then shows an error page.
- The state, nonce and PKCE verifier of a sign-in in progress travel in a 10-minute signed
  cookie. Its key is derived from the client secret, so restarts do not break a sign-in in
  progress; rotating the secret does.
- Serve the UI over HTTPS (Entra requires an https redirect URI except for `localhost`) and set
  `trusted_proxies` behind a reverse proxy.
- Turning OIDC off, or changing the issuer, ends existing OIDC sessions.

#### CORS Settings

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Enable CORS | `enable_cors` | bool | `true` | Enable Cross-Origin Resource Sharing headers. |
| CORS Origins | `cors_origins` | []string | `["*"]` | Allowed origins. Restrict in production. |

#### Rate Limiting Settings

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Rate Limit Enabled | `rate_limit_enabled` | bool | `true` | Enable per-IP API rate limiting. |
| Rate Limit Requests | `rate_limit_requests` | int | `300` | Maximum requests allowed within the window. |
| Rate Limit Window | `rate_limit_window` | duration | `1m` | Time window for the request counter. |

The default allows 300 requests per minute from each client IP; a client over the limit gets
`429 Rate limit exceeded`. `GET /api/v1/health`, `/api/v1/liveness` and `/api/v1/version` are exempt and do
not count toward the limit, so health checks keep working while a client on the same IP is busy. Raise
`rate_limit_requests` for scripted bulk work, or set `rate_limit_enabled: false` when only trusted clients
reach the API.

#### Trusted Proxies

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Trusted Proxies | `trusted_proxies` | []string | `[]` | CIDR blocks or IP addresses of reverse proxies whose forwarded headers are honored. |

The rate limiter and the request logs identify a client by its IP address. By default that is the address of
the TCP peer, and `X-Forwarded-For` and `X-Real-IP` are ignored: any client can set them, so honoring them
would let one client claim a fresh address on every request and escape the rate limit.

When scanorama runs behind a reverse proxy (nginx, Caddy, a load balancer), every request arrives from the
proxy's address and all clients share one rate-limit budget. List the proxy in `trusted_proxies` to key them
by their own address instead:

- Forwarded headers are read only when the TCP peer is inside one of the listed networks.
- `X-Forwarded-For` is read from the right: scanorama skips addresses that are themselves trusted proxies and
  takes the first one that is not. The leftmost entry is whatever the client sent and is never taken on its
  own word. When every hop is trusted, the leftmost is the client.
- Without `X-Forwarded-For`, `X-Real-IP` from a trusted proxy is used.

Two rules keep this safe:

- **Every trusted proxy must set or append `X-Forwarded-For` itself** (nginx:
  `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`; Caddy does this by default). A proxy that
  sets only `X-Real-IP` passes the client's own `X-Forwarded-For` through unchanged, and since
  `X-Forwarded-For` wins, the client picks its address again.
- **List proxy addresses only, never a subnet your clients live in.** A client whose own address is inside a
  trusted range is treated as a proxy, so whatever it puts in `X-Forwarded-For` is believed. Prefer bare IPs
  (one host each); use a CIDR block such as `10.0.0.0/8` only for a range that holds nothing but proxies.

`trusted_proxies` is read at startup; restart scanorama after changing it.

```yaml
api:
  host: 127.0.0.1
  trusted_proxies:
    - 127.0.0.1    # nginx on the same host
    - ::1
```

```yaml
api:
  enabled: true
  host: 127.0.0.1
  port: 8080
  read_timeout: 10s
  write_timeout: 10s
  idle_timeout: 60s
  max_header_bytes: 1048576
  max_request_size: 10485760  # 10 MB

  tls:
    enabled: false
    cert_file: ""
    key_file: ""

  auth_enabled: false
  api_keys: []

  enable_cors: true
  cors_origins:
    - "*"

  rate_limit_enabled: true
  rate_limit_requests: 300
  rate_limit_window: 1m

  trusted_proxies: []
```

---

### Discovery

Top-level key: `discovery`

Addresses that must never be probed, and networks to register at start-up.

The section is stored in the database when the server starts, and on a SIGHUP reload that adds a network or an exclusion to it or turns `auto_seed` on, not on any other reload. Missing networks and exclusions are added; entries already there are never changed or removed. After that the database decides what is excluded:

- An entry deleted in the web UI is gone until the next start or the next such reload, and then comes back while it is still in the file.
- An entry deleted from the file stays until you delete it in the web UI or with the CLI.

If the section cannot be stored, none of it is: the server does not start, and a reload keeps the previous settings.

> **Note:** `schedule` and `ports` (per network and under `defaults`) and `defaults.timeout` have no effect. Create discovery schedules in the web UI or with the CLI.

When startup or reload adds a network, Scanorama retries if host writes hold up
the initial count. A network creation or range edit through the API can return
a conflict asking you to retry after host writes finish.

#### Top-Level Settings

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Networks | `networks` | []NetworkConfig | `[]` | Networks to register with `auto_seed`. See [Network Entry](#network-entry) below. |
| Global Exclusions | `global_exclusions` | []string | `[]` | IP addresses and CIDR ranges excluded from **all** discoveries and scans (e.g., gateways, critical infrastructure). Applied whatever `auto_seed` says. |
| Auto Seed | `auto_seed` | bool | `true` | Register the listed networks, with their exclusions. When `false`, exclusions listed under a network are not applied, and the log says so. |

#### Default Discovery Settings

Nested under `discovery.defaults`.

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Method | `method` | string | `ping` | Discovery method for listed networks without their own: `ping`, `tcp`, `arp`. |
| Timeout | `timeout` | string | `30s` | No effect. |
| Schedule | `schedule` | string | `0 */12 * * *` | No effect. |
| Ports | `ports` | string | `22,80,443,8080,8443,3389,5432,6379` | No effect. |

#### Network Entry

Each entry under `discovery.networks` is a network to register. One that is already registered, under the same CIDR or else the same name, is kept as it is: `cidr`, `method`, `description` and `enabled` are only used when the network is first registered. Change them in the web UI afterwards.

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Name | `name` | string | — | Unique name for this network, at most 255 characters. **Required.** |
| CIDR | `cidr` | string | — | Network in CIDR notation (e.g., `192.168.1.0/24`). **Required.** |
| Method | `method` | string | *(inherits default)* | Discovery method override for this network. |
| Schedule | `schedule` | string | *(empty)* | No effect. |
| Description | `description` | string | *(empty)* | Human-readable description. |
| Exclusions | `exclusions` | []string | `[]` | IP addresses and CIDR ranges inside this network that are never probed, besides the global ones. Also added to a network that is already registered. Those outside its registered CIDR are stored as global exclusions, and the log names them. |
| Enabled | `enabled` | bool | `true` | Enable or disable this network for discovery. |
| Ports | `ports` | string | *(empty)* | No effect. |

```yaml
discovery:
  auto_seed: true
  global_exclusions:
    - "10.0.0.1"

  defaults:
    method: ping

  networks:
    - name: office-lan
      cidr: 192.168.1.0/24
      method: ping
      description: "Office LAN"
      enabled: true
      exclusions:
        - "192.168.1.1"

    - name: server-vlan
      cidr: 10.10.0.0/24
      method: tcp
      description: "Server VLAN"
      enabled: true
```

---

### Logging

Top-level key: `logging`

Controls log level, format, and output destination. Scanorama does not rotate its log file: use logrotate with `copytruncate`, or log to `stdout` under systemd.

#### Core Settings

| Setting | YAML Key | Type | Default | Description |
|---------|----------|------|---------|-------------|
| Level | `level` | string | `info` | Minimum log level: `debug`, `info`, `warn`, `error`. Scheduler messages follow it too: `error` is a scheduled run that failed, `warn` one that was skipped because of an overlap or a missing network, or that could not cover everything, `info` the start and result of each run, and `debug` each host scan. Messages without a `level` field, such as those of the daemon process, are always written. The log page in the web UI shows API server messages of every level. |
| Format | `format` | string | `text` | Log output format: `text` (human-readable) or `json` (structured). |
| Output | `output` | string | `stdout` | Where `api` and `daemon start` log: `stdout`, `stderr`, or an absolute file path. `stdout` and `stderr` are recognized in any case, and an empty value means `stdout`. For a file named like a stream, write `./stderr` or `./stdout`; `--log-file` reads its value the same way. Other commands log to stderr. |

```yaml
logging:
  level: info
  format: text
  output: stdout
```

---

## Validation Rules

Configuration is validated by `Config.Validate()` after loading. If any rule fails, startup is aborted with a descriptive error message.

### Database Validation (`validateDatabase`)

| Rule | Error |
|------|-------|
| `host` must not be empty | `database host is required (set SCANORAMA_DB_HOST or configure in file)` |
| `database` must not be empty | `database name is required (set SCANORAMA_DB_NAME or configure in file)` |
| `username` must not be empty | `database username is required (set SCANORAMA_DB_USER or configure in file)` |

### Scanning Validation (`validateScanning`)

| Rule | Error |
|------|-------|
| `worker_pool_size` must be > 0 | `worker pool size must be positive` |
| `max_concurrent_targets` must be > 0 | `max concurrent targets must be positive` |
| `scan_mode` must be one of `connect`, `syn`, `ack`, `udp`, `aggressive`, `comprehensive` | `invalid scan_mode: "<value>" (valid: connect, syn, ack, udp, aggressive, comprehensive)` |

### API Validation (`validateAPI`)

Skipped entirely when `api.enabled` is `false`.

| Rule | Error |
|------|-------|
| `port` must be 1–65535 | `API port must be between 1 and 65535` |
| `host` must not be empty | `API host address is required when API is enabled` |
| `read_timeout` must be > 0 | `API read timeout must be positive` |
| `write_timeout` must be > 0 | `API write timeout must be positive` |
| `idle_timeout` must be > 0 | `API idle timeout must be positive` |
| `max_header_bytes` must be > 0 | `API max header bytes must be positive` |
| When `auth_enabled` is true, `api_keys` must have ≥ 1 entry | `at least one API key must be provided when authentication is enabled` |

### API Rate Limiting Validation (`validateAPIRateLimiting`)

Skipped when `rate_limit_enabled` is `false`.

| Rule | Error |
|------|-------|
| `rate_limit_requests` must be > 0 | `rate limit requests must be positive when rate limiting is enabled` |
| `rate_limit_window` must be > 0 | `rate limit window must be positive when rate limiting is enabled` |

### API Trusted Proxies Validation (`validateAPITrustedProxies`)

| Rule | Error |
|------|-------|
| Each `trusted_proxies` entry must be an IP address or CIDR block | `invalid trusted proxy "<entry>": must be an IP address or CIDR block` |

### TLS Validation (`validateTLS`)

Skipped when `api.tls.enabled` is `false`.

| Rule | Error |
|------|-------|
| `cert_file` must not be empty | `TLS certificate file is required when TLS is enabled` |
| `key_file` must not be empty | `TLS key file is required when TLS is enabled` |
| `ca_file` must be empty | `client certificate authentication is not supported, remove this setting; clients that need a private CA use SCANORAMA_CA_FILE` |

The certificate and key are read when the API server starts, not here, because client commands load the same file and may not be allowed to read the key.

### Logging Validation (`validateLogging`)

| Rule | Error |
|------|-------|
| `level` must be one of `debug`, `info`, `warn`, `error` | `invalid log level: <value>` |
| `format` must be one of `text`, `json` | `invalid log format: <value>` |

---

## Changing Settings Without a Restart

### Reloading the config file (SIGHUP)

`scanorama daemon start` reads its config file again when it receives SIGHUP (`scanorama api` does not support this):

```sh
sudo kill -HUP "$(systemctl show --property=MainPID --value scanorama)"
```

An invalid file is rejected as a whole, and the daemon keeps its current settings. Otherwise the outcome depends on the setting:

| Settings | Effect of a reload |
|----------|--------------------|
| `api.*`, except those listed below | Applied. The API server is rebuilt. |
| `scanning.worker_pool_size`, `scanning.max_concurrent_targets`, `scanning.scan_mode`, `scanning.nmap_min_version` | Applied. The API server is rebuilt. |
| `discovery.global_exclusions`, `discovery.networks`, `discovery.auto_seed` | Added networks and exclusions are applied, and the API server is rebuilt. Removed ones stay in the database. While `auto_seed` is off, changes to `networks` have no effect. |
| `discovery.defaults.method`, `discovery.networks[].cidr`, `discovery.networks[].method`, `discovery.networks[].description`, `discovery.networks[].enabled` | Only used when a network is first registered. A registered network is not changed. |
| `database.*`, `logging.level`, `logging.format`, `logging.output`, `daemon.pid_file`, `daemon.work_dir`, `daemon.user`, `daemon.group`, `daemon.shutdown_timeout` | Not applied until the daemon is restarted. |
| `api.tls.ca_file`, `discovery.networks[].schedule`, `discovery.networks[].ports`, `discovery.defaults.schedule`, `discovery.defaults.ports`, `discovery.defaults.timeout`, `daemon.daemonize` | None. The daemon does not use these settings, not even after a restart. |

While the API is disabled, a change listed as applied takes effect when the API is enabled.

The daemon log names the changed settings in each group, without their values:

```
Configuration reloaded, applied: api.api_keys, api.rate_limit_requests
WARNING: not applied until the daemon is restarted: logging.level
```

Rebuilding the API server stops running scans and discoveries and drops WebSocket connections, as a restart does. The new server starts when all open requests are answered, or after `daemon.shutdown_timeout`. A request that takes longer is still answered. If the new server cannot start, for example because its port is in use or a changed `discovery` section cannot be stored, the daemon goes back to the previous settings and TLS certificate and logs the error. If the previous server cannot start either, the API stays down until the next successful reload or a restart.

A reload also reads the files named by `api.tls.cert_file` and `api.tls.key_file` again, so it picks up a renewed certificate even when no setting changed. The new certificate is used for new connections; the API server is not rebuilt, and running scans continue. If the files cannot be loaded, or hold a certificate outside its validity period while the current one is valid, the daemon logs the error and keeps the certificate and settings it has.

Otherwise a reload compares only the settings in the config file. It does not notice new contents of `api.oidc.client_secret_file`, and environment variables keep the values they had when the process started.

### Settings in the web UI

The **Settings** page groups settings under **Scanning**, **Discovery**, **Host names** and **Data retention**. Everyone who can sign in can read them. Changing them requires the admin role. The settings (`GET` and `PUT /api/v1/admin/settings`) are stored in the database, not in the config file. They are separate from the settings in this document and need no reload.

**Host names** sets the order in which name sources are tried for a host's display name (`identity.rank_order`). The default is `["cert","mdns","snmp","dns_zone","ptr"]`. A new order applies to the next request, in every list, sort and export. It ranks the sources and turns none off: sources left out of a value set through the API come last, in the default order. A custom name, then a hostname you typed, always win.

#### Data retention

New installations start with a 365-day age limit and no per-host limit. Upgrades keep both saved values, including `0`.

**Set both limits to `0` to keep everything.** Zero turns off only that limit. For example, with `auto_purge_days = 0` and `max_scan_history = 1`, cleanup keeps all discovery runs and event logs but only the latest finished scan results for each host. When both limits apply, cleanup removes results that exceed either limit.

| Setting | What cleanup removes |
|---|---|
| `retention.auto_purge_days` | Finished scan results, empty scan records, finished discovery runs, evaluated host status events, host timeout events, and webhook delivery logs older than this many days. |
| `retention.max_scan_history` | Results beyond the most recent number of finished scans you specify for each host. Cleanup also removes scan records emptied this way. Discovery runs and event logs are unaffected. |

The cleanup runs when the server starts and then every hour, in small batches, for at most 10 minutes at a time. A run that stops early, because of the time limit or after 10 hosts failed, is continued by the next one with what it did not reach. Only finished scans and discovery runs (completed or failed) count and are deleted. If either setting holds anything but a whole number of at least 0, nothing is deleted and the log has a warning.

**Deleted history cannot be brought back.** Before you lower a limit, make a backup if you may need the older history.

What stays:

- Hosts, names, tags, notes, user decisions, and identity observations.
- A host's current ports, services, slow-scan mark and scan timing, when a port was first seen open, and when a closed port reopened (including ports last seen more than a year ago). The slow-scan mark and timing use the latest measured scan without service or OS detection, which take a fixed time however few ports they check. The durations of those scans remain in individual scan history until that history expires. If an older job was deleted or its detection settings were never recorded, its timing may still affect the mark until a newer qualifying scan replaces it.
- Results other hosts still need. A scan of several hosts loses only the results of the hosts that are past the limit, and is deleted when none are left. Until then its number of hosts up is still that of the original scan, but its open ports and results cover only the hosts that remain, and it can still be listed under a host whose results are gone.
- Active (`pending` or `running`) scans and discovery runs, and timeout events attached to an active discovery run.
- Scans and discovery runs created or finished less than a day ago (keeping recent unresolved failures visible). A Smart Scan entry stays for 7 days, and a full TCP one or its timing sample for `smartscan.full_tcp_cooldown_days`, because it stops the same stage from being queued again.
- Each registered network's latest finished discovery run, even when it is older than `retention.auto_purge_days`, together with the host timeout and host status events needed for its discovery diff.
- Host status events that have not yet been evaluated against alert rules (`alert_evaluated_at` is empty), and any unattempted webhook delivery log rows.

Scan counts, scan comparisons, discovery diffs of removed runs, activity, webhook delivery logs, and profile usage cover only the history that is left.

---

## Example Configurations

### Minimal Configuration

The bare minimum to get Scanorama running. Everything else uses defaults.

```yaml
database:
  host: localhost
  port: 5432
  database: scanorama
  username: scanorama
  password: changeme

logging:
  level: info
```

### Production Configuration

A hardened configuration suitable for production deployments.

```yaml
daemon:
  pid_file: /var/run/scanorama/scanorama.pid
  work_dir: /var/lib/scanorama
  user: scanorama
  group: scanorama
  shutdown_timeout: 60s

database:
  host: db.internal.example.com
  port: 5432
  database: scanorama
  username: scanorama
  # password: set via SCANORAMA_DB_PASSWORD env var
  ssl_mode: verify-full
  max_open_conns: 25
  max_idle_conns: 5
  conn_max_lifetime: 5m
  conn_max_idle_time: 5m

scanning:
  worker_pool_size: 10
  scan_mode: connect
  max_concurrent_targets: 50

api:
  enabled: true
  host: 127.0.0.1           # Bind to localhost; reverse proxy handles external traffic
  port: 8080
  read_timeout: 10s
  write_timeout: 10s
  idle_timeout: 60s
  max_header_bytes: 1048576
  max_request_size: 10485760  # 10 MB

  tls:
    enabled: false           # TLS terminated at reverse proxy

  auth_enabled: true
  api_keys:
    - "sk_prod_your_secret_key_here"

  enable_cors: true
  cors_origins:
    - "https://dashboard.example.com"

  rate_limit_enabled: true
  rate_limit_requests: 300
  rate_limit_window: 1m

  trusted_proxies:            # the reverse proxy in front of scanorama
    - 127.0.0.1
    - ::1

discovery:
  auto_seed: true
  global_exclusions:
    - "10.0.0.1"             # Core router
    - "10.0.0.2"             # Firewall

  defaults:
    method: ping

  networks:
    - name: office-lan
      cidr: 192.168.1.0/24
      method: ping
      description: "Office LAN"
      enabled: true
      exclusions:
        - "192.168.1.1"

    - name: server-vlan
      cidr: 10.10.0.0/24
      method: tcp
      description: "Server VLAN"
      enabled: true

logging:
  level: info
  format: json               # Structured JSON for log aggregation
  output: /var/log/scanorama/scanorama.log
```

### Development Configuration

A permissive configuration for local development and testing.

```yaml
daemon:
  pid_file: /tmp/scanorama.pid
  work_dir: /tmp/scanorama
  shutdown_timeout: 5s

database:
  host: localhost
  port: 5432
  database: scanorama_dev
  username: scanorama
  password: devpassword
  ssl_mode: disable
  max_open_conns: 10
  max_idle_conns: 2
  conn_max_lifetime: 5m
  conn_max_idle_time: 5m

scanning:
  worker_pool_size: 3
  scan_mode: connect
  max_concurrent_targets: 10

api:
  enabled: true
  host: 0.0.0.0
  port: 8080
  read_timeout: 30s
  write_timeout: 30s
  idle_timeout: 120s
  max_header_bytes: 1048576
  max_request_size: 10485760  # 10 MB

  tls:
    enabled: false

  auth_enabled: false
  api_keys: []

  enable_cors: true
  cors_origins:
    - "*"

  rate_limit_enabled: false

discovery:
  auto_seed: true
  global_exclusions: []

  defaults:
    method: ping

  networks:
    - name: local-net
      cidr: 192.168.1.0/24
      method: ping
      description: "Local development network"
      enabled: true

logging:
  level: debug
  format: text
  output: stdout
```

---

## See Also

- [DEPLOYMENT.md](DEPLOYMENT.md) — Building, running, systemd setup, database migrations, CLI usage, security, and monitoring.
- Swagger UI at `/swagger/` on a running instance — REST API endpoint reference.
