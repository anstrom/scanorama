package devicetype

import (
	"slices"
	"strings"
)

// Match the complete issuer CN. Report the catalog name once even when
// several ports present certificates from the same issuer.
func scoreCertIssuers(t *tally, issuers []string) {
	for _, row := range rules.CertIssuer {
		for _, issuer := range issuers {
			if slices.ContainsFunc(row.Keywords, func(name string) bool {
				return strings.EqualFold(name, strings.TrimSpace(issuer))
			}) {
				t.add(EvidenceCertIssuer, row.Keywords[0], row.Add, percent)
				break
			}
		}
	}
}
