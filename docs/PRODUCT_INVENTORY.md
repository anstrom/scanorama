# Product inventory

On **Hosts**, read **Device**, **OS** and **Software** separately. Open a host
and go to **Products** for the evidence, decisions and history. The table and
details use the same [host identity](#host-identity-and-decisions).

## Pre-1.0 client changes

Keep the `/api/v1` prefix. Update generated clients from the [API schema](swagger/swagger.json).

| Previous operation or field | Replacement |
| --- | --- |
| `/devices`, `/devices/{id}`, attach or detach at `/devices/{id}/hosts/{host_id}`, host `device_id` and `device_name` | Use the host UUID and `/hosts/{id}`. Separate device records and attachments have no equivalent. |
| Host `products[]`, `device_suggestions_disabled`, GET `/hosts/{id}/products` | Read `identity.hardware`, `identity.os` and `identity.software[]` on the host. Use each answer's `state`, `product_id`, `label`, `description`, `suggestion_state` and `suggestions`. Top-level `hardware` still means physical or virtual. |
| PUT or DELETE `/hosts/{id}/product`, POST `/hosts/{id}/identities/manual` or `/hosts/{id}/identities/decisions` | POST [a decision](#host-identity-and-decisions) to `/hosts/{id}/identity/decisions`. Replace `confirmed` with `select`, use `reject` for one target or `unknown` for hardware. Undo with `revoke`. |
| GET `/hosts/{id}/identities` and observation import responses | Replace `current` with the host's `identity` and fetch `decisions` via GET `/hosts/{id}/identity/decisions`. Read observations directly in `history[]` without the `observation` wrapper or `claims`. Use `findings[].events[].decision_ids` to trace choices. The `claim_id` field is gone. |
| GET `/products` or `/identity/catalog` | GET `/catalog/products` or `/catalog/products/{id}`. Use `vendor` for the manufacturer and check `kind` before selecting a product. |
| `/private-catalog`, including `/hosts/{id}`, `/preview` and `/confirm` | Use the same suffixes under [`/local-rules`](LOCAL_RULES.md#api). Lookup returns scoped answers and `user_decided` in place of a single match and `manual`. |
| POST `/products/contributions/preview` | POST `/catalog/contributions/preview`. Both this and MCP `preview_product_contribution` take `target` and `vendor` in place of `host_id` and `manufacturer`, plus `kind`. Review the [new export](PRODUCT_CONTRIBUTIONS.md) before sharing. |

For a selection, send `kind`, host or endpoint `scope` and a product's own
`product_id` or an unlisted `label`. An OS selection needs `family` unless it names catalog firmware.
Replace `verdict` and `basis_observation` with `action` and a `supersedes`
array of decision IDs, empty for a first choice.

**CLI.** Use [`hosts identity`, `hosts decisions` and `hosts decide`](CLI.md#host-identity)
for JSON. The `hosts` table now shows role and UUID with answers below each row.
For `contribution-impact`, replace `--manufacturer` with `--vendor`, supply `--kind`
and repeat `--acknowledge-name` for each acknowledged public label.

**MCP.** Read [`untrusted.identity`](MCP.md#host-identity-and-decisions) on host
results in place of separate OS fields. Use `list_identity_decisions` for history
and `decide_host_identity` to write. Replace `get_product_match` with `lookup_local_rules`
and `list_private_rules`, `preview_private_rule` and `confirm_private_rule` with
[`list_local_rules`, `preview_local_rule` and `confirm_local_rule`](MCP.md#remember-a-product-on-this-installation).

## Linux distribution from SSH

A current OpenSSH greeting can name the Linux distribution that packaged the
server. On a general-purpose computer or a host whose type is still unknown,
this can fill in the OS or refine an nmap answer of Linux when one of its
matches names only a Linux kernel. The nmap guess stays in the technical
details. Look under **Products** for the evidence and under **Ports and
services** for the greeting. The greeting belongs to the listener, which may
be served by a container or forwarded from another machine.

Scanorama shows a Debian release when the package revision includes it. For
Ubuntu, it shows a release only when the OpenSSH version and package revision
match a catalog entry verified in the Ubuntu archive.

## Nmap service details

When a service probe reports a recognized distribution or a software
identifier, Scanorama can use it in **Products**. A distribution belongs to
the responding listener and can supply the same kind of OS evidence as an
SSH greeting. A software identifier can supply a version when the scan
leaves its service version empty.

For a small set of reviewed Nmap matches, Scanorama keeps the service name
and ignores the product, version and any OS or software identifiers from that
reply. This also applies to stored scans. Independent replies can still
identify the product on the same port.

## Certificate subjects

The certificate details on the host page show the organizations and units
listed in the subject. These are separate from the certificate issuer and
DNS names.

## Plugin observations

The [local collection engine](PRODUCT_ARCHITECTURE.md#collecting-device-evidence-after-a-local-scan)
groups the values from one reply into one observation. It supplies the host
ID, observed address and port, plugin ID, receive time and reviewed parser
references. A decoder can only emit declared capabilities. An invalid value
rejects the whole reply. The combined text limit is 4096 bytes.

The [inventory writer](../internal/db/plugin_observations.go) records each
reply in `identity_observations` with state `collected`. The row retains
the scan network ID if that network contains the address at collection.
Later network deletion leaves that provenance intact.
A host assertion has port zero and an empty transport. A TCP or UDP
observation belongs to a single listener. These records are separate from service
banners, product claims and operator decisions.

Immediately before each exchange, the runner captures an ownership snapshot.
The writer locks the host and rejects a reply if the address changed hands
since that snapshot, even if the original owner has it again. An unresolved
MAC conflict also blocks a write, except on a floating address. The scan's
MAC alone cannot vouch for a subsequent reply.

`CurrentPluginObservations` reads a batch of hosts in one database query.
It selects the newest complete reply per host, address, source and
endpoint within the inventory observation window (30 days by default).
Retiring an address invalidates earlier observations there. A listener
closure invalidates earlier replies on that transport and port, including
those collected after an `open|filtered` result. Summarized closures cover
registered ports and previously collected endpoints. An explicit result
takes precedence. A later valid reply can establish new evidence.

A late reply can remain in history without becoming current. Timeouts,
missing coverage, filtered ports, unrelated banner updates and offline
recognition never renew prior evidence. The writer reports only committed
changes to current evidence. After the initial score calculation and all
collectors finish, Scanorama refreshes knowledge and device type for changed
hosts before running the Smart Scan hook.

## Recognize a device from a reply

A reviewed source can supply named fields for exact matching. Every required
field must appear in **one current reply**. Scanorama compares strings exactly,
including case. Quote numeric-looking identifiers in YAML. A partial reply
cannot borrow a field from another endpoint, host or earlier observation.
Reclassifying stored replies runs offline and preserves the collection time.

Device role and hardware model use independent rules. The
[role catalog](../internal/productrules/device.yaml) assigns points once per
matching rule, even if several endpoints report the same values. When a title
repeats the same keyword for that role, only the higher score counts. The
[model catalog](../internal/identity/assets/device_hints.yaml) accepts
`structured_hints` only for sources reviewed to report host hardware.
An ordinary service response cannot suggest a host model. The one exception
is an advertised mDNS service (`mdns.service`): a rule must name both its `type`
and its `model` to identify an exact model. A `service_family` rule may match
the type alone when the service identifies a hardware family, as with Adax
heaters. Never add such rules for a type that can describe
another device, such as `_ipp._tcp`, where a print server advertises the models
of its printers.

For example, this synthetic entry under a device uses a test-only source.
A second model can use a different board value and hardware catalog ID.

```yaml
structured_hints:
  - id: lab-speaker
    product: devialet-dione
    match:
      source: lab.device
      fields: {platform: Audio, board: D1}
```

The host list and details show the source from `identity.hardware.evidence`.
A reviewed match on a structured device model can be accepted automatically.
Conflicting models need review. Saved decisions and rejections take precedence.

## Roon Server

Scanorama recognizes Roon Server when a host sends a valid SOOD reply with the
Roon Server service ID from UDP port 9003. A local scan can check that endpoint
when it reports the port open or `open|filtered`. Smart Scan plans a separate
Roon discovery check when TCP port 9330 is open or there is a previous reply in
the past 90 days of the current address period. After a reply it waits at least
seven days before checking again. Rejecting Roon Server, giving it a version,
or choosing different software on that endpoint stops the check. Confirming
Roon Server without a version still lets Scanorama refresh the release. A host
whose scans have missed TCP 9330 can be discovered when a later scan covers it.

The host lists Roon Server under software at the responding endpoint. A
recognizable release includes its version and build. Scanorama keeps those
details and the ports, and discards the server name and unique ID.

## UniFi access points and gateways

When a local scan reports UDP 10001 as open or `open|filtered`, Scanorama
can send one unicast Ubiquiti discovery request to that same IPv4 address.
Imported reports never trigger this request. The interface in the reply
must match the target. The reported name and MAC cannot rename or reassign
the host, and bridge firmware stays separate from host firmware.

The shared discovery port and vendor alone cannot establish the device role.
The AP bridge platform and description support an access point classification.
The **U6-LR** model requires platform `UFP-UAP-B`, chipset
`MT7622_SOC` and board `a620` together. An unknown board leaves the model
unresolved. Look for **UniFi discovery** in **Products**.

For a gateway, the exact model code or the platform alone can identify a
[Dream Router 7](https://techspecs.ui.com/unifi/cloud-gateways/udr7)
(`UDR7`) or [Dream Machine Pro](https://techspecs.ui.com/unifi/cloud-gateways/udm-pro)
(`UDM-Pro` or [`UDMPRO`](https://tnware.github.io/unifi-controller-api/reference/devices/#udmpro)).
These codes also support the router role. If both fields are present they
must agree. An unfamiliar explicit code can appear as a reported model.
An unfamiliar platform alone cannot establish a model.

## Device checks in Smart Scan

Smart Scan asks for open ports first, then for the services on them, the host
name and the device. OS detection comes last. It runs automatically only when
the device can have a general-purpose OS or its kind is still unknown, the host
hasn't reported its OS itself, and the last detection is missing or due for
renewal. If several addresses are joined into one device, one that is known to
need no OS scan settles it for all of them. Port and service checks never detect the
OS, even if the profile they use does. You can still request an OS scan for
selected hosts.

A full Smart Scan run checks one host in order and can repeat a recent check.
It respects network exclusions and saved user decisions. After each check,
the run waits for the scan and its follow-up collection to finish before
choosing the next one. If a check fails, the run records the failure and
continues with the remaining checks that apply. An operating system check is
skipped when the host reports its OS directly or runs embedded firmware.

If a completed check gets no reply from the host, Smart Scan makes one quick
discovery check for the run. It uses ARP on the local network (neighbor
discovery for IPv6) and ping elsewhere. If the host doesn't answer, the run
ends normally and leaves the remaining checks unstarted. This does not change
the host's status or remove anything already known about it.

Only one run can be active for a host. The run checks a limited set of ports.
Scanning all TCP ports is a separate action. You can stop a run, and a server
restart marks any unfinished run as interrupted. Scanorama keeps the five
most recent runs per host and removes them when the host is deleted.

In the web UI, **Smart Scan** on a host starts a run and opens it beside the
host's details. Closing that panel doesn't stop the run. **Show the last Smart
Scan** opens the latest report again without starting a new run.

The **Scans** page lists all checks of one Smart Scan of a host as one row, with
the device's name, one result and the whole duration. Clicking it opens the host
with the report of that Smart Scan or, if that is gone, with its last check. This applies however
the Smart Scan started: from the host, for several hosts, by a refresh, by a
schedule or as an automatic follow-up. **Started by** says who or what that was.
Of the scans made before an upgrade to the version that added this, only those
in a stored run are grouped. The others stay rows of their own that name the
check. Who started them is known only for automatic scans and those of another
scanner.
API clients get the same rows with `combine_smart_scans=true` on
`GET /api/v1/scans`; without it, every check is an item of its own.

API clients start a run with `POST /api/v1/smart-scan/hosts/{id}/run`, poll the
same URL with `GET`, and stop with `DELETE` and the run's ID in `run_id`. `GET`
answers 204 without a body for a host that never had a run. With `run_id` it
returns that run, or 404 once its report is gone. If another run has followed
the given one, the stop is refused and the newer run goes on. A refusal to start or stop gives a `reason`, and names the run it is
about, if any. The report gives the latest
answer, each check's outcome, and what changed after the run finished. A
change with an empty value and a previous value means the item was removed.

Smart Scan looks for regular port coverage in the address's current ownership
period. It records coverage when the host's results are stored. Port expansion
and full TCP scans count when at least one port was probed. Other scans count
when they checked at least 100 ports, except for OS detection, identity,
device identification, and service scans. A timed-out host does not establish
coverage. Coverage survives scan history cleanup. After upgrading, an address
may get a port scan if its old history could not establish coverage. Schedules
that fill gaps include addresses that need this scan even when their scores
are high.

OS detection includes known open TCP ports on the address alongside its
configured ports.

Smart Scan chooses the next check after the host's running checks finish. Full
TCP scans and timing samples run in the background and don't hold it back.

If a full TCP scan or timing sample finds a known open TCP port closed,
Scanorama waits 31 seconds for connection rate limits to clear and checks
the affected ports again with a slower connect scan. A confirmed refusal
closes the port. A filtered or missing result leaves its state as it was.
The recheck has up to 90 seconds within the job's remaining time. If it
doesn't finish, the prior port state stays in place. The speed measurement
uses only the original scan.

When a Smart Scan stage would run a UDP-only port list as a connect scan and
the scanner lacks raw-socket access, it uses the stage's default TCP ports.
The stage preview explains the fallback.

For a confidently inferred router, Smart Scan checks UDP 10001 when
the adapter maker is Ubiquiti or unknown. A current adapter sighting
takes precedence over the maker in the host list. A previous discovery
reply within 90 days during this address assignment can also qualify the host.

For an HP printer with TCP 631 open, Smart Scan can ask for the model and
firmware version. A shared print queue alone doesn't qualify a computer.
A printer with another maker's adapter needs an HP printer banner and
either the printer role or open TCP 9100. An unfamiliar model can appear
as the text the printer reported.

Cast device information uses one HTTPS request to TCP 8443. It applies when
that port is open and the host advertises Cast, a service probe identifies
Cast on TCP 8443 or 8009, or both TCP 8008 and 8009 are open. TCP 8008
helps find the device. The information request only uses TCP 8443.

AirPlay device information reads `/info` on TCP 7000. It needs that port
to be open and an AirPlay or AirTunes advertisement or a service reply
identifying AirPlay, AirTunes or RAOP on TCP 7000.

These checks record the name, manufacturer, model and firmware the receiver
reported. Firmware appears as the host's system version when the reply names
the same hardware product that Scanorama identified and the catalog marks it
as embedded. A device can answer both checks in one Smart Scan.

Hue bridge information sends one HTTP GET to `/api/config` on TCP 80
without signing in. It needs that port to be open and either a Hue mDNS
advertisement, a Hue bridge service fingerprint, or the title
“hue personal wireless lighting” on that port. It records the model,
software build number and API version.

For all three HTTP checks, a redirect, client error or unusable reply delays
that check for seven days at the host's current address assignment. A timeout,
connection failure, interrupted exchange or server error allows a later run
to retry. An automatic follow-up waits seven days after a successful reply.
A Smart Scan run can ask again for a fresh reply.

A current exact or reported model ends the printer check. A user decision,
including **Unknown**, also ends the Cast, AirPlay and Hue checks. UniFi can still
refresh interface links if the device last answered discovery between 7
and 90 days ago during this address assignment. Setting or confirming the device type skips full identification.
Smart Scan can still check the model using the type you chose.

A stage you request for a host also waits for running identification. Each
check has its own seven-day retry interval for the current address assignment,
also on identified hosts. A port that opens after a service scan lets the next
one run sooner. A full identification scan
can cover several plugin ports but run at most two plugins, so it has separate
history. Full identification waits only if the previous full scan covered
all the ports and protocols needed now. A refresh tries each variant at
most once per host while it holds the address.

### One device with several addresses

Select two or more rows in **Hosts** and choose **Join**. On a host page,
choose **Join** under **Addresses** and search for another address or name.
Review the selection and confirm. Joining two devices combines existing manual
joins. Addresses linked by a report still depend on that report. A floating, vacated, cluster or service address cannot join.

The host list shows one row per device. Search for any address or filter
by its network. Each filter condition can match a different address on the
same device. An **is not** condition excludes a device if any address has
the value. **Active** includes only devices with no paused addresses.
**No MAC conflicts** requires every address to be free of pending conflicts.
The addresses section on each host page lists open
services under the address where they were seen. Follow an address to edit
its record. Each address keeps its URL, names, notes, tags, settings, scan
results and history. Scans, exclusions and Smart Scan still use individual
addresses. Home, group pages and network totals count devices. The map
still shows individual address cells. Bulk changes apply to every address
of the selected devices. Review the address list before deleting.

Choose **Separate** beside one address or **Separate all** to undo a join.
Scanorama won't join separated addresses automatically again, but you
can join them at any time. Manual choices
follow the host across changes of address or MAC. A different host taking
the old address starts without the previous membership. Separating a
reporting host leaves other confirmed interfaces together. **Also at**
lists confirmed addresses outside the device and offers **Join**.

Use **Merge** for duplicate records when you want to move the history to
one host and delete the other record. The survivor keeps its own join or
separation. If it has neither, it takes the other record's choice. Two
joins combine both groups. Use **Join** to keep both records.

The list uses the lowest member UUID as a stable link and tie-breaker.
Each host is identified independently. For each of name, type, model and
OS the latest user decision wins. Existing names and types without
decision dates tie. Automatic names follow the configured source order,
inferred types use confidence, and accepted products outrank reported
models. With no established answer, a visible suggestion can supply the
label. The most recent observation wins, followed by the strength of the
suggestion and the host UUID. If the winner is only a product family, the
device shows a model of that family from another address instead, however
old, unless a user chose the family or only a weaker kind of answer names
the model. A suggestion never establishes identity.
OS applicability uses the chosen model and the user-set or independently
identified role of the address that supplied the displayed type. If that
address has no independent role, the strongest independent classification
among the other addresses wins. An OS guess cannot establish that role.
Software and the evidence for each answer stay on their own host.
A device counts once for each product found on its addresses. A device
is online when any member is up. Otherwise down takes precedence over
unknown, followed by gone.

The CLI accepts host UUIDs from the list.

```text
scanorama hosts join HOST_ID HOST_ID [HOST_ID...]
scanorama hosts separate HOST_ID [--all]
```

The API accepts `POST /hosts/join` with `host_ids` and
`POST /hosts/{id}/separate` with `all` (false for just this address).
On the host list, `pagination.total_items` counts matching devices and
`pagination.total_addresses` counts all their addresses before paging.
For joined devices, `addresses` holds the host IDs, addresses and statuses.
The detail response includes each address's open ports. Use the selected
host's `address_identity` for decision IDs when editing.

CSV and JSON exports list **one row per address**. A filter selects
devices and the download includes every address of each match. Each row
contains the address's own host ID, name, MAC, tags, notes, services and
identity. The shared columns are `device_id`, `device_name`, `device_role`,
`device_model`, `device_os` and `addresses`. Both `os` (address) and
`device_os` (device) include the version when known. Sorting uses the
displayed label. OS family filters group releases together.

### Automatic joins

When a console reports its model code and up to 32 interfaces, Scanorama
keeps private IPv4 and MAC pairs in configured networks with that reply.
Scanorama joins the addresses when the other address has a current host
with the reported MAC and was held in the same address period at the time
of the report. Floating addresses and unresolved MAC conflicts do not
qualify. The automatic link disappears when the reply expires, a newer
reply omits the address, the MAC changes, or either network is removed.
An explicit join survives the loss of a report. Shared names and SSH host
keys never cause an automatic join.

Each address keeps its own name and identity. When another active address
shares the MAC, the model remains a suggestion. Scanorama discards public
interface addresses, physical port details, remote access names, device and
installation IDs, and the unverified second version field.

## From stored evidence to a product

A matching [structured rule](../internal/identity/assets/rules.yaml) can identify
a product. OS detections also use unambiguous catalog names and aliases, subject
to the [OS quality checks](#how-scanorama-chooses-an-os). Only reviewed
[device hints](../internal/identity/assets/device_hints.yaml) enable hardware
name and model matching. A Cast receiver must supply both the service type and
a recognized model in the same reply. A Mac, iPad or Apple Watch code can
suggest a family while keeping the more specific reported label.

Home Assistant, ESPHome, HEOS, Homey and Kodi advertise application-specific DNS-SD types.
Scanorama accepts the software on the advertised address, transport and port
only when a scan independently found that listener open. The announcement must
be at least as recent as the latest open observation. After a new scan, the
software may need to advertise again. A type listing alone never opens a port.
The TXT key `version` gives the application release for
[Home Assistant](https://github.com/home-assistant/core/blob/dev/homeassistant/components/zeroconf/__init__.py)
and [ESPHome](https://api-docs.esphome.io/mdns__component_8cpp_source), as
well as Homey. HEOS reports its software release in `vers` and can report
the receiver's hardware model in `model`. Homey also runs on self-hosted
servers, so its service identifies the application.

Devialet can report firmware over mDNS. Its build number
stays in the observation while its release uses the same three-part version
as AirPlay. The browser keeps only
reviewed TXT fields, leaving out unit IDs, serial numbers and custom names.

[Text rules](../internal/evidencerules/rules) suggest products. A matching
web title can describe a service behind a proxy. A manufacturer may use an
SNMP model label on only some firmware versions. Both the label and the
signal must match. A role score or a catalog alias for a hardware family
does not by itself identify a product.

The [coverage test](../internal/services/catalog_coverage_test.go) lists
the products that still need independent evidence and explains each gap.

## Kubernetes clusters

The host panel links control plane nodes, workers and the addresses they
serve. The cluster takes its name from the API address when one is known.
The answering node is the active node with the same current MAC. If several
nodes match, Scanorama leaves the owner unknown.

An API certificate can appear at both a node and a floating address, also
in a cluster with one node. If both have the same MAC and a recent scan
found Cilium's health port (4240) open on only one of them, that one is the
node: Cilium listens there on the node's own address. A later scan that finds
the port on the other address corrects the answer, and with both open the port
decides nothing. The device identification profile and the profiles for
general computers check this port. Otherwise the node's own DNS name can
distinguish the addresses.
Distinct node certificates can also identify a shared IP. Scanorama compares authority key IDs and IP
names, never the issuer's display name. A service address needs an open
service, no node listeners and exactly one active node sharing its MAC.

Under **Floating VIP / cluster address**, a manual choice in either direction
takes priority. An automatically detected address keeps its flag through a
missed scan until the supporting observation ages out of the inventory
window. During failover the address keeps its identity and the new MAC
does not trigger a conflict.

On nodes and cluster addresses, known cluster ports get their own names
instead of the general ones for those numbers, such as `kubelet`,
`cilium-health` (4240) and `hubble-peer` (4244). Ports 50000 and 50001 are
named `talos-apid` and `talos-trustd` only if the certificate on port 50000
or an OS you set shows Talos Linux. After you set an OS, the names follow
with the next scan or within an hour. A service recognized on one of these four
ports keeps its own name.

After upgrading, refresh the inventory so the certificate reader can
collect IP names and authority key IDs. Reclassifying old records alone
cannot recover them. No Kubernetes credentials are needed.

## Which evidence counts

One rule decides whether a structured reply, service banner, HTTP title or
header, certificate, SNMP answer or mDNS name can identify a host. Host
summaries, device type scoring, product matches, local rule previews and the
banners in the service inventory all use it. A value counts when all of these
hold:

- It was read within the inventory observation window (30 days by default).
- It came from the address the host holds now, in the current period of that
  address.
- It came from the same device. No MAC conflict is pending, and the host's MAC
  has not been replaced since. A floating address can change MAC.
- Its port was not found closed since in the same period. SNMP uses UDP 161.
  An mDNS advertisement uses the port it names. Host records without a port
  are exempt from this check.

A scan report from an earlier address period leaves the hostname, MAC
history, and ports unchanged, even if the original MAC has returned.

A host can be shown under a hostname that was taken from an mDNS or SNMP answer. That
name stays on display, but only the answer itself can identify the host.
For device type scoring, custom names and hostnames entered by a user count.
Reverse DNS names count for hardware, device type scoring and scoped rules when the
lookup for the current address falls within the observation window and follows
the start of the current address period. Copied PTR names and hostnames of
unknown origin supply no evidence.

An address begins a new period when it is retired, when another host takes it
over and when its host's MAC is replaced. It also does when a host without a MAC
gets its first one and a device with another MAC was seen there in the period.
Evidence and port states belong to the period they were read in. Getting the
address back does not bring them back, whatever their times say. Merging two host
records does not end the period of the address that survives.

When both records have a certificate or SNMP answer, the one from the
surviving address, period and adapter wins, even if a pending MAC conflict
temporarily hides it. The banner grabber's read and the script output are
chosen separately, even when they share a row. If neither belongs to the
current owner, the target keeps its copy. A vendor from the retired address
never supplies an adapter hint. A merge keeps the full MAC history. It keeps
the target's adapter sighting only if the target retains its address and MAC.
If either changes, the name stays a suggestion until discovery or a scan
sees the MAC at that address.

Scans from different jobs stay in history. If both records have a result
for the same port and protocol in the same job, the current owner's result
wins. Port lists and retention prefer the current owner's results, even if
an older period has a later timestamp. Retention keeps the earliest opening
across all periods. Product observations and review history stay.

The state of a port follows the same rule: the newest observation of the current
period counts, in whatever order results are stored. If the times are equal, closed
wins over open, and open over filtered. Scans, closures that nmap summarizes and
imported observations all count. A port of a virtual host is not a listener of its
own, so an imported one says nothing about the port. Device type scoring and
platform hints use only these states. A state has no age limit, but both use it
only within the observation window, like other evidence. Deleting a scan changes the
history, not the state it found.

Host lists, host details and port filters show the latest state of each
port. A port with no state in the current address period, or whose host has
a pending MAC conflict, keeps the last state in the scan history.

An open port keeps its last recognized service when a later sweep identifies
nothing. A scan recognizes a service when probing names it or reports a
product. A banner that identifies the service also counts. A port number
alone supplies no service name. A closure or change of address owner ends
the service. A later reply that only names the same service keeps the
product, version and time from the earlier reply. HTTP and HTTPS count as
the same service for this comparison. A later banner that reports a
different product or version replaces the scan's details. A compatible
banner leaves those details with the scan. Scan results keep the names
and times each scan recorded.

Coverage and the missing-service filter count only live listeners of the
current owner. A recognized scan reply, banner or SNMP answer must also be within
the evidence window to identify a service for coverage and the knowledge
score.

A filtered port or a scan that misses the port does not end evidence. Neither
does retiring another address of the host. Evidence that no longer counts
stays visible on the host, and its port counts again once it is read again.

One read is one record. Its values share the address, the MAC and the time at
which the read began, and are stored or refused together. The next read by the
same source replaces all of them, so a page that no longer has a title loses
it. The banner grabber and nmap's scripts are separate sources. Only another
read of the very same certificate, by fingerprint, adds to a stored one.

A scan that sees the MAC of a host without one stores it, as discovery does. When
another MAC answers a scan that this server ran, the host stays as it is and gets
the MAC conflict that discovery would raise, so an operator can tell whether the
device has a new network card. A remote scan raises none, since it may have reached
another segment with the same addresses.

A read is refused when its address changed hands while it ran, or when a MAC of
another device answered. This holds for port results, a detected OS, banners,
certificates and replies alike. What another address or port returns after a
redirect is left out. A title that nmap read after a redirect to a DNS name is left
out too, since the report doesn't say which address answered. An imported report
opens and closes ports at the time of the scan, not of the import. When the host's
status or ports became known more recently, the report leaves that information
intact. Its ports still take their place by time. A late report can also date a
matching adapter at the original scan time. It cannot replace a newer sighting.
A value whose time is missing, or more than five minutes in the future, never counts. Neither do
replies, banners, certificates and port states stored before migration 102, and SNMP
data, mDNS names and services of a port scan stored before migration 103, until
they are read again. SNMP data and mDNS names stay on display.

A certificate name counts as resolved by DNS only in the period of its certificate,
and for the observation window from the lookup. A name from an old certificate can
still be the host's display name while DNS resolves it to the host. It no longer
suggests a model.

An mDNS model counts as the host's own only from a reviewed service such as
AirPlay. A shared printer's model stays with its service and does not conflict
with the host's model. Two different models from reviewed services leave the
model open, also when they come from a direct lookup of the host.

A network name and a current open port can identify an Apple Watch, iPhone,
or iPad family. The port observation must come from the same address period,
and a known adapter maker must agree. A reported model takes precedence.
Apple Watch appears as Wearable. The hardware catalog supplies watchOS for
Apple Watch and iOS for iPhone, with no version from the name or port.

The rule applies to IPv4 and IPv6 addresses. Only IPv4 hosts have structured
replies: the UDP collectors, mDNS import and nmap targets do not support IPv6.

At startup and every hour, Scanorama checks all inferred and unclassified
device types in batches. This picks up changes to the rules, the observation
window and the evidence, even if a host has not been scanned again. Independent
evidence can keep a type while its confidence and supporting details change.
The Wearable type is available in host filters and exports.

Scanorama only locks hosts whose results differ, checks them again under the
lock and saves changes. A failed host is logged and tried again next time.
The API server runs the pass, or the daemon does when the API is disabled.

## Certificate evidence

A certificate can provide separate clues about the host name, manufacturer
and model. DNS verification controls whether a certificate name can win the
display name. An unchecked name has a details icon in **Identity**.

A `brand_hints` entry with `source: cert_issuer` matches the entire issuer
common name and requires a compatible device type. A match restricts model
suggestions to that manufacturer. A conflict with another manufacturer's
model leaves the choice open. Public certificate authorities and arbitrary
issuer text do not establish hardware identity. Issuers are reported strings,
not proof of origin. An entry with `source: adapter_vendor` matches the vendor of
the network adapter in the same way. None is bundled.

When an issuer identifies a company, the catalog can list related brands.
[Linkplay](https://www.linkplay.com/aboutus) suggests WiiM on media devices
only when stronger evidence is absent. A platform alone cannot identify
a model. [Sound United](https://news.harman.com/releases/harman-completes-sound-united-acquisition-to-expand-premium-audio-leadership)
has several brands. It leaves the device open until a distinct signal such
as a Denon model name is available.

For HP printers, look for an explicit model in the certificate subject.
An issuer such as `HPI123ABC` on a printer can suggest HP but cannot identify
a model. The same value in the common name, issuer and alternate names is
one clue. Scanorama currently stores the common names and DNS alternate names,
not every field of the subject.

## Home appliances

A complete Home Connect or Miele name can identify the appliance maker.
The adapter must agree. Scanorama checks the vendor or compares the address
encoded in the name with the host's MAC. A short brand prefix on its own
only suggests a maker. A confirmed maker takes precedence over the adapter
company in **Device**. The **Vendor** column still describes the adapter.

Home Connect names can give a model followed by a MAC, or an appliance type
followed by an 18-digit serial number. A Miele name gives only the maker.
Scanorama checks both forms of the EUI-64 address. The device answer omits
the serial number and address. It has no catalog ID or support assessment.
The API returns the maker, any model or type, and whether the MAC matched
in `identity.hardware.evidence.appliance`.

## Apple TV and iPhone identifiers

A fresh mDNS model such as `AppleTV14,1` identifies **Apple TV 4K (3rd generation)**.
Two codes can describe the same model. For example, `AppleTV3,1` and
`AppleTV3,2` both identify the third generation. An unlisted code appears
as **Reported by device**. A name, service type or OS guess alone cannot
establish the generation.

Software can imitate an AirPlay receiver. A conflicting adapter vendor blocks
a match when the rule restricts the vendor. A missing vendor allows a match.
A saved model or rejection takes precedence.

To add a model, create a [hardware entry](../internal/identity/assets/catalog/hardware)
under its family and add the exact codes to the family's `identifiers.models`
in [device hints](../internal/identity/assets/device_hints.yaml). The pattern
matches the entire field. Setting `vendor_aliases` restricts known vendors to
the catalog vendor and those aliases. Lifecycle support requires its own
[verified mapping](../internal/lifecycle/hardware.yaml).

## Read a host’s inventory

**Device** shows the hardware answer. **Type** describes the device’s role,
such as a router. **Hardware form** in the details says whether the host is
physical or virtual. **Vendor** identifies the network adapter. The type
filters and coverage counts still measure the role.

A guest with no more specific role appears as **Virtual machine**
(`virtual_machine` in the API, MCP and exports). It counts as identified.
A guest running a file server can still appear as **NAS** with virtual
hardware. [Adapter assignments](../internal/productrules/README.md#hardware)
can identify a guest even when it offers no services. Startup and hourly
refreshes apply the current rules to saved hosts and keep manual and
confirmed types.

The device name appears above its status and source. **Reported by device**
means the device gave a model that no reviewed rule identified. Without a
model or suggestion, **Device** shows the adapter maker and type when known.
If the device reports different models, the summary shows one best guess.
You can choose a model in the host details.
The product stays unidentified even when a description is available.
Without a description or conflicting reports, the UI shows **Unidentified**.
A saved decision takes priority. Scanorama reads stored evidence each time
you open the inventory.

Migration 004 starts every existing host without a dated adapter sighting.
Stored models are available immediately. A name alone stays a suggestion
until a discovery or scan observes the matching MAC at the current address.
Editing the displayed vendor cannot confirm a name or rule out a model.
Local and imported discoveries use the sweep start time. An older report
cannot replace newer evidence or clear a newer MAC conflict.

**OS** shows the operating system. Open **Software** to see each product with its
version and port when known. Accepted products appear first, followed by
other visible candidates. For example, DSM belongs under **OS** and Plex Media
Server on TCP port 32400 belongs under **Software**.

The dashboard, OS filter and sort group hosts by family or, for an OS
without a family, by catalog platform name. An accepted OS outside the
catalog with no family counts under **Other**. The host still shows the
reported name. Select a count to see those hosts.
The coverage matrix shows the product and version when available.
In CSV and JSON host exports, `os` contains the same group name.
Exports omit the raw nmap fingerprint. The device fields are `device`,
`device_state`, `device_source`, `device_suggestion_state` and `device_description`.
The device label and source come from the shown candidate. A suggestion or
maker can appear even when `device_state` is `unidentified`. Conflicting evidence sets
`device_suggestion_state` to `conflicting` even with an operator's choice.
If reading hosts or resolving identities fails before download, the server returns
an error. If it fails later, the server cuts the download short. Discard
an interrupted file.

The host page, lists, Home, CLI and MCP use the same best guess. **Conflict** means live decisions disagree.
Rejected products are marked separately. Support appears only when supplied
by the server. **Stale evidence** means a saved answer remains in place even
though the evidence needs review.

## Choose a device model

Open **Device** under **Products** in the host details and select **Choose
another**. Search the catalog or select a **Product family** to narrow the
list. Select the family itself or a model in **Catalog product** and save.
Accepting a suggestion for the same product records the same choice.

With **Enter an unlisted name**, an exact name or alias of a product of the
same kind selects that catalog entry. Case and outer spaces do not matter.
If several entries match, choose one. Otherwise an unmatched name is saved
as a label marked **Not in catalog**.

**Unknown** hides hardware suggestions until you change or undo the decision.

## Review a product

- Select **Wrong** to dismiss the displayed device or OS answer, or **Reject**
  on a device or OS suggestion in technical details.
- Open **OS** and select **Choose another** (or select **Set OS** if the row is hidden)
  to choose firmware or an OS family. A product or unlisted name and a version
  are optional. **Correct** confirms the displayed detection. **Automatic** hands
  the choice back to detection.
- Software is filled in by scans and existing software decisions. Correct a
  recognition error in its rule so the fix applies to every host.
- Open **Decision history** to review earlier decisions or undo a live or
  inactive one, including a saved software decision. Undo leaves any superseded
  decision in history. If someone else changed the answer while you were editing,
  review the refreshed answer before saving again. Your draft stays open.

Administrators may decide. Operator and readonly sessions can read decisions.
When authentication is off, the catalog offers bundled products only. Reasons
are hidden and **Private choice** conceals a local product and its endpoint.
That decision can still be undone.

## Where each answer comes from

A host has several answers that look alike but don't replace each other. A saved
product decision supplies no role evidence. An eligible observed model can inform
classification. A name is only a hint about the model. The order of name sources
decides which name is shown and nothing else.

### Current rules

See the [decision rules](#agreed-rules-for-operator-decisions) for hardware, OS and software.

| Answer | Sources | Clearing the operator's value | Merging two hosts |
| --- | --- | --- | --- |
| Display name | Custom name, typed hostname, the [name sources](CONFIGURATION.md#settings-on-the-admin-page) in the saved order, hostname without a known source, address | The next source applies | The surviving host's names win, but a missing name is filled in and a typed hostname replaces a detected one |
| OS | Set or confirmed by an operator, then the eligible OS evidence below | The eligible detection returns with its time, or the fields clear | Both pins stay live. The OS columns show the surviving host's pin, then the other host's pin, then the detection at the surviving address. |
| Device type (role) | Manual or confirmed, inferred from current evidence | The type is inferred again | The operator's value wins, then the more complete one, then the surviving host's |
| Hardware form (physical or virtual) | Operator's override, inferred on each read | Inferred again | The surviving host's override, then the other one |
| Hardware, OS and software (`identity`) | Operator decisions, then current observations and suggestions | The remaining decisions and evidence apply. History stays available. | Both hosts keep their decisions on the surviving host. Conflicting live choices are disputed. |

### How Scanorama chooses an OS

The API and MCP report `os_applicability` separately from the OS answer.
Scanorama uses the identified hardware product, including the policy of
its product family. Otherwise it uses a device type set or confirmed by a
user or identified confidently without the OS guess.

- **General** covers servers, workstations, laptops, phones, tablets and
  hypervisors. Virtual machines are always general, even when they relay
  an appliance model.
- **Embedded** covers printers, cameras, speakers, TVs, media players,
  hubs, smart home and IoT devices, appliances, climate and energy
  equipment, game consoles, VoIP devices, NAS devices, routers, firewalls,
  switches and access points. Scanorama leaves out the OS row when there
  is no named system. It ignores nmap guesses and kernel families alone.
- **Undetermined** means the hardware and type do not settle the question.
  Kubernetes shared addresses have no OS of their own and no applicability.

An operator's choice comes first. A direct report can identify firmware
such as DSM 7.2 or RouterOS without a kernel family. A home-built NAS
that reports Ubuntu still shows Ubuntu. A direct report normally takes
priority over a fingerprint. On general and undetermined hosts a newer
exact match for a different family can replace an older SMB reply.

Hardware can name a catalog OS with `os_product` when it applies to every
device of that model or line. Models inherit the line's OS. A `ships_with`
relation by itself says nothing about what is running. Keep a reference to
the manufacturer's documentation with each mapping. For example,
[Apple TV HD and 4K](https://support.apple.com/guide/tv/which-apple-tv-model-do-i-have-atvbac878c90/tvos)
run tvOS, while the broader Apple TV family includes earlier systems.
Other examples are [iPhone](https://support.apple.com/guide/iphone/iphone-models-compatible-with-ios-27-iphe3fa5df43/27/ios/27),
[Apple Watch](https://support.apple.com/en-il/118490),
[LG webOS TV](https://webostv.developer.lge.com/faq/general-what-webos-tv),
[DiskStation](https://kb.synology.com/en-sg/UG/Syno_UsersGuide_NAServer_7_4/1),
[Dream Router 7](https://ui.com/download/software/udr7) and
[Dream Machine Pro](https://ui.com/download/software/udm-pro).
Use only a named operating system for this mapping. A generic firmware label
is useful only with a version that the device itself reports.
Devialet's [Phantom Ultimate](https://help.devialet.com/hc/en-us/articles/28557659122962-Differences-between-Phantom-and-Phantom-Ultimate)
also runs Devialet OS. No model supplies a version.

An OS can set `firmware_version: true` if its maker numbers it like the
firmware that the device reports, as
[Devialet](https://help.devialet.com/hc/en-us/sections/201129261-Release-Note)
does. The version then comes from the Cast or AirPlay reply. webOS has
numbers of its own, so a TV's firmware number isn't shown as its version.

The catalog is the fallback for accepted hardware. It cannot renew support
or count as a direct report. A current SNMP system description can give
a catalog OS name and dotted release, a Debian major release, a Cisco IOS software version, or
a RouterOS board description. UniFi discovery can name UniFi OS explicitly
or report a BZ access point firmware release. A Protect bridge version
belongs to that component. For HP Color LaserJet Pro MFP 4301–4303,
one dotted firmware version in the printer's IPP response qualifies.
Component lists and build numbers do not.

[AirPlay](https://github.com/openairplay/airplay-spec/blob/master/src/service_discovery.md)
reports the public OS version in `osvers`. The same TXT record must have a
recognized Apple model that agrees with the resolved hardware. A rejected
model cannot supply a version. An iPad reports iOS before version 13 and
[iPadOS from 13](https://support.apple.com/en-gb/103821).
Other Apple models distinguish tvOS, iOS, macOS and
[HomePod Software](https://support.apple.com/en-us/108045). The AirPlay server's
`srcvers` and a component's firmware version cannot supply this information.
On Macs, `_device-info._tcp` can give only a generation in `osxvers`.
Scanorama uses an explicit [device-info table](https://github.com/rapid7/recog/blob/master/xml/mdns_device-info_txt.xml)
and the [Darwin release history](https://en.wikipedia.org/wiki/Darwin_(operating_system)#Release_history).
For example, 24 means macOS 15 and 25 means macOS 26. An unknown generation
supplies no version. A Mac model announced through Apple's mDNS services
alone suggests macOS. An Apple vendor name cannot do that.

The DNS-SD browser saves versions in dated `mdns.service` observations.
On [Shelly devices](https://www.shelly.com/blogs/documentation/kbsa-discovering-shelly-devices-via-mdns),
only a three-part release in `_shelly._tcp`'s `ver` field supplies firmware.
Direct lookups keep them beside the matching model in `mdns.device`.
A fresh discovery renews the observation even when the version is unchanged.
In a direct lookup, a missing SRV record leaves the model usable. An AirPlay
release needs a matching SRV target. A Mac can report its generation without
a port in a `_device-info` record under its own host label. A different SRV
target disqualifies the service. If the target lists addresses in the queried
family, one must match the queried address.
An advertisement cannot open a port. A later closure of the advertised port
ends both the model and version evidence from that reply.
The older `hosts.mdns_osxvers` field remains available to API clients
and never supplies evidence for an OS answer.

Scanorama identifies **Talos Linux** when the same current TLS certificate
on open TCP port 50000 lists both `talos` and `talos.default` as DNS
alternative names. This identifies the Linux family and leaves the version
empty. The API port alone is insufficient. A floating address may show the
platform hint without inheriting the node's OS. Stored certificates qualify
as soon as the inventory is read after an upgrade.

A text rule can only suggest an OS. A page title, server
header, certificate or name may belong to a service behind a proxy. Such
a hint cannot replace a usable fingerprint.
A rule that reads the fingerprint itself cannot confirm it.

Nmap compares TCP behavior with known devices. Even a 100% match can name
a different device with the same network stack. Only the technical details
of a host show the original **Nmap guess** (`os_detected` in the detail API).

- A fingerprint needs evidence of both an open and a closed TCP port.
  For older scans, stored ports can establish at most a family.
- Only an exact match to a general-purpose catalog OS can supply a name
  and version. A compatible match can otherwise supply just Linux, Windows,
  macOS or BSD. An unfamiliar device name never becomes the OS name.
  An exact match such as Windows Server can still help identify the device
  type. The evidence list shows the family and the points it contributed.
- A contradictory family or ambiguous class rules out the match.
  The Android TV fingerprint is a media-device match. Its Android family
  and the original name, including any version, appear in technical details.
  Windows CE, Windows XP Embedded and real-time systems such as VxWorks are recorded
  in the Embedded family. Hardware and device type still determine
  whether Scanorama shows an OS answer.
  Scanorama also checks mobile guesses against hardware, adapter vendor
  and device type.
- Scanorama records a Windows report only if the SMB reply names Windows
  and the LAN manager does not identify Samba. Rules can read the OS name
  and family even when nmap found no match, unless an operator rejected
  the reported OS.

Scanorama applies these rules to stored observations, including system names
inside fingerprint labels. Smart Scan uses the most recent SMB report or OS
detection attempt to decide when to check again. A scan that found no match on a host that
was up still counts. The OS scan waits until ports, services, the
host name and the device have been checked.

A detected OS is evidence. An operator's choice is a decision.
Scans keep recording detections while the OS is pinned. Late remote results can
be discarded before the OS is recorded. The newest report of each source
replaces its earlier ones, also if it names no OS. In the scoped inventory a
pinned OS is accepted with the source `operator`, and another detected OS is a
candidate. Resetting, revoking or rejecting the last pin restores the single
eligible detection with its original time. Without one, the OS fields clear.

Setting, confirming or clearing the OS stores a decision together with the OS.
Setting an OS ends an earlier rejection of it. Clearing an OS that nobody set
stores no decision. OS names can have up to 120 characters after trimming.

Confirming requires one current detection with an OS family or a
catalog firmware name. If confirmation fails, scan again or set the OS by
hand. The report must be less than 30 days
old and from the current ownership period of the address. Rejected systems are
left out. Equally strong reports that disagree leave nothing to confirm.
The version is empty if they report the same OS at the same time with
different versions.

The resolver first checks ownership, user decisions and clues independent of
the OS. It then resolves direct OS reports and pins. Only those answers can
help determine hardware form. With the form fixed, the resolver identifies
hardware and decides whether an OS matters. Finally it evaluates eligible
fingerprints, the device role and support. A fingerprint cannot establish a
virtual machine and thereby make itself applicable. Scoped local rules and
their previews use the eligible detection even while an OS is pinned.

Only general hosts count toward OS coverage (`os_general`). The coverage
panel lists `os_undetermined` separately. **Missing OS** selects general
hosts without an accepted OS or a known family. The **Unknown** OS filter
selects general hosts without a display group. A suggested family can
supply a group but does not count toward coverage or the knowledge score.
An accepted name such as DSM counts without an inferred kernel family.
Embedded and undetermined hosts never count as missing an OS.

If only SSH is open and an nmap guess
is the only reason to call the host a Linux server, it stays in the
undetermined count.

### Knowledge score

The knowledge score measures what the inventory knows about an address.

| Points | What earns them |
| --- | --- |
| 25 | A known device type |
| 10 or 20 | A known hardware manufacturer earns 10. A known model or an accepted hardware product earns 20 total. |
| 20 | A regular port scan in this address period, including a scan that found no open ports |
| Up to 25 | The share of current open ports with an identified service, rounded down. If none are open now, the latest regular scan earns all 25 only if it found none open. |
| 10 | A known OS, or an embedded device for which the OS does not matter |

A stored result from a Smart Scan port expansion or full TCP scan counts
as regular. An ordinary scan must probe at least 100 ports. A targeted OS
check does not earn the regular scan points. An undetermined OS applicability with no known OS earns zero
OS points. A recent sighting earns no points. Services count when Scanorama
has evidence that identified them. A name from a port number alone earns
no service credit.

The score reflects the current inventory, including decisions made by a user,
changes in address ownership, and evidence that has expired. A device shown
with several addresses uses the highest score of its addresses. Schedules
compare the threshold with the score of the address being considered. On
upgrade, older scan records earn credit when the retained dates and scan
details establish that the scan qualifies.

A display name confidence, a device type confidence and an operator's answer
measure different things. Never compare them.

### What the times mean

A host that answers and a record that is written are different events.

| Time | Meaning |
| --- | --- |
| `last_observed_at` | Newest time a sweep or scan got an answer from the host. A scan supplies the time of the answer, so a result that is stored late raises it only to that time. Discovery uses the time of the transaction that stores the sighting instead. It never goes back. Internal. |
| `last_seen` | The record was last seen, also without an answer, for example through a DNS record |
| `last_unobserved_seen_at` | The record was seen without an answer, set when it is created or merged. An answer clears it only if it is at least as new. Internal. |
| `os_detected_at` | The scan detected the OS. The newest detection is shown. Of two with the same time, the one with the higher observation ID is newer. Older ones are kept as observations only. |
| `observed_at` of a name candidate | SNMP and DNS zone names have their own times: when the data was collected and when the zone record was last seen. The hostname has none, and that of the mDNS name is not used here, so `last_seen` stands in, and that is no proof that the name is that recent. PTR and certificate names have their own times in the host details only. |
| `observed_at` of an observation | The evidence was collected. Importing, merging, reviewing and recognizing it again keep this time. |
| `decided_at` of a decision | The operator decided |

Identity observations and certificates count for less than 30 days from when they
were collected. `observation_max_age` changes this limit, also for banners and page
titles, SNMP data and mDNS names, and for the ports that the device type is scored by
and platform hints use.

### Agreed rules for operator decisions

These rules give the `identity` object of a host, including its detected or pinned
OS. The [examples](../test/fixtures/identity) show the rules as JSON.
`rules.json` lists the examples each rule needs. `decisions.json` gives the
events on a host and the answer that follows. `requests.json` gives requests
with their status and response body. Go tests can load them with
`identityfixture.Load`.

Every host response gets an `identity` object with one answer for `hardware`, one
for `os` and a list for `software`. A software entry stands for one product on
one endpoint. The same product on another port or virtual host is another entry.
Kinds stay separate even when their labels match.

Read `shown` for the one candidate to display, or null when there is none.
It includes `label`, `state`, `source` and a nullable `target` with the
product ID and unversioned label for a decision. The source names the
operator or the evidence behind the candidate. An OS can include `family`
and a report can include `observed_at`. Display states are `accepted`,
`reported`, `disputed`, `suggested` and `description`. The newest named
choice represents a dispute. A maker description has no decision target.
A hidden answer stays blank. Read `identity.os.shown` for the displayed
OS and `identity.os` for the answer and release details. Host responses
no longer duplicate OS names, families, versions or confidence at the top level.

Product counts and filters use the distinct visible catalog IDs of these
candidates. A host can belong to a suggested product without an accepted
answer. Scans, OS applicability and support use established facts only.
Support requires an accepted catalog product.

The Products page lists **All makes and models** by maker. A model is one exact
hardware model. Product families, operating systems and software count as
products, not as models. The totals of a maker and a family add up the products
below them, so a host counts once for each of its products.

| Field | Meaning |
| --- | --- |
| `state` | `accepted`, `disputed`, `unknown` or `unidentified`. Hardware can also be `reported`. |
| `source` | `operator` or `observed`. Null if no answer is accepted, unless the operator answered `unknown`. |
| `product_id`, `label` | Only accepted catalog products have an ID. The label names a product or reported model. Suggestions have their own fields. |
| `description` | Maker and device type, included for unidentified hardware when either is known. |
| `family` | OS family, for the OS only |
| `version`, `edition`, `build` | Release details. The OS has only `version`. |
| `stated` | For the OS and software: the details that the operator gave, such as `["version"]`. The others were observed. A client that edits one detail sends only the stated ones again. |
| `scope` | The host, or an address, transport, port and optional virtual host |
| `evidence` | The source and time of the answer and whether it is `fresh` or `stale`. A corroborated name includes `adapter_observed_at`. |
| `support` | `supported`, `ended`, `unknown`, `needs-review` or `not-assessed` |
| `decision_ids` | Live decisions behind the answer, including OS pins |
| `choices` | The different live choices of a disputed answer |
| `suggestion_state` | `available`, `empty`, `hidden` by `unknown`, or `conflicting` |
| `suggestions` | Products or labels with fresh evidence that nobody accepted. Each OS suggestion can have its own `family`. `refines` marks a model of the accepted family. |
| `rejected` | Rejected targets with the decision to undo |

Reasons and private evidence stay out of this object. Within each display group, software is sorted by
address, transport, port, virtual host and then label, without case.
`decision_ids`, `choices` and `rejected` have the oldest decision first.

**One form for a scope.** Addresses, transports and virtual hosts are brought into
one form before anything is compared, grouped, sorted or returned. Case and a
final dot of a virtual host make no difference, nor do two ways to write an IP
address. Virtual hosts that still differ are independent.

**Which evidence counts.** A host has an address for one ownership period.
Retirement ends the eligibility of all evidence and port state from that period.
Reassignment starts a new period, including when timestamps coincide and when the
same host gets the address back. A report counts only in the period in which it
was collected. Withhold evidence whose ownership period cannot be established,
such as a report without a period from the very time the address changed hands.
Withheld reports stay in the history.

In a merge, the surviving address retains its ownership period and
floating-address flag, whichever host record survives. The period of the other
address ends. The examples name a period where times alone can't tell it.

Only the newest report of each source on each endpoint counts, also if it maps to
no product, and for software the newest one of each product there. Each service
that a host advertises over mDNS has a newest report of its own. A report stops
counting when its port closes or it is 30 days old. A later report from the port
counts again. A report about a virtual host does not show that the port is open. A
hint about software says nothing about its version, edition or build, and neither
does a private rule.

An SSH greeting or an HTTP `Server` header can name catalog software on the
address, transport and port that answered. For example, `nginx/1.24.0 (Ubuntu)`
reports NGINX 1.24.0 there. It says nothing about the host OS, hardware or a
server behind a proxy. A port guess or a version number alone cannot identify
software. The evidence source is `banner-grab` (Service banner) or `nmap-script`
(Nmap script banner). Scanorama reads the current banner without adding a
history entry. When service detection and a banner identify the same product,
the newest evidence supplies the release for that one answer. The same
decisions, rejections and support checks apply to both sources.

**Precedence.** These steps give the answer about one subject:

1. The operator's decision or pinned OS is the answer. `unknown` hides every
   suggestion, even while a merged choice disputes it.
2. Without one, structured observations are accepted if they agree, leaving out
   rejected targets. A family agrees with its own models, and the model is used.
3. Remove the accepted product, its family and rejected targets from the other
   reports. The strongest reports left are suggested if they agree. Observations
   are stronger than hints, and hints are stronger than private rules.
4. If reports of equal strength disagree in step 2 or 3, `suggestion_state`
   is `conflicting`. The candidate with the most independent sources comes
   first in `suggestions`. Each source counts once per candidate. A family
   supports its models. For ranking only, a shorter hardware name can
   support a longer one. For example, WiiM Pro Plus comes before WiiM Pro.
   Both stay suggestions. Similar names cannot establish an accepted model
   or refine a saved choice. Tied leaders suggest their closest shared
   catalog family if eligible. Otherwise the newest report wins, then source
   and target order. Other safe candidates follow. Weaker reports cannot
   break a tie.

A detection of just an OS family agrees with a named OS of that family.
On its own, it is accepted without a name and never assessed. In a conflict
the family can be suggested. Inventory filters, sorting, counts and exports
use the shown candidate's family when known. A suggestion cannot confirm
the OS, classify a device or establish scan knowledge.

Rejecting a family leaves its models. Each software product has its own entry
on an endpoint. A proxy and the application behind it can both be accepted
even when different sources report them for the same service. A suggestion,
a label or a product of a private rule is never assessed.

A bare adapter vendor never suggests hardware. A reviewed hint can map a vendor to
one catalog product, which is then a hint like any other. Such a hint doesn't
count for a floating address, a vacated address, a shared MAC or a virtual
machine. Discovery or a scan must have seen the same MAC in the current
address period and observation window. A port result, name or service can
copy the stored MAC. That copy cannot refresh it. The same limits apply to
appliance names, even when they contain a matching MAC.

A reviewed model from a device reply can identify a product automatically.
Examples include an mDNS service with a reviewed type and model and an
SNMP description that exactly names a catalog model. The same vendor rules
apply to model codes and catalog aliases. Models on
virtual machines, floating addresses or hosts with a shared MAC can only
suggest hardware. A reported model can conflict with a catalog match even
if no rule knows it or its text is unsafe to show. The server hides models
with a serial or MAC label or at least 12 consecutive hexadecimal digits.
It ignores separators when checking for identifiers.
It allows up to 120 letters, digits, spaces and common model punctuation.
A printer queue may describe a different device, so its model stays with
the service.

Scanorama accepts reviewed inventory imports, including UniFi discovery,
directly. They do not need an adapter check.

A reviewed mDNS or reverse DNS name can confirm a model when the entire
device label matches and the current adapter independently matches the
product or brand. If a longer model from the same maker starts with that
name, even an exact match only suggests. So do numbered copies and spelling
approximations. A complete family identifier can confirm the family only.
The name
keeps its own time and source, `mdns.name` or `dns.reverse`. A lookup that
began before the address changed hands does not count. A stored hostname
or copy of a PTR record lacks the lookup time. Verified certificate names
can only suggest hardware.

An exact `Plejd-Gateway` name suggests the Plejd Gateway. A current Plejd
adapter confirms it when there is no longer sibling. On an energy device,
`envoy` can confirm the Enphase IQ Gateway family. Numbered names such as
`envoy-2` can only suggest it. Both require an Enphase adapter because a
proxy shares the name. The HTTP
`Server` values `envoy` and `lighttpd` identify software on that endpoint.
Neither identifies a gateway. The exact page title `UniFi OS` suggests the
OS without selecting a console or a release.

Page titles also suggest self-hosted software, such as Jellyfin, Grafana or
Webmin, on the endpoint that sent them. Most titles must match exactly. A
title says nothing about the host's operating system or hardware. Where a
program lets its user rename the page, only the default title is recognized.
The titles were selected from Rapid7 Recog and checked against each program's
source. See
the [license notice](../internal/evidencerules/LICENSE.recog).

A Tibber Pulse name must encode the current adapter's last five bytes or
all six. It only suggests the meter. The Overkiz services `_kizbox._tcp`
and `_kizboxdev._tcp` suggest the gateway family. A gateway name containing
the PIN needs the Overkiz adapter prefix or the full device server issuer.
The answer includes neither the PIN nor a guessed Somfy model.

A private rule only suggests. Its match never renews the evidence of a catalog
product, while a public hint does. The brand behind a certificate's company is a
hint too, but only if nothing else that counts tells about the hardware, and it
renews nothing. Responses give its source as `private` and never name the rule.

**Time.** An operator's choice stays accepted, however old it is. Its evidence
is the newest of the decision itself and any report of the same product that
still counts. When that is 30 days old, support needs a review. A report keeps
its own time. A detected answer without fresh evidence disappears.

While Scanorama runs, an inferred role follows its evidence within about
an hour plus the length of one pass. Only evidence that supports the role
keeps it. A saved or selected product or an unrelated match cannot keep it.
Manual and confirmed roles stay.

**The same time.** A port reported open and closed at the same time is closed. If a
source records one value per read, the higher of two observation IDs is the newer
report of the same time. The ID resolves no other tie: different values of one read,
such as two models in one mDNS reply, conflict, and so do two sources. Two equally
strong sources that name different products still conflict. If both name the same
product at the same time with different details, the product is accepted and those
details stay empty. `evidence` then names the source that sorts first. Decisions
of the same time are ordered by ID.

**Release details.** A `select` for software can state `version`, `edition` and
`build`. To correct one, select the product again with all details that still
apply. This replaces the separate reviews of these fields. What the operator
stated wins over what is observed. If a fresh observation collected after the
decision reports another value, the stated value stays and support needs a
review. An earlier observation never causes this review.

A detail that the operator left out comes from the newest fresh observation of the
product that agrees with every stated detail. An observation that contradicts one
supplies nothing. A detail that only one side has is no contradiction. Without
such an observation, or if it doesn't have the detail either, the detail stays
empty. For a pinned OS, the same applies to the family and version.

**Decisions.** `POST /hosts/{id}/identity/decisions` takes one of four actions.

| Action | Target | Effect |
| --- | --- | --- |
| `select` | Product or label, or an OS family | Accept it. Hardware and OS have one choice each, software one per product and endpoint. |
| `reject` | Product or label | Hide only this target in this scope, also when it is observed again |
| `unknown` | No target, hardware only | The operator cannot identify the product. Hides suggestions. |
| `revoke` | No target, only `supersedes` | Undo the named decisions |

- A target is `scope`, `kind` and either `product_id` or `label`. It needs no
  observation or claim, so a hint can be rejected. Labels are compared without
  case and outer spaces. Only a manual OS pin matches a typed name to the catalog.
- `supersedes` lists every live decision that the new one replaces: for `select`
  of hardware or OS the live answers of that kind, for `unknown` the
  live hardware answers, and for any target
  a live decision about that same target, also an inactive one. The list is empty
  if there is none.
- The server compares `supersedes` and stores the decision under the lock of the
  host. Two writes replacing the same prior decision set are serialized. The
  second receives 409 if the first changed that set. Independent targets can both
  succeed. Only pins made with `PUT /hosts/{id}/os` retain last-writer-wins.
- Sending a request again with its old `supersedes` is a 409 and stores nothing.
  Sending it with the current IDs is a new decision and renews the date.
- `revoke` can name some or all live decisions, also inactive ones. The others
  stay live. A decision that was superseded or revoked can't be undone, so naming
  it is a 409.
- After an undo, suggestions return with their original time if they haven't
  expired. An earlier choice never returns, and a cleared choice is no
  suggestion.
- A second choice on one host replaces the first. Only merges can leave several
  live choices. If they differ, the answer is disputed and not assessed until a
  new choice supersedes them all or undoing leaves no difference. Equal choices
  agree and keep their decisions. Software choices of one product also differ if
  they state different release details. A detail that only one of them states is
  no difference. A choice and a rejection of the same product are disputed too:
  the choice is in `choices` and the rejection in `rejected`.
- An endpoint must have an address that the host has now.
- A software decision applies unless the host no longer has the address, or the
  newest report of the port says that it is closed. In those cases it is
  `inactive`: still live and in the history, but not in the current identity. A
  choice on a closed port is saved as inactive too. It applies once the port is
  observed open. A port without a report since the host got the address counts
  as open, so software can be recorded before a scan. Rejections work the same
  way.
- A decision never moves to another host that gets the address, unless the two
  hosts are merged.

**Decision history.** `GET /hosts/{id}/identity/decisions` lists every decision of
a host, newest first, with `page` and `page_size` as in the other lists. Whoever
may read the host may read it. Clients find inactive decisions here to undo them.

| Field | Meaning |
| --- | --- |
| `id`, `action`, `reason`, `decided_at` | The decision. An OS pin is a `select` and a reset a `revoke`. |
| `kind`, `scope`, `product_id`, `label` | The target. All are null for a `revoke`. |
| `family`, `version`, `edition`, `build` | What the operator stated |
| `supersedes` | The decisions it replaced or undid, oldest first |
| `state` | `live`, `inactive`, `superseded` by a new decision or `revoked` by an undo. Null for a `revoke`, which answers nothing and can't be undone. |

**OS pins.** `PUT /hosts/{id}/os` pins the OS, confirms the detected one or resets
it with `automatic`. A pinned name that is in the catalog gets its product ID. Any
other name stays a label.

`POST /hosts/{id}/identity/decisions` can set the same manual OS. Send `select`,
`kind: "os"`, host scope and `supersedes`. Send a known `family` unless
the choice names catalog firmware. The name can be a
bundled `product_id` or a `label`. Both the name and `version` are optional.
Both routes update the host's OS fields and the same decision history. Rejecting
the detected OS hides it, and undoing the rejection restores it if still eligible.
Use PUT to confirm a detection.

- Before a pin is stored or compared, a family alias such as FreeBSD becomes its
  family, and outer spaces of the name and version are removed. An unknown family
  is a 400.
- A new pin supersedes every live pin of the host and a rejection of the same OS.
- `confirm` requires a single eligible detected OS matching the family, name and
  version the client displayed. If the sources agree on no version, the client
  displayed none and sends none. Conflicting equally strong sources provide no OS
  to confirm. An OS that is already set by hand can't be confirmed. Return 409 without `current_decision_ids`, so a
  client can tell it from a conflict of decisions.
- A reset undoes every live pin of the host, but no pin of another host. On a host
  without a pin it succeeds and stores no decision.
- Pins from merged hosts are disputed if the family or the name differs, whatever
  the versions are. A pin without a name differs from one with a name. If both
  are the same, only two stated versions can differ. `revoke` can undo one pin.
- The stored OS columns can keep the surviving host's pin until the dispute is
  resolved. The `identity` object is the authority.
- The PUT request has no edition, build or product ID, and no `supersedes`, so the
  last of two concurrent pins wins without a 409. The history has both.

**Errors** use the error object of the other endpoints. If `supersedes` doesn't
match, it also has `current_decision_ids`. A 401 and a 403 keep the texts that the
API sends today. The other messages in the examples are free.

| Status | When |
| --- | --- |
| 400 | Unknown action, kind or product, a product of another kind, a wrong scope or port, a virtual host that is no DNS name, an address the host doesn't have, a missing or extra target, an OS choice without a family or catalog firmware name, release details outside a software choice or OS pin, an undo that names no decision, no `supersedes` or a decision named twice in it, an unknown field, a bad page, an unknown OS family, or a label that is blank, longer than 120 characters or has control characters |
| 401 | No valid credentials |
| 403 | The session's role can't change hosts, which includes readonly and operator. API keys and the sessions created from them have no role and can. |
| 404 | No such host |
| 409 | `supersedes` doesn't match the live decisions, or no single detected OS matches the one to confirm |
| 503 | The catalog or the host repository isn't available. This includes labels, undo and the history, because the responses name products. |

If several errors apply, don't rely on which one is returned.

### Host identity and decisions

All paths are relative to `/api/v1`. Every response with a full host has the
`identity` object: the list, the details, and changes that return the host.

| Method and path | Who | Response |
| --- | --- | --- |
| GET `/hosts`, `/hosts/{id}` | Everyone who can read hosts | Hosts with `identity` |
| PUT `/hosts/{id}/os` | Admins and API keys | The host after setting, confirming or resetting its OS |
| POST `/hosts/{id}/identity/decisions` | Admins and API keys, not operator or readonly | 200 with the details of the host, after the decision |
| GET `/hosts/{id}/identity/decisions` | Everyone who can read hosts | The [decision history](#agreed-rules-for-operator-decisions), with `page` and `page_size` (50, at most 100) |

This accepts a model for a host without a live decision about its hardware:

```json
{"action": "select", "kind": "hardware", "scope": {"type": "host"}, "product_id": "apple-iphone-15", "supersedes": []}
```

A decision that names other decisions than the live ones stores nothing:

```json
{
  "error": "Conflict",
  "message": "supersedes does not match the live decisions",
  "current_decision_ids": ["0b8f1c1e-6f0e-4c56-9a53-6f1f2c7a9d10"],
  "timestamp": "2026-01-13T12:00:00Z",
  "request_id": "0f8fad5b-d9cb-469f-a165-70867728950e"
}
```

Show the user the current answer before you send the request again with these IDs.
The other errors are in the [table above](#agreed-rules-for-operator-decisions).
A request body over the size limit is a 413.

**Local products and rules.** They take part only while authentication is enabled.
Without it, everyone can read the hosts, so a response names no local product or rule. A
decision about a local product is left out of `identity`. In the history its `kind`,
`scope`, `product_id`, `label` and release fields are null, so even a software endpoint
stays private. Its ID, action, time, state and `supersedes` remain visible. A new choice
still has to name the ID of a live choice it replaces. The history has no reasons at
all then, because any of them can name such a product. A name that an operator typed
instead of choosing a product is shown, like the name and notes of the host.

If a product disappears or changes kind, saved decisions keep their original kind
and use the saved product ID as their label.

**If something is unavailable.** Host responses keep working when the
[local rules](LOCAL_RULES.md) can't be opened. `identity` then uses the bundled catalog,
reports the omission in `diagnostics`, and uses the saved ID as the label for a decision
about a local product. Decisions and their history answer 503
until the rules can be read again. If only a rule file is rejected, the
[last valid rules](LOCAL_RULES.md#files) stay in use, also for decisions, and choosing a
product that they don't have is a 400. The file is read again at most every 10 seconds.
If the database can't be read, host responses fail as a whole: none is sent without
`identity`. A change to a host can be stored in that case, so read the host again before
you repeat it.

## Data and updates

Use a fresh database for this pre-1.0 inventory. There is no conversion of old
product confirmations, claim reviews or findings. The scoped inventory stores
observations in `identity_observations`, decisions in `identity_decisions` and
support history in `identity_findings`. It resolves the current answers from
eligible evidence and live decisions. A late report cannot reopen a listener
closed since the report was collected.

Clearing an OS override restores an eligible detection with its original
timestamp. Merging hosts transfers observations, decisions and support history
to the surviving host. Incompatible choices remain in dispute until an operator
resolves them. Evidence from a retired address stays in history.

Product history survives scan retention. Deleting a host removes its
history. Allow for history growth when planning database capacity.

The first lifecycle mappings cover GitLab maintenance cycles and Apple
iPhone 6, 13 and 15 device support. A model's end of sale has no bearing
on its support status. Other products, including UniFi OS, show unknown
support. The local snapshot includes the [provider notice](../internal/lifecycle/LICENSE.endoflife.date).
See [configuration](CONFIGURATION.md#product-lifecycle) for freshness and
network settings. The server updates finding history at startup, hourly, when
reading evidence history and when importing an observation. A stale or disputed result can move an existing warning
to review. A supported upgrade resolves it. A correction can withdraw it.

## API

All paths below are relative to `/api/v1`. The generated Swagger reference
contains request and response schemas. Read and change choices through
[host identity and decisions](#host-identity-and-decisions). Admin operations
require authenticated access.

| Method and path | Purpose |
| --- | --- |
| GET `/catalog/products` | Search the product catalog |
| GET `/hosts/{id}/identities` | Read observation history and support findings |
| POST `/admin/identity/hosts/{id}/observations` | Import a trusted, timestamped report for the host's current address |
| POST `/admin/identity/refresh` | Explicitly fetch the two public schedules |
| GET or PUT `/admin/identity/snapshot` | Export or import a complete trusted snapshot, retaining its original fetch time |

Example admin import for a host whose current address is 192.0.2.20 follows.
Use the actual collection time. The server assigns the observation ID,
network scope, host ID and source. The caller is responsible for verifying
that the data belongs to the intended host.

```json
{
  "observed_at": "2026-12-26T10:00:00Z",
  "subject": {"address":"192.0.2.20","port":443,"transport":"tcp","virtual_host":"git.example"},
  "state": "open",
  "evidence": [
    {"signal":"imported-application","name":"GitLab","version":"17.8.2"},
    {"signal":"imported-server","name":"nginx","version":"1.26.2"}
  ]
}
```

For offline sites, export the snapshot from a trusted connected instance
after refresh and transfer that JSON to the offline instance. The checksum
detects accidental changes. Verify the source separately. The newest fetch
time wins, including across application upgrades. A failed refresh leaves
cached data intact.
