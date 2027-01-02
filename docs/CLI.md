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
# Create a read-only key for a dashboard (prints the key once)
scanorama apikeys create --name "Example dashboard" --role readonly

# Keep the key in a file only you can read
mkdir -p ~/.config/scanorama
touch ~/.config/scanorama/api-key
chmod 600 ~/.config/scanorama/api-key
"${EDITOR:-nano}" ~/.config/scanorama/api-key   # paste the key, save
export SCANORAMA_API_KEY_FILE="$HOME/.config/scanorama/api-key"

scanorama apikeys list
scanorama apikeys show <id>
scanorama apikeys update <id> --role operator
scanorama apikeys revoke <id>   # <id>: full ID, short ID as listed, or unique key prefix
```

Roles are `readonly`, `operator` and `admin`. Without `--role`, `create` makes an admin key
and prints the role. The `operator` role can run scans and discovery. Use `readonly` for
clients that only read inventory or results. Config keys are always admin.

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

`discover` starts a discovery job on the server and waits for it to finish. Discovery accepts
IPv4 networks up to /16 and IPv6 networks up to /112. Use ping, ICMP, TCP, or DNS for IPv6.
ARP works only on a local IPv4 segment.
OS detection requires a port scan, so discovery doesn't detect operating systems.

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

#### Discovering from another machine (remote discovery)

The server finds only the hosts it can reach, and sees MAC addresses only on its own network
segments. `discover --local` runs the sweep with the nmap of the machine you are at, for example a
laptop plugged into another segment, and sends nmap's report to the server. The server stores it
like one of its own discoveries: the hosts that answered, their MAC addresses and vendors, and what
changed since the last run. The job is listed as **Remote**.

That machine needs only the `scanorama` executable, `nmap`, the server's URL and an API key that may
start discoveries. With `SCANORAMA_SERVER_URL` set no config file is needed:

```bash
export SCANORAMA_SERVER_URL=https://scanorama.lan:8080
export SCANORAMA_API_KEY=sk_live_abc123...

# Sweep the segment this machine is on. sudo gives nmap raw sockets, so it sends ARP probes and
# reports MAC addresses; -E keeps the two variables above for the root process.
sudo -E scanorama discover --local 10.0.5.0/24 --method arp

# Sweep the networks of all of this machine's interfaces
sudo -E scanorama discover --local --all-networks

