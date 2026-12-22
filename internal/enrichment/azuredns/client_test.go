package azuredns

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	tokenPath  = "/tenant/oauth2/v2.0/token"
	armPath    = "/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Network/"
	testSecret = "private+test&value="
	validToken = `{"access_token":"test-token"}`
)

func testConfig() Config {
	return Config{
		TenantID: "tenant", ClientID: "client", ClientSecret: testSecret,
		SubscriptionID: "sub", ResourceGroup: "rg", ZoneName: " Example.ORG. ", ZoneType: ZoneTypePublic,
	}
}

func testClient(t *testing.T, cfg Config, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	cfg.TokenEndpoint = server.URL + "/"
	cfg.ARMEndpoint = server.URL
	client, err := NewClient(cfg)
	require.NoError(t, err)
	return client
}

func withToken(t *testing.T, arm http.HandlerFunc) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == tokenPath {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Empty(t, r.Header.Get("Authorization"))
			assert.Equal(t, "application/x-www-form-urlencoded", r.Header.Get("Content-Type"))
			assert.NoError(t, r.ParseForm())
			assert.Equal(t, url.Values{
				"grant_type": {"client_credentials"}, "client_id": {"client"}, "client_secret": {testSecret},
				"scope": {"https://management.azure.com/.default"},
			}, r.PostForm)
			_, _ = io.WriteString(w, validToken)
			return
		}
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
		arm(w, r)
	}
}

func TestSyncPublic(t *testing.T) {
	client := testClient(t, testConfig(), withToken(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.RequestURI {
		case armPath + "dnsZones/example.org/all?api-version=2018-05-01":
			_, _ = fmt.Fprintf(w, `{"value":[
				{"name":"@","type":"Microsoft.Network/dnsZones/SOA",
				 "properties":{"SOARecord":{"serialNumber":4294967295}}},
				{"name":"@","type":"Microsoft.Network/dnsZones/A",
				 "properties":{"TTL":60,"ARecords":[{"ipv4Address":"192.0.2.1"},{"ipv4Address":"192.0.2.2"},
				 {"ipv4Address":"bad"},{"ipv4Address":"::1"}]}},
				{"name":"App.","type":"Microsoft.Network/dnsZones/AAAA",
				 "properties":{"TTL":120,"AAAARecords":[{"ipv6Address":"2001:0DB8::1"},
				 {"ipv6Address":"192.0.2.3"},{"ipv6Address":"bad"},{"ipv6Address":"fe80::1%%eth0"}]}}
			],"nextLink":"http://%s/next?$skipToken=a%%2Fb"}`, r.Host)
		case "/next?$skipToken=a%2Fb":
			_, _ = io.WriteString(w, `{"value":[
				{"name":"WWW","type":"Microsoft.Network/dnsZones/CNAME",
				 "properties":{"TTL":30,"CNAMERecord":{"cname":"APP.Example.ORG."}}},
				{"name":"@","type":"Microsoft.Network/dnsZones/TXT",
				 "properties":{"TTL":80,"TXTRecords":[{"value":["One ","Chunk"]},{"value":["Two"]}]}},
				{"name":"_LDAP._TCP","type":"Microsoft.Network/dnsZones/SRV",
				 "properties":{"TTL":900,"SRVRecords":[{"priority":1,"weight":2,"port":389,"target":"DC.Example.ORG."},
				 {"priority":0,"weight":0,"port":0,"target":"."}]}},
				{"name":"@","type":"Microsoft.Network/dnsZones/NS","properties":{}}
			]}`)
		default:
			t.Errorf("unexpected ARM request %q", r.RequestURI)
			http.NotFound(w, r)
		}
	}))

	result, err := client.Sync(t.Context())
	require.NoError(t, err)
	require.NotNil(t, result.Serial)
	assert.Equal(t, int64(4294967295), *result.Serial)
	assert.Equal(t, []Record{
		{"example.org", "A", "192.0.2.1", 60},
		{"example.org", "A", "192.0.2.2", 60},
		{"app.example.org", "AAAA", "2001:db8::1", 120},
		{"www.example.org", "CNAME", "app.example.org", 30},
		{"example.org", "TXT", "One Chunk", 80},
		{"example.org", "TXT", "Two", 80},
		{"_ldap._tcp.example.org", "SRV", "1 2 389 dc.example.org", 900},
		{"_ldap._tcp.example.org", "SRV", "0 0 0 .", 900},
	}, result.Records)
}

