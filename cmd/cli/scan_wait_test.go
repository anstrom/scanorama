package cli

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJobWaitRetriesRateLimitsAndSlowsPolling(t *testing.T) {
	for _, kind := range []string{"scan", "discovery"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var requests []time.Duration
				client := waitTestClient(func(w http.ResponseWriter, _ *http.Request) {
					requests = append(requests, time.Since(start))
					switch len(requests) {
					case 1:
						w.Header().Set("Retry-After", "7")
						writeTestError(w, http.StatusTooManyRequests, "try again")
					case 2:
						_, _ = fmt.Fprint(w, `{"status":"running"}`)
					case 3:
						w.Header().Set("Retry-After", start.Add(23*time.Second).UTC().Format(http.TimeFormat))
						writeTestError(w, http.StatusTooManyRequests, "try again")
					default:
						_, _ = fmt.Fprint(w, `{"status":"completed"}`)
					}
				})
				wait := scanWait{interval: 2 * time.Second, timeout: time.Minute}
				if kind == "scan" {
					require.NoError(t, waitForScan(client, "scan-1", wait))
				} else {
					job, err := waitForDiscovery(client, "job-1", wait)
					require.NoError(t, err)
					assert.Equal(t, scanStatusCompleted, job.Status)
				}
				assert.Equal(t, []time.Duration{0, 7 * time.Second, 11 * time.Second, 23 * time.Second}, requests)
			})
		})
	}
}

func TestJobWaitRateLimitStopsAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		client := waitTestClient(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.Header().Set("Retry-After", "120")
			writeTestError(w, http.StatusTooManyRequests, "try again")
		})
		wait := scanWait{interval: 2 * time.Second, timeout: 5 * time.Second}
		err := waitForScan(client, "scan-42", wait)
		require.ErrorContains(t, err, "could not read the status of scan scan-42")
		assert.Equal(t, 1, calls)
		assert.Equal(t, wait.timeout, time.Since(start))
	})
}

func TestJobWaitBacksOffWithoutRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var requests []time.Duration
		client := waitTestClient(func(w http.ResponseWriter, _ *http.Request) {
			requests = append(requests, time.Since(start))
			if len(requests) == 1 {
				writeTestError(w, http.StatusTooManyRequests, "try again")
				return
			}
			_, _ = fmt.Fprint(w, `{"status":"pending"}`)
		})

		wait := scanWait{interval: 2 * time.Second, timeout: 100 * time.Second}
		_, err := waitForDiscovery(client, "job-42", wait)
		require.ErrorContains(t, err, "job job-42 is still pending")
		assert.Equal(t, []time.Duration{
			0, 2 * time.Second, 6 * time.Second, 14 * time.Second, 30 * time.Second,
			60 * time.Second, 90 * time.Second, 100 * time.Second,
		}, requests)
		assert.Equal(t, wait.timeout, time.Since(start))
	})
}

func TestJobWaitDeadlineReachesStatusRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		client := waitTestClient(func(w http.ResponseWriter, req *http.Request) {
			<-req.Context().Done()
			writeTestError(w, http.StatusTooManyRequests, "try again")
		})
		wait := scanWait{interval: 2 * time.Second, timeout: 5 * time.Second}
		err := waitForScan(client, "scan-42", wait)
		require.ErrorContains(t, err, "could not read the status of scan scan-42")
		assert.Equal(t, wait.timeout+5*time.Second, time.Since(start))
	})
}

func waitTestClient(handler http.HandlerFunc) *APIClient {
	return &APIClient{
		baseURL:    "https://server.example",
		httpClient: &http.Client{Transport: handlerTransport{handler}},
	}
}

func TestJobWaitFindsCompletionAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		client := waitTestClient(func(w http.ResponseWriter, _ *http.Request) {
			if time.Since(start) >= 4*time.Second {
				_, _ = fmt.Fprint(w, `{"status":"completed"}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"status":"running"}`)
		})
		require.NoError(t, waitForScan(client, "scan-1", scanWait{interval: 3 * time.Second, timeout: 5 * time.Second}))
		assert.Equal(t, 5*time.Second, time.Since(start))
	})
}

func TestJobWaitRespectsRetryAfterFromMiddleware(t *testing.T) {
	handler := middleware.RateLimit(1, 3*time.Second, slog.Default())(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, `{"status":"completed"}`)
		}))
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		client := waitTestClient(handler.ServeHTTP)
		_, err := client.Get("/scans/scan-1")
		require.NoError(t, err)
		time.Sleep(time.Second)
		require.NoError(t, waitForScan(client, "scan-1", scanWait{interval: time.Second, timeout: 8 * time.Second}))
		assert.Equal(t, 3*time.Second, time.Since(start))
	})
}

func TestFinishedScanRetriesRateLimitedResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		client := waitTestClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/scans/scan-1" {
				_, _ = fmt.Fprint(w, `{"status":"completed"}`)
				return
			}
			if time.Since(start) == 0 {
				w.Header().Set("Retry-After", "2")
				writeTestError(w, http.StatusTooManyRequests, "try again")
				return
			}
			_, _ = fmt.Fprint(w, `{"results":[],"total_hosts":0,"open_ports":0}`)
		})
		wait := scanWait{interval: time.Second, timeout: time.Minute}
		_, err := awaitScanResults(client, "scan-1", start.Add(wait.timeout), wait)
		require.NoError(t, err)
		assert.Equal(t, 2*time.Second, time.Since(start))
	})
}

func TestLocalDiscoveryWaitRetriesRateLimitedStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const cidr = "192.0.2.0/24"
		start := time.Now()
		client := waitTestClient(func(w http.ResponseWriter, _ *http.Request) {
			switch time.Since(start) {
			case 0:
				_, _ = fmt.Fprintf(w, `{"data":[{"networks":[%q]}]}`, cidr)
			case time.Second:
				w.Header().Set("Retry-After", "3")
				writeTestError(w, http.StatusTooManyRequests, "try again")
			default:
				_, _ = fmt.Fprint(w, `{"data":[]}`)
			}
		})
		wait := scanWait{interval: time.Second, timeout: time.Minute}
		waited, err := waitOutServerDiscovery(client, io.Discard, cidr, wait, start.Add(wait.timeout))
		require.NoError(t, err)
		assert.True(t, waited)
		assert.Equal(t, 4*time.Second, time.Since(start))
	})
}

func TestFinishedScanResultsKeepHTTPTimeoutAfterJobDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := waitTestClient(func(w http.ResponseWriter, r *http.Request) {
			deadline, ok := r.Context().Deadline()
			require.True(t, ok)
			assert.Equal(t, apiRequestTimeout, time.Until(deadline))
			time.Sleep(2 * time.Second)
			_, _ = fmt.Fprint(w, `{"results":[],"total_hosts":0,"open_ports":0}`)
		})
		client.httpClient.Timeout = apiRequestTimeout
		_, err := fetchScanResults(client, "scan-1", time.Now(), time.Second)
		require.NoError(t, err)
	})
}

func TestRetryAfterDelay(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for value, want := range map[string]time.Duration{
		"":                              0,
		"soon":                          0,
		"-5":                            0,
		" 60 ":                          time.Minute,
		"Fri, 02 Jan 2026 03:04:35 GMT": 30 * time.Second,
		"Fri, 02 Jan 2026 03:04:00 GMT": 0,
		"-99999999999999999999":         0,
	} {
		assert.Equal(t, want, retryAfterDelay(value, now), value)
	}
	for _, value := range []string{"9223372036854775807", "99999999999999999999"} {
		assert.Greater(t, retryAfterDelay(value, now), 200*365*24*time.Hour, value)
	}
}
