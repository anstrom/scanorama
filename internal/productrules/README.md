# Trusted recognition catalog

This package owns the built-in type scoring data and ordered service
fingerprints. It has no dependency on the classifier, enrichment pipeline or
[product inventory](../../docs/PRODUCT_INVENTORY.md). Only the embedded,
reviewed YAML can supply numeric weights. A local rule can supply
identity evidence independently. Never turn a product match into another
contribution to a type score.

## Adding a rule

Edit [device.yaml](device.yaml) for classification or [services.yaml](services.yaml)
for ordered banner recognition. Both are embedded at build time. Rebuild to
ship an edit. The Go loader checks the schema version, field names, scoring
targets, weights, composite inputs and regular expressions. No external
catalog can change the built-in weights.

Each keyword row scores once per signal, even if multiple aliases match.
Separate rows can accumulate. A vendor row can list whole phrases in
`exclude` to skip companies that share a keyword with another vendor.
A component vendor's `includes_text` lists IoT keywords that corroborate the
vendor in an OS name, SNMP description or banner. The first match raises the
vendor score to at least `component_points` once across all sources.
`includes_hostname` lists chip names to ignore in IoT hostname patterns
when that vendor matches. Other words in the same name still count.
Model patterns and service fingerprints use
the first match. Preserve order when adding rules. Use single-quoted YAML
strings for regexes so backslashes reach Go unchanged.

| Group | Interpretation |
| --- | --- |
| `vendor`, `text`, `title` | Whole words in registry names, descriptive text and web titles |
| `cert_issuer` | Exact TLS issuer common names, case-insensitive, once per row across current certificates outside VIPs |
| `os_family`, `os_class` | Normalized OS family and device class |
| `port`, `category`, `mdns` | Protocol-specific ports, categories and service types |
| `structured` | Exact fields from a single reviewed protocol reply |
| `oid` | Longest matching SNMP enterprise or product prefix |
| `mac_models`, `mdns_model` | Exact Mac models followed by identifier patterns |
| `hostname` | First DNS labels, once per pattern across all names |
| `guest`, `openwrt`, node and Mac settings | Inputs to the composite checks |
| `fingerprints` | Service and optional version capture after local overrides |

## Structured device roles

Each `structured` row has a unique lowercase, hyphen-separated `id`, a
`match` with a reviewed `source` and exact string `fields`, and an `add`
mapping of device types to points. All fields must match one reply.
Predicates for the same source must be disjoint. Repeated replies score
once per rule. When a title keyword repeats a structured field value for
the same role, the higher score wins. The title contributes only points
above the structured score. Other keywords score normally, even aliases
from the same title rule. Only the source
and rule ID appear in the structured evidence detail.

## Hardware

A virtual NIC signature can contribute both a hardware hint and a device
type score. For example, the existing vendor group is defined as follows.

```yaml
- keywords: ['vmware', 'proxmox server solutions']
  hardware: virtual
  add: {server: 25}
```

A virtual vendor row with a server weight enables the existing guest server
checks. Omit `add` for a hardware-only vendor hint. A workstation weight
alone leaves guest server scoring off. The same vendor
rows and the additional `guest.virtual_prefixes` feed independent hardware
inference. A virtual interface needs an open host service in `guest.host_ports`
to count as virtual hardware. A web endpoint alone may be a shared address.
An open port that alone meets the hypervisor threshold in the YAML port table
makes a virtual NIC ambiguous. The NIC could belong to the management
interface of a physical host. Keep both signals and report `unknown`.
A known mDNS model or specific device name can support physical hardware.
Missing or contradictory observations, confirmed VIPs, known virtual router
MACs and vacated addresses resolve to `unknown`. Shared MAC hints alone
remain advisory.
The two classifiers never install a product claim on a guest.

Host list and detail responses include `hardware`, `hardware_source`,
`hardware_confidence` and supporting `hardware_evidence` when available.
The score is a heuristic. A zero score can retain inconclusive evidence.
Use `PUT /api/v1/hosts/{id}` with `{"hardware":"physical"}`,
`{"hardware":"virtual"}` or `{"hardware":"unknown"}` to override hardware.
The override survives refreshes and leaves the device type untouched.
Use `{"hardware":"automatic"}` to restore inference from current observations.

