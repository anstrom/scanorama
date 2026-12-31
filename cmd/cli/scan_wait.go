package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	maxJobPollInterval = 30 * time.Second
	finalStatusTimeout = 5 * time.Second
)

var errPollDeadline = errors.New("job wait ended")

// scanWait specifies the initial polling interval and the command's wait budget.
type scanWait struct {
	interval time.Duration
	timeout  time.Duration
}

// waitForJob polls a scan or discovery job. read returns its status, or its
// failure reason if the server marked it failed.
func waitForJob(
	client *APIClient, endpoint, label string, deadline time.Time, wait scanWait,
	read func(*APIResponse) (string, error),
) error {
	var status string
	var finishedErr error
	err := pollUntil(client, endpoint, deadline, wait.interval, func(resp *APIResponse) (bool, error) {
		state, readErr := read(resp)
		if state == scanStatusCompleted || state == scanStatusFailed {
			finishedErr = readErr
			return true, nil
		}
		status = state
		return false, readErr
	})
	switch {
	case err == nil:
		return finishedErr
	case errors.Is(err, errPollDeadline):
		return jobWaitTimeout(label, status, wait.timeout)
	default:
		return jobWaitInterrupted(label, err)
	}
}

// pollUntil checks job status. A final read gets a short budget of its own unless the server
// asked us to wait past the deadline.
func pollUntil(
	client *APIClient, endpoint string, deadline time.Time, interval time.Duration,
	read func(*APIResponse) (bool, error),
) error {
	delay := min(max(interval, time.Millisecond), maxJobPollInterval)
	for {
		final := !time.Now().Before(deadline)
		resp, err := pollRequest(client, endpoint, deadline, final)
		var retry time.Duration
		var apiErr *APIError
		switch {
		case err == nil:
			done, readErr := read(resp)
			if done || readErr != nil {
				return readErr
			}
		case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests:
			retry = retryAfterDelay(apiErr.retryAfter, time.Now())
		case errors.Is(err, context.DeadlineExceeded) && !time.Now().Before(deadline):
			// A request already in flight reached the deadline. Try the
			// final check under its own shorter timeout.
		default:
			return err
		}
		if final {
			return errPollDeadline
		}
		remaining := time.Until(deadline)
		time.Sleep(min(max(delay, retry), remaining))
		if retry > max(remaining, 0) {
			return errPollDeadline
		}
		delay = min(delay*2, maxJobPollInterval)
	}
}

// getResultPage uses the normal HTTP timeout even if the job deadline has
// passed. That deadline only limits retries after a rate-limited response.
func getResultPage(
	client *APIClient, endpoint string, deadline time.Time, interval time.Duration,
) (*APIResponse, error) {
	delay := min(max(interval, time.Millisecond), maxJobPollInterval)
	for {
		resp, err := client.Get(endpoint)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
			return resp, err
		}
		now := time.Now()
		retry := max(delay, retryAfterDelay(apiErr.retryAfter, now))
		if !now.Add(retry).Before(deadline) {
			return nil, errPollDeadline
		}
		time.Sleep(retry)
		if !time.Now().Before(deadline) {
			return nil, errPollDeadline
		}
		delay = min(delay*2, maxJobPollInterval)
	}
}

func pollRequest(client *APIClient, endpoint string, deadline time.Time, final bool) (*APIResponse, error) {
	if final {
		deadline = time.Now().Add(finalStatusTimeout)
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	return client.requestWithContext(ctx, http.MethodGet, endpoint, nil)
}

func retryAfterDelay(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	// ParseInt returns the nearest limit for a number that is out of range.
	seconds, err := strconv.ParseInt(value, 10, 64)
	if err == nil || errors.Is(err, strconv.ErrRange) {
		const maxSeconds = math.MaxInt64 / int64(time.Second)
		return time.Duration(min(max(seconds, 0), maxSeconds)) * time.Second
	}
	if when, dateErr := http.ParseTime(value); dateErr == nil {
		return max(0, when.Sub(now))
	}
	return 0
}

func jobWaitTimeout(label, status string, timeout time.Duration) error {
	if status == "" {
		return fmt.Errorf("could not read the status of %s before the wait ended after %s", label, timeout)
	}
	return fmt.Errorf("%s is still %s after %s; it keeps running on the server", label, printable(status), timeout)
}

func jobWaitInterrupted(label string, cause error) error {
	return fmt.Errorf("stopped waiting for %s, which may still be running on the server: %w", label, cause)
}
