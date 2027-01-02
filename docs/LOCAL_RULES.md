# Local rules

Local rules suggest a product from text that a device shows, such as a page title. They belong to one installation
and never leave it. Everything here works offline.

## API

Paths are relative to `/api/v1`. All authenticated roles and API keys can read and preview.
Only confirmation writes. It requires an admin session, an API key or a session created from a key.
To allow previews only, set `api.allow_catalog_writes: false`. With authentication disabled, the catalog and host counts use only bundled products.

| Operation | Request and successful response |
| --- | --- |
| GET `/catalog/products` | One `{revision, products}` for client-side search and sort. Send the returned `ETag` in `If-None-Match` for a 304 when unchanged. `model` is set for an exact model only, and `model_codes` lists the codes that devices report for it. |
| GET `/catalog/product-counts` | Host count by visible product ID, omitting zeros. Use `GET /hosts?product={id}` for the matching hosts. Each host counts once per shown product, including suggestions. For local products use the optional `host_filter` in place of the ID to keep local names out of browser history. |
| GET `/catalog/products/{id}` | Canonical product ID. Returns `{revision, product, rules, structured_rules, recognition}`. The `recognition` paths describe bundled matches and active local model tables. Each path requires all its conditions, with any one value per condition. A path with `model_table` reads a [list of model codes](MODEL_CODES.md): it names the `source` and `license` of the list, the `fallback` product for a code outside it and, if the pattern allows, an `example`. |
| GET `/local-rules` | Reload files and return `{revision, rules, can_rollback, can_save, diagnostics, products}`. The required boolean `can_save` tells whether the server allows this caller to confirm. On a failed reload, show diagnostics alongside the last valid state. |
| GET `/local-rules/hosts/{id}` | Host UUID. Returns `revision`, `identity`, `matches`, `candidates`, `shared`, `platform_products` and `user_decided`. |
| POST `/local-rules/preview` | Send `revision`, `action` and optionally a `target_host` UUID. Include `rule` for `upsert`, `rule_id` for `enable` or `disable`, neither for `disable-all` or `rollback`. Returns the changes, impact, up to 100 affected `hosts` with the labels they show `before` and `after`, diagnostics, optional target, revision, action, `handle` and `expires_at`. |
| POST `/local-rules/confirm` | Send `{"handle":"…"}` with the same credential within five minutes. Returns `{"revision":"…"}`. Each handle works once. |
| POST `/catalog/contributions/preview` | Send a host UUID in `target`, plus `kind`, `vendor`, `product` and `confirmed_public_identity: true`. Returns a decision, reason, missing evidence, privacy notice and optional product ID, impact, local names and export. |

Each product summary has `id`, `kind` (hardware, os or software), `name`, `vendor`, `aliases`, `models`,
optional `parent`, `source` (bundled, administrator or private) and `lifecycle`. The latter describes
mapping coverage (`mapped`, optional `provider_product`, `milestone` and `cycle`). Assessing support for
an installation requires the host's release and a current schedule.

See the [recorded responses](../test/fixtures/localrules) for examples. If a contribution returns
`local_names` without `export`, ask the user to verify those public labels before resending the same
request with exactly those labels in `acknowledged_names`. Only `export` is for sharing.

POST bodies must be one JSON object within `api.max_request_size`. The API returns 400 for invalid
input or unknown fields, 401 for missing credentials, 403 for disabled or denied operations, 404
for a missing host or product, 409 for a stale revision, unavailable rollback or expired, consumed
or changed preview, 413 for an oversized body, 429 for too many live previews and 503 for an
unavailable store, catalog or inventory. After a 409, list the rules and preview again.
The rule dialog keeps your draft if that reload fails. Choose **Retry reload** to continue.
The preview expiry uses the server clock.

If the rule directory cannot be opened, the product catalog and host matching use the bundled rules.
Catalog lists, product details and host identities report omitted local rules in `diagnostics`.
Repair the directory and reload rules to restore access to the local rules and allow saving again.
If a reload fails after a successful load, the last valid rules remain active and writes are refused
until the files and directories are valid.

