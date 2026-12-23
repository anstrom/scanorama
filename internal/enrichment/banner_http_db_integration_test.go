//go:build integration

package enrichment

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	zgrablib "github.com/zmap/zgrab2/lib/http"
	zgrabhttp "github.com/zmap/zgrab2/modules/http"
)

func TestBannerGrabber_StoresHTTPWithLongServerHeader(t *testing.T) {
	repo, target := bannerDatabaseFixture(t)
	grabber := NewBannerGrabber(repo, slog.Default(), "")
	server := strings.Repeat("é", 110)
	header := make(zgrablib.Header)
	header.Set("Server", server)
	ctx := context.Background()
	grabber.storeZGrabHTTPBanner(ctx, target, 80, &zgrabhttp.Results{Response: &zgrablib.Response{
		Header: header, StatusCode: 200, BodyText: "<title>Example</title>",
	}})

	rows, err := repo.ListPortBanners(ctx, target.HostID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	banner := rows[0]
	require.NotNil(t, banner.Version)
	assert.Equal(t, strings.Repeat("é", 100), *banner.Version)
	require.NotNil(t, banner.Service)
	assert.Equal(t, "http", *banner.Service)
	require.NotNil(t, banner.HTTPStatusCode)
	assert.EqualValues(t, 200, *banner.HTTPStatusCode)
	require.NotNil(t, banner.HTTPTitle)
	assert.Equal(t, "Example", *banner.HTTPTitle)
	var headers map[string]string
	require.NoError(t, json.Unmarshal(banner.HTTPResponseHeaders, &headers))
	assert.Equal(t, server, headers["Server"])
}
