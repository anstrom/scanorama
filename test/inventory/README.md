# Inventory benchmark

Measures host sorting, the missing-name filter and coverage on a synthetic
inventory through the API server's router (#2100). Two additional scenarios
measure `GET /hosts/{id}` for host index 2 (a rescan, OpenSSH, GitLab and
mDNS) and `GET /stats/summary` for the dashboard. These are single API
requests, excluding other requests and rendering in the browser.

Normal CI runs only two things from this directory: a test that pins the
digest of the logical inventory, and an integration test that a host page and
coverage take the same number of statements for any number of hosts. Timings
need the `inventorybench` build tag.

## Run

The benchmark takes its PostgreSQL from `INVENTORY_BENCH_DATABASE_URL` and
from nowhere else. It fails without it. The role has to be allowed to create
databases: each run creates one, and drops it at the end. The database named in
the URL is only connected to, not migrated. The integration test is separate:
it uses `TEST_DB_*` like other database tests, and skips without a database.

Use a PostgreSQL 18 of your own, on Linux. The block below is one round, one
run of every size, on a new container. It stops at the first failure, and
removes the container only if it created it.

```bash
(
set -eu
round=1
# Fails when the name is taken, before the trap below can remove anything.
docker run -d --name scanorama-2100 -p 127.0.0.1:55400:5432 \
  -e POSTGRES_USER=bench -e POSTGRES_PASSWORD=bench postgres:18-alpine
trap 'docker rm -f -v scanorama-2100' EXIT
# Over TCP the server answers only once it has finished setting up.
timeout 60 sh -c 'until docker exec scanorama-2100 pg_isready -q -h 127.0.0.1 -U bench; do sleep 1; done'

mkdir -p bench-out
export INVENTORY_BENCH_DATABASE_URL='postgres://bench:bench@127.0.0.1:55400/bench?sslmode=disable'
export INVENTORY_BENCH_OUT="$PWD/bench-out"
# One size per process, so that peak memory belongs to that size.
for size in 1000 5000 10000 50000 100000; do
  INVENTORY_BENCH_SIZE="$size" INVENTORY_BENCH_RUN="$round" \
    go test -tags=inventorybench -run TestInventoryBenchmark -count=1 -v -timeout 3h ./test/inventory
done
)
```

Run at least two rounds, with `round` counting up, on an idle machine, and
compare only runs of the same machine and PostgreSQL.

| Variable (`INVENTORY_BENCH_…`) | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | required | `postgres://user:password@host:port/database`, `sslmode` optional |
| `SIZE` | 1000 | hosts |
| `SAMPLES` | 40 | measured requests per scenario and client count, at least |
| `WARMUP` | 5 | requests before measuring, one at a time |
| `CLIENTS` | `1,8` | concurrent clients |
| `OUT`, `RUN` | temp dir, 1 | where the results go, and the run's label |
| `SCENARIOS` | | regular expression selecting scenarios |

Each run first checks order, pages, counts and rows, then writes
`results-*.jsonl` (latency, allocations, memory and statement count),
`statements-*.jsonl` (median time of each statement), `plans-*.txt`
(`EXPLAIN (ANALYZE, BUFFERS)` of the statements the server sent) and
`environment-*.json`.

## Comparing the final build (#2167)

The baseline is the production code of
`dcb4240e0607741540c463e8aef4e49ea0e5fec4` with the test files of the commit
before the last one of pull request 2181, `FETCH_HEAD~1`. The last commit
makes the writer store the origin of evidence, which the schema has since
migration 102 and the baseline does not have. Use the tests in this
checkout for the final build.

```bash
git fetch origin pull/2181/head
git worktree add --detach ../inventory-baseline dcb4240e0607741540c463e8aef4e49ea0e5fec4
git -C ../inventory-baseline checkout FETCH_HEAD~1 -- test/inventory
```

To include `detail` and `dashboard` on the baseline, apply just the change
that adds those two requests. Run this from the final checkout. The baseline
keeps its original writer, expectations and list scenarios.

```bash
git diff baaeb288 HEAD -- test/inventory/bench_test.go | git -C ../inventory-baseline apply
```

Checks for a comparison with the final build:

- Use separate fresh clusters for the baseline and the final build. Their
  schemas are incompatible; never give the final build a baseline database.
- Keep the hosts, job grouping, scan ages, source evidence, page sizes,
  filters, rank orders and scenarios. Record both code revisions, and check
  that both digests are equal.
- Check the stored row counts in `writer_test.go`. The final build recognizes
  observations when reading the page. It has no separate recognition run to
  publish. Production recognition and capability lookup affect the response
  without changing either digest.
- Check each kind separately. Hardware selections use canonical model IDs
  (`devialet-dione`, `ubiquiti-usw-flex`). A certificate hint can appear
  alongside a different selection. The writer stores both declined answers
  in the fixed workload as `unknown`, which hides suggestions. An uncataloged
  OS retains its label. A rejected product remains in the
  rejection list for its TCP endpoint, outside accepted software.
- Keep the name, order, pagination and count expectations. Check again that a
  saved rank order takes effect.
- Coverage counts detected service products and banners as evidence whether or
  not the product is accepted. Keep that unless the coverage contract changes,
  and report a changed result on its own.
- Explain every constant change of a statement count.

Run both builds back to back, in paired rounds. Forty-eight concurrent samples
are a short burst, so in both builds add a sustained pass of at least 200
samples with eight clients, as a second command in the loop above:

```bash
  INVENTORY_BENCH_SIZE="$size" INVENTORY_BENCH_RUN="$round-sustained" \
    INVENTORY_BENCH_CLIENTS=8 INVENTORY_BENCH_SAMPLES=200 \
    go test -tags=inventorybench -run TestInventoryBenchmark -count=1 -v -timeout 3h ./test/inventory
```

