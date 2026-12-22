package scanning

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/enrichment"
)

type recordingCertVerifier struct {
	calls []string
	errs  map[string]error
}

func (r *recordingCertVerifier) VerifyHost(_ context.Context, _ uuid.UUID, ip string) error {
	r.calls = append(r.calls, ip)
	return r.errs[ip]
}

func TestVerifyCertNames(t *testing.T) {
	targets := []enrichment.BannerTarget{
		{HostID: uuid.New(), IP: "10.0.0.1"},
		{HostID: uuid.New(), IP: "10.0.0.2"},
		{HostID: uuid.New(), IP: "10.0.0.3"},
	}

	t.Run("a failure moves on to the next host", func(t *testing.T) {
		v := &recordingCertVerifier{errs: map[string]error{"10.0.0.2": errors.New("boom")}}
		verifyCertNames(context.Background(), v, targets)
		assert.Equal(t, []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}, v.calls)
	})

	t.Run("an expired budget stops", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		v := &recordingCertVerifier{}
		verifyCertNames(ctx, v, targets)
		assert.Empty(t, v.calls)
	})
}
