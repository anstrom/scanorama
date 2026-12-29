# Product catalog

See the [product architecture proposal](PRODUCT_ARCHITECTURE.md) for the
full design, including scoped recognition, inventory history, lifecycle
enrichment and findings. This page describes the catalog authoring format.

A product is a reusable identity. A GitLab VM and a Kubernetes deployment can
refer to the same GitLab entry. Changing the deployment, observed release or
recognition logic leaves the product ID intact.

## Dependencies

**Recognition definitions reference products by ID.** A product may have
zero, one or many recognition rules. A rule that identifies several things
can reference several products. Keep these references in the recognition
layer. To show which rules point to a product, derive an index from those
references. A catalog entry never lists its recognizers.

| Layer | Owns | GitLab example |
| --- | --- | --- |
| Catalog | Durable IDs, names, vendor and descriptive links | `gitlab`, a software product |
| Recognition | Evidence and the product IDs it supports | A result may identify GitLab and NGINX together |
| Inventory | Observed hosts, addresses, endpoints and changes over time | An application server VM exposes GitLab over HTTPS |
| Enrichment | Provider mappings and dated assessments | GitLab 17.8.2 maps to maintenance cycle 17.8 |
| Findings | Local policy and reasons for review | Maintenance ended for the last observed cycle |

The [catalog schema](../internal/productcatalog/schema.json) is the single
source of truth for the YAML format. The [loader](../internal/productcatalog/catalog.go)
validates entries together, independently of stored inventory. The [product inventory](PRODUCT_INVENTORY.md)
uses [scoped rules](../internal/identity/assets/rules.yaml) targeting these
IDs. The [device classifier](../internal/productrules/README.md) runs separately.

## Authoring an entry

Put one YAML document at `<kind>/<id>.yaml`. The [example catalog](examples/product-catalog)
contains eight entries, including this [GitLab entry](examples/product-catalog/software/gitlab.yaml).

```yaml
kind: software
id: gitlab
name: GitLab
vendor: GitLab
subtype: application
source:
  provider: recog
  revision: f1191e24332c51d6a3d98457f64fba8dec340784
```

| Kind | Meaning | Optional detail |
| --- | --- | --- |
| `hardware` | Equipment or virtual hardware | `model`, e.g. a specific speaker model |
| `os` | The system software, including appliance firmware | `model` when relevant to the system image |
| `software` | Other software and components | `subtype`, e.g. `application`, `daemon`, `runtime` or `firmware` |

For a UniFi switch, the switch itself is hardware. Its system firmware can
be an OS entry. Independently identified SSH software is a third entry.
Neither the port number nor the fact that a particular switch exposes SSH
belongs in any of the three entries. An unidentified device can appear in
inventory without any matching product or open ports.

Every entry requires a kind, stable ID, name, vendor and
source provider. Use a globally unique lowercase hyphenated ID. Preserve
it through renames. Aliases are alternative names for the same identity.
The loader rejects an alias that shadows another ID or repeats a name or
alias of the same kind after trimming and case folding. An alias does not
authorize a recognition rule.
`family` is a grouping label. `description` is optional. Quote numeric model
names to keep them strings.

`source` records **where the descriptive metadata came from**. Its optional
revision identifies the source snapshot. It neither names an individual
rule nor implies that a recognizer is installed. The examples use names
from [Recog](https://github.com/rapid7/recog/tree/f1191e24332c51d6a3d98457f64fba8dec340784)
with curated IDs and subtypes. See the [license](examples/recog/LICENSE) and
[copyright notice](examples/recog/COPYING). The Northstar examples are fictional.

### Product relationships

The optional `relations` block only links products to other products.
The [Wave Mini](examples/product-catalog/hardware/northstar-wave-mini.yaml)
belongs to a broader family and ships with a system image.

```yaml
relations:
  parent: northstar-wave
  ships_with: [wave-os]
```

- `parent` names one broader identity of the same kind. Parent chains must be acyclic.
  Hardware parents and children must share a vendor.
- `ships_with` lists products bundled by default.
- `runs_on` lists compatible execution environments.

All targets must exist. A device can ship with an OS that runs on the device.
A catalog link never establishes that something is installed, reachable or
approved. Record each link where it is asserted and derive reverse lookups.

### Changing the schema

Update the schema, Go model and examples together. All files use the current
schema. There is no per-entry format version or migration step. Unknown
fields fail validation, including fingerprints, rule IDs, observed versions,
IP addresses and ports.

## Validate and preview

Run these commands from the Scanorama repository root.

```sh
go run ./cmd/productcatalog validate docs/examples/product-catalog
```

To reproduce the full offline schema exercise, set `RECOG` to a local
Rapid7 Recog checkout containing the pinned commit. Choose a new output
directory on each run. The preview reads a Git archive from standard input.

```sh
revision=f1191e24332c51d6a3d98457f64fba8dec340784
git -C "$RECOG" archive --format=tar "$revision" xml LICENSE COPYING |
  go run ./cmd/productcatalog preview build/recog-preview
go run ./cmd/productcatalog validate build/recog-preview/catalog
```

The preview reads fixed vendor and product values from the same record and
namespace, skips captures and interpolations, and retains family and model
labels only when unambiguous. It discards recognition patterns, examples,
observed versions and network fields. It preserves the Git revision and
copies both upstream notices alongside the preview.

| Input namespace | Kind | Validated preview entries |
| --- | --- | ---: |
| `hw.*` | `hardware` | 495 |
| `os.*` | `os` | 450 |
| `service.*` and `service.component.*` | `software` | 1,187 |

Grouping by exact kind, vendor and name produced 2,156 distinct identities.
The generator held 24 identities with colliding proposed IDs in `skipped.txt`.
For example, Ubuntu's `Linux` and `Ubuntu Linux` would both become
`os-ubuntu-linux`. The other 2,132 entries passed structural validation.
These counts differ from [#2067](https://github.com/anstrom/scanorama/issues/2067),
which grouped by vendor and name across kinds and applied additional
quality filters for manual selection.

Generated IDs are proposals for review only. Resolve collisions and check the
meaning of names before accepting an entry.
Upstream names sometimes include release numbers or cover an entire product
family. Passing validation cannot establish that a product is distinct or
that Scanorama can recognize it.