## What a rule can do

A match is only ever a **suggestion**. Its source is `administrator` or `private`, and both have the same strength. It
does not become an accepted identity, starts no support assessment and never changes a device type score. Reviewed
evidence wins:

1. structured observations and operator decisions
2. suggestions of bundled rules
3. suggestions of administrator and private rules

Two local rules that suggest different hardware, or a different OS, for one host cancel each other out: the host
shows a conflict and no suggestion, also when one of them is an administrator rule. A model takes precedence over its
own family. Software is judged for each endpoint separately, so several applications on one host don't conflict.
Software needs text from an endpoint: a host name or an OS name alone never suggests it.

## Files

| Owner | File | Changed by |
|-------|------|-----------|
| Administrator | `/etc/scanorama/products.d/rules.json` | Hand or configuration management |
| Private | `products.d/rules.json` in the work directory | Scanorama, after a confirmed preview |

Both hold entries in the same format. The administrator file needs `format` and `rules`:

```json
{
  "format": 3,
  "rules": [
    {
      "id": "local-lab-sensor",
      "yaml": "product: {kind: hardware, id: local-lab-sensor, name: Lab sensor, vendor: Example Labs}"
    }
  ]
}
```

Keys are in lowercase and may not repeat. The private file also holds the previous revision, which a rollback restores.
Each revision can have 500 entries, and 1,000 regular expressions in entries that take effect. A file can have 4 MiB.

An administrator entry takes precedence. A private entry cannot reuse its ID, or override a product that it overrides
or adds rules to. Administrator entries cannot be disabled: remove them instead. If an administrator entry is invalid,
the whole file is rejected. Invalid private entries are left out one by one and reported.

The administrator file must be a regular file, or a relative link to one inside the directory. When a file is rejected,
the last valid rules stay active. If the administrator file is already invalid when Scanorama starts to use the rules,
the private rules are off too, because it takes precedence over them. After you correct the file, host responses use it within seconds, or as soon as
someone lists the rules. The rule list still shows the valid state, and names the problem with the file. Nothing can
be saved until the file is correct.

A private entry can be suspended with `"disabled": true`, which Scanorama sets when you disable it.

To edit the private file, stop Scanorama or use the API: an edit that another program makes in the very moment of a save
is lost. After an earlier edit, the save fails and the edit stays.

## Entries

The ID of an entry starts with `local-`. No bundled product has such an ID, so a local product cannot pick up bundled
metadata, a lifecycle or a rule weight by accident. An entry has either `yaml` or `model_table`. The YAML has `rules`
and exactly one of `product`, `target`, `platform` and `generic`. A YAML entry can have 16 KiB, with its ID and
override, and 10 rules.

### A product of your own

```yaml
product:
  kind: hardware # or os, software
  id: local-lab-sensor # the ID of the entry
  name: Lab sensor
  vendor: Example Labs
  model: R2 # optional
rules:
  - {signal: hostname, operator: prefix, pattern: lab-sensor-}
  - {signal: snmp_text, operator: exact, pattern: Example Labs sensor}
  - {signal: snmp_oid, operator: exact, pattern: '.1.3.6.1.4.1.32473.1'}
  - {signal: os_text, operator: exact, pattern: Example Sensor OS}
  - {signal: os_family, operator: exact, pattern: Embedded}
  - {signal: os_class, operator: exact, pattern: sensor}
  - {signal: mac_vendor, operator: exact, pattern: Example Adapters}
```

The fields of `product` are those of the [product catalog](PRODUCT_MODEL.md), without `source` and `relations`. Rules
are optional: without them, the product can only be selected by hand.

Names and aliases follow the rules of the public catalog, across all layers and without regard to case: an alias cannot
be a name, alias or ID of another product, and one vendor cannot have two products with the same name. Only an override
may use the names of the product that it replaces.

One entry can offer several models, and name the platforms that the product uses:

