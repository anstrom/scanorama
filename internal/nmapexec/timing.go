package nmapexec

import "time"

// HostTimeoutDuration converts a per-host timeout to nmap's millisecond
// resolution. Keep the previous truncation for values above a millisecond
// and avoid turning a short positive limit into nmap's unlimited zero.
func HostTimeoutDuration(duration time.Duration) time.Duration {
	if duration <= 0 {
		return duration
	}
	return max(time.Millisecond, duration.Truncate(time.Millisecond))
}
