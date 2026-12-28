# Product inventory

On **Hosts**, read **Device**, **OS** and **Software** separately. Select the
count in a cell to expand additional products of the same kind.
Open a host and go to **Products** to see details. Each inventory row describes
either the host or one address, transport, port and optional virtual host.
GitLab and NGINX can appear together on a route. Their versions and support
assessments are independent. A previous version labeled as history cannot
trigger a new support warning.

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
A host assertion has port zero and an empty transport. A UDP observation
belongs to a single listener. These records are separate from service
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
An ordinary service response cannot suggest a host model.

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

The host list and detail view show the matching source ID in
`detection_source`. Raw reply fields stay out of summaries. Conflicting
model evidence requires an operator decision. A suggestion never confirms
a device, changes a declined answer or replaces a saved model.

## UniFi access points

When a local scan reports UDP 10001 as open or `open|filtered`, Scanorama
can send one unicast Ubiquiti discovery request to that same IPv4 address.
Imported reports never trigger this request. The interface in the reply
must match the target. The reported name and MAC cannot rename or reassign
the host, and bridge firmware stays separate from host firmware.

The shared discovery port and vendor alone cannot establish the device role.
The AP bridge platform and description support an access point classification.
The **U6-LR** model suggestion requires platform `UFP-UAP-B`, chipset
`MT7622_SOC` and board `a620` together. An unknown board leaves the model
unresolved. Look for **Detected from ubiquiti.discovery** in **Products**.

## Certificate evidence

A certificate can provide separate clues about the host name, manufacturer
and model. DNS verification controls whether a certificate name can win the
display name. An unchecked name has a details icon in **Identity**.

A `brand_hints` entry with `source: cert_issuer` matches the entire issuer
common name and requires a compatible device type. A match restricts model
suggestions to that manufacturer. A conflict with another manufacturer's
model leaves the choice open. Public certificate authorities and arbitrary
issuer text do not establish hardware identity. Issuers are reported strings,
not proof of origin.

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

## Apple TV and iPhone identifiers

A fresh mDNS model such as `AppleTV14,1` suggests **Apple TV 4K (3rd generation)**.
Two codes can describe the same model. For example, `AppleTV3,1` and
`AppleTV3,2` both suggest the third-generation Apple TV. A well-formed
unlisted code such as `iPhone99,1` suggests **Apple iPhone** with no model.
A hostname, AirPlay service or OS guess alone cannot establish the generation.
Older cached model text needs a new mDNS reply before it can supply a code.

Software can imitate an AirPlay receiver. A conflicting adapter vendor blocks
the suggestion. With a missing vendor or an emulator on Apple hardware, check
the suggestion before confirming. Use **Add product** if no suggestion appears.
A saved model or declined suggestion takes precedence.

To add a model, create a [hardware entry](../internal/identity/assets/catalog/hardware)
under its family and add the exact codes to the family's `identifiers.models`
in [device hints](../internal/identity/assets/device_hints.yaml). The pattern
matches the entire field. Setting `vendor_aliases` restricts known vendors to
the catalog vendor and those aliases. Lifecycle support requires its own
[verified mapping](../internal/lifecycle/hardware.yaml).

## Read a host’s inventory

The **Device** column shows a device selection or hardware identity. Without
a match it shows **Linux virtual machine** for a Linux guest, **Virtual machine**
for other virtual hosts, or a
distinct reported mDNS model with its source. Otherwise it shows a dash.
Friendly names stay in **Name** and network adapter vendors stay in **Vendor**.
A recognized virtual adapter and Linux together can identify a VM even
without SSH. The OS fallback skips shared MACs, VIPs, vacated addresses,
hypervisor management ports and conflicting physical device evidence.
The adapter vendor alone cannot establish virtualization or a hardware brand.
The **OS** and **Software** columns show what runs on that host. Open the
host to see endpoint services grouped separately from host-wide software.
For example, an SSH banner can identify OpenSSH on port 22. Its vendor
belongs to the SSH software and says nothing about who made the hardware.

A whole hostname label plus a compatible device type can identify a family
without establishing its retail model. A Roborock vacuum label can suggest
**Roborock Robot Vacuum** while the model remains open. Choose **Add product**,
search for a known hardware family, then **Choose model** to type an unlisted
model. This saves a host-specific answer and leaves the shared catalog intact.

## Choose a device model

Select **Choose model** beside a suggested brand or confirmed device. For
Devialet, select a model from the list or type one. Then select **Save model**.
You can also use **Add product** to search for Devialet or a model name.

Scanorama checks mDNS names and advertised models, reverse DNS (PTR) names and TLS certificate
names that resolve back to the host. It matches the first DNS label against
the [device recognition hints](../internal/identity/assets/device_hints.yaml).
The host list and details show the source.

