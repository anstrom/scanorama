package enrichment

import "context"

type runCheckKey struct{}

// WithRunChecks reports the results of collectors invoked by one scan job.
func WithRunChecks(ctx context.Context, report func(kind string, port int, outcome, value string)) context.Context {
	return context.WithValue(ctx, runCheckKey{}, report)
}

func runCheck(ctx context.Context, kind string, port int, outcome, value string) {
	if report, ok := ctx.Value(runCheckKey{}).(func(string, int, string, string)); ok {
		report(kind, port, outcome, value)
	}
}

const (
	CheckGreeting = "greeting"
	CheckWeb      = "web_page"
	CheckCert     = "certificate"
	CheckDNS      = "dns"
	CheckMDNS     = "mdns"
	CheckSNMP     = "snmp"
	checkAsked    = "asked"
	checkAnswered = "answered"
	checkNoReply  = "no_reply"
)

func runNameCheck(ctx context.Context, kind, name string) {
	if name != "" {
		runCheck(ctx, kind, 0, checkAnswered, name)
	}
}
