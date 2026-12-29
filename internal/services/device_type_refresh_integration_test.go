//go:build integration

package services

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
	identityfixture "github.com/anstrom/scanorama/test/fixtures/identity"
)

func fixedClock(at time.Time) func() time.Time { return func() time.Time { return at } }

// started is the reclassifier of a process that starts at a time.
func (s *storedInventory) started(at time.Time) *DeviceTypeReclassifier {
	return NewDeviceTypeReclassifier(s.hosts, slog.New(slog.DiscardHandler)).WithClock(fixedClock(at))
}

func (s *storedInventory) phone(id uuid.UUID, ip string, at time.Time) {
	s.t.Helper()
	snapshot, err := s.hosts.MDNSSnapshot(s.t.Context())
	require.NoError(s.t, err)
	s.saved(s.hosts.UpdateMDNSInfo(s.t.Context(), id, db.IPAddr{IP: net.ParseIP(ip)},
		db.MDNSInfo{Model: "iPhone15,4", Snapshot: snapshot, ObservedAt: at}))
}

func (s *storedInventory) refresh(ids []uuid.UUID, now func() time.Time) {
	s.t.Helper()
	_, _, err := s.hosts.RefreshDeviceTypes(s.t.Context(), ids, now)
	require.NoError(s.t, err)
}

// phones adds hosts whose only evidence is a model, classified when it was read.
func (s *storedInventory) phones(count int, at time.Time) []uuid.UUID {
	s.t.Helper()
	s.db.SetMaxIdleConns(4) // or every statement opens a connection
	ids := make([]uuid.UUID, count)
	for i := range ids {
		ids[i] = uuid.New()
		ip := fmt.Sprintf("10.9.%d.%d", i/250, i%250+1)
		s.exec(`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2::inet, 'up')`, ids[i], ip)
		s.phone(ids[i], ip, at)
	}
	s.refresh(ids, fixedClock(at))
	require.Equal(s.t, map[string]int{"phone inferred": count}, s.roles())
	return ids
}

// roles counts the hosts with each type and source.
func (s *storedInventory) roles() map[string]int {
	s.t.Helper()
	var all []string
	require.NoError(s.t, s.db.SelectContext(s.t.Context(), &all,
		`SELECT concat_ws(' ', device_type, device_type_source) FROM hosts`))
	out := map[string]int{}
	for _, role := range all {
		out[role]++
	}
	return out
}

// written changes whenever anything writes to a host.
func (s *storedInventory) written() []string {
	s.t.Helper()
	var all []string
	require.NoError(s.t, s.db.SelectContext(s.t.Context(), &all, `SELECT id || ' ' || xmin FROM hosts ORDER BY id`))
	return all
}

// TestDeviceTypeRefresh_GivesEveryRoleExample compares the role in every example of the
// identity contract that has one, after the first pass that follows each change.
func TestDeviceTypeRefresh_GivesEveryRoleExample(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	s := newStoredInventory(t)
	tested := 0
	for i := range set.Cases {
		example := &set.Cases[i]
		if !slices.ContainsFunc(example.Checks, func(c identityfixture.Check) bool { return c.Role != nil }) {
			continue
		}
		tested++
		t.Run(example.Name, func(t *testing.T) {
			s := *s
			s.t = t
			s.exec(`DELETE FROM hosts`)
			hosts := map[string]uuid.UUID{}
			for _, h := range example.Hosts {
				hosts[h.ID] = uuid.New()
				s.exec(`INSERT INTO hosts (id, ip_address, status, device_type, device_type_source,
					device_type_confidence) VALUES ($1, $2::inet, 'up', $3, $4, 70)`,
					hosts[h.ID], h.Address, h.Role.Type, h.Role.Source)
			}
			next := 0
			for j := range example.Checks {
				check := &example.Checks[j]
				for ; next < len(example.Events) && !example.Events[next].At.After(check.At); next++ {
					s.replay(hosts, set, &example.Events[next])
				}
				require.NoError(t, s.started(check.At).RefreshAll(t.Context()))
				host, err := s.hosts.GetHost(t.Context(), hosts[check.Host])
				require.NoError(t, err)
				got := identityfixture.Role{Type: *host.DeviceType, Source: *host.DeviceTypeSource}
				assert.Equal(t, *check.Role, got, "check %d", j)
			}
			require.Equal(t, len(example.Events), next)
		})
	}
	assert.Equal(t, 3, tested)
}