```yaml
product: {kind: hardware, id: local-hifi, name: Hi-Fi, vendor: Example Labs}
models: [HF 1, HF 2] # instead of product.model
platforms: [linkplay] # bundled or local
rules:
  - {signal: http_title, operator: exact, pattern: Example Hi-Fi}
  - {signal: port, operator: exact, pattern: 8899/tcp} # only supports the title
```

The models are choices for an operator who selects this hardware. The selected one is a label of the local product, not
a model of the bundled catalog. While a host shows only a platform, and no hardware is suggested, the products that use
the platform are listed as possible ones.

### Match a family of models by code

If a maker puts a model code in the names of its devices, add the maker with its list of codes and models:

1. Sign in, open **Products**, choose **All makes and models** and then **Add a maker**.
2. Enter the maker and the product family. Scanorama offers the ones it knows. Models that you add to a family
   it knows appear in that family.
3. Choose where the code is: in the device's network name, or in the model that it reports over mDNS. Give an example,
   such as `aster-r2b`, and the code in it, `r2b`. The form then says which names match. For names that an example
   can't describe, choose **Edit pattern**.
4. Set the network adapter maker if other makers could use similar names.
5. Paste the codes and models, one pair on each line. A tab, a semicolon, a comma or spaces can separate them, but
   use one kind for the whole list. Use a tab or a semicolon if the codes contain commas. The table below the list
   shows how Scanorama reads it.
6. Choose **Preview changes** to see which hosts change and what they would show. Then choose **Confirm and save**.

To change the list later, choose **Edit maker** in the details of the family or one of its models, or **Edit** in
**Local rules**. **Edit as text** there opens the JSON below. To stop using the list, choose **Disable**. A disabled
list stays in **Local rules**, where you can enable it again. Local rules can't be deleted.

The same list as JSON goes in `rules` in an administrator file, or in `rule` in an upsert preview. This made-up
example recognizes Aster Works readers:

```json
{
  "id": "local-aster",
  "model_table": {
    "vendor": "Aster Works",
    "family": "Aster readers",
    "input": "network_name",
    "adapter_brand": "Aster Works",
    "pattern": "^aster-(?P<code>[a-z0-9]+)$",
    "rows": [
      {"code": "r1", "model": "Aster R1"},
      {"code": "r2", "model": "Aster R2"},
      {"code": "r2b", "model": "Aster R2"}
    ]
  }
}
```

With a current sighting of an Aster Works adapter, `aster-r2b.example` suggests **Aster R2**, and
`aster-r9.example` suggests **Aster readers**. The `network_name` input uses the first DNS label.
Use `mdns.device` to read a model announced over mDNS.

Both inputs accept an optional `adapter_brand`. This can be any adapter maker. Set it when a pattern
could also match names used by other makers. If set, a current adapter sighting must agree with the
full registered name or a whole brand word within it. An adapter with a private (locally administered)
MAC address supplies no maker for this check.

The pattern must start with `^` and end with `$`, with one named capture called `code`. Matching ignores
case. Codes start with an ASCII letter or digit and can also contain commas, hyphens and underscores.
Each code appears once, ignoring case. Several codes can name the same model. You can optionally include
an HTTPS `source` URL and a `license`.

A table takes up to 500 rows and 256 KiB as JSON. The entry ID can have 96 bytes, the pattern 256 bytes
(without large repetitions), a code 64 bytes, and a source URL 2,048 bytes. A vendor, family, model,
adapter maker or license can have 120 characters. Each table uses one of the file's 1,000 regular expressions.
List and preview return the structured entry. An invalid table returns HTTP 400. Its `rule_error` gives
`field` and `message`, and includes `row` for a problem in a row, starting at 1.

To extend a bundled hardware family, give `family_id` instead of `family` and `vendor`. Its local models use
the bundled family as their parent. A known local code can refine a bundled fallback for an unknown code.
If a later version maps that code to a bundled model or explicitly maps it to the family, the bundled mapping
wins for automatic recognition. A saved choice of the local model still refers to its local ID.

