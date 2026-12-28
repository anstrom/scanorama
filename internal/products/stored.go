package products

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
)

const (
	tlsProduct       = "tls_product"
	httpServer       = "http_server"
	maxIdentityBytes = 128
	maxHeaderBytes   = 16 << 10
	tokenWiimPro     = "wiim-pro"
	tokenLinkplay    = "linkplay"
	tokenESPIDF      = "esp-idf"
)

// Accept only complete public names. Never return a substring of a certificate
// name or allow an arbitrary server identifier into catalog evidence.
var serverName = regexp.MustCompile(`^([a-z0-9 -]+)(?:/\d+(?:[.]\d+)*)?$`)

// Every token normalizedValue can emit for tls_product or http_server.
var storedTokens = []string{tokenWiimPro, tokenLinkplay, tokenESPIDF}

var errUnmatchableSignal = errors.New("tls_product and http_server match only normalized tokens " +
	"(tls_product: wiim-pro, linkplay; http_server: wiim-pro, linkplay, esp-idf); " +
	"for other devices use hostname, http_title, os_text or service_banner")

// matchesStoredToken reports whether stored evidence can ever satisfy the rule.
// Signals other than tls_product and http_server are not restricted.
func matchesStoredToken(rule Rule) bool {
	if rule.Signal != tlsProduct && rule.Signal != httpServer {
		return true
	}
	matcher := compileRule(rule)
	return slices.ContainsFunc(storedTokens, func(token string) bool {
		return normalizedValue(rule.Signal, token) == token && matcher.matches(token)
	})
}

func normalizedValue(signal, raw string) string {
	if signal != tlsProduct && signal != httpServer {
		return strings.TrimSpace(raw)
	}
	if len(raw) > maxIdentityBytes || strings.IndexFunc(raw, func(r rune) bool { return r < ' ' || r > '~' }) >= 0 {
		return ""
	}
	name := strings.ToLower(strings.Trim(raw, " "))
	if signal == httpServer {
		parts := serverName.FindStringSubmatch(name)
		if parts == nil {
			return ""
		}
		name = parts[1]
	}
	switch name {
	case "wiim pro", "wiim-pro", "wiimpro":
		return tokenWiimPro
	case tokenLinkplay:
		return tokenLinkplay
	case tokenESPIDF:
		if signal == httpServer {
			return tokenESPIDF
		}
	}
	return ""
}

// AddCertificateNames compares complete DNS SANs and the legacy subject CN
// against the same public vocabulary. A DNS name may end in a root dot,
// but unlike a common name it cannot contain spaces.
func (s Signals) AddCertificateNames(cn *string, dnsSANs []string) {
	for _, name := range dnsSANs {
		if !strings.Contains(name, " ") {
			s.addToken(tlsProduct, strings.TrimSuffix(name, "."))
		}
	}
	s.AddCertificateCN(cn)
}

// AddCertificateCN reads Certificate.SubjectCN from a stored leaf certificate.
// A missing name supplies no evidence. Initialize Signals before adding facts.
func (s Signals) AddCertificateCN(cn *string) {
	if cn != nil {
		s.addToken(tlsProduct, *cn)
	}
}

// AddHTTPHeaders reads PortBanner.HTTPResponseHeaders. The collector stores a
// JSON object with canonical header names. Ignore absent or malformed records.
func (s Signals) AddHTTPHeaders(headers []byte) {
	if len(headers) == 0 || len(headers) > maxHeaderBytes {
		return
	}
	var fields struct {
		Server string `json:"Server"`
	}
	if json.Unmarshal(headers, &fields) == nil {
		s.addToken(httpServer, fields.Server)
	}
}

func (s Signals) addToken(signal, raw string) {
	if token := normalizedValue(signal, raw); token != "" && !slices.Contains(s[signal], token) {
		s[signal] = append(s[signal], token)
	}
}