# Sweep a registered network from here, with its configured method
sudo -E scanorama discover --local --network lab
```

- nmap reports a MAC address only for a host on a segment the machine is in, and only with raw
  sockets. Without them (no `sudo`) nmap sends TCP connect probes, finds fewer hosts and no MAC
  addresses; the command says so, and the job is marked unprivileged.
- After the import the server does not probe the hosts itself: no DNS or mDNS lookups, no automatic
  scan of new hosts and no reading of the gateway's ARP table. It may not reach that segment, and
  where the same address range is also in use near the server, its probes would reach other devices.
- The report must be fresh: one of a sweep that began more than an hour ago, or that does not say when
  it began, is refused, because its hosts are stored as seen now. What the server learned since the
  sweep began stays: a host it has seen since is not marked gone, and one it found down or gone since
  is not set up. The start time is the sweeping machine's clock, so keep it set right.
- The server's exclusions still apply. They are read before anything is swept and nmap skips them;
  if they cannot be read, nothing is swept. The server also drops excluded hosts from a report.
- A registered network is swept with its own method unless `--method` is given. The `dns` method
  asks the server's resolver, so it is not available with `--local`. A registered network with
  discovery disabled is not swept: the server takes no sweep of it.
- Hosts of the network that did not answer are marked gone, as after a discovery the server runs.
  They are left as they are when the sweep could not have seen them: nmap had no raw sockets (for
  the ping, icmp and arp methods), the network has more than 10000 addresses, no host answered, or
  the report counts fewer addresses than the network has outside the server's exclusions.
- While the server runs its own discovery of the network, it takes no sweep of it: the command
  waits for that to finish, up to six minutes, and then sends the report.
- The report must be the report of the sweep: the server refuses one with hosts outside the network.
- The multicast name sweep (mDNS) still runs on the server, for its own segments.

The same import is available to other tools as `POST /api/v1/discovery/import`, which takes the
output of `nmap -sn -oX`.

#### Browsing local mDNS services

```bash
scanorama discover --local --mdns --network home
scanorama discover --local --mdns 192.168.0.0/24
scanorama discover --local --mdns --network home --dry-run
```

Choose one active registered network by name or give a directly connected IPv4 CIDR.
Both forms use the same server credentials as remote discovery and require a successful
exclusions lookup. Allow local network access if your OS restricts multicast.

By default Scanorama takes a server inventory snapshot before browsing and uploads
the observations for existing hosts. The server checks address ownership against the
snapshot and reports how many hosts were saved or skipped. Use `--dry-run` to
preview the results without requesting a snapshot or uploading any observations.

Multicast questions for catalog services and the DNS-SD service list
(`_services._dns-sd._udp.local.`) reach the whole link. CIDR and exclusion filters
apply to responses. All questions share a four-second window. Scanorama shows
endpoints whose advertised target resolves to the responding address. Models come
from allowlisted TXT fields for each service. Two services on one host may report
different models.

A responder can list types on behalf of other devices. Host details and
`hosts --mdns` show up to 16 unrecognized types from its latest nonempty list
separately, without ports, models or device type points. Scanorama does not
query those names. A report holds up to 1,024 entries, with endpoints first.
When catalogs differ, the server skips unknown endpoints and listings for
known types. The CLI reports both counts. Older servers may reject the
entire report, so upgrade the server before the CLI.
This command runs no nmap sweep and leaves host availability unchanged.

### Host identity

`scanorama hosts` now prints the role and host UUID in place of the two OS columns.
Below each row it prints the server's `shown` candidate for hardware, the OS
and each software product by endpoint. It includes the state and source of
that candidate. A suggestion can be shown while the answer is unidentified.
Use the identity command for other evidence, rejections and disputed choices. An unknown role can accompany accepted hardware. The `--os` filter
accepts an OS family or firmware name such as DSM. The displayed OS comes from the resolved identity.
`hosts --mdns` shows the hardware answer alongside role and stored services. The advertised model stays with its service. Treat labels and service text
as untrusted data.

Use these commands for the complete [identity and decision format](PRODUCT_INVENTORY.md#host-identity-and-decisions).
They print JSON. Keep decision history, rule data and previews private.

```sh
scanorama catalog                 # all products, including local ones when permitted
scanorama catalog apple-iphone-15 # one product and public rules
scanorama hosts identity "$host"
scanorama hosts decisions "$host" --page 1
scanorama hosts decide "$host" decision.json
scanorama local-rules list
scanorama local-rules lookup "$host"
scanorama local-rules preview change.json
scanorama local-rules confirm "$handle"
```

For a first hardware choice, put
`{"action":"select","kind":"hardware","scope":{"type":"host"},"product_id":"apple-iphone-15","supersedes":[]}`
in `decision.json`. To select an OS, use host scope and a known `family`. For example,
`{"action":"select","kind":"os","scope":{"type":"host"},"family":"Linux","product_id":"ubuntu","version":"22.04","supersedes":[]}`.
The product ID or label and the version are optional.

Decisions require host write permission and return the updated identity. After a conflict,
read the host and its decisions again before replacing live IDs. Hidden decisions retain
their IDs in history, with null `kind`, `scope` and target details.

For `change.json`, use the [local rule preview request](LOCAL_RULES.md#api) with the current
revision. Include `target_host` to compare the resolved identity before and after the change.
Use `local-rules lookup` to see the current identity alongside matches and candidates.
Check the impact before confirming with the same credential. Saving requires an authorized
caller, and a server where `api.allow_catalog_writes` is not `false`. A catalog mapping alone says nothing about
installed support. See [contribution impact](PRODUCT_CONTRIBUTIONS.md#inspect-affected-hosts-locally)
for the new `--kind`, `--vendor` and `--acknowledge-name` flags.

Use `scanorama hosts --platforms` to see possible Kubernetes and Talos endpoints
in saved inventory. Each hint shows the matching ports and supporting evidence.
Certificate rules prefer DNS SANs and can use a legacy subject CN for one of
the required names on the same certificate. Other rules use combinations of
open ports and, where required, the OS family. Shared addresses are flagged.
These hints neither verify a certificate chain nor establish cluster membership.


### Scanning

`scan` submits a scan job to the server and waits for the results. One scan job takes up to 100
targets. With more live hosts, `--live-hosts` starts one job per 100 hosts.

`scan`, `discover`, and `profiles test` check job status less often as a run continues.
If the server rate-limits a status check, the command retries within its wait timeout and
honors any `Retry-After` delay. At the deadline, the command makes one final short status check
if the server has not asked it to wait longer. If the job is still running, the command prints its
ID. If it could never read the status, it reports that separately. The same retry policy applies
while reading scan results or waiting to submit a local discovery report.

```bash
# Scan a specific target
scanorama scan --targets 192.168.1.1

