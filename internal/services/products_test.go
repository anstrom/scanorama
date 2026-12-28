package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	scanerrors "github.com/anstrom/scanorama/internal/errors"
)

func TestProductSignals(t *testing.T) {
	id := uuid.New()
	hosts := &privateCatalogHostMock{manual: id, data: map[uuid.UUID]devicetype.Signals{id: {Vendor: "Example"}}}
	hosts.evidence = db.HostEvidence{
		HostSignals: db.HostSignals{Reads: []db.PortRead{
			{HTTPHeaders: db.JSONB(`{"Server":"Linkplay/1.0","Cookie":"secret"}`)},
		}},
		Certificates: []*db.CurrentCertificate{{SANs: []string{"private.example", "WiiMPro"}}},
	}
	signals, err := ProductSignals(t.Context(), id, hosts)
	require.NoError(t, err)
	require.Equal(t, []string{"Example"}, signals["mac_vendor"])
	require.Equal(t, []string{"wiim-pro"}, signals["tls_product"])
	require.Equal(t, []string{"linkplay"}, signals["http_server"])
	hosts.err = errors.New("unavailable")
	_, err = ProductSignals(t.Context(), id, hosts)
	require.ErrorIs(t, err, hosts.err)
	hosts.err, hosts.deleted = nil, map[uuid.UUID]bool{id: true}
	_, err = ProductSignals(t.Context(), id, hosts)
	require.True(t, scanerrors.IsNotFound(err))
}

// batchReads records what every read asked for.
type batchReads struct {
	privateCatalogHostMock
	ids   [][]uuid.UUID
	times map[time.Time]bool
}

func (r *batchReads) HostEvidence(
	ctx context.Context, ids []uuid.UUID, at time.Time,
) (map[uuid.UUID]*db.HostEvidence, error) {
	r.ids, r.times[at] = append(r.ids, ids), true
	return r.privateCatalogHostMock.HostEvidence(ctx, ids, at)
}

func TestInventoryEvaluationReadsInBatches(t *testing.T) {
	ids := make([]uuid.UUID, observationBatch+1)
	for i := range ids {
		ids[i] = uuid.New()
	}
	gone := ids[3]
	reads := &batchReads{times: map[time.Time]bool{}}
	reads.deleted = map[uuid.UUID]bool{gone: true}
	var visited []uuid.UUID
	err := eachObservedHost(t.Context(), ids, time.Now(), reads, func(id uuid.UUID, host *observedHost) error {
		require.Equal(t, id == gone, host == nil)
		visited = append(visited, id)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, ids, visited)
	first, last := ids[:observationBatch], ids[observationBatch:]
	require.Equal(t, [][]uuid.UUID{first, last}, reads.ids, "one read per batch, for all its evidence")
	require.Len(t, reads.times, 1, "every batch is judged at one time")
}
