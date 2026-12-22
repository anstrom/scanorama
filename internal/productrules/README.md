# Trusted recognition catalog

This package owns the built-in type scoring data and ordered service
fingerprints. It has no dependency on the classifier, enrichment pipeline or
[product evaluator](../products/README.md). Only reviewed Go definitions can
supply numeric weights. A community rule has a named strength and can supply
identity evidence independently. Never turn a product match into another
contribution to a type score.

## Migration inventory

Each entry in a keyword group is one scoring unit. Keep aliases and different
brands that shared a row together. For example, Synology, QNAP and Asustor in
one vendor string earn the NAS weight once. Separate matching rows can still
accumulate. Order affects which keyword is reported and how equal-point
evidence is displayed.

| Previous table | Trusted group | Interpretation |
| --- | --- | --- |
| vendorRules | [Vendor](keywords.go) | Whole words in MAC vendor names |
| textRules | [Text](keywords.go) | OS name, SNMP description and service banners, with source-specific scaling |
| titleRules | [Title](keywords.go) | HTTP titles after removing repeated titles from banners |
| osFamilyRules | [OSFamily](network.go) | Normalized OS families |
| osClassRules | [OSClass](network.go) | Generic nmap device classes |
| portRules | [Port](network.go) | Service and product ports by number and protocol, also used by identification port selection |
| categoryRules | [Category](network.go) | Generic port categories |
| mdnsRules | [MDNS](network.go) | Normalized DNS-SD service types |
| oidRules | [OID](network.go) | Longest matching enterprise or product OID prefix |
| macModels | [MacModels](models.go) | Exact model identifiers before model patterns |
| mdnsModelRules | [MDNSModel](models.go) | First matching model pattern |
| hostnameRules | [Hostname](models.go) | One match per pattern across all host labels |
| builtinFingerprints | [ServiceFingerprints](services.go) | First matching service and its version capture, after user overrides |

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