# Scan with explicit ports
scanorama scan --targets "192.168.1.1,192.168.1.10" --ports "22,80,443"

# Scan all known live hosts
scanorama scan --live-hosts

# Filter live hosts by OS family
scanorama scan --live-hosts --os-family windows

# Use the built-in Linux profile
scanorama scan --targets 192.0.2.10 --profile linux-server

# Scan types
scanorama scan --targets 192.168.1.1 --type connect       # TCP connect (default, no raw sockets)
scanorama scan --targets 192.168.1.1 --type syn           # SYN stealth (requires nmap raw-socket rights)
scanorama scan --targets 192.168.1.1 --type ack           # TCP ACK firewall mapping (requires raw sockets)
scanorama scan --targets 192.168.1.1 --type udp           # UDP port scan (requires raw sockets)
scanorama scan --targets 192.168.1.1 --type aggressive    # OS + version + scripts
scanorama scan --targets 192.168.1.1 --type comprehensive # Full 65535-port range
```

Port lists can name protocols, for example `T:22,U:161,162`. Connect scans use the TCP
entries and reject a UDP-only list. SYN scans can run both protocols when nmap has raw-socket rights.

A target list can include IPv4 and IPv6 addresses and CIDRs. A mixed scan runs nmap once per
family under one timeout. If either run fails, the scan reports a failure. Use an IPv6 address or
CIDR to select IPv6, since hostname targets use nmap's default IPv4 resolution.

Range scans skip the network and broadcast addresses of registered IPv4 networks with prefixes
shorter than /31. To scan one of those addresses, enter it as a separate target. The automatic
skips do not appear in the list of user exclusions.

For discovery and port scans run by the server, an address that stays assigned to an active local
interface can supply the scanner's MAC address and vendor. Imported reports use the evidence in the report.

#### Scanning from another machine (remote scans)

The server can only scan what it can reach. `scan --local` runs nmap on the machine you are at,
for example a laptop plugged into another network segment, and sends nmap's report to the server. The
server stores what the report says: the hosts that answered, their ports, services and OS, and the
output of nmap's scripts. The scan is listed with the origin **Remote**.

That machine needs only the `scanorama` executable, `nmap`, the server's URL and an API key that may
create scans. With `SCANORAMA_SERVER_URL` set no config file is needed:

```bash
export SCANORAMA_SERVER_URL=https://scanorama.lan:8080
export SCANORAMA_API_KEY=sk_live_abc123...

# TCP connect scan of the segment this machine is on (no root needed)
scanorama scan --local --targets 10.0.5.0/24

# SYN scan: needs raw sockets. -E keeps the two variables above for the root process.
sudo -E scanorama scan --local --targets 10.0.5.0/24 --type syn --ports 1-1024

