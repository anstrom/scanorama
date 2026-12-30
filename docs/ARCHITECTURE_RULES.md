# Architecture rules

These rules are binding for every change to collection, recognition, inventory
and the views built on them. Code review checks each change against them and
cites a rule by its number. A violation blocks the merge.

To change a rule, change this page in its own pull request and get the
maintainer's approval first. Never change a rule in the pull request that
needs the change. [Product identity, inventory and lifecycle](PRODUCT_ARCHITECTURE.md)
gives the background. Where the two disagree, this page applies.

## Purpose

- **P1. Answer in this order:** what is this device, which services and
  software does it run, and, where it matters, which operating system. A device
  with a known identity and known services is complete without an OS.
- **P2. Scanorama is an inventory, not a monitoring system.** Describe what is
  there. Don't rate it as healthy or in need of attention. A finding about a
  product whose support has ended is a fact and may be shown.

## Evidence

- **E1. Observations don't change.** Keep the source, scope, address, endpoint
  and time of what was seen. A new interpretation never rewrites an observation
  or its time.
- **E2. Ownership comes before interpretation.** Evidence identifies a host only
  if it came from an address in the period in which the host held it, and no MAC
  conflict is open. A floating address is exempt from the conflict check. A MAC
  address is evidence, never the key of a host.
- **E3. State which evidence counts, and for what.** Don't share one general
  "eligible" flag between these uses:
  - Automatic identification needs recent evidence. If it came from a port,
    the port must not have been found closed since.
  - Dating or explaining a user's decision may use older evidence that agrees
    with it, from the same host and address period.
  - Renewing support status needs recent evidence that agrees, from a source
    allowed to do so. A private rule never renews it for a bundled product.
- **E4. A rule reads one observation.** Two observations may support each other
  only if they belong to the same host, the same address period and compatible
  scopes, and come from independent sources. Reading the same observation
  twice adds nothing.
- **E5. Evidence from an endpoint stays there.** A service behind a proxy
  doesn't identify the host.

## Catalog and operating systems

- **C1. There are three kinds of products:** hardware, OS and software. Each
  has its own release and support dates.
- **C2. `os_applicability` says whether an OS answer matters:** `general`,
  `embedded` or `undetermined`. It isn't an answer. Never create an
  "embedded" OS product.
- **C3. Never guess the OS of an embedded device.** Accept firmware that
  the device itself reports. It needs no kernel family.
- **C4. A name guessed by nmap isn't an answer.** An nmap result may only give an OS from
  the catalog for general computers or a plain family, with open and closed TCP
  ports as support. Show the raw text only in technical details.

## Collection and extensions

- **X1. Use the simplest mechanism that works:** a catalog rule first, then a
  pure parser for payloads that a rule can't express, then a plugin when a new
  request to the device is needed.
- **X2. Rules, parsers and plugins record facts, never answers.** They don't
  write to hosts, set a state or decide precedence.
- **X3. Plugins are compiled in and do no I/O.** They declare a trigger over
  stored evidence, a bounded read-only request and a decoder. A trigger stops
  firing once its question is answered, also when a user answers "unknown".
  There is no loader for external plugins.
- **X4. The probe engine does all network traffic for plugins.** It alone sends
  their requests and applies exclusions, limits and time budgets. It checks that
  the host still holds the address directly before each send.
- **X5. No product or vendor checks in the scan planner.** Put them in a rule
  or a plugin trigger.

## Scanning

- **S1. One function decides the next scan.** Previews, filters and counts use
  the same decision or are proven equal to it by a test.
- **S2. Ports and services come first, then device identification, and OS
  detection last.** Automatic OS detection never runs for embedded hosts or when
  the OS is already known directly.
- **S3. Store the stage, variant, address period and outcome of a scan as
  fields.** Never read them from a name.
- **S4. Every run ends.** It finishes when no eligible work is left within its
  scope and limits. Within a run, try each stage and variant only a bounded
  number of times per host and address period. A host that stays unidentified is
  a normal result. Count work that failed or couldn't start.

## Resolving

- **R1. `identity.Resolver` is the only place that decides an identity.**
- **R2. Resolve in five phases.** A phase uses only the phases listed for it:

  | Phase | Decides | May use |
  | --- | --- | --- |
  | A | Ownership, user decisions, role and form clues that need no OS | Evidence |
  | B | OS answers that don't depend on the hardware product | A |
  | C | Hardware form: physical, virtual or unresolved, never from an OS guess | A, B |
  | D | Hardware product and `os_applicability` | A, C |
  | E | Final OS, role and support status | A, B, C, D |

- **R3. A conclusion never supports itself.** It can't give authority to
  evidence it was based on, not even through another answer.
- **R4. A user's decision outranks automatic answers.** Observed and reported
  evidence outranks hints. Private rules only suggest.
- **R5. Suggestions are for display.** Their order never changes an OS answer,
  the hardware form, a scan decision or support status.
- **R6. Keep the state of an answer apart from the state of its suggestions.**
  A valid model that isn't in the catalog is reported, not unidentified.

## Views

- **V1. One snapshot per request.** Every answer, count and filter in a response
  uses the same data, time, catalog and visibility.
- **V2. The backend chooses what to show.** The frontend displays it and never
  works out its own best guess.
- **V3. Keep three results apart:** what to show for a host, which products a
  host belongs to, and what is established well enough to act on. Scans and
  support status use only the last one. Support status needs an accepted
  product from the catalog.
- **V4. A product's count and its host list come from the same function.**
- **V5. Show one best guess.** Leave out conflicting evidence and outliers, or
  keep them in technical details.
- **V6. Measure each kind of knowledge on its own.** OS coverage counts general
  hosts and lists undetermined ones separately. Embedded hosts never count as
  missing an OS.
- **V7. Explain recognition as it works.** A description of a rule names every
  condition the code checks, such as an open port.
- **V8. Checks of contributed rules stay strict.** They run apart from the
  resolver, and a tie between related products fails instead of falling back to
  their common family.

## Known exceptions

Existing code that doesn't follow these rules yet. New code must not add to
it, and a change that touches it must not make it worse. Remove an entry when
its issue is closed.

| Rules | Issue |
| --- | --- |
| C2, C3, C4, V6 | [#2302](https://github.com/anstrom/scanorama/issues/2302) |
| S1, S3 | [#2260](https://github.com/anstrom/scanorama/issues/2260) |
| S2 | [#2303](https://github.com/anstrom/scanorama/issues/2303) |
| X3, X5 | [#2304](https://github.com/anstrom/scanorama/issues/2304) |
| R5 | [#2296](https://github.com/anstrom/scanorama/issues/2296) |
| R2, R3, R6, V2, V3 | [#2297](https://github.com/anstrom/scanorama/issues/2297) |
| V1 | [#2259](https://github.com/anstrom/scanorama/issues/2259) |
| P2 | [#2306](https://github.com/anstrom/scanorama/issues/2306) |
