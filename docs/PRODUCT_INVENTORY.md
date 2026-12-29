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
- Its port was not found closed since in the same period. This does not apply
  to replies that describe the whole host, such as mDNS. The port of SNMP is
  UDP 161.

A host can be shown under a hostname that was taken from an mDNS or SNMP answer. That
name stays on display, but only the answer itself can identify the host.
For device type scoring, custom names and hostnames entered by a user count.
Scanorama ignores copied PTR names and hostnames of unknown origin because it
cannot tie them to a lookup time in the current address period.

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
never supplies an adapter hint.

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

Host lists, host details, coverage, port filters and the service inventory show the
same ports, with this state. A port that has none in the current period, or whose host
has a pending MAC conflict, keeps the last state in the scan history.

What a scan found to run on a port has no age limit in the service inventory and in
coverage. It counts as long as the period lasts, the host has the same MAC and no
conflict is pending, and the port was not found closed since. After that the port
stays listed, with the service `unknown`. Banners and SNMP answers count there by the
rules above.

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
status or ports became known more recently than that, the report changes nothing
about the host itself, but its ports still take their place by time. A value whose
time is missing, or more than five minutes in the future, never counts. Neither do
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

The rule applies to IPv4 and IPv6 addresses. Only IPv4 hosts have structured
replies: the UDP collectors, mDNS import and nmap targets do not support IPv6.

At startup and every hour, Scanorama checks all inferred and unclassified
device types in batches. This picks up changes to the rules, the observation
window and the evidence, even if a host has not been scanned again. Independent
evidence can keep a type while its confidence and supporting details change.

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

## Where each answer comes from

A host has several answers that look alike but don't replace each other. A saved
product decision supplies no role evidence. An eligible observed model can inform
classification. A name is only a hint about the model. The order of name sources
decides which name is shown and nothing else.

### Current rules

The first source that has a value wins, except in the scoped inventory.

