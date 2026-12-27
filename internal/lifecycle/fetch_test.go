package lifecycle

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProviderRefresh(t *testing.T) {
	var urls []string
	const gitlabJSON = `{"schema_version":"1.2.1","result":{"name":"gitlab",
	"labels":{"eol":"Maintenance Support"},"releases":[
	{"name":"17.8","eoasFrom":"2025-02-20","eolFrom":"2025-04-17","isEol":true}]}}`
	const iphoneJSON = `{"schema_version":"1.2.1","result":{"name":"iphone",
	"labels":{"eol":"Supported"},"releases":[
	{"name":"6","discontinuedFrom":"2016-09-07","eolFrom":"2023-01-23","isEol":true},
	{"name":"13","isEol":false},{"name":"15","isEol":false}]}}`
	second := iphoneJSON
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, req.Method)
		require.Empty(t, req.Header)
		require.Equal(t, http.NoBody, req.Body)
		urls = append(urls, req.URL.String())
		body := gitlabJSON
		if req.URL.String() == apiURL+"iphone/" {
			body = second
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	s, err := fetch(t.Context(), client)
	require.NoError(t, err)
	require.Equal(t, []string{apiURL + "gitlab/", apiURL + "iphone/"}, urls)
	require.Equal(t, "2025-04-17", s.Releases[0].EndOfLife)
	require.Equal(t, "2023-01-23", s.Releases[1].EndOfLife)
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	offline, err := Decode(raw)
	require.NoError(t, err)
	require.Equal(t, s, offline)

	for _, second = range []string{
		"{}", gitlabJSON, strings.ReplaceAll(iphoneJSON, "Supported", "Unknown"),
		strings.ReplaceAll(iphoneJSON, "2023-01-23", "2023-02-30"), strings.Repeat(" ", MaxSnapshotBytes+1),
	} {
		s, err = fetch(t.Context(), client)
		require.Error(t, err)
		require.Empty(t, s, "never replace the last good snapshot with a partial update")
	}
}

func TestDecodeRejectsInvalidSnapshot(t *testing.T) {
	invalid := [][]byte{[]byte("{}"), []byte(string(bundled) + "{}"), make([]byte, MaxSnapshotBytes+1)}
	for _, in := range invalid {
		_, err := Decode(in)
		require.Error(t, err)
	}
	for _, change := range []func(*Snapshot){
		func(s *Snapshot) { s.Releases = append(s.Releases, s.Releases[0]) },
		func(s *Snapshot) { s.FetchedAt = time.Now().Add(time.Hour) },
		func(s *Snapshot) { s.Releases = nil },
		func(s *Snapshot) { s.Releases[0].Cycle = "18.zz" },
		func(s *Snapshot) { s.Releases[0].Product = "other" },
		func(s *Snapshot) { s.Releases[0].EndOfLife = ""; s.Releases[0].IsEOL = nil },
	} {
		s := Bundled()
		change(&s)
		s.ID = s.checksum()
		raw, err := json.Marshal(s)
		require.NoError(t, err)
		_, err = Decode(raw)
		require.Error(t, err)
	}
}
