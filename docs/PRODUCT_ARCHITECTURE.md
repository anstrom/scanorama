# Product identity, inventory and lifecycle

**Design proposal · 27 December 2026 · For maintainer review**

An operator sees GitLab and NGINX at the same HTTPS address. Which release did
we see, which product does it belong to, and why did a support warning appear
today when the last scan was yesterday? Scanorama should answer all three
questions from saved evidence. It should also explain what it cannot tell,
such as whether the proxy and application run on the same machine.

The binding rules are in [Architecture rules](ARCHITECTURE_RULES.md). This page gives
the background and examples.

## Decision

Keep one portable product catalog with exactly three kinds. A recognition
rule points to a product by stable ID. Inventory retains observations and
the claims made about them. Enrichment links each assessment to **one
identified product in one observation**. Findings apply local policy to
those results and to the inventory itself.

| Layer | Owns | Changes when |
| --- | --- | --- |
| Catalog | Product identities and descriptive relationships | A maintainer curates a name, model or link |
| Recognition | Rules, evidence interpretation and candidate claims | Rules or their inputs change |
| Inventory | Observations, scoped decisions and their history | A collector reports evidence or an operator records a decision |
| Enrichment | Provider mappings, snapshots and dated evaluations | A mapping, snapshot, accepted claim or calendar date changes |
| Findings | Policy, reasons and review history | Evidence, an evaluation or a local expectation changes |

These are boundaries within one offline-capable application. They require
no new services. Collection supplies observations before recognition.
Recognition reads the catalog and an observation, then returns claims for
inventory to retain. No derived result feeds back as collection evidence.

The arrows below mean “references”. Follow them from a warning back to
the evidence that justified it.

```text
Finding event ──► Assessment ──► Release evaluation ──► Mapping + snapshot
                      │
                      ├──► Operator decisions ──► Basis observation
                      └──► Claim ──► Recognition run ──► Observation
                             │
                             └──► Rule ──► Catalog product
```

The diagram shows an automatic claim. A manual claim references its
decision and product directly. An exposure finding can reference the
observed endpoint directly when the software is unknown.

**Implementation status.** See [product inventory](PRODUCT_INVENTORY.md)
for supported products and the API. The inventory uses the scoped catalog,
recognition rules and decision history. The examples below describe logical records. The implementation
embeds assessments in current results and finding events and uses
reviewed Go mappings for the first lifecycle provider.

### Schema decisions at a glance