| Answer | Sources | Clearing the operator's value | Merging two hosts |
| --- | --- | --- | --- |
| Display name | Custom name, typed hostname, the [name sources](CONFIGURATION.md#settings-on-the-admin-page) in the saved order, hostname without a known source, address | The next source applies | The surviving host's names win, but a missing name is filled in and a typed hostname replaces a detected one |
| OS | Set or confirmed by an operator, newest detection | The eligible detection returns with its time, or the fields clear | Both pins stay live. The OS columns show the surviving host's pin, then the other host's pin, then the detection at the surviving address. |
| Device type (role) | Manual or confirmed, inferred from current evidence | The type is inferred again | The operator's value wins, then the more complete one, then the surviving host's |
| Hardware form (physical or virtual) | Operator's override, inferred on each read | Inferred again | The surviving host's override, then the other one |
| Device product (`PUT /hosts/{id}/product`) | Operator's answer, including none and unknown, then hints read from current evidence | Hints apply again. The answer isn't kept. | A live hardware choice clears the legacy field. Otherwise the surviving host's answer wins, then the other host's. |
| Scoped hardware, OS and software (`/identities`) | Operator's decisions and claims from observations of the last 30 days. They are disputed if they differ. | Claims apply again. Decisions are kept. | Observations and decisions of both hosts are joined. Different choices are disputed. |

A detected OS is evidence, and the OS that an operator set or confirmed is not.
Scans keep recording detections while the OS is pinned. Late remote results can
be discarded before the OS is recorded. The newest report of each source
replaces its earlier ones, also if it names no OS. In the scoped inventory a
pinned OS is accepted with the source `operator`, and another detected OS is a
candidate. Resetting, revoking or rejecting the last pin restores the single
eligible detection with its original time. Without one, the OS fields clear.

Setting, confirming or clearing the OS stores a decision together with the OS.
Setting an OS ends an earlier rejection of it. Clearing an OS that nobody set
stores no decision. OS names can have up to 120 characters after trimming.

Confirming requires one current detection with an OS family. If confirmation
fails, scan again or set the OS by hand. The report must be less than 30 days
old and from the current ownership period of the address. Rejected systems are
left out. Sources that name different systems leave nothing to confirm, and
neither does a newest report without an OS family. The version is empty if they
report the same OS at the same time with different versions.

The device type, the hardware form and rule previews use the OS that the operator
set, or else a detected one from a report that still counts. The OS columns can show
an older detection.

A host counts as missing its OS as long as the OS family is unknown. This applies to
the coverage counts and to every filter. If a source names the OS but no family, as
an import of DSM can, the scoped inventory still has the OS. No family is derived
from it.

A display name confidence, a device type confidence and an operator's answer
measure different things. Never compare them.

A few results of the current rules are known problems. The agreed rules below
replace them. The `identity` object of a host already follows the agreed rules:

- A claim from another source disputes an operator's scoped choice of hardware or
  software instead of losing to it (#2162).
- The scoped inventory shows a pinned OS without its time and can't review it. A
  version that the operator left out stays empty. Outside the catalog the OS shows
  only in the OS columns (#2162).
- A scoped choice leaves the host summary after 30 days. The same model saved
  as the device product stays (#2162).
- A cleared scoped choice returns as a candidate, and a model hint can't be
  rejected (#2162).
- When both hosts have only legacy device product answers, a merge loses
  the removed host's product and reason (#2166).
- The legacy scoped inventory lists only the newest of two different hardware
  choices as disputed. The decision history used by the new identity object
  keeps both choices, with the reason and time of each.

### What the times mean

A host that answers and a record that is written are different events.

| Time | Meaning |
| --- | --- |
| `last_observed_at` | Newest time a sweep or scan got an answer from the host. A scan supplies the time of the answer, so a result that is stored late raises it only to that time. Discovery uses the time of the transaction that stores the sighting instead. It never goes back. Internal. |
| `last_seen` | The record was last seen, also without an answer, for example through a DNS record |
| `last_unobserved_seen_at` | The record was seen without an answer, set when it is created or merged. An answer clears it only if it is at least as new. Internal. |
| `os_detected_at` | The scan detected the OS. The newest detection is shown. Of two with the same time, the one with the higher observation ID is newer. Older ones are kept as observations only. |
| `product_confirmed_at` | The operator saved the device product |
| `observed_at` of a name candidate | SNMP and DNS zone names have their own times: when the data was collected and when the zone record was last seen. The hostname has none, and that of the mDNS name is not used here, so `last_seen` stands in, and that is no proof that the name is that recent. PTR and certificate names have their own times in the host details only. |
| `observed_at` of an observation | The evidence was collected. Importing, merging, reviewing and recognizing it again keep this time. |
| `decided_at` of a decision | The operator decided |

Identity observations and certificates count for less than 30 days from when they
were collected. `observation_max_age` changes this limit, also for banners and page
titles, SNMP data and mDNS names, and for the ports that the device type is scored by
and platform hints use.

### Agreed rules for operator decisions

These rules give the `identity` object of a host, including its detected or pinned
OS. The older fields and operations keep the current rules above until #2166
removes them. The [examples](../test/fixtures/identity) show the rules as JSON.
`rules.json` lists the examples each rule needs. `decisions.json` gives the
events on a host and the answer that follows. `requests.json` gives requests
with their status and response body. Go tests can load them with
`identityfixture.Load`.

Every host response gets an `identity` object with one answer for `hardware`, one
for `os` and a list for `software`. A software entry stands for one product on
one endpoint. The same product on another port or virtual host is another entry.
Kinds never mix: a label or ID that also names software hides no software.

| Field | Meaning |
| --- | --- |
| `state` | `accepted`, `suggested`, `disputed`, `none`, `unknown` or `unidentified` |
| `source` | `operator` or `observed`. Null if no answer is accepted, unless the operator answered none or unknown. |
| `product_id`, `label` | The accepted product, never a suggested one. `product_id` is null outside the catalog. |
| `family` | OS family, for the OS only |
| `version`, `edition`, `build` | Release details. The OS has only `version`. |
| `stated` | For the OS and software: the details that the operator gave, such as `["version"]`. The others were observed. A client that edits one detail sends only the stated ones again. |
| `scope` | The host, or an address, transport, port and optional virtual host |
| `evidence` | Newest support for the answer: `fresh` or `stale`, its source and when it was observed or stated |
| `support` | `supported`, `ended`, `unknown`, `needs-review` or `not-assessed` |
| `decision_ids` | Live decisions behind the answer, including OS pins |
| `choices` | The different live choices of a disputed answer |
| `suggestion_state` | `available`, `empty`, `hidden` by none or unknown, or `conflicting` |
| `suggestions` | Products or labels with fresh evidence that nobody accepted. `refines` marks a model of the accepted family. |
| `rejected` | Rejected targets with the decision to undo |

Reasons and private evidence stay out of this object. Software is sorted by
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

**Precedence.** These steps give the answer about one subject:

1. The operator's decision or pinned OS is the answer. None and unknown also hide
   every suggestion, even while a merged choice disputes them.
2. Without one, structured observations are accepted if they agree, leaving out
   rejected targets. A family agrees with its own models, and the model is used.
3. Remove the accepted product, its family and rejected targets from the other
   reports. The strongest reports left are suggested if they agree. Observations
   are stronger than hints, and hints are stronger than private rules.
4. If reports of equal strength disagree in step 2 or 3, nothing is suggested and
   `suggestion_state` is `conflicting`. Weaker reports are not used instead.

A detection of just an OS family is accepted without a name and not assessed. It
agrees with a named OS of that family and is never a suggestion.

Rejecting a family leaves its models. Observed software has no conflicts, because
each product has its own entry. A suggestion, a label or a product of a private
rule is never assessed.

A bare adapter vendor never suggests hardware. A reviewed hint can map a vendor to
one catalog product, which is then a hint like any other. Such a hint doesn't
count for a floating address, a vacated address or a virtual machine. Its time is
the newest port result or collected reply in the current address period with the
same known MAC. The first answer can count if its period is known. A host with
no such record gives no adapter hint, even if discovery saw it more recently.

The name that a host gives over mDNS suggests hardware like its other replies, and so
do names in a certificate that DNS confirmed. No other host name does: nothing tells
in which period the stored hostname was collected.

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

**Decisions.** `POST /hosts/{id}/identity/decisions` takes one of five actions.

| Action | Target | Effect |
| --- | --- | --- |
| `select` | Product or label, or an OS family | Accept it. Hardware and OS have one choice each, software one per product and endpoint. |
| `reject` | Product or label | Hide only this target in this scope, also when it is observed again |
| `unknown`, `none` | No target, hardware only | Two different answers: the operator doesn't know, or nothing fits. Both hide suggestions. |
| `revoke` | No target, only `supersedes` | Undo the named decisions |

- A target is `scope`, `kind` and either `product_id` or `label`. It needs no
  observation or claim, so a hint can be rejected. Labels are compared without
  case and outer spaces. Only a manual OS pin matches a typed name to the catalog.
- `supersedes` lists every live decision that the new one replaces: for `select`
  of hardware or OS the live answers of that kind, for `unknown` and `none` the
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
`kind: "os"`, host scope, a known `family` and `supersedes`. The name can be a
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
  to confirm. An OS that is already set by hand can't be confirmed, nor one that
  was detected without a family. Return 409 without `current_decision_ids`, so a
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
| 400 | Unknown action, kind or product, a product of another kind, a wrong scope or port, a virtual host that is no DNS name, an address the host doesn't have, a missing or extra target, an OS choice without a family, release details outside a software choice or OS pin, an undo that names no decision, no `supersedes` or a decision named twice in it, an unknown field, a bad page, an unknown OS family, or a label that is blank, longer than 120 characters or has control characters |
| 401 | No valid credentials |
| 403 | The session's role can't change hosts, which includes readonly and operator. API keys and the sessions created from them have no role and can. |
| 404 | No such host |
| 409 | `supersedes` doesn't match the live decisions, or no single detected OS matches the one to confirm |
| 503 | The catalog or the host repository isn't available. This includes labels, undo and the history, because the responses name products. |

If several errors apply, don't rely on which one is returned.

`POST /hosts/{id}/identities/decisions` is a separate operation with another body,
described under [API](#api). It stays unchanged until #2166 removes it.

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
and a local product has its ID as its label. Decisions and their history answer 503
until the rules can be read again. If only a rule file is rejected, the
[last valid rules](LOCAL_RULES.md#files) stay in use, also for decisions, and choosing a
product that they don't have is a 400. The file is read again at most every 10 seconds.
If the database can't be read, host responses fail as a whole: none is sent without
`identity`. A change to a host can be stored in that case, so read the host again before
you repeat it.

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

Migration 105 keeps the OS that an operator sets apart from the detected ones.
Rows that earlier versions stored for a manual OS no longer count. Detections from
before the migration have neither a family nor a known ownership period, so
confirming one needs a new scan. Until then a detected OS doesn't count for the
device type either. An OS that was set before the migration stays set, but has no
decision.

Clearing an OS override restores the latest detection with its original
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