Model IDs come from the entry ID and model name. Adding or reordering rows keeps those IDs. A saved choice
whose last row is removed keeps its ID and shows the product as missing. Adding the model back restores the
product. Disabling and rolling back use the same preview and confirmation as other entries.

### More evidence for a known product

```yaml
target: apple-iphone-6 # a bundled product, or a local one
rules:
  - {signal: hostname, operator: exact, pattern: old-test-phone}
```

### Text that many products share

Such text cannot tell products apart. A platform reports it, and withholds the suggestions of rules that match the same
text. A generic rule does the same for text that says nothing about a platform, such as a common login title. Both
affect only rules of their own and lower layers: a private one affects private rules, an administrator's one
administrator and private rules. Bundled rules are never affected.

```yaml
platform:
  id: local-sensor-firmware # the ID of the entry
  name: Sensor firmware
  products: [local-lab-sensor] # known to use it, may be empty
rules: # optional
  - {signal: http_title, operator: exact, pattern: Sensor setup}
```

```yaml
generic: {id: local-login-pages, name: Login pages}
rules:
  - {signal: http_title, operator: exact, pattern: Please sign in}
```

A platform and a product can name each other; one side is enough. The link belongs to the entry that contains it, so a
private link to a bundled product or platform stays private.

### Override a bundled product

An entry with a `product` can take the place of the suggestions for one bundled product. Add `override` next to `yaml`:

```json
{"override": {"target_id": "synology-dsm", "target_version": "..."}}
```

The version comes with the product in the rule list. It covers what an override replaces: the catalog entry and its text
rules in `internal/evidencerules`. An upgrade that changes one of them changes the version, and the override stops until
you review it. The version does not cover structured recognition and device type hints, which an override does not
replace: they can still name the bundled product, and an upgrade can change them without a notice.

The local product inherits nothing: give it its own name, models and rules. The bundled product stays in the catalog,
and accepted identities are not affected.

## Signals and operators

| Signal | Belongs to | Value |
|--------|------------|-------|
| `hostname` | host | A name from mDNS or reverse DNS (PTR) |
| `os_text` | host | The detected OS name from a scan |
| `snmp_text`, `snmp_oid` | host | SNMP system description and object ID |
| `mdns_service` | host | An announced service type whose port has not since been found closed |
| `mdns_model` | host | The model announced by the device over mDNS |
| `http_title` | endpoint | A page title |
| `service_banner` | endpoint | A service banner |
| `http_server` | endpoint | Only `wiim-pro`, `linkplay` or `esp-idf` |
| `tls_product` | endpoint | Only `wiim-pro` or `linkplay` |

These signals only support others:

| Signal | Belongs to | Value |
|--------|------------|-------|
| `mac_vendor` | host | The vendor of the MAC address |
| `os_family`, `os_class` | host | The OS family and device class from a scan |
| `port` | endpoint | A port that a scan found open, such as `9100/tcp` |
| `port_category` | endpoint | The category of such a port |

For software, all host signals only support as well, because they don't say where it runs. Supporting evidence is listed
next to a match of the same entry. Alone, or together with other supporting evidence, it never suggests a product: the
product stays an unresolved **candidate** in the preview and lookup.

Rules see only evidence that may still identify the host, as the [inventory](PRODUCT_INVENTORY.md) decides it: found in
the last 30 days, at the current address of the host, from the same device, and on a port that was not found closed
since. Each read of a port counts on its own. Scanorama compares the first 200 characters of a title and the first 512
of a banner. An `exact` rule does not match a value that reaches this limit, because the rest of it is not known.
A service name that Scanorama only derived from the port number is not evidence.

A name counts at the time of its own lookup. Reverse DNS uses the latest answer for the current address,
looked up after the host acquired it. A typed name or a copy in the display fields supplies no evidence.
The three OS signals come from the same detection, even when an operator has set or confirmed a different OS.
The SNMP description and object ID come from one response on UDP 161. Closing that port ends the response.
The adapter vendor takes its time from the newest port result or collected reply with the host's MAC
at the current address in this period. A closed port can still date the adapter. A future read or a
read without a time or origin never counts.

