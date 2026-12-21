package azuredns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	maxPages     = 500
	maxPageBytes = 16 << 20
)

// Client reads one Azure DNS zone.
type Client struct {
	cfg  Config
	http *http.Client
}

// Result contains a complete listing and the SOA serial, when available.
type Result struct {
	Records []Record
	Serial  *int64
}

type page struct {
	Value    []recordSet `json:"value"`
	NextLink string      `json:"nextLink"`
}

func (c *Client) listingURL() string {
	resource, action, version := "dnsZones", "all", "2018-05-01"
	if c.cfg.ZoneType == ZoneTypePrivate {
		resource, action, version = "privateDnsZones", "ALL", "2024-06-01"
	}
	return fmt.Sprintf("%s/subscriptions/%s/resourceGroups/%s/providers/Microsoft.Network/%s/%s/%s?api-version=%s",
		strings.TrimRight(c.cfg.ARMEndpoint, "/"), c.cfg.SubscriptionID, c.cfg.ResourceGroup,
		resource, c.cfg.ZoneName, action, version)
}

// Sync fetches a fresh token and lists every record set. A failed page discards
// the entire listing so callers cannot mistake partial results for deletions.
func (c *Client) Sync(ctx context.Context) (Result, error) {
	token, err := c.token(ctx)
	if err != nil {
		return Result{}, err
	}

	origin, err := url.Parse(c.cfg.ARMEndpoint)
	if err != nil {
		return Result{}, errors.New("invalid ARM endpoint")
	}
	result := Result{Records: make([]Record, 0)}
	next := c.listingURL()
	for i := range maxPages {
		p, err := c.fetchPage(ctx, origin, next, token)
		if err != nil {
			return Result{}, fmt.Errorf("list Azure DNS page %d: %w", i+1, err)
		}
		for j := range p.Value {
			result.appendSet(c.cfg.ZoneName, &p.Value[j])
		}
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if p.NextLink == "" {
			return result, nil
		}
		next = p.NextLink
	}
	return Result{}, fmt.Errorf("listing Azure DNS zone exceeds %d pages", maxPages)
}

func (c *Client) fetchPage(ctx context.Context, origin *url.URL, link, token string) (page, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, http.NoBody)
	if err != nil || req.URL.User != nil || req.URL.Scheme != origin.Scheme || req.URL.Host != origin.Host {
		return page{}, errors.New("invalid or cross-origin ARM link")
	}
	req.Header.Set("Authorization", "Bearer "+token)

	var p page
	if err := c.doJSON(req, maxPageBytes, &p); err != nil {
		return page{}, err
	}
	if p.Value == nil {
		return page{}, errors.New("missing ARM record set list")
	}
	return p, nil
}

// Never surface response text, redirect URLs or transport diagnostics that
// might echo a credential. Preserve cancellation and timeout errors.
func (c *Client) doJSON(req *http.Request, limit int64, dst any) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return requestError(req.Context(), err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return requestError(req.Context(), err)
	}
	if int64(len(body)) > limit {
		return fmt.Errorf("response exceeds %d bytes", limit)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return errors.New("invalid JSON response")
	}
	return nil
}

func requestError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return errors.New("failed to complete Azure HTTP request")
}
