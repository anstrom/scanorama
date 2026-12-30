package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
)

// Keep endpoint order and review states exactly as the server resolved them.
func displayIdentity(out io.Writer, host *hostRecord) {
	id := &host.Identity
	address := db.Host{KubernetesRole: host.KubernetesRole}
	if !address.IsClusterAddress() {
		displayAnswer(out, "Hardware", &id.Hardware, "")
		if host.OSApplicability != identity.OSEmbedded || id.OS.Shown != nil {
			displayAnswer(out, "OS", &id.OS.Answer, releaseDetails(id.OS.Family, id.OS.Version, nil, nil))
		}
	}
	for i := range id.Software {
		s := &id.Software[i]
		displayAnswer(out, "Software", &s.Answer, releaseDetails(nil, s.Version, s.Edition, s.Build))
	}
}

func releaseDetails(family, version, edition, build *string) string {
	return identityField("family", family) + identityField("version", version) +
		identityField("edition", edition) + identityField("build", build)
}

func identityField(name string, value *string) string {
	if value == nil {
		return ""
	}
	return fmt.Sprintf(" %s=%q", name, *value)
}

func displayAnswer(out io.Writer, kind string, a *identity.Answer, details string) {
	if a.State == "" {
		outf(out, "  %s unavailable\n", kind)
		return
	}
	scope := string(a.Scope.Type)
	if a.Scope.Type == identity.ScopeEndpoint {
		scope += fmt.Sprintf(" %s %d/%s", a.Scope.Address, a.Scope.Port, a.Scope.Transport)
		if a.Scope.VirtualHost != "" {
			scope += " " + a.Scope.VirtualHost
		}
	}
	outf(out, "  %s [%s] %s", kind, printable(scope), a.State)
	if shown := a.Shown; shown != nil {
		outf(out, " label=%q", shown.Label)
		if shown.Target != nil {
			outf(out, "%s", identityField("id", shown.Target.ProductID))
		}
		outf(out, "%s shown=%s source=%s", details, shown.State, printable(shown.Source))
	}
	if a.Evidence != nil {
		outf(out, " evidence=%s/%s", printable(a.Evidence.Source), a.Evidence.State)
		if app := a.Evidence.Appliance; app != nil && app.MatchedMAC {
			outf(out, " corroborated-by=mac-address")
		} else if a.Evidence.AdapterObservedAt != nil {
			outf(out, " corroborated-by=mac-vendor")
		}
	}
	outf(out, " support=%s suggestions=%s", a.Support, a.SuggestionState)
	if len(a.DecisionIDs) > 0 {
		outf(out, " decisions=%s", strings.Join(a.DecisionIDs, ","))
	}
	outln(out)
}
