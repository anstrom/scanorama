# Scanorama

[![CI](https://github.com/anstrom/scanorama/actions/workflows/main.yml/badge.svg)](https://github.com/anstrom/scanorama/actions/workflows/main.yml)
[![Security](https://github.com/anstrom/scanorama/actions/workflows/security.yml/badge.svg)](https://github.com/anstrom/scanorama/actions/workflows/security.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/anstrom/scanorama)](https://goreportcard.com/report/github.com/anstrom/scanorama)
[![codecov](https://codecov.io/gh/anstrom/scanorama/branch/main/graph/badge.svg)](https://codecov.io/gh/anstrom/scanorama)

Scanorama finds the devices on your networks and keeps an inventory of them. It runs `nmap` on demand
or on a schedule, stores the results in PostgreSQL, and shows you what each host is, what it runs and
what has changed since the last scan.

It is a single Go binary with the web UI and database migrations built in. Install it on a Linux host
next to PostgreSQL and `nmap`.

![Scanorama home page: every network as a building with one window per address](docs/images/home.png)

## What it does

- **Discovery:** finds hosts by ARP, ping, TCP probe or reverse DNS. You can compare any two runs to
  see which hosts are new, changed or gone. Hosts that disappear are marked `gone` and kept.
- **Inventory:** collects MAC vendor, operating system, open ports, service banners, HTTP titles, TLS
  certificates, DNS, mDNS and SNMP details for each host. You can filter, group and tag hosts, and
  [show several addresses as one device](docs/PRODUCT_INVENTORY.md#one-device-with-several-addresses).
- **Identification:** works out the device type and matches hardware, operating systems and software
  against a [product catalog](docs/PRODUCTS.md). When the evidence doesn't settle the exact model, it
  says so. You can review the evidence and correct any answer.
- **Port scans:** `connect`, `syn`, `ack`, `udp`, `aggressive` and `comprehensive` scans, with reusable
  profiles and a diff between scans.
- **[Smart Scan](docs/PRODUCT_INVENTORY.md#device-checks-in-smart-scan):** works out what is missing for
  a host and runs only the checks that fill the gap.
- **Schedules:** runs discovery and scans on cron schedules. You can also
  [refresh the whole inventory](docs/CLI.md#inventory-refresh) with one API call.
- **Remote scans:** `scanorama scan --local` and `scanorama discover --local` run `nmap` on your own
  machine and send the report to the server, for
  [networks the server can't reach](docs/CLI.md#scanning-from-another-machine-remote-scans).
- **Exclusions:** addresses you exclude, globally or per network, are left out of every discovery and scan.
- **Alerts and metrics:** alert rules, webhooks, and Prometheus metrics at `/metrics`.
- **Access control:** API keys and optional OpenID Connect sign-in (tested with Microsoft Entra ID), with
  `admin`, `operator` and `readonly` roles.

![Scanorama Hosts Inventory](docs/images/hosts.png)

## Quick start

You need Linux, **PostgreSQL 15+** and **nmap 7.80+**.

### Install a package

Download the latest `amd64` or `arm64` package from
[GitHub Releases](https://github.com/anstrom/scanorama/releases).

On Debian or Ubuntu, the package sets up the database and starts the service:

```bash
sudo apt-get install ./scanorama_<version>_linux_amd64.deb
```

On RHEL or Fedora, set up the database yourself:

```bash
sudo dnf install ./scanorama_<version>_linux_amd64.rpm
sudo postgresql-setup --initdb && sudo systemctl enable --now postgresql
sudo -u postgres scanorama setup
sudo systemctl enable --now scanorama
```

### Build from source

You also need Go (version in `go.mod`), Node.js (version in `.nvmrc`) and `make`.

```bash
git clone https://github.com/anstrom/scanorama.git
cd scanorama
make dist            # builds the web UI and embeds it into build/scanorama
sudo make install    # installs systemd unit, /etc/scanorama, nmap setcap, and DB
```

### Open it

The web UI is at `http://127.0.0.1:8080` and the API docs are at `http://127.0.0.1:8080/swagger/`.

Scanorama runs as an unprivileged `scanorama` user. The installer gives the `nmap` binary the network
capabilities it needs for SYN scans, OS detection and ARP discovery (`CAP_NET_RAW`, `CAP_NET_ADMIN`) and
for RPC and IKE checks (`CAP_NET_BIND_SERVICE`). The [deployment guide](docs/DEPLOYMENT.md) covers remote
access, TLS, authentication and upgrades.

### Coming from a pre-1.0 version

- Version 1.0 needs a [fresh installation](docs/DEPLOYMENT.md#migrations); it can't upgrade a pre-release
  database.
- Host responses in the API carry `identity` in place of `products`, and the output of `scanorama hosts`
  has changed. See the [client changes](docs/PRODUCT_INVENTORY.md#pre-10-client-changes).
- Check your [configuration and rule files](docs/DEPLOYMENT.md#pre-10-inventory-settings).

## Command line

The same binary is a client for a running server. Set `SCANORAMA_API_KEY` if authentication is on.

```bash
scanorama networks add --name office --cidr 192.168.1.0/24 --method arp
scanorama discover --network office
scanorama scan --targets 192.168.1.0/24 --ports "22,80,443" --type syn
scanorama schedule add-discovery "nightly" "0 2 * * *" office
```

The [CLI and API reference](docs/CLI.md) has every command, REST examples and the filter syntax.

## AI assistants (MCP)

`scanorama mcp` lets an MCP client such as Claude Desktop or Claude Code read your inventory and help
identify unknown hosts.

```bash
claude mcp add scanorama --env SCANORAMA_API_KEY_FILE="$HOME/.config/scanorama/api-key" \
  -- scanorama mcp --server https://scanorama.lan
```

It is read-only unless you start it with `--allow-writes` (inventory edits), `--allow-scans` or
`--allow-catalog-writes` (private catalog changes). A hosted assistant receives the inventory details it
reads, so see [MCP setup and privacy](docs/MCP.md) before you connect one.

## Unknown products

If you recognize a product that Scanorama doesn't, you can:

- **Keep it private:** save a [local rule](docs/LOCAL_RULES.md) in the web UI's Products page or
  [through an assistant](docs/MCP.md#remember-a-product-on-this-installation). It stays on your
  installation. Saving needs authentication and `api.allow_catalog_writes: true` on the server.
- **Share it:** [contribute a match](docs/PRODUCT_CONTRIBUTIONS.md) to the public catalog.

## Development

```bash
make dev-setup   # install Go tools, npm deps, and git hooks
make dev         # start dev Postgres (Docker), Go backend (:8080), and Vite UI (:5173)
make test-unit   # Go unit tests (no DB required)
make test        # full Go test suite including integration tests
make ci          # format, vet, lint, unit tests, frontend checks, swagger drift
```

The backend is Go and the web UI is React and TypeScript. Docker is only used for the development and
test databases. The published container images can't run SYN or OS scans
([#554](https://github.com/anstrom/scanorama/issues/554)).

[CONTRIBUTING.md](CONTRIBUTING.md) covers setup, project structure, tests and commit rules.

## Documentation

| Document | Contents |
|---|---|
| [Deployment](docs/DEPLOYMENT.md) | Packages, systemd, PostgreSQL, `nmap` privileges, TLS, monitoring, upgrades |
| [Configuration](docs/CONFIGURATION.md) | Every setting, environment variables, single sign-on, reloading |
| [CLI and API](docs/CLI.md) | Commands, REST API, WebSockets, filter syntax |
| [MCP server](docs/MCP.md) | Client setup, flags, tools, privacy |
| [Product inventory](docs/PRODUCT_INVENTORY.md) | How Scanorama identifies devices, operating systems and software |
| [Supported products](docs/PRODUCTS.md) | The catalog of hardware, operating systems and software |
| [Local rules](docs/LOCAL_RULES.md) | Private product rules for your installation |
| [Product contributions](docs/PRODUCT_CONTRIBUTIONS.md) | How to add a product match to the public catalog |

## License

MIT, see [LICENSE](LICENSE). Apple model identifiers and names come from AppleDB under its
[MIT license](internal/productrules/LICENSE.appledb).

The embedded MAC vendor snapshot (`internal/oui/oui.tsv.gz`) is derived from the public OUI
registries (MA-L, MA-M, MA-S, IAB) published by the IEEE Registration Authority, as packaged by
Debian's `ieee-data`.