// replay stores what an event of an example found and refreshes the role at the time.
func (s *storedInventory) replay(hosts map[string]uuid.UUID, set *identityfixture.Set, e *identityfixture.Event) {
	s.t.Helper()
	ctx, id := s.t.Context(), hosts[e.Host]
	switch {
	case e.Type == "decide":
		checked, err := identity.CheckDecision(identity.OperatorDecision{
			Action: identity.DecisionAction(e.Decision.Action), Kind: productcatalog.Kind(e.Decision.Kind),
			Scope: identity.HostScope(), Target: identity.Target{ProductID: *e.Decision.ProductID},
		}, func(id string) (identity.ProductInfo, bool) {
			p, ok := set.Products[id]
			return identity.ProductInfo{Kind: productcatalog.Kind(p.Kind), Name: p.Name}, ok
		})
		require.NoError(s.t, err)
		_, err = db.NewDecisionRepository(s.db).Decide(ctx, id, checked)
		require.NoError(s.t, err)
	case e.Type == "observe" && e.Source == "mdns.name":
		snapshot, err := s.hosts.MDNSSnapshot(ctx)
		require.NoError(s.t, err)
		s.saved(s.hosts.UpdateMDNSInfo(ctx, id, db.IPAddr{IP: net.ParseIP(e.Address)},
			db.MDNSInfo{Name: "lab-" + e.ProductID + ".local", Snapshot: snapshot, ObservedAt: *e.ObservedAt}))
	case e.Type == "observe":
		s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(ctx, e.Address, s.banner(id, *e.ObservedAt, "", e.Label)))
	default:
		s.t.Fatalf("no way to replay %s", e.Type)
	}
	s.refresh([]uuid.UUID{id}, fixedClock(e.At))
}

// Evidence expired while the process was down. The first pass of the next one finds
// it, and later passes and processes leave the hosts alone.
func TestDeviceTypeRefresh_AfterRestart(t *testing.T) {
	s := newStoredInventory(t)
	read := time.Now().UTC().Truncate(time.Microsecond)
	expired := read.Add(identity.Policy{}.ObservationWindow())
	s.phones(3, read)
	stored := s.written()

	before := s.started(expired.Add(-time.Microsecond))
	require.NoError(t, before.RefreshAll(t.Context()))
	assert.Equal(t, stored, s.written(), "nothing has expired")

	after := s.started(expired)
	require.NoError(t, after.RefreshAll(t.Context()))
	assert.Equal(t, map[string]int{"unknown inferred": 3}, s.roles())
	stored = s.written()
	require.NoError(t, after.RefreshAll(t.Context()))
	require.NoError(t, s.started(expired.Add(time.Hour)).RefreshAll(t.Context()))
	assert.Equal(t, stored, s.written(), "no further changes")
}

