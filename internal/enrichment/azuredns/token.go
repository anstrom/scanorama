package azuredns

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const maxTokenBytes = 1 << 20

func (c *Client) token(ctx context.Context) (string, error) {
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {c.cfg.ClientID},
		"client_secret": {c.cfg.ClientSecret},
		"scope":         {defaultARMEndpoint + "/.default"},
	}
	endpoint := strings.TrimRight(c.cfg.TokenEndpoint, "/") + "/" + c.cfg.TenantID + "/oauth2/v2.0/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.New("invalid Azure token request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	var response struct {
		Token string `json:"access_token"`
	}
	if err := c.doJSON(req, maxTokenBytes, &response); err != nil {
		return "", fmt.Errorf("fetch Azure token: %w", err)
	}
	if strings.TrimSpace(response.Token) == "" {
		return "", errors.New("missing Azure access token")
	}
	return response.Token, nil
}