The thresholds are in the description of pull request 2181.

## Reading the numbers

- Server and clients share one process, so allocations include the test's
  request and response. PostgreSQL's memory is not counted.
- Peak memory is the highest resident size of the whole process, in MiB, while
  a scenario is measured: server, clients and what the benchmark holds. It is
  not the memory of one request. Allocations are in MB (10^6 bytes).
- Statement times come from separate requests through a proxy between the
  server and PostgreSQL. They include the transfer and reading of results, so
  their share of a request's latency is approximate.
- The statement count counts `BEGIN` and `COMMIT`, and the API key lookup of
  every request.
- Request logs are discarded and rate limiting is off.
- PostgreSQL's JIT changes large queries, and not every build has it.
  `environment-*.json` records `jit_available`; compare only runs where it and
  the `jit` setting agree.
- There are about 64 scan jobs per 1,000 hosts. The host list query gets slower
  with more of them, so the grouping is defined with the inventory, in
  `logical_test.go`.
- The server loads `/etc/scanorama/products.d` when it exists. Run on a machine
  without private product rules.

## The inventory

`logical_test.go` defines every host from a seed and its index, so a smaller
inventory is a prefix of a larger one. `environment-*.json` records two
digests: `digest` of the hosts, and `workload_digest`, which adds the grouping
into scan jobs. `expect_test.go` works out names, order, pages, counts and
products from the same definitions without calling production code. After
loading, the number of rows in each table is checked against the hosts.

About 22% of hosts have no usable name (some have only unusable ones). The
others are named by custom names, hostnames, mDNS, SNMP, PTR, DNS zone records
and verified certificate names, often several, with shared names as ties.
60% were port-scanned, many twice, 15% serve certificates, some advertise mDNS
services, and some carry a device confirmation, a declined answer or a rejected
product.

## Rebuilding it on another schema

Only `writer_test.go` knows the schema. For a new one, rewrite `store` and
`expectedRows` so that the database holds the same facts. Leave
`logical_test.go` alone: the digest test fails if the data changes. Evidence
counts for 30 days, so the writer dates it back from the run, by 22 days at
most.

| Logical fact | Where this schema keeps it |
|---|---|
| host, status, last seen, score, MAC, vendor, device type, OS | `hosts` |
| custom name, manual and unsourced hostname, mDNS name | `hosts` |
| PTR names, SNMP name, DNS zone records, certificates | `host_dns_records`, `host_snmp_data`, `dns_zone_records`, `certificates` |
| port results, earlier and latest, and banners | `scan_jobs`, `port_scans`, `port_banners` |
| scan job grouping (`hostsPerJob`, `rescanEarlier`) | `scan_jobs`, `port_scans.job_id` |
| mDNS advertisements | `identity_observations` |
| where and when evidence was read | `origin` of `port_scans`, `port_banners`, `certificates`; `identity_observations.period`; `certificates.dns_checked_at`; `address_periods` and `address_ports` from triggers |
| observed software and OS | `identity_observations` |
| selected device, declined answer, rejected product | `identity_decisions` and `identity_live_decisions` |

`api_test.go` reads the list and coverage responses (`data[].id`,
`display_name`, `identity`, `mdns_services`,
`pagination.total_items`, and the coverage counts) and saves the rank order
through `PUT /admin/settings`.

The writer supplies exact matches with both TCP port states for the expected
OS labels. For hosts with an OS and a certificate, it saves any specified
device type as an operator choice. This keeps the expected certificate hints
independent of the OS fingerprint.

Resolving a batch of detections takes nine statements for host facts,
decisions, observations, classifier inputs and certificates. Smart Scan
shares the inventory resolver. Each standalone call takes 15 statements
including the transaction, planner reads, support schedule and decision
ports. A batch with operator selections adds seven historical evidence
reads. The two calls together take 37 statements at 150 hosts and 44 at
1,200 because the larger suggestion set also includes selections.
Device type refresh shares the six evidence queries with the OS resolver.
It adds only the three reads for host facts, decisions and observations.
An unchanged batch costs 11 statements including the transaction, up from
8. A changed batch costs 24, up from 18. It reads again under lock and
writes the result. Each pass also lists eligible hosts once.

## Hourly device type refresh

With the same `INVENTORY_BENCH_DATABASE_URL` and `INVENTORY_BENCH_SIZE` as above,
run `go test -tags=inventorybench -run '^TestDeviceTypeRefreshBenchmark$' -count=1 -v ./test/inventory`.
The first pass brings the fixture up to date. The next two measure an unchanged
inventory and one with the saved confidence cleared on 10% of hosts, spread
across batches. Elapsed time includes the pauses between batches. Database
time is the sum of statement times at the proxy, including fetching rows.

## Single-request inventory reads

With the same isolated PostgreSQL and `INVENTORY_BENCH_DATABASE_URL` as above,
set `INVENTORY_BENCH_SIZE` to 5000 or 20000. Set `INVENTORY_BENCH_JOINED=10`
to group 10% of hosts in pairs. The request benchmark logs status count
latency and the plan line for the interface report index when used. Run
`go test -tags inventorybench -run '^TestInventoryRequests$' -count=1 -v ./test/inventory`.
This portable subset measures the median of five sequential requests after
one warmup. A separate warmed client goes through the SQL proxy. The counts
include authentication, transaction boundaries and the transaction clock.

The HTTP request uses the full resolver for membership, OS grouping and
planning. In this fixture that includes the support schedule, the ports of
decisions, and seven historical evidence queries for operator selections.
The planner reads reply ages only for hosts with earlier plugin replies.
The standalone planner checks above use the same resolver.
