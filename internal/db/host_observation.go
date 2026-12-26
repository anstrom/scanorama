package db

// A host has two times next to last_seen that say when it really answered
// (migration 085). last_seen itself is moved by every write that concerns the
// host, also by a scan that stores its results long after the answer.
//
//   - last_observed_at is the latest time one of our own probes got an answer
//     from the host. It is only ever raised.
//   - last_unobserved_seen_at is the latest time the record, or one merged into
//     it, was recorded as seen without such an observation behind it. It is
//     NULL once an observation has reached it. Only an insert and a merge set
//     it; a write that is not an observation leaves both columns alone.
//
// hostDuplicateQuery reads a host by its observations alone when the second
// column is NULL.

// sightingObservedAtSQL is the time of a discovery sighting: now when the host
// itself answered, $7 as in DiscoveredHost.args, and NULL otherwise.
const sightingObservedAtSQL = `CASE WHEN $7::boolean THEN NOW() END`

// sightingObservedSQL records the observation of a discovery sighting.
// GREATEST keeps a later observation even if transactions commit out of order.
// A NULL sighting time leaves the observation and its outstanding bound alone.
const sightingObservedSQL = `last_observed_at = GREATEST(hosts.last_observed_at, ` + sightingObservedAtSQL + `),
			last_unobserved_seen_at = CASE
				WHEN hosts.last_unobserved_seen_at <= GREATEST(hosts.last_observed_at, ` + sightingObservedAtSQL + `)
				THEN NULL ELSE hosts.last_unobserved_seen_at END`

// mergedObservationSQL is the part of the merge that combines the two times of
// the target t and the source s: the later observation, and the later bound
// unless that observation has reached it. Both are maxima, and a bound is
// dropped only when the final observation would reach it too, so merging
// several hosts gives the same result in any order. GREATEST ignores NULL.
const mergedObservationSQL = `last_observed_at = GREATEST(t.last_observed_at, s.last_observed_at),
			last_unobserved_seen_at = CASE
				WHEN GREATEST(t.last_unobserved_seen_at, s.last_unobserved_seen_at)
					<= GREATEST(t.last_observed_at, s.last_observed_at) THEN NULL
				ELSE GREATEST(t.last_unobserved_seen_at, s.last_unobserved_seen_at) END`