func TestSyncPrivate(t *testing.T) {
	cfg := testConfig()
	cfg.ZoneType = ZoneTypePrivate
	client := testClient(t, cfg, withToken(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, armPath+"privateDnsZones/example.org/ALL?api-version=2024-06-01", r.RequestURI)
		_, _ = io.WriteString(w, `{"value":[
			{"name":"@","type":"Microsoft.Network/privateDnsZones/SOA","properties":{"soaRecord":{"serialNumber":0}}},
			{"name":"DB","type":"Microsoft.Network/privateDnsZones/A",
			 "properties":{"ttl":300,"aRecords":[{"ipv4Address":"10.0.0.8"}]}},
			{"name":"Proxy","type":"Microsoft.Network/privateDnsZones/CNAME",
			 "properties":{"ttl":60,"cnameRecord":{"cname":"DB.Example.ORG."}}}
		]}`)
	}))
	result, err := client.Sync(t.Context())
	require.NoError(t, err)
	require.NotNil(t, result.Serial)
	assert.Zero(t, *result.Serial)
	assert.Equal(t, []Record{
		{"db.example.org", "A", "10.0.0.8", 300},
		{"proxy.example.org", "CNAME", "db.example.org", 60},
	}, result.Records)
}

func TestSyncTokenErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"denied", http.StatusUnauthorized, testSecret, "401"},
		{"missing token", http.StatusOK, `{"error":"` + testSecret + `"}`, "missing"},
		{"malformed", http.StatusOK, testSecret, "invalid JSON"},
		{"too large", http.StatusOK, validToken + strings.Repeat(" ", maxTokenBytes), "exceeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testClient(t, testConfig(), func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tokenPath, r.URL.Path)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			_, err := client.Sync(t.Context())
			require.ErrorContains(t, err, tc.want)
			assert.NotContains(t, err.Error(), testSecret)
		})
	}
}

func TestSyncARMErrors(t *testing.T) {
	for _, status := range []int{401, 403, 404, 429, 500} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			client := testClient(t, testConfig(), withToken(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/next" {
					http.Error(w, r.Header.Get("Authorization"), status)
					return
				}
				_, _ = fmt.Fprintf(w, `{"value":[{"name":"@","type":"A","properties":{"aRecords":[
					{"ipv4Address":"192.0.2.1"}]}}],"nextLink":"http://%s/next"}`, r.Host)
			}))
			result, err := client.Sync(t.Context())
			require.ErrorContains(t, err, strconv.Itoa(status))
			assert.NotContains(t, err.Error(), "test-token")
			assert.Zero(t, result)
		})
	}
}

