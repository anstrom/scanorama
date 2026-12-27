# Product catalog definitions

See the [generated list of supported products](../../docs/PRODUCTS.md).
Public drafts include only the definition and its fixtures. After accepting a
contribution, maintainers run `make product-docs` and commit the refreshed
reference separately.

This directory contains the recognition definitions. The separate
[product catalog](../../docs/PRODUCT_MODEL.md) describes hardware, operating
systems and software. Keep its entries outside these embedded directories.

Each file contains one YAML document conforming to [schema.json](schema.json).
Use a stable, globally unique lowercase ID with hyphens between words. The
catalog uses paths relative to this directory.

| Kind | File path | Example |
| --- | --- | --- |
| Product identity | `products/<id>.yaml` | [Synology DSM](products/synology-dsm.yaml) |
| Shared platform | `platforms/<id>.yaml` | [ESP-IDF](platforms/esp-idf.yaml) |
| Generic rule pack | `generic/<id>.yaml` | [Network services](generic/network-services.yaml) |

Use `schema_version: 1`, a display name, and a provenance note explaining where
the definition comes from. For a product, include the manufacturer. Add aliases,
public documentation links, and operator notes where relevant. A product's optional
`models` list supplies both the manual picker and device recognition from
mDNS, PTR and verified certificate names. Use the actual model spelling. For
example, `models: ["USW-Flex", "UDM-Pro"]` lets `USW-Flex-2.local` identify
Ubiquiti USW-Flex. The matcher accepts an optional manufacturer prefix and
ignores case, spaces, hyphens and underscores. An exact label wins before
removing a trailing instance number or serial. Keep a generation-neutral
model in the list if that is all a device announces. A model shared by two
brands needs a distinguishing prefix or independent evidence such as a
confirmed product, a matching brand hint, or a unique manufacturer match
from the network adapter vendor. The adapter vendor alone cannot identify a model.

Products can also define `brand_hints` for a family that uses a distinctive
device label without announcing an exact model. For example, HP printers can
announce `HPI` followed by six hexadecimal digits.

```yaml
brand_hints:
  - device_type: printer
    pattern: 'HPI[0-9a-f]{6}'
```

Each hint requires a known device type and a Go regular expression. The
expression matches the entire leftmost DNS label, ignoring case. A hint
returns the product family only when the host has that device type and all
matching hints refer to the same family. Use patterns for publicly documented
or observed vendor formats and keep individual device names private.

Rules name a signal, an operator, a pattern, and an evidence strength of
`weak`, `moderate`, or `strong`. Use `exact`, `contains`, and `prefix` for
literal patterns and `regex` for Go regular expressions. Generic packs require
at least one rule. Product and platform records can also document knowledge
without recognition rules, as in [Mill heaters](products/mill-heaters.yaml).
A product's optional `platforms` list references the platform IDs it runs on. It adds no match
evidence. When a host matches a platform and no product is resolved, the host's product match
lists these products as `platform_candidates` so the owner can see which products share the platform.
Recognition of ESP-IDF supplies evidence about the platform.

An owner can also record what a host is, with `PUT /api/v1/hosts/{id}/product` or in the host's
product match panel: a catalog product (`confirmed`), `none` of these, or `unknown`, with an
optional reason. It is a user-supplied annotation returned as `user_product`. It changes neither
the automatic match nor the device type, and public contributions never include it.

Go callers use `ValidateDefinition` to check a file and `Load` to check a
complete set, including unique IDs and platform references. `LoadEmbedded`
loads the shipped examples. The catalog exposes a SHA-256 hash of rule groups
ordered by canonical path and rules ordered by signal, operator, pattern, and
strength. Schema compatibility is checked separately. Presentation metadata,
platform references, and records without rules do not participate in the hash.

## Reviewed enrichment capabilities

