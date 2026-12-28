# Public support schedules

The [bundled snapshot](snapshot.json) comes from two public endoflife.date
API v1 schedules, [GitLab](https://endoflife.date/api/v1/products/gitlab/)
and [iPhone](https://endoflife.date/api/v1/products/iphone/). The snapshot
includes the [upstream license](LICENSE.endoflife.date). Fetch retains the
product, release name, end-of-support date and explicit end-of-support flag.
It discards end-of-sale dates, active-support dates and latest releases.

Only an explicit call to `Fetch` contacts the provider. Export its returned
snapshot as JSON for offline transfer. Use `Decode` to validate the entire
file before replacing the cache. The checksum detects accidental changes.
Obtain the file from a trusted source and preserve its original timestamp.

The evaluator supports GitLab major.minor.patch versions and exact iPhone 6,
13 and 15 models. Unknown cycles, unverified package sources, ambiguous
builds, contradictory provider data and expired snapshots cannot trigger a
new end-of-support warning.

[Hardware mappings](hardware.yaml) associate exact catalog model IDs with
reviewed provider products and release cycles. The same table determines
which hardware cycles a complete snapshot must contain. A family match or
a device's firmware version cannot select a support schedule. Products
without an explicit mapping, including Apple TV, remain unknown.

To add a model, verify that its provider cycle covers the precise hardware,
add its mapping and increment `MappingRevision` in `Evaluate`. Check that the
bundled snapshot and refresh fixtures contain the cycle. Adding a new
provider product also requires reviewing the fixed fetch list and milestone
label in Go. Hardware observations never change outbound requests.