Each hint points to a stable [hardware ID](../internal/identity/assets/catalog/hardware).
Scanorama validates the hints against the scoped catalog at load time. The
picker and the matcher read each model label from the same hardware entry.
For example, the label `USW-Flex` points to `ubiquiti-usw-flex`.
The API returns this ID as `hardware_product_id`. The existing `product_id`
remains the key for a saved device answer. An administrator or private
replacement of that key keeps its own choices and skips the bundled hints.
An inferred name match never writes an inventory claim or confirmation.

- A printer named `HPIABC123` matches the HP printer naming pattern. The
  host shows **HP** and leaves the model blank. Select **Choose model** to
  supply it. The same name on an unrelated device type is insufficient.
- `USW-Flex-2` identifies **Ubiquiti USW-Flex**. A complete model name takes
  priority over interpreting a trailing number as a device number.
- `Phantom108dB-ABC123.local` identifies **Devialet Phantom 108 dB**. The
  name leaves the generation open. Use **Override model** to save a more
  specific choice like **Phantom I 108 dB**.

Put a selectable model in the hardware catalog. Use `relations.parent`
to make it selectable under its family. A shared vendor does not link two
entries. List only hardware IDs under `model_hints` to enable name matching.
Identifier codes and structured rules also reference hardware IDs and do
not enable name matching. For example, a saved WiiM Pro under
`wiim` resolves to `wiim-pro`. The legacy `/products` picker lists WiiM Pro
under `wiim-pro` alone because the browser treats labels as name hints.

Matching ignores case and common separators. A name of at least ten characters
can have one mistyped letter inside a word. Model numbers must match.
If several brands share a model name, a confirmed brand or a matching
printer name can narrow the choices. The network adapter vendor can break a
remaining tie if it matches exactly one manufacturer. Conflicting models or
unresolved ties require manual selection. A saved model always takes priority.

Weaker clues such as an unattributed hostname can suggest a brand and move
likely models to the top of the picker. You can still choose another model
or type one. These suggestions stay unsaved until you select **Save model**.

Use **Edit model** to change the model. To remove just the model, empty the
field and select **Clear model**. The device and its note stay confirmed.
If the name still identifies the model, the detected value reappears.
The model belongs to this host and survives rescans. It does not change the
automatic match or lifecycle findings.

## Review a product

- **Add product** records a host observation and confirms the selected
  product. Enter a version only if you know it. Version decisions attach to
  that observation. Changing a hardware model replaces the previous manual
  selection in the same slot.
- **Confirm**, **Reject**, **Unsure** and **Undo** record review decisions.
  A confirmation on one virtual host has no effect on another virtual host.
  An identity confirmation alone cannot verify an uncertain version.
- **Device product match** opens the separate host classifier. Its result
  and private rules remain available while the scoped catalog grows. The
  classifier's single match does not drive lifecycle findings.

The [catalog](../internal/identity/assets/catalog) contains hardware, operating systems and software. [Recognition rules](../internal/identity/assets/rules.yaml) use
exact structured names and reviewed aliases. A host with no open ports can
still have manually confirmed products. No additional probes run.

## Data and updates

Migration 096 recognizes the matching preview migration
`095_product_identity` and skips its backfill on those installations.
It stores structured product observations, rule results, decisions,
findings and imported schedules. Port reports pair service product and
version from one row. Host OS changes and retired addresses are captured
separately. The migration seeds the latest service and dated OS data only
where the address history is unambiguous. It never imports raw banners.
Migration 097 keeps the latest closure for each address, port and
transport. An older report that arrives late cannot reopen a closed
listener. The upgrade cannot recover closures already purged from scan
history or safely attribute observations across ambiguous address changes.

Clearing an OS override restores the prior detection with its original
timestamp, if one exists. Merging hosts transfers product observations,
decisions and support history to the surviving host. For competing decisions
about the same product, the most recent one applies. The surviving host's
decision wins a tie.

Product history survives scan retention. Deleting a host removes its
history. Allow for history growth when planning database capacity.

The first lifecycle mappings cover GitLab maintenance cycles and Apple
iPhone 6, 13 and 15 device support. A model's end of sale has no bearing
on its support status. Other products, including UniFi OS, show unknown
support. The local snapshot includes the [provider notice](../internal/lifecycle/LICENSE.endoflife.date).
See [configuration](CONFIGURATION.md#product-lifecycle) for freshness and
network settings. Evaluation runs at startup, hourly and when reading or
changing a host. A stale or disputed result can move an existing warning
to review. A supported upgrade resolves it. A correction can withdraw it.

## API

All paths below are relative to `/api/v1`. The generated Swagger reference
contains request and response schemas. Review and manual entry use the
normal host write permission. Admin operations require authenticated access.

| Method and path | Purpose |
| --- | --- |
| GET `/identity/catalog` | List product IDs and the current revision |
| GET `/hosts/{id}/identities` | Read current claims, findings, decisions and evidence history |
| POST `/hosts/{id}/identities/manual` | Record a host product, for example `{"product":"apple-iphone-6"}` |
| POST `/hosts/{id}/identities/decisions` | Review a claim by basis observation ID, component, product, field and verdict. Include the last decision ID in `supersedes` when editing. |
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
