# Trusted recognition catalog

This package owns the built-in type scoring data and ordered service
fingerprints. It has no dependency on the classifier, enrichment pipeline or
[product evaluator](../products/README.md). Only the embedded, reviewed YAML can supply numeric weights. A community rule has a named strength and can supply
identity evidence independently. Never turn a product match into another
contribution to a type score.

## Adding a rule

Edit [device.yaml](device.yaml) for classification or [services.yaml](services.yaml)
for ordered banner recognition. Both are embedded at build time. Rebuild to
ship an edit. The Go loader checks the schema version, field names, scoring
targets, weights, composite inputs and regular expressions. No external
catalog can change the built-in weights.

Each keyword row scores once per signal, even if multiple aliases match.
Separate rows can accumulate. Model patterns and service fingerprints use
the first match. Preserve order when adding rules. Use single-quoted YAML
strings for regexes so backslashes reach Go unchanged.

| Group | Interpretation |
| --- | --- |
| `vendor`, `text`, `title` | Whole words in registry names, descriptive text and web titles |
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

[The inventory](inventory.yaml) maps trusted hints to the IDs returned by
products.LoadEmbedded(). Product and platform YAML owns the display names,
manufacturers and aliases. Entries marked "Type hint only" have no identity
rules. A vendor or shared protocol can point to several records. The crosswalk
documents those associations and never contributes points or candidate matches.

* Keywords apply wherever the literal occurs in Vendor, Text or Title.
  OIDs, ports and mDNS services refer to exact table keys.
* Hostnames and models are synthetic examples for the regexes. The exact
  MacModels table belongs to `apple-mac`. OSFamily's iOS hint is shared by
  `apple-iphone` and `apple-ipad` under the Cisco IOS guard.
* The `generic` inventory section lists role words, shared software stacks,
  service ports and protocols without a device product attribution. All
  OSClass and Category rows are generic. ServiceFingerprints describe server
  software and protocols, independently of device product identity.

When a trusted hint changes, update the corresponding references. The coverage
test checks the keys and pattern examples against the live tables and resolves
the IDs against the embedded catalog. Additional independent definitions do
not need entries here.

### Examples

* [synology-dsm](../products/products/synology-dsm.yaml) overlaps NAS vendor,
  text, title and hostname groups, OID 1.3.6.1.4.1.6574 and shared port 5000/tcp.
  Only the product definition decides whether the stored evidence identifies DSM.
* [mill-heaters](../products/products/mill-heaters.yaml) documents a product
  with climate hints in vendor, title and hostname groups. The shared
  [esp-idf](../products/platforms/esp-idf.yaml) platform has no dedicated type
  rule. ESP32 and ESP8266 text hints can support IoT independently.
* [network-services](../products/generic/network-services.yaml) shares the
  SSH banner prefix with the OpenSSH service fingerprint. Generic port and
  category hints remain separate from service identification.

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