# Rescan, from here, the hosts the server already knows are up
scanorama scan --local --live-hosts
```

- The server's exclusions still apply. They are read before anything is scanned and nmap skips them;
  if they cannot be read, nothing is scanned. The server also drops excluded hosts from a report.
- Before nmap runs, the command asks the server to mark its inventory, and it sends that mark back with
  the report. Results for an address that changed hands after the mark (another device took it, or the
  host moved away and back) are left out, as for a scan the server runs: the report describes a device
  that may no longer be at that address. If the server gives no mark, nothing is scanned.
- `--profile` is not available with `--local`: give `--type` and `--ports`.
- `--timeout` limits how long nmap may run. Without it the limit is estimated from the number of
  ports and addresses, up to one hour.
- A request may be at most the server's `api.max_request_size` (10 MB unless configured), a little
  less for the report itself. Scan a network whose report is larger in parts.
- If the server does not take the report (it is down, or the connection drops) or takes it and fails
  to store it, the report is saved in a file and the command to send it later is printed.
  `--local --report FILE` sends that saved report of the given targets without running nmap:

  ```bash
  scanorama scan --local --report /tmp/scanorama-scan-123.xml --targets 10.0.5.0/24 --type syn --ports 1-1024
  ```

  The saved file is nmap's XML followed by the server's mark from before the scan, so a report sent
  days later is still judged by what changed since the scan. An nmap report made any other way has no
  mark and is refused; run the scan with `scan --local` instead.

- A host's status and last-seen time count from when the scan ran, not from when the report arrives. A
  host the report found up is last seen at the time nmap had its answer, and one the server has seen
  since keeps the later time. What the server learned after the scan stays: a host that got another
  status since, that discovery missed again since, or whose ports a later scan probed, is left as it is,
  and so is a host found down that was seen since. The ports of the report are stored all the same when
  they are certain to be the host's: the state found last counts, whichever report arrives first. The
  scan itself is listed as completed when nmap ended. The port rows of a report carry the time of the
  scan, its banner and certificate rows the time they were stored.
- The ports of such a late report are stored only when the address did not change hands and the MAC in
  the report is the host's, or neither is known. A scan through a router sees no MAC, so its late
  report changes nothing for a host whose MAC the server knows. Send those reports soon after the scan.
- The times in a report are those of the scanning machine's clock. If that clock is behind, a fresh
  report looks old and hosts the server learned something about in that span are left as they are; if it is
  ahead, a late report can replace what the server learned in that span. Keep the clock set right.
- Send a saved report to the server that gave its mark. Another server, or the same one after its
  database was rebuilt, cannot tell which addresses changed hands since the scan.

- The report must be the report of the scan: when every target is an address or a CIDR, the server
  refuses a report with hosts outside them.
- A scan may cover at most 65536 addresses, as on the server; a larger one is refused before nmap runs.
- Like a scan the server runs, a remote scan does not record MAC addresses; those come from discovery
  (see [remote discovery](#discovering-from-another-machine-remote-discovery)).
- After the import the server does not probe the hosts itself: no banner grabbing, SNMP, DNS or mDNS
  lookups, and no smart-scan stage. It may not reach that segment at all, and where the same address
  range is also in use near the server, its probes would reach other devices and be stored on the
  scanned hosts. Device types and alerts still use the stored results. The inventory uses those
  results when it calculates a knowledge score. A
  scan you start on the server later, or a schedule, treats these hosts like any other: discovery of a
  network the server cannot reach marks them gone after a few runs.
- The inventory has one host per address. When the scanner sees a MAC address (it is on the hosts'
  own segment and runs as root) and the server has another one stored for that address, the results for
  that host are left out: the scanner reached another device. Without a MAC on either side the server
  cannot tell, so do not send scans of a segment whose addresses the server also sees as other devices.

The same import is available to other tools: `GET /api/v1/scans/import/snapshot` before nmap runs, then
`POST /api/v1/scans/import` with the output of `nmap -oX` and that snapshot.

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

### Settings & Retention

```bash
# List runtime settings (including retention.auto_purge_days and retention.max_scan_history)
scanorama settings get

# Remove finished scan results, discovery runs, host status/timeout events, and webhook logs after 365 days
scanorama settings update --key retention.auto_purge_days --value 365

