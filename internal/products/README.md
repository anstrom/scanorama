# Product catalog definitions

Each file contains one YAML document conforming to [schema.json](schema.json).
Use a stable, globally unique lowercase ID with hyphens between words. The
catalog uses paths relative to this directory.

| Kind | File path | Example |
| --- | --- | --- |
| Product line | `products/<id>.yaml` | [Synology DSM](products/synology-dsm.yaml) |
| Shared platform | `platforms/<id>.yaml` | [ESP-IDF](platforms/esp-idf.yaml) |
| Generic rule pack | `generic/<id>.yaml` | [Network services](generic/network-services.yaml) |

Use `schema_version: 1`, a display name, and a provenance note explaining where
the definition comes from. For a product, include the manufacturer. Add aliases,
public documentation links, and operator notes where relevant.

Rules name a signal, an operator, a pattern, and an evidence strength of
`weak`, `moderate`, or `strong`. Use `exact`, `contains`, and `prefix` for
literal patterns and `regex` for Go regular expressions. Generic packs require
at least one rule. Product and platform records can also document knowledge
without recognition rules, as in [Mill heaters](products/mill-heaters.yaml).
A product's optional `platforms` list references platform IDs for documentation.
Recognition of ESP-IDF supplies evidence about the platform.

Go callers use `ValidateDefinition` to check a file and `Load` to check a
complete set, including unique IDs and platform references. `LoadEmbedded`
loads the shipped examples. The catalog exposes a SHA-256 hash of rule groups
ordered by canonical path and rules ordered by signal, operator, pattern, and
strength. Schema compatibility is checked separately. Presentation metadata,
platform references, and records without rules do not participate in the hash.

## Offline evaluation

Pass stored signal values to `Catalog.Evaluate` using the signal names in the
schema. Keep each observation separate. Values are trimmed, empty values are
skipped, and literal comparisons are case-sensitive. Go regular expressions
use their own case flags. Evidence keeps the strongest matching rule per
definition, signal, and trimmed value.

A product qualifies with at least one strong match on OS text, a service banner,
an HTTP title, SNMP text or OID, or an mDNS service. If a platform or generic
pack also matches the same signal and value, the evidence is marked as shared
and cannot qualify the product. Weak and moderate evidence is reported without
accumulating toward acceptance. If multiple products qualify, the result
reports ambiguity and leaves the product unresolved. Platform matches and
their evidence are returned independently.

Use `WithDefinition` to validate a proposed addition or replacement against
the complete catalog and evaluate it alongside the baseline. A replacement
uses the existing canonical path. The [synthetic fixtures](testdata/catalog-fixtures.yaml)
exercise the full catalog, with product and platform expectations checked
alongside independent device-type expectations.