| Record | References and cardinality | Invariant |
| --- | --- | --- |
| Product | Zero or one parent and any number of descriptive links | The catalog loads independently. |
| Rule | One or more outputs, each referencing one product | Only a rule knows what it recognizes. |
| Observation | One host, optionally one listener or route, zero or more evidence items | A rule reads one observation. See [E4](ARCHITECTURE_RULES.md#evidence) for corroboration. |
| Recognition run | One observation, zero or more claims | Publish its whole result together. |
| Decision | One subject, product and field, with a basis observation | Preserve the original automatic result. |
| Assessment | One accepted claim and either one evaluation or an unknown reason | Several claims may share release data. |
| Finding | One policy and subject, one or more events | Each transition records why it happened. |

## 1. Catalog

Use one file per product at `<kind>/<id>.yaml`. The [JSON Schema](../internal/productcatalog/schema.json)
checks each entry and the [loader](../internal/productcatalog/catalog.go)
checks paths, global ID uniqueness, references and parent cycles.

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

| Kind | Examples | Optional kind-specific field |
| --- | --- | --- |
| `hardware` | Physical or virtual equipment, such as an iPhone model | `model` |
| `os` | Ubuntu, DSM, UniFi OS or the system firmware of an appliance | `model` |
| `software` | GitLab, OpenSSH, NGINX, Docker, a library or a component firmware package | `subtype` |

Require `kind`, `id`, `vendor`, `name` and `source.provider`. Keep the ID
through renames and provider changes. Never reassign it. The optional
`source.revision` identifies the metadata snapshot. It says nothing about
an installed release. Use one current schema without per-entry version tags.

Use `family` for a label, `aliases` for other names and `relations.parent`
for one broader product of the same kind. A model may have variants.
`ships_with` and `runs_on` describe bundles and compatibility. No rule,
observed version, host, lifecycle date or provider lookup key belongs here.
A relationship cannot establish installation, exposure or approval. Retain
old models so operators can identify them even after support ends.

## Collecting device evidence after a local scan

The [probe engine](../internal/enrichment/probe/engine.go) runs compiled Go
plugins. The [registry](../internal/enrichment/plugins/registry.go) is part
of the binary. A catalog edit cannot start a probe.

The [inventory read](../internal/db/probe_evidence.go) supplies current open
ports, adapter maker, role, advertised services, banners, HTTP titles and
SNMP system description. The resolver answers the model question in the
same snapshot. A current exact model, a reported model or an operator
answer, including “unknown,” closes that question. A family alone or a
suggestion leaves the question open.

[Smart Scan](../internal/db/scan_decision.go) asks the same triggers in
registry order. The planner reads the classifier inputs once for the batch
of OS and plugin candidates. It chooses one eligible identification variant
and uses the plugin's preview text and discovery endpoint. A UDP check can
also scan TCP hint ports to confirm the host is reachable. The job records
the plugin ID as its variant. Queued or running identification blocks other
checks on the same host during this address period. A confirmed role skips
full identification but can guide a model check. An inconclusive attempt leaves other variants
eligible and holds this one for seven days. A full identification scan has
its own history because it can cover multiple endpoints but run one plugin.
The engine checks the new scan result before collection.

- [HP printers](../internal/enrichment/plugins/hp/plugin.go) require open
  TCP 631. A known role other than printer rules out the host. An HP
  adapter needs a printer role, open TCP 9100, a PDL data stream service,
  an HP printer banner or a default HP printer name. A shared queue can
  advertise IPP or IPPS, so neither advertisement suffices. With an unknown
  maker, require the banner or name. With another maker, require the banner
  and either the printer role or open TCP 9100. Unusable firmware values
  leave the reported model intact.
  The decoder discards serial numbers, counters and job data.
- [UniFi discovery](../internal/enrichment/plugins/ubiquiti/plugin.go) accepts
  open or `open|filtered` UDP 10001. It can request a scan for a router
  with a Ubiquiti or unknown adapter maker or for a previous responder
  during the last 90 days of this address assignment. It checks the interface against
  the target. Even with a model answer, the plugin refreshes console
  interface links only if the device answered discovery during its current
  address period and its last eligible reply is between 7 and 90 days old.
  An older timestamp can permit a refresh without reviving expired facts.
  A matching printer takes priority over an unanswered UDP port
  when a scan covers both.
- [Roon discovery](../internal/enrichment/plugins/roon/plugin.go) checks UDP 9003
  on a local scan that reports it open or `open|filtered`. Smart Scan requires
  open TCP 9330 or a reply within 90 days, and waits seven days after a reply.
  Rejecting Roon Server, stating its version, or choosing different software
  at the discovery endpoint ends the checks. A valid SOOD reply with the
  Roon Server service ID supplies version, build and port facts. The catalog
  recognizes software on the responding listener.

The writer saves observations only. The resolver applies catalog rules to
the model field and can show an unmapped model as text. Printer firmware
remains a fact about the components reported by the printer.

### Register a plugin

1. Review the output IDs and parser references in the
   [capability registry](../internal/capability/registry.go). Each output
   describes a reported value. Keep guesses about a product or model in
   [offline recognition rules](PRODUCT_INVENTORY.md#recognize-a-device-from-a-reply).
   Use the plugin ID as the source and append a dot and field name to form
   each capability ID. Grant hardware eligibility only when the protocol
   identifies the device itself.
2. Define a `probe.Plugin` with a stable lowercase ID, capability IDs,
   a plain preview reason, a pure `Trigger(probe.Evidence)` and a pure decoder. Declare exactly one
   request. Set `UDPPort` with a datagram builder, or set `IPPPort` for
   the fixed printer attribute request. A trigger can narrow eligibility
   but cannot authorize a destination. Callbacks perform no I/O, run
   concurrently and must honor cancellation.
3. Add the descriptor to `plugins.New`. The server shares one engine and
   inventory writer across queued, scheduled and Smart Scan jobs through
   `scanning.WithProbes`. Invalid or duplicate registrations fail startup.
   Registration order sets priority. Revisit the attempt budget when adding
   another plugin. The defaults allow eight concurrent hosts and one attempt
   per host. UDP gets one second and IPP gets three seconds. The host
   budget is five seconds.
4. Exercise the decoder with saved synthetic replies and malformed input.
   See [the two-plugin loopback tests](../internal/enrichment/probe/engine_test.go)
   for a fake writer, timeouts, concurrent scans and failure isolation.

### Test collection and recognition locally

With the test PostgreSQL database running (`make test-db-up`), run these
checks from the repository root on Unix. The collectors use loopback
responders. No physical device or network scan is required.

```sh
go test ./internal/identity ./internal/devicetype -run 'TestStructured|TestUniFi'
go test -tags integration ./internal/scanning -run 'TestPluginImportAndLocalPolicy|TestUbiquitiLocalDiscovery|TestPrinter'
```

The [echo fixture](../internal/scanning/probes_db_test.go) stores a board
value, refreshes host knowledge and reads it back through the inventory page.
The [model fixtures](../internal/identity/structured_model_test.go) show how
two different board values select different hardware IDs using YAML alone.
Add an exact rule under `structured_hints` in
[device hints](../internal/identity/assets/device_hints.yaml), with a unique
rule ID and a matching hardware catalog entry. Test an unknown board as well.

### Scope and budgets

The [scan adapter](../internal/scanning/probes.go) pairs stored hosts with
their original local results. It checks the scanned IP, CIDR or nmap user
hostname and the original exclusions. After queueing and request preparation,
the runner checks the address, host status, MAC conflicts and current exclusions
again before each send. It skips imports and fails closed on policy lookup errors.
Only an observed open port qualifies by default. UDP plugins can opt in
to `open|filtered` with `AllowOpenFiltered`. Explicit results take precedence
over summarized port ranges. A plain filtered port never qualifies.

The engine allows eight sends per second with a burst of eight across
scans. Each attempt uses one IPv4 endpoint.

- UDP uses a connected socket with broadcast disabled on Unix and skips
  the exchange elsewhere. The request and reply each fit in 4096 bytes.
- [IPP](../internal/enrichment/probe/ipp.go) sends one Get-Printer-Attributes
  operation to `/ipp/print` over HTTP POST. It requests only
  `printer-make-and-model` and `printer-firmware-string-version`. The
  engine uses a numeric address, no proxy, credentials, redirects or
  compression, and separate 16 KiB limits for response headers and body.
  It accepts only HTTP 200 with `application/ipp`.

Interface networks,
registered networks and scan CIDRs all count as possible subnet boundaries.
This conservative choice can skip a valid host at either end of a smaller
scan range inside a larger subnet. A /31 or /32 creates no such boundary.
A host ending in .255 inside a /23 can qualify.

One engine limits concurrent hosts across scans. The per-host deadline
starts after the first rate token and covers requests, policy checks,
decoding and writes. The exchange deadline starts after the ownership check. The one-minute batch
limit includes policy queries and waiting for a slot. The runner reports
unfinished scheduling and returns IDs for writes that already committed.
See [product inventory](PRODUCT_INVENTORY.md#plugin-observations) for the
writer contract and when Smart Scan sees the result.

## 2. Recognition

Validate each rule target against the assembled catalog. A product can have
zero or many rules. A rule may support several products, each with its own
evidence and optional release details. Derive reverse lookups from rules.
Recognition can only consume reviewed, already collected signals.
Retire `product`, `platform` and `generic` as catalog kinds. Model shared
software such as a runtime as software. Keep generic clues in recognition
as supporting evidence. A protocol such as SSH is an endpoint label.

A **claim** is a proposed identification. An automatic claim names a
subject, a catalog ID, a recognition run, the rule and its supporting
evidence. The run identifies the observation.
Derive the kind from the catalog. Leave unmatched labels as evidence.
Keep the raw version string, edition and build independently optional.
Each value must trace to evidence for that same product. A version without
a product stays unresolved. Never borrow a proxy version for its application.

### Rule contract

Give each rule a unique ID, an input scope, a reviewed signal, a condition
and one or more outputs. Each output names a product and may bind release
fields to values from the same evidence record. Here a trusted inventory
import supplies structured product and version fields.

```yaml
id: gitlab-import
scope: route
signal: imported-application
match: {field: name, exact: GitLab}
outputs:
  - product: gitlab
    component: application
    version_from: version
```

Reject unknown fields, duplicate IDs, missing targets and bindings outside
the input signal. A rule cannot enable collection, issue requests or run
code. Record the revision of the entire ruleset, including output bindings,
on each recognition run. A source revision in the catalog cannot serve
this purpose.

### Acceptance

Resolve claims within the subject they describe. The initial policy accepts
exact identities from trusted structured reports or explicit operator
decisions. Accept a version only if the same report explicitly binds it to
that product or an operator verifies it for this observation. Other signals
produce candidates until a reviewed rule establishes equivalent evidence.

- A host has at most one accepted hardware identity and one accepted OS.
  A model refines its parent. Conflicting observations need review even
  when one is newer. An operator decision takes priority.
- Accept a reviewed match on a structured device model. Also accept a
  complete, unambiguous model name or reviewed family identifier when
  the current adapter vendor independently agrees on the product or brand.
  Check longer models from the same maker, including structured-only
  products and known variants outside the catalog. Instance suffixes
  disqualify a name. Keep the maker and type during a device conflict.
  Offer each distinct safe model for review without assessing support.
  Migration 004 starts `adapter_sightings` empty.
  Discovery and port scans record the observed MAC, vendor and time in
  one row for the host, address and period. Port scans check the scan
  snapshot. Local and imported discovery use the sweep start. Lock the
  hosts first. Skip a result if a newer address period, sighting or MAC
  conflict exists. A move made by this result counts immediately.
  A later sighting can keep the vendor only for the same MAC at that
  address in that period. At equal times prefer a known maker. Only a
  current sighting can confirm a name or rule out a competing model.
  Merges combine MAC histories without transferring sightings.
  Date reverse DNS from the start of the lookup. Check the address period
  and observation window for both sources. Do not infer physical hardware
  on virtual machines, floating addresses or hosts that share an adapter.
  Apply the same vendor restrictions to model codes and catalog aliases.
  Private rules, names alone and certificate hints can only suggest.
- Accept reviewed inventory imports such as UniFi discovery directly.
  These imports bypass the adapter check.
- A complete appliance name can give a maker and model or type outside the
  catalog. Corroborate it with the vendor or an embedded MAC that matches
  the current holder. Discard the serial number and address. The accepted
  label has no product ID and cannot open a support finding.
- Keep every distinct model from an mDNS browse. Compare current model
  reports even when an operator has chosen one of the products. An unknown
  model can contradict a catalog match. Reject addresses and serial numbers
  in model fields. Show other unknown models as bounded plain text. Without
  a better answer, describe the device by maker and role. Neither state
  creates a product ID or a lifecycle finding. Resolve stored evidence on
  read so changes apply without another scan.
- Software products coexist by default. Outputs can name an exclusive
  `component` within a subject. Two interpretations of the same web server
  slot compete. A web server and an application occupy different slots.
  For parallel instances require distinct, evidenced slot identifiers.
  If the product is clear but versions disagree, accept the product alone.
- Keep endpoint evidence local to that endpoint. Even an OS hint there
  may describe a backend. Require independent host evidence or a scoped
  operator decision to accept a host identity.
- Record operator confirmation, rejection or uncertainty separately from
  automatic results. A confirmation settles only the fields it covers.
  Show conflicting evidence and retain earlier decisions on reevaluation.

Recog is optional. The [metadata preview](PRODUCT_MODEL.md#validate-and-preview)
maps `hw.*` to hardware, `os.*` to OS and both `service.*` and
`service.component.*` to software. Generated IDs require curation.
[Issue #2067](https://github.com/anstrom/scanorama/issues/2067) concerns
metadata quality. A separate experiment could bundle pinned recognition
data with attribution and compare it against local fixtures. Neither an
engine choice nor an import is required for this model.

## 3. Inventory

Keep observations immutable. An observation has a unique ID, time, source,
network scope, host ID at collection and observed address. A host can have
many addresses over time and zero endpoints. Address reuse cannot transfer
identity or decisions. A sourced form such as `virtual-machine` can coexist
with multiple roles such as `application-server` and `container-host`.

Endpoint observations add transport, port, state and optional virtual host.
Each claim inherits one of these subject keys from its observation.

| Subject | Key | Consequence |
| --- | --- | --- |
| Host | Network scope and stable host ID | A host keeps its history across address changes. |
| Listener | Host key, normalized address, transport and port | Two addresses on one host may expose different software on the same port. |
| Route | Listener key and requested virtual host | A shared IP cannot merge different sites. |

An absent virtual host identifies only the listener. A named route can
report a proxy without identifying the underlying listener software.
Require listener evidence to make a listener claim. Group similar results
for display without merging their histories. A service label
such as `https` describes the endpoint. There is no separate service identity
until we have evidence linking multiple endpoints to one deployment.

Here is a condensed, synthetic inventory view. Short IDs stand in for opaque
identifiers. The claims are derived records, shown beside the observation.

```yaml
observation:
  id: obs-42
  observed_at: "2026-12-26T10:00:00Z"
  source: inventory-import
  scope: office
  host_id: host-7
  address: 192.0.2.20
  endpoint: {transport: tcp, port: 443, state: open, virtual_host: git.example}
  service: https
  evidence:
    app: {signal: imported-application, name: GitLab, version: "17.8.2"}
    server: {signal: imported-server, name: nginx, version: "1.26.2"}
recognition_run:
  id: run-8
  observation_id: obs-42
  ruleset: "r3"
  catalog_revision: "c1"
  state: complete
claims:
  - id: claim-1
    run_id: run-8
    subject: route
    component: application
    product: gitlab
    version: "17.8.2"
    evidence: [app]
    rule: gitlab-import
    automatic: accepted
  - id: claim-2
    run_id: run-8
    subject: route
    component: web-server
    product: nginx
    version: "1.26.2"
    evidence: [server]
    rule: nginx-import
    automatic: accepted
```

### Operator decisions

Keep decisions append-only. Resolve the subject key from the basis
observation and the specified scope. Require an actor and timestamp.

```yaml
id: decision-4
basis_observation: obs-42
subject: route
component: application
product: gitlab
field: identity
verdict: confirmed
actor: operator-2
decided_at: "2026-12-26T12:00:00Z"
```

Use one field per decision. An identity confirmation or rejection applies
to that subject and product until revoked or superseded. A conflicting
identification in the same slot suspends automatic use and requests review.
An explicit `unknown` withholds acceptance. A version, edition or build
decision requires the exact value and applies only to the basis observation.
Corrections link to the previous decision via `supersedes`. Decisions never
advance the time at which a product was seen.

Manual selection also works for products without rules. Record a local
operator observation with its own time and location when the operator
supplies new evidence. A manual claim references its basis observation and
confirming decision directly, without inventing a rule or recognition run.

### Deriving current state

1. For each observation publish one complete recognition run at a time.
   A successful reevaluation replaces the previous set atomically, even
   when empty. Ignore late jobs for superseded rulesets. Retain old runs
   for audit. A failed job cannot erase the last complete result.
2. Group observations by subject and component, falling back to product ID
   for independent software. For each reporting source, take its latest
   relevant observation by collection time. Use observation ID only for
   stable display. Equally recent conflicting reports remain ambiguous.
   Compare the latest reports of independent sources within one configured
   reporting interval of the newest report. Disagreement blocks acceptance
   of the disputed field until the sources agree, the conflicting report
   ages out or an operator adjudicates the evidence. If the interval is
   unset, compare all unexpired reports. A later unrelated signal says
   nothing about this slot. When a reevaluation retracts a claim, invalidate
   assessments that depended on it. Do not silently reinstate a superseded
   version.
3. Track identity and version with separate last-seen times and claim
   references. A newer identification without a version leaves the prior
   release visible as history only. Never use it for a new warning.
   Contradictory evidence blocks a current conclusion about the disputed
   field. Expired evidence stays visible as last seen.
4. Only an open endpoint supplies service evidence. On explicit listener
   closure or confirmed address retirement, move outstanding exposure and
   lifecycle findings for affected endpoints to `needs-review`. Require new
   evidence before reopening. A gap, filtered result or additional address
   cannot establish removal. Without retirement evidence, let the old
   observation expire under policy.

A move starts a separate endpoint history. A host may serve different
applications on its LAN and management addresses. Carrying an approval
across addresses could silently authorize a new exposure. Keep host-level
decisions, flag possible moves for review and never transfer endpoint
approvals automatically. During overlap, related findings can be grouped
for display while retaining their distinct evidence.

## 4. Lifecycle enrichment

Use [endoflife.date API v1](https://endoflife.date/docs/api/v1/) as an
optional source. This stage interprets saved identifications. Existing
[collection code](../internal/enrichment/) also uses the word “enrichment”
for gathering signals. Lifecycle evaluation never requests a probe.

Maintain reviewed mappings outside the catalog. Keys are Scanorama product
IDs. Require a provider product, a named support milestone and exactly one
of a fixed cycle or an allowlisted resolver. Reject duplicate mappings,
unknown IDs and unsupported milestones before activation.
These mappings are illustrative, including IDs beyond the example catalog.

```yaml
provider: endoflife.date
mappings:
  gitlab:
    product: gitlab
    resolver: gitlab-major-minor
    milestone: maintenance-support
  apple-iphone-6:
    product: iphone
    cycle: "6"
    milestone: device-support
```

- For [GitLab](https://endoflife.date/api/v1/products/gitlab/), map
  `17.8.2` to the exact release name `17.8` and use maintenance support
  (`eolFrom`). Active support (`eoasFrom`) ends earlier. Do not apply
  this convention to other products. Reject ambiguous suffixes, incomplete
  versions and editions whose support terms cannot be determined.
- For [iPhone](https://endoflife.date/api/v1/products/iphone/), the exact
  hardware model selects a release without an iOS version. End of sale
  (`discontinuedFrom`) and end of support (`eolFrom`) are separate.
  A family alone cannot select the model.
- An unmapped UniFi OS release remains identifiable. Its lifecycle is
  `unknown`. Never guess the nearest cycle or use another product's data.

### Applicability before version matching

Allow a mapping to require an edition, distribution or package source.
Before selecting a cycle, check that the evidence establishes whose
support schedule applies. A distribution may maintain OpenSSH through
backports. Its upstream version alone cannot establish the maintenance
status of that package. If a distribution-specific policy depends on a
second observation, require an explicit link to the same installation,
retain both claim IDs and expire the assessment when either input expires.
Sharing an IP or host is insufficient. The pilot returns `unknown` for
such cases until it can verify that link.

### Refresh and offline operation

Refresh a fixed, reviewed set of public schedules independently of what the
site runs. Allow offline import. Online refresh is opt-in. Never construct a
request from a local observation or send any local identifiers or evidence.
Validate snapshots before replacement and keep the last good copy on error.
Store the snapshot identifier, fetch time and mapping revision. Recompute
locally when the day changes, a snapshot or mapping changes, or an accepted
claim changes. No rescan is required. Evaluate only currently relevant
releases during scheduled work. Leave historical evaluations intact.

### Binding a result to evidence

Share an evaluation across claims with the same product, resolved cycle,
relevant edition or build, milestone, provider, mapping revision, snapshot
and UTC evaluation date. Keep a separate link to **each** contributing
claim and decision. Repeated checks of the same inputs are idempotent.
When resolution fails, attach the unknown reason directly to that claim.

An example evaluation uses the GitLab maintenance date from the linked
release data. Times and revision identifiers are illustrative.

```yaml
evaluation:
  id: eval-9
  product: gitlab
  provider: endoflife.date
  provider_product: gitlab
  cycle: "17.8"
  mapping_revision: "m2"
  snapshot: "s12"
  fetched_at: "2026-12-27T04:00:00Z"
  checked_at: "2026-12-27T05:00:00Z"
  eval_date: "2026-12-27"
  milestone: maintenance-support
  end_of_life: "2025-04-17"
  status: ended
assessment:
  id: assessment-6
  claim_id: claim-1
  decision_ids: [decision-4]
  evaluation_id: eval-9
  observation_state: current
  snapshot_state: fresh
```

### Time and uncertainty

Keep `observed_at`, `fetched_at` and `checked_at` distinct. Evaluate the
release as of the check. Never rewrite what was known at observation time.
Preserve the provider label and apply the following rules in order.

1. Missing coverage, conflicting facts at snapshot time or an uncertain
   match yield `unknown` with a reason. Keep any raw version unchanged.
2. For a known end date, mark the milestone `ended` from 00:00 UTC on that
   date. A cached flag describing yesterday cannot override today's date
   transition. Before the cutoff require evidence of current support.
3. Without a date accept an explicit status for that milestone from a
   fresh snapshot. Never synthesize a date. Otherwise return `unknown`.
4. Label the result `supported` only for the mapped milestone. Treat
   extended coverage and private contracts separately. Without evidence of
   entitlement, report only the public milestone.

Give policies separate maximum ages for the observation and the snapshot.
For the pilot use 30 days and 7 days respectively, both configurable.
At either limit move the assessment out of current use. Preserve its last
known value, age and reason. Importing an old file or rechecking a cached
answer cannot reset these clocks. Run the same checks at startup after
downtime and when either limit expires.

For example, an offline site imports a schedule fetched on 1 December
with a deadline of 27 December. On the 27th, show that the cached deadline
passed and that the schedule is stale. Suppress new automatic findings and
move previous warnings to review. A fresh schedule confirming that date
can open the warning without another scan if the observation is still
current. Keep this distinction visible to operators working offline.

## 5. Findings

**First release.** Implement lifecycle findings. Keep the expectation
model below as a design for later exposure review.

An expectation records what an operator allows at a host or endpoint.
Confirming GitLab does not approve its exposure. A policy can surface a new
unreviewed service even when its software and lifecycle are unknown.
Key expectations by exact subject and criterion (service or product).
Do not inherit an allowance from a host to its routes. Record
`allowed` or `unwanted`, actor, time and optional reason. Absence means
`unreviewed`. A rejection of an identity is never an exposure policy.

For lifecycle findings, require a current accepted claim, a fresh evaluation
and an applicable ended milestone. Show what was last seen and when, the
provider, cycle, date and evidence. For example, “GitLab 17.8.2 was observed
on git.example on 26 December. The provider lists maintenance support for
17.8 as ended on 17 April 2025.” This makes no claim about a vulnerability
or a customer's private support contract.

Use a stable policy ID, subject key and component for grouping. Include
product and milestone for lifecycle findings and the relevant criterion
for exposure findings. Carry the policy revision and cycle in the event
history. An upgrade between two ended cycles updates the same finding.

```yaml
id: finding-14
policy: maintenance-ended
subject:
  scope: office
  host_id: host-7
  address: 192.0.2.20
  transport: tcp
  port: 443
  virtual_host: git.example
component: application
product: gitlab
milestone: maintenance-support
events:
  - at: "2026-12-27T05:00:00Z"
    policy_revision: "p1"
    cycle: "17.8"
    state: open
    reason: support-ended
    assessment_id: assessment-6
```

Append an event when the conclusion or its material basis changes. A repeat
check updates last-checked information without another notification.
Keep operator acknowledgment separate from status. New positive evidence
of a supported release moves the finding to `resolved`. A provider
correction or retracted identification that disproves the original
conclusion moves it to `withdrawn` with an explicit reason.
Missing or stale inputs move an open finding to `needs-review`. A gap
cannot establish remediation. Reopen the same finding if the condition
recurs, preserving the intervening changes.

### Worked timeline

Assume a single named route, fresh schedules and the same application slot.
All versions and transitions in this table are test inputs.

| Event in arrival order | Current view | Lifecycle finding |
| --- | --- | --- |
| Monday, trusted report of GitLab 17.8.2 | GitLab 17.8.2 | Open for ended maintenance |
| Operator confirms identity | The same product and observed version | Unchanged |
| Tuesday, report identifies GitLab without a version | GitLab, version unknown. Show 17.8.2 as last seen Monday. | Needs review |
| A Sunday report arrives late | Tuesday still determines the current version | Unchanged |
| New rules reinterpret Tuesday's evidence as GitLab Runner in the same slot | Conflict with the confirmation. Preserve both runs for inspection. | Needs review, no Runner warning |
| Wednesday, trusted GitLab report with a supported release, operator settles the conflict | GitLab with Wednesday's version | Resolved, link the new assessment |

## Acceptance cases

| Scenario | Required outcome |
| --- | --- |
| A silent host is later assigned a different IP | Preserve its history by host ID. Do not copy it to a new occupant of the old address. |
| A speaker exposes SSH | Show SSH and any identified daemon separately. Preserve the speaker identity. |
| A NAS exposes Docker | Hardware, DSM and Docker coexist. A published app alone cannot prove Docker. |
| Two virtual hosts share one ingress | Keep independent claims and versions. Infer no cluster topology. |
| GitLab is identified but only NGINX has a version | GitLab lifecycle stays unknown. NGINX retains its own version. |
| A phone is discontinued but still supported | Keep the model searchable. No end-of-support finding. |
| A support deadline passes overnight | Reevaluate the saved claim once, preserving its observation time. Repeat runs do not duplicate findings. |
| Refresh fails or a provider revises a date | Keep the previous snapshot and history. Explain a correction separately from a network change. |
| A second collector reports another version minutes later within the same interval | Keep identity, mark version disputed and suspend automated lifecycle conclusions. |
| A host moves addresses and retires its previous address | Review old endpoint findings. Carry only host decisions forward. |
| An OS distributor may maintain an older package | No upstream end-of-support finding without applicable package evidence. |
| A release moves from one ended cycle to another | Update one open finding and retain its review history. |

## Review decisions

The two independent reviews challenged how the design handles time,
scope and provider data. These decisions explain the main tradeoffs.

| Objection or suggestion | Decision and cost |
| --- | --- |
| Claude and Gemini both questioned using an address in endpoint identity. Gemini suggested using it only for multi-address hosts. | Keep the address for every endpoint. This avoids merging distinct interfaces or changing keys when a second address appears. A move may require renewed review. |
| Claude objected to recalculating lifecycle data for every claim. | Share release evaluations. The extra assessment link preserves the evidence behind each finding. |
| Claude asked how to handle a missing version. Gemini also flagged conflicting reports arriving minutes apart. | Keep history and withhold disputed conclusions. This can delay a warning until evidence agrees. |
| Gemini favored issuing warnings from stale schedules with a visible tag. | Display expired cached dates but gate automatic findings on freshness. Offline sites need periodic imports for current warnings. |
| Gemini challenged using a single upstream version to judge distribution packages. | Require evidence for the applicable support policy. Leave unverified cases unknown. |
| Gemini objected to putting the cycle in the finding key and advised deferring exposure policy. | Keep cycle in event history and start with lifecycle findings. Exposure review will need its own policy tests. |

## Delivery and open decisions

1. Validate rule references and replace the single winner with scoped claims.
   Exercise the cases above using synthetic observations.
2. Add a local evaluator with frozen GitLab and iPhone fixtures and a test
   clock. Test unmapped products, conflicting evidence and date boundaries.
3. Add refresh and findings after testing offline behavior, request privacy,
   deduplication and corrections. Defer database layout, UI, migrations,
   deployment correlation and fingerprint engine selection.

Before enabling automated findings, validate the pilot's freshness limits
against actual reporting intervals and review each trusted source. Leave
contract-specific decisions to operators. Keep the first provider
integration small until a second provider demonstrates a need for a common
interface.