The [Go registry](capabilities.go) lists reviewed sources independently of
catalog definitions. Use `SupportedCapabilityIDs()` for the global list in
the API and generated docs (#1606). For each ID, `LookupCapability(id)`
returns the parser reference and output signal. A definition with a rule for
that signal can use the result. This association grants no collection rights
and says nothing about observations on any host.

For example, the existing [HTTP title parser](../enrichment/http_title.go)
produces a title stored in `port_banners.http_title`. A trusted provider can
project that observation as
`StoredFact{Source: "http.title", ParserRef: "enrichment.extractHTTPTitle", Value: "Example"}`.
Use `SignalsFromFacts` once and pass the resulting `http_title` values to both
baseline and preview evaluation. An unknown source or mismatched parser
rejects the snapshot. These labels check consistency only. Never accept a
contribution as a trusted fact provider.

Definitions and community patches may match existing signals. They cannot
declare or enable capabilities, supply requests, replace parsers or execute
commands. Keep new sources, parser references and signal mappings under Go
review. Collection policy, parser implementations, recordings and the identity
facts store belong to [#1426](https://github.com/anstrom/scanorama/issues/1426).
The projection here is transient and does not define a storage schema.

## Public contribution drafts

`DraftContribution` checks the embedded public catalog using a manufacturer
and product name that the user has explicitly confirmed as public. Collect
those labels separately from stored observations. The draft can report an
existing match, propose a new product or amendment, or explain what evidence
is missing for a contribution.

The first supported new discriminator is an exact HTTP title built from the
public manufacturer and product labels. A product already prefixed with its
manufacturer keeps that name. Labels containing compact or separated MAC-like
identifiers are rejected. Shared platform evidence, local hostnames, and
manual device labels cannot supply the new discriminator. Stored observations
are used to verify the decision. The files contain the confirmed public labels
and synthetic fixtures. Review the public labels and all proposed files before
sharing, since a plausible label can still contain site-specific information.

Each patch carries its format and schema versions, base and candidate rules
hashes, repository-relative files, provenance, and suggested PR text. The
catalog fixture suite loads the generated YAML from `testdata/contributions`
after the files are applied. Exact title casing is part of the fixture file
identity. The synthetic cases isolate product matching
from device-type scoring. The draft function performs no writes or submission.

## Offline evaluation

Pass stored signal values to `Catalog.Evaluate` using the signal names in the
schema. Keep each observation separate. Values are trimmed, empty values are
skipped, and literal comparisons are case-sensitive. Go regular expressions
use their own case flags. Evidence keeps the strongest matching rule per
definition, signal, and trimmed value.

A product qualifies with at least one strong match on OS text, a service banner,
an HTTP title, a TLS product or HTTP server token, SNMP text or OID, or an
mDNS service. If a platform or generic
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

## Stored TLS and HTTP facts

For one host, start with `signals := products.Signals{}`. For each stored
leaf certificate call `signals.AddCertificateCN(cert.SubjectCN)`. For each
stored port banner call `signals.AddHTTPHeaders(banner.HTTPResponseHeaders)`.
Both methods work offline. They omit missing, malformed and unknown values.
An absent token means no evidence, including when a device returns a 404.

The adapters accept up to 16 KiB of header JSON and up to 128 printable
ASCII bytes per common name or Server value. They compare whole names
case-insensitively after trimming spaces. Only Server may have a slash and
a dotted numeric version. The reviewed vocabulary for #1426 is:

| Stored name | tls_product | http_server |
| --- | --- | --- |
| WiiM Pro, WiiMPro, WiiM-Pro | wiim-pro | wiim-pro |
| Linkplay | linkplay | linkplay |
| ESP-IDF | absent | esp-idf |

Only canonical tokens enter these signals and their evidence. The evaluator
also checks direct inputs. Keep names, versions, other headers, raw banners,
issuers and SANs private. The examples are synthetic and make no claim about
which names a particular firmware exposes.

There is no structured response-body signature in the stored banner fields.
The existing synthetic `http_body` example exercises the shared platform rule
only. For body-only responses, #1426 would need a reviewed parser to supply
a normalized stack fact. No raw body retention is needed. Neither that
signature nor a shared server identifies a Mill heater.

## Local catalog storage

Pass the configured daemon work directory to `OpenStore` and pass
`AdminCatalogDir` to enable the standard administrator directory. The private
directory is `<work_dir>/products.d`, normally `/var/lib/scanorama/products.d`.
It is service-owned with mode `0700`. The managed `catalog.json` and its lock
use mode `0600`. On a container or other replaceable installation, mount a
persistent volume at the work directory or its `products.d` subdirectory.
Keep the administrator directory separate and mount it read-only for the
daemon if applicable.

The optional administrator file is `/etc/scanorama/products.d/catalog.json`.
It contains a JSON object with a `rules` array. Each entry has an `id` and a
`yaml` string containing one v1 definition. Administrator IDs match their
definition IDs. Private additions use `local-` IDs; a private override also
uses a `local-` storage ID, while its YAML keeps the embedded definition's
ID and kind. To replace an embedded definition, include
`override: {"target_id": "...", "target_version": "..."}` as JSON metadata.
Use the embedded entry version reported by the store. Replacement applies
the entire YAML definition, and an administrator's active definition is
protected from private replacement.

`Snapshot` exposes the active sources, local diagnostics, private rules, and
revision. Pass that revision and the proposed complete private rule set to
`Preview`, evaluate the returned candidate, then pass the same preview to
`Save`. A stale revision requires a fresh snapshot and preview. Removing a
private override from the proposed set restores the embedded rule. Use
`Rollback` with the current revision to recover the prior saved set after
validation.

A private rule that cannot take effect, for example after an upgrade, is left
out and reported as a diagnostic; the other private rules stay active. This
includes products that name a platform whose rule was left out. Such a rule
stays stored and does not block other changes, but a new or changed rule must
be valid. `Rollback` restores the prior set the same way.

The administrator layer is activated as a unit. A rejected administrator
layer leaves only embedded rules active until repaired, and an unreadable
private file leaves the administrator and embedded rules active.
Reload failures of a whole layer keep the last valid catalog and expose a
recovery diagnostic. Rejected files are kept for repair. Public callers should use the embedded
catalog for exports and documentation.

Back up the private `catalog.json` with its ownership and permissions. It
contains both the current and previous revisions in one atomic snapshot.
Restore it with the daemon stopped, preserving service ownership and mode
`0600`, then start the daemon to validate it against the installed catalog.
Back up any separately managed administrator file alongside it.

## Check a public contribution offline

From a clean, trusted checkout of the target branch with the Go toolchain
and dependencies cached, run the following against a separate checkout
containing the proposed files.

```sh
GOPROXY=off go run ./cmd/validate-contribution /path/to/candidate-repository
```

The binary embeds the trusted catalog, schema and corpus at build time.
Building from the candidate would erase the difference. The check expects
exactly one generated product addition or amendment and its new synthetic
fixture file. It reproduces the public draft, including its eligibility and
fixture checks, and compares both files byte for byte. Regenerate the pair
if formatting, comments or the baseline changed. Existing fixtures must
remain intact. Reviewers still verify the claimed identity and provenance.

The pull request check builds from the base commit and reads catalog data
from the proposed merge. It does not validate unrelated source code.

On pull requests to main, CI requires this check when all changed paths
are under `products/`, `platforms/`, `generic/` or `testdata/contributions/`
in this directory. A definition or fixture submitted alone fails the check.
Keep public contributions separate from code and documentation edits.

Every change under `internal/products/` runs the backend suite. Changes to
the schema, the shared regression corpus or a mix of code and data follow
the engineering review path and do not require a generated two-file patch.