func TestSyncPageValidation(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"value":[]}`, ""},
		{`{}`, "missing"},
		{`{"value":null}`, "missing"},
		{`{"value":[`, "invalid JSON"},
		{`{"value":[]}` + strings.Repeat(" ", maxPageBytes), "exceeds"},
	} {
		client := testClient(t, testConfig(), withToken(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, tc.body)
		}))
		result, err := client.Sync(t.Context())
		if tc.want == "" {
			require.NoError(t, err)
			assert.Equal(t, Result{Records: []Record{}}, result)
		} else {
			require.ErrorContains(t, err, tc.want)
		}
	}
}

func TestSyncRejectsUntrustedLinks(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected request to another origin")
	}))
	defer other.Close()

	for _, link := range []string{other.URL, "https://%s", "/relative", "//%s", "http://user@%s", "http://%zz"} {
		t.Run(link, func(t *testing.T) {
			client := testClient(t, testConfig(), withToken(t, func(w http.ResponseWriter, r *http.Request) {
				next := strings.ReplaceAll(link, "%s", r.Host)
				_, _ = fmt.Fprintf(w, `{"value":[],"nextLink":%q}`, next)
			}))
			_, err := client.Sync(t.Context())
			require.ErrorContains(t, err, "invalid or cross-origin")
		})
	}

	for _, step := range []string{"token", "ARM"} {
		t.Run(step+" redirect", func(t *testing.T) {
			cfg := testConfig()
			cfg.HTTPClient = &http.Client{}
			redirect := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
			})
			if step == "ARM" {
				redirect = withToken(t, redirect)
			}
			client := testClient(t, cfg, redirect)
			_, err := client.Sync(t.Context())
			require.ErrorContains(t, err, "307")
			assert.Nil(t, cfg.HTTPClient.CheckRedirect)
			assert.Zero(t, cfg.HTTPClient.Timeout)
			assert.Positive(t, client.http.Timeout)
		})
	}
}

func TestSyncPageLimit(t *testing.T) {
	var pages atomic.Int32
	client := testClient(t, testConfig(), withToken(t, func(w http.ResponseWriter, r *http.Request) {
		if pages.Add(1) > maxPages {
			http.Error(w, "past limit", http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprintf(w, `{"value":[],"nextLink":"http://%s/loop"}`, r.Host)
	}))
	_, err := client.Sync(t.Context())
	require.ErrorContains(t, err, "exceeds")
	assert.EqualValues(t, maxPages, pages.Load())
}

func TestSyncCancellation(t *testing.T) {
	for _, step := range []string{"token", "first page", "next page"} {
		t.Run(step, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if step == "next page" && r.URL.Path != "/next" {
					_, _ = fmt.Fprintf(w, `{"value":[],"nextLink":"http://%s/next"}`, r.Host)
					return
				}
				cancel()
				http.Error(w, "canceled", http.StatusRequestTimeout)
			})
			if step != "token" {
				handler = withToken(t, handler)
			}
			client := testClient(t, testConfig(), handler)
			_, err := client.Sync(ctx)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestConfig(t *testing.T) {
	cfg := testConfig()
	require.NoError(t, cfg.Validate())
	assert.Equal(t, "example.org", cfg.ZoneName)
	client, err := NewClient(cfg)
	require.NoError(t, err)
	assert.Equal(t, "https://login.microsoftonline.com", client.cfg.TokenEndpoint)
	assert.Equal(t, "https://management.azure.com", client.cfg.ARMEndpoint)
	assert.Positive(t, client.http.Timeout)

	for _, value := range []string{"", ".", "..", "a..b", "../x", "a/b", "a?b", "a#b", "a b", "a\tb", "a%2fb", `a\b`} {
		for _, field := range []*string{&cfg.TenantID, &cfg.SubscriptionID, &cfg.ResourceGroup, &cfg.ZoneName} {
			old := *field
			*field = value
			require.Error(t, cfg.Validate(), "replaced %q with %q", old, value)
			*field = old
		}
	}
	for _, field := range []*string{&cfg.ClientID, &cfg.ClientSecret, &cfg.ZoneType} {
		old := *field
		*field = ""
		require.Error(t, cfg.Validate())
		*field = old
	}
	cfg.ZoneType = "unsupported"
	_, err = NewClient(cfg)
	require.Error(t, err)

	for _, endpoint := range []string{
		"file:///tmp", "relative", "https://user@example.org", "https://a/?q=1", "http://management.azure.com",
	} {
		cfg = testConfig()
		cfg.TokenEndpoint = endpoint
		require.Error(t, cfg.Validate())
		cfg = testConfig()
		cfg.ARMEndpoint = endpoint
		require.Error(t, cfg.Validate())
	}
}

func TestSecretRedactionInFormattingAndLogs(t *testing.T) {
	cfg := testConfig()
	cfg.ClientSecret = "super-secret-value-xyz"
	client, err := NewClient(cfg)
	require.NoError(t, err)

	assert.NotContains(t, cfg.String(), cfg.ClientSecret)
	assert.NotContains(t, fmt.Sprintf("%+v", cfg), cfg.ClientSecret)
	assert.NotContains(t, client.String(), cfg.ClientSecret)
	assert.NotContains(t, cfg.LogValue().String(), cfg.ClientSecret)
}

func TestSafeErrorCodeExtractionAndOriginNormalization(t *testing.T) {
	armErr := []byte(`{"error":{"code":"AuthorizationFailed","message":"secret text"}}`)
	assert.Equal(t, "AuthorizationFailed", extractSafeErrorCode(armErr))
	entraErr := []byte(`{"error":"invalid_client","error_codes":[7000215],"error_description":"never show"}`)
	assert.Equal(t, "invalid_client:AADSTS7000215", extractSafeErrorCode(entraErr))
	assert.Empty(t, extractSafeErrorCode([]byte(`{"error":{"code":"contains spaces and secret"}}`)))

	origin, err := url.Parse("https://management.azure.com")
	require.NoError(t, err)
	same, err := url.Parse("HTTPS://MANAGEMENT.AZURE.COM:443/subscriptions/x")
	require.NoError(t, err)
	otherPort, err := url.Parse("https://management.azure.com:8443/subscriptions/x")
	require.NoError(t, err)
	downgrade, err := url.Parse("http://management.azure.com/subscriptions/x")
	require.NoError(t, err)

	assert.True(t, sameOrigin(same, origin))
	assert.False(t, sameOrigin(otherPort, origin))
	assert.False(t, sameOrigin(downgrade, origin))
}

func TestSyncRecordLimitAcrossPages(t *testing.T) {
	cfg := testConfig()
	cfg.MaxRecords = 2
	client := testClient(t, cfg, withToken(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case armPath + "dnsZones/example.org/all":
			_, _ = fmt.Fprintf(w, `{"value":[{"name":"@","type":"TXT","properties":{
				"txtRecords":[{"value":["one"]}]}}],"nextLink":"http://%s/next"}`, r.Host)
		case "/next":
			_, _ = fmt.Fprintf(w, `{"value":[{"name":"@","type":"A","properties":{
				"aRecords":[{"ipv4Address":"192.0.2.1"},{"ipv4Address":"192.0.2.2"}]}}],
				"nextLink":"http://%s/unused"}`, r.Host)
		default:
			t.Errorf("unexpected page after reaching record limit: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	result, err := client.Sync(t.Context())
	require.ErrorIs(t, err, ErrTooManyRecords)
	assert.Zero(t, result)
}

func TestSyncRedactsSecretInErrorCode(t *testing.T) {
	cfg := testConfig()
	cfg.ClientSecret = "secret-like-a-code"
	client := testClient(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"error":"invalid_%s"}`, r.FormValue("client_secret"))
	})
	_, err := client.Sync(t.Context())
	require.ErrorContains(t, err, "401")
	assert.NotContains(t, err.Error(), cfg.ClientSecret)
}

func TestSyncRedactsMalformedRedirectLocation(t *testing.T) {
	cfg := testConfig()
	cfg.ClientSecret = "secret+redirect&value"
	client := testClient(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://x/%zz?"+r.FormValue("client_secret"))
		w.WriteHeader(http.StatusFound)
	})
	_, err := client.Sync(t.Context())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), cfg.ClientSecret)
	assert.NotContains(t, err.Error(), "Location")
	assert.Contains(t, err.Error(), "failed to complete Azure HTTP request")
}