In the sensor example, the hostname, SNMP description, object ID and OS name are alternatives. Each pattern
matches one value. A pattern cannot start in one name and finish in another. The OS family, device class and
adapter vendor can support a match, but even together they cannot identify the sensor.

Operators are `exact`, `prefix`, `contains` and `regex`. The first three are case-sensitive. A pattern can have 256
bytes, and a regular expression no large repetitions. A rule has no weight: one matching rule that is not supporting is
enough.

Bundled platforms and generic rules withhold local suggestions too. A rule for a product therefore suggests nothing from
an SSH banner, whatever service name stands in front of it, or from the values `linkplay` and `esp-idf`. Such a product
is a candidate as well. The preview counts the hosts with new ones as `new_candidates`.

## Preview and confirmation

Lookup returns the same `identity` as the host page. With `target_host`, compare `target.before.identity` and
`target.after.identity` in the preview. Both use the same evidence and operator decisions. A rule can appear in
`matches` even when stronger evidence wins. `user_decided` refers to the host’s device type.

A preview evaluates all hosts and changes nothing. It lists the first 100 hosts that change, and counts the hosts that
get another answer, another platform or possible product, or a product with other models. Confirming evaluates them
again. If one of these counts or outcomes differs, for example because a scan found new evidence, nothing is saved and
you need a new preview. New hosts that the change does not affect make no difference, and neither does it matter which
hosts only have a new candidate.

## Files of the previous format

Formats 1 and 2 are not converted. Scanorama reports an older file, leaves it unchanged and uses none of its rules.
To reuse format 2 entries, save a copy of the file, move the old file away and recreate the entries in a format 3
administrator file or through preview and confirmation. The YAML entries keep the same shape.

For format 1 files:

- Move any `catalog.json` outside the administrator or private `products.d` directory for safekeeping.
  Scanorama checks only for the file's presence. It never reads or converts it. Recreate the rules you need
  in the administrator's `rules.json` or use preview and confirmation to save private rules.
- Previous content in `rules.json` blocks changes until you move the file away, so that nothing overwrites it.
- An entry with `schema_version` is refused.

To move a rule, write a new entry for it: `manufacturer` is now `vendor`, and `kind: product` becomes `hardware`, `os`
or `software`. `models` and `platforms` move beside `product`. Some things are gone on purpose:

- `strength`. No rule is weak or strong. A combination of weak rules never identified a product before either.
- `http_body`. Scanorama does not store page bodies, so no rule could match one in the inventory.
- Overrides of a platform or generic rule. Their text belongs to many products, so one override would affect them all.
- `provenance`, `documentation` and `notes`. Use `description` or a YAML comment.

## Contributing a rule

A public contribution starts from a kind, vendor and product name that you confirm as public, not from a private rule.
Scanorama drafts the complete files: a catalog entry for a new product, an exact rule for its page title, and
synthetic fixtures. It copies no host, address, observation, reason or private product into them. The effect on your
inventory is counted locally.

The names you confirm become public. Scanorama refuses names that look like an address or a serial number, and names
that review keeps out of the catalog, such as AirPlay. It also stops at a name that a host in your inventory has. Many
devices announce their model as their own name, so the report lists these names, and you can acknowledge exactly them if
the vendor uses them in public. The acknowledgment is not part of the files for GitHub.

**These checks are only a safety net.** They cannot recognize everything that is private: the name of a person can look
like a model, and so can a serial number that is short, or split by spaces or hyphens. You must read the whole draft
before you share it with anyone. Scanorama publishes nothing: you open the pull request yourself.

See [offline validation and maintainer review](PRODUCT_CONTRIBUTIONS.md#maintainer-review) for the
scoped draft files and the checks that run before a change is accepted.