// A new version of the rules classifies the hosts of the previous one after it starts.
func TestDeviceTypeRefresh_AfterRuleChange(t *testing.T) {
	s := newStoredInventory(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ids := s.phones(4, now)
	s.exec(`UPDATE hosts SET device_type = 'camera'`)
	s.exec(`UPDATE hosts SET device_type = NULL, device_type_source = NULL WHERE id = $1`, ids[1])
	s.exec(`UPDATE hosts SET device_type_source = 'manual' WHERE id = $1`, ids[2])
	s.exec(`UPDATE hosts SET device_type_source = 'confirmed' WHERE id = $1`, ids[3])

	require.NoError(t, s.started(now).RefreshAll(t.Context()))
	want := map[string]int{"phone inferred": 2, "camera manual": 1, "camera confirmed": 1}
	assert.Equal(t, want, s.roles())
	stored := s.written()
	require.NoError(t, s.started(now).RefreshAll(t.Context()))
	assert.Equal(t, stored, s.written(), "answers already match")
}

// Two processes may do the same pass at the same time.
func TestDeviceTypeRefresh_TwoProcesses(t *testing.T) {
	s := newStoredInventory(t)
	read := time.Now().UTC().Truncate(time.Microsecond)
	expired := read.Add(identity.Policy{}.ObservationWindow())
	const count = 2*deviceTypeRefreshBatch + 50
	s.phones(count, read)
	done := make(chan error, 2)
	for range cap(done) {
		go func() { done <- s.started(expired).RefreshAll(t.Context()) }()
	}
	for range cap(done) {
		require.NoError(t, <-done)
	}
	// Each leaves alone what the other holds, so together they did everything.
	assert.Equal(t, map[string]int{"unknown inferred": count}, s.roles())
}

// Compare each saved answer with a fresh classification after a mixture of changes
// to hosts and observations. Keep the sequence reproducible.
func TestDeviceTypeRefresh_MatchesExplicitClassification(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	ids := s.phones(125, now.Add(-time.Hour))
	rng := rand.New(rand.NewPCG(2161, 1479))
	for step := range 225 {
		i := rng.IntN(len(ids))
		id := ids[i]
		ip := fmt.Sprintf("10.9.0.%d", i+1)
		read := now.Add(time.Duration(step-225) * time.Millisecond)
		name := []string{"diskstation", "", "printer"}[rng.IntN(3)]
		switch rng.IntN(10) {
		case 0:
			_, err := s.hosts.UpdateCustomName(ctx, id, &name)
			require.NoError(t, err)
		case 1:
			_, err := s.hosts.UpdateHost(ctx, id, db.UpdateHostInput{Hostname: &name})
			require.NoError(t, err)
		case 2:
			vendor := []string{"Synology Incorporated", "", "Apple, Inc."}[rng.IntN(3)]
			_, err := s.hosts.UpdateHost(ctx, id, db.UpdateHostInput{Vendor: &vendor})
			require.NoError(t, err)
		case 3:
			os := []string{"pfSense", "Apple tvOS", ""}[rng.IntN(3)]
			accuracy := 100
			s.saved(s.hosts.UpdateDetectedOS(ctx, ip, s.began(read), &db.Host{
				ID: id, OSName: &os, OSDetectedAt: &read, OSConfidence: &accuracy,
				OSDetails: db.JSONB(`{"open_and_closed_tcp":true}`),
			}))
		case 4:
			s.phone(id, ip, read)
		case 5:
			port := []int{8006, 631, storedPort}[rng.IntN(3)]
			s.portState(id, port, []string{db.PortStateOpen, db.PortStateClosed}[rng.IntN(2)], read)
		case 6:
			banner := []string{"Synology DiskStation", "HP LaserJet", "Welcome"}[rng.IntN(3)]
			s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(ctx, ip, s.banner(id, read, banner, "")))
		case 7:
			title := []string{"Proxmox Virtual Environment", "Synology DiskStation", "Welcome"}[rng.IntN(3)]
			s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(ctx, ip, s.banner(id, read, "", title)))
		case 8:
			descr := []string{"Synology DiskStation", "HP LaserJet", "Example"}[rng.IntN(3)]
			s.saved(db.NewSNMPRepository(s.db).UpsertSNMPData(ctx, ip,
				&db.HostSNMPData{HostID: id, SysDescr: &descr, Read: s.began(read)}))
		case 9:
			snapshot, err := s.hosts.MDNSSnapshot(ctx)
			require.NoError(t, err)
			mdns := []string{"diskstation.local", "printer.local", "welcome.local"}[rng.IntN(3)]
			s.saved(s.hosts.UpdateMDNSInfo(ctx, id, db.IPAddr{IP: net.ParseIP(ip)},
				db.MDNSInfo{Name: mdns, Snapshot: snapshot, ObservedAt: read}))
		}
	}
	at := now.Add(identity.Policy{}.ObservationWindow() - time.Minute)
	require.NoError(t, s.started(at).RefreshAll(ctx))
	for _, id := range ids {
		// Read one host at a time so a bug confined to batch reads cannot
		// change both sides of the comparison.
		signals, err := s.hosts.DeviceTypeSignals(ctx, []uuid.UUID{id}, at)
		require.NoError(t, err)
		want := devicetype.Classify(signals[id].Signals)
		got, err := s.hosts.GetHost(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, string(want.Type), *got.DeviceType, id)
		assert.Equal(t, "inferred", *got.DeviceTypeSource, id)
		assert.Equal(t, want.Confidence, *got.DeviceTypeConfidence, id)
		evidence, err := json.Marshal(want.Evidence)
		require.NoError(t, err)
		assert.JSONEq(t, string(evidence), string(got.DeviceTypeEvidence), id)
	}
}
