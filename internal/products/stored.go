package products

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

const (
	tlsProduct       = "tls_product"
	httpServer       = "http_server"
	maxIdentityBytes = 128
	maxHeaderBytes   = 16 << 10
)

// Accept only complete public names. Never return a substring of a certificate
// name or allow an arbitrary server identifier into catalog evidence.
var serverName = regexp.MustCompile(`^([a-z0-9 -]+)(?:/\d+(?:[.]\d+)*)?$`)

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
		return "wiim-pro"
	case "linkplay":
		return "linkplay"
	case "esp-idf":
		if signal == httpServer {
			return "esp-idf"
		}
	}
	return ""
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