# Set both limits to 0 to keep everything.
scanorama settings update --key retention.auto_purge_days --value 0
scanorama settings update --key retention.max_scan_history --value 0
```

Cleanup runs at server startup and every hour. New installations default `retention.auto_purge_days`
to `365` and `retention.max_scan_history` to `0`. Upgrades keep both saved values.
The age limit covers scan results, discovery runs, and event logs. The per-host limit
applies only to scan results. Zero turns off each limit independently. Hosts, names, current
ports and services, user decisions, pending alerts, and each network's latest discovery run (with
its diff events) are kept. See [Data retention](CONFIGURATION.md#data-retention).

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
| **System** | `GET /api/v1/health`, `/liveness`, `/status`, `/version`, `/metrics`, `/admin/status`, `/admin/workers`, `/admin/logs`, `GET/PUT /api/v1/admin/settings` |
| **Hosts** | `GET/POST/DELETE /api/v1/hosts`, `GET/PUT/DELETE /api/v1/hosts/{id}`, `GET /api/v1/hosts/{id}/scans` |
| **Scans** | `GET/POST /api/v1/scans`, `GET/PUT/DELETE /api/v1/scans/{id}`, `/results`, `POST /start`, `POST /stop` |
| **Discovery** | `GET/POST /api/v1/discovery`, `POST /import`, `GET /compare?run_a=&run_b=`, `GET /{id}/diff`, `POST /{id}/start`, `POST /{id}/stop` |
| **Networks** | `GET/POST /api/v1/networks`, `/stats`, `/{id}/enable`, `/{id}/disable`, `/{id}/rename`, `/{id}/discover`, `/{id}/scan`, `/{id}/exclusions` |
| **Exclusions** | `GET/POST /api/v1/exclusions`, `DELETE /api/v1/exclusions/{id}` |
| **Profiles** | `GET/POST /api/v1/profiles`, `GET/PUT/DELETE /api/v1/profiles/{id}`, `POST /api/v1/profiles/{id}/clone` |
| **Schedules** | `GET/POST /api/v1/schedules`, `GET/PUT/DELETE /api/v1/schedules/{id}`, `/enable`, `/disable`, `/next-run` |
| **Auth** | `GET/POST/DELETE /api/v1/auth/session`, `/auth/oidc/login`, `/auth/oidc/callback`, `/auth/sessions`, `GET/POST /api/v1/apikeys`, `PUT/DELETE /api/v1/apikeys/{id}` |
| **WebSockets** | `GET /api/v1/ws` (general events), `GET /api/v1/ws/scans` (scan progress), `GET /api/v1/ws/logs` (live logs) |

Admins can manage keys in **Admin → API keys** or through the REST API. You can also run
[`scanorama apikeys`](#api-keys) on the server host to manage keys directly in the database.
REST API writes require authentication to be enabled. A key cannot demote or revoke itself
over the REST API, including through a browser session it started.

`/api/v1/discovery/compare` returns `new_hosts`, `gone_hosts`, `changed_hosts`, and
`unchanged_count`. `gone_hosts` has the hosts that went away after run A and were still gone when run B
ended. Comparing a run with itself short-circuits to all-unchanged; comparing runs
from different networks returns `422`.

### Request and response fields

The API returns 400 for unknown fields in JSON request bodies.

- **Hosts** — Set `notes` on update and use `tags` for labels. Omit `description` and `metadata`.
  Send `ip_address` on create only. Read `discovery_method` for how Scanorama found a host and `/hosts/{id}/scans` for its scan history.
- **Schedules** — Omit `description`, `max_run_time`, `retry_delay`, `retry_on_error`, `max_retries`,
  `notify_on_fail`, `notify_emails`, `detect_os` and `options`. Use `?enabled=true` or `?enabled=false` to
  filter schedules. The response includes the run counts and, when recorded, `last_duration` in
  nanoseconds.
- **Discovery jobs** — Send `networks` as the target and omit `name`. Use the job ID to
  identify a run. Use `tcp` in place of `tcp_connect` for discovery, networks and schedules,
  including CLI flags and discovery config files.
- **Alert rules** — Set either `host_id` or `tag`. Rules can't target a group, so omit `group_id`.
- **Profiles** — Omit `tags` and `default` on create and update. In responses, `default` means
  the profile is built in. Read `scripts` for the list of scripts. Use `/profiles/{id}/clone` to copy a profile.
  Use `linux-server` and `windows-server` for the built-in Linux and Windows profiles. Both cover
  servers and workstations. In v1.0, the unmodified built-in workstation profiles and the Linux
  Standard and IoT / Embedded templates are retired. Existing scan schedules switch to Linux
  for `linux-workstation` and `template-linux-standard`, Windows for `windows-workstation`,
  and Device identification for `template-iot-embedded`. If the replacement is missing,
  the schedule uses automatic profile selection. Schedules moved from the two templates check
  more ports, UDP included, and need raw-socket rights for nmap. Historical scan jobs retain their configuration
  and results. The profile ID is cleared when its profile is deleted.
  Only `template` belongs inside `timing`. Send `max_retries`, `host_timeout` and `scan_delay` at
  the top level. The API rejects other nested timing fields, including RTT limits and `max_scan_delay`.
  Requests and responses use duration strings for both fields. Clients that read nanosecond counts
  from responses must now parse strings. A zero duration is omitted from responses.

  For example, `{"host_timeout":"1m30s","scan_delay":"250ms"}` gives nmap up to 90 seconds per
  host and spaces probes 250 milliseconds apart. The overall scan deadline still applies. Set
  `host_timeout` to `"0s"` to use that deadline for each host. A positive timeout must be a whole
  number of milliseconds up to 30 minutes. The scan delay must be between zero and 60 seconds.
  Invalid values return 400. Existing profiles above the host limit run with a 30-minute cap.
- **Scans** — `/scans/activity` has been removed. Omit `tags` and `schedule_id` on create and update. Omit `options` on create.
  On update, `targets`, `options` and `os_detection` only check for conflicts with a started
  scan. They do not change its configuration. The list and export endpoints ignore `?tag=`.
  Scan results include `hostname` when a display name is available. For service versions and
  banners, use the host's service details.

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

Send one JSON object per `filter` parameter. A group contains only `op` and `conditions`.
A single condition contains `field`, `cmp`, and `value`. Include `value2` only with
`between`, which requires both values. The API returns HTTP 400 for misplaced, unknown,
or repeated keys or for content after the JSON object. Errors for nested conditions
include their positions, starting at zero.

The `search` parameter matches IP addresses, any name the host can be shown under, and the
name or maker of the hardware shown in the Device column. Global search uses the same host
matches. The `vendor` parameter matches either the network adapter vendor or the maker of the
shown hardware. Both parameters match case-insensitive substrings.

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
