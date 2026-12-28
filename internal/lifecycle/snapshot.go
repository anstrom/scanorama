package lifecycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	MaxSnapshotBytes = 1 << 20
	refreshTimeout   = 30 * time.Second
	apiURL           = "https://endoflife.date/api/v1/products/"
)

// Snapshot is the portable offline format. Its ID detects accidental
// modification. Import snapshots only from a trusted source.
type Snapshot struct {
	ID        string    `json:"id"`
	FetchedAt time.Time `json:"fetched_at"`
	Releases  []Release `json:"releases"`
	Notice    string    `json:"notice"`
}

type Release struct {
	Product   string `json:"product"`
	Cycle     string `json:"cycle"`
	EndOfLife string `json:"end_of_life,omitempty"`
	IsEOL     *bool  `json:"is_eol,omitempty"`
}

//go:embed snapshot.json
var bundled []byte

//go:embed LICENSE.endoflife.date
var license string

// Bundled returns a fresh copy, retaining its original fetch time.
func Bundled() Snapshot {
	var s Snapshot
	if err := json.Unmarshal(bundled, &s); err != nil {
		panic(err) // The embedded build artifact is checked by TestBundled.
	}
	return s
}

func (s Snapshot) checksum() string {
	s.ID = ""
	data, _ := json.Marshal(s) // validated time and JSON primitives
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Decode validates an entire exported snapshot before it replaces the
// cache. The local import time never extends its useful lifetime.
func Decode(data []byte) (Snapshot, error) {
	if len(data) > MaxSnapshotBytes {
		return Snapshot{}, errors.New("lifecycle snapshot too large")
	}
	var s Snapshot
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return Snapshot{}, fmt.Errorf("invalid lifecycle snapshot: %w", err)
	}
	if d.Decode(new(any)) != io.EOF || s.FetchedAt.IsZero() || s.FetchedAt.After(time.Now()) ||
		s.Notice != license || s.ID != s.checksum() {
		return Snapshot{}, errors.New("invalid lifecycle snapshot metadata or checksum")
	}
	if err := s.validate(); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

var cycleName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)

func (s Snapshot) validate() error {
	seen := make(map[string]bool, len(s.Releases))
	var haveGitLab bool
	for _, r := range s.Releases {
		key := r.Product + "/" + r.Cycle
		if labels[r.Product] == "" || !cycleName.MatchString(r.Cycle) || seen[key] {
			return errors.New("invalid or duplicate lifecycle release")
		}
		seen[key] = true
		if r.EndOfLife != "" {
			if _, err := time.Parse(time.DateOnly, r.EndOfLife); err != nil {
				return fmt.Errorf("invalid lifecycle date for %s", key)
			}
		} else if r.IsEOL == nil {
			return fmt.Errorf("missing lifecycle facts for %s", key)
		}
		if r.Product == gitlab {
			if !gitlabVersion.MatchString(r.Cycle + ".0") {
				return errors.New("invalid GitLab cycle")
			}
			haveGitLab = true
		}
	}
	if !haveGitLab {
		return errors.New("incomplete lifecycle snapshot")
	}
	for _, mapping := range hardware {
		if !seen[mapping.product+"/"+mapping.cycle] {
			return errors.New("incomplete lifecycle snapshot")
		}
	}
	return nil
}

// Fetch always requests the same two public schedules. No local observation
// can influence the request path, request body or choice of products.
func Fetch(ctx context.Context) (Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return fetch(ctx, client)
}

func fetch(ctx context.Context, client *http.Client) (Snapshot, error) {
	s := Snapshot{FetchedAt: time.Now().UTC().Truncate(time.Second), Notice: license}
	for _, product := range []string{gitlab, iphone} {
		releases, err := fetchProduct(ctx, client, product)
		if err != nil {
			return Snapshot{}, fmt.Errorf("refresh %s lifecycle: %w", product, err)
		}
		s.Releases = append(s.Releases, releases...)
	}
	if err := s.validate(); err != nil {
		return Snapshot{}, err
	}
	s.ID = s.checksum()
	return s, nil
}

func fetchProduct(ctx context.Context, client *http.Client, product string) ([]Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL+product+"/", http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("provider HTTP status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxSnapshotBytes+1))
	if err != nil || len(body) > MaxSnapshotBytes {
		return nil, errors.New("unreadable or oversized provider response")
	}
	var data struct {
		Version string `json:"schema_version"`
		Result  struct {
			Name     string
			Labels   struct{ EOL string }
			Releases []struct {
				Name    string
				IsEOL   *bool
				EOLFrom string
			}
		}
	}
	if json.Unmarshal(body, &data) != nil || !strings.HasPrefix(data.Version, "1.") ||
		data.Result.Name != product || data.Result.Labels.EOL != labels[product] {
		return nil, errors.New("unexpected provider schema, product or milestone")
	}
	out := make([]Release, 0, len(data.Result.Releases))
	for _, r := range data.Result.Releases {
		out = append(out, Release{Product: product, Cycle: r.Name, IsEOL: r.IsEOL, EndOfLife: r.EOLFrom})
	}
	return out, nil
}