Run `go test ./internal/productrules ./internal/devicetype ./internal/enrichment`
to check catalog coverage, classification parity and service matching.

## Catalog references

[The inventory](inventory.yaml) documents how trusted hints relate to the
[audited definitions](../productcatalog/testdata/disposition.csv). A vendor
or shared protocol can point to several records. The inventory contributes
neither points nor candidate matches.

* Keywords cover Vendor, Text, Title and CertIssuer.
  OIDs, ports and mDNS services refer to exact table keys.
* Hostnames and models are synthetic examples for the regexes. The exact
  MacModels table belongs to `apple-mac`. OSFamily's iOS hint is shared by
  `apple-iphone` and `apple-ipad` under the Cisco IOS guard.
* The `generic` inventory section lists role words, shared software stacks,
  service ports and protocols without a device product attribution. All
  OSClass and Category rows are generic. ServiceFingerprints describe server
  software and protocols, independently of device product identity.

When a trusted hint changes, update the corresponding references. The coverage
test checks the keys and pattern examples against the live tables.
For example, an SSH banner can match a service fingerprint without
identifying the host's hardware.

## Engine exceptions and versioning

[The classifier](../devicetype/classify.go) retains algorithms that combine
signals. These include the Cisco IOS family guard, Mac versus mobile devices
using a closed lockdown port, and OpenWrt recognition using LuCI or OS plus
Dropbear and the DNS/DHCP router decision. It also owns OS accuracy and port
discounts, duplicate suppression, exact model scoring, thresholds and ties.
The enrichment engine owns matching, capture extraction and local overrides.
Scan profiles, collection and persistence are outside this catalog.

Use devicetype.RulesVersion() for inferred device types. It hashes the typed
groups, tie order, thresholds, banner scaling and an explicit engine revision.
Bump engineRevision in [rules.go](../devicetype/rules.go) for algorithm changes
outside those inputs. Service fingerprints and products.Catalog.RulesHash()
are independent of scoring a given set of stored signals. Continue to use
devicetype.ShouldApply to preserve manual types.

## Home Assistant discovery data

The marked mDNS rows in [device.yaml](device.yaml) adapt service names
from Home Assistant Core's `homeassistant/generated/zeroconf.py`. The
[Apache 2.0 notice](LICENSE.home-assistant) credits the Home Assistant
contributors and pins the source commit used by the comparison tool.
Scanorama lowercases the selected names, removes the local domain and
supplies its own weights. An explicit `{}` asks for the service without
scoring it. The loader includes `mdns_hints` in the same browse table and
rejects duplicates and hints reaching the classification threshold. Per role
the strongest hint counts once, only when ordinary mDNS services give that
role no points. No integration match implies a maker or product.

The marked pairs in [device hints](../identity/assets/device_hints.yaml)
adapt first labels and MAC prefixes from `homeassistant/generated/dhcp.py`
at the same commit. A current adapter must match the full prefix, including
any partial byte. These pairs only suggest a family. Overkiz keeps its
existing certificate alternative and requires the full gateway PIN format.

From the repository root, use Python 3.10+ with PyYAML and curl to fetch
the three files at that commit and compare them locally.

```sh
(
  set -eu
  directory="$(mktemp -d)"
  commit="$(python3 scripts/home-assistant/compare.py --commit)"
  for file in dhcp.py zeroconf.py ssdp.py; do
    curl -fsSL --output "$directory/$file" \
      "https://raw.githubusercontent.com/home-assistant/core/$commit/homeassistant/generated/$file"
  done
  python3 scripts/home-assistant/compare.py "$directory"
)
```

For an existing checkout, pass its `homeassistant/generated` directory
directly. The tool reads only local files and prints JSON. The `commit`
field identifies the catalog pin. The tool cannot verify the revision of
the supplied files.

The tool reads literal assignments. It keeps integration filters for review,
skips MAC-only and registration entries, and subtracts catalog service keys
and simple matching hostname patterns. Complex glob and regex overlaps need
manual review. For paired DHCP rows it removes exact name and prefix
matches, lists possible overlaps between a wildcard and a narrower pattern
with the same MAC prefix under `hostname_mac_overlap`, and lists the rest
under `hostname_mac`. SSDP entries remain review candidates.
Neither the build nor Scanorama runs this tool.
