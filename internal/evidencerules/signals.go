package evidencerules

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Signal names one kind of stored evidence.
type Signal string

// The signals a rule can match. Host signals describe the host as a whole,
// endpoint signals were read from one port.
const (
	SignalOSText        Signal = "os_text"
	SignalSNMPText      Signal = "snmp_text"
	SignalSNMPOID       Signal = "snmp_oid"
	SignalMDNSService   Signal = "mdns_service"
	SignalMDNSModel     Signal = "mdns_model"
	SignalHostname      Signal = "hostname"
	SignalServiceBanner Signal = "service_banner"
	SignalHTTPTitle     Signal = "http_title"
	SignalHTTPServer    Signal = "http_server"
	SignalTLSProduct    Signal = "tls_product"
	SignalHTTPBody      Signal = "http_body"

	SignalMACVendor    Signal = "mac_vendor"
	SignalOSFamily     Signal = "os_family"
	SignalOSClass      Signal = "os_class"
	SignalPort         Signal = "port" // of the observed endpoint, such as 9100/tcp
	SignalPortCategory Signal = "port_category"
)

const (
	tokenWiimPro  = "wiim-pro"
	tokenLinkplay = "linkplay"
	tokenESPIDF   = "esp-idf"
)

type signalPolicy struct {
	endpoint bool
	// sharedOnly evidence is never stored and never identifies a product.
	sharedOnly bool
	// localOnly evidence depends on names chosen at one site, or it is only
	// supporting. Bundled rules cannot use it.
	localOnly bool
	// supporting evidence is listed next to evidence that identifies a product.
	// On its own it leaves the product an unresolved candidate.
	supporting bool
	// tokens are the only values a normalized signal can have.
	tokens []string
}

var signalPolicies = map[Signal]signalPolicy{
	SignalOSText:        {},
	SignalSNMPText:      {},
	SignalSNMPOID:       {},
	SignalMDNSService:   {},
	SignalMDNSModel:     {localOnly: true},
	SignalHostname:      {localOnly: true},
	SignalServiceBanner: {endpoint: true},
	SignalHTTPTitle:     {endpoint: true},
	SignalHTTPServer:    {endpoint: true, tokens: []string{tokenWiimPro, tokenLinkplay, tokenESPIDF}},
	SignalTLSProduct:    {endpoint: true, tokens: []string{tokenWiimPro, tokenLinkplay}},
	SignalHTTPBody:      {endpoint: true, sharedOnly: true},
	SignalMACVendor:     {localOnly: true, supporting: true},
	SignalOSFamily:      {localOnly: true, supporting: true},
	SignalOSClass:       {localOnly: true, supporting: true},
	SignalPort:          {endpoint: true, localOnly: true, supporting: true},
	SignalPortCategory:  {endpoint: true, localOnly: true, supporting: true},
}

// Signals holds the values of one observation by signal.
type Signals map[Signal][]string

// AddText keeps a complete stored value. Some columns (such as sysDescr)
// have no length limit. An oversized value must neither invalidate the
// host nor match an exact pattern on a truncated prefix.
func (s Signals) AddText(signal Signal, value string) {
	if value != "" && len(value) <= maxValueBytes {
		s[signal] = append(s[signal], value)
	}
}

const (
	maxIdentityBytes = 128
	maxHeaderBytes   = 16 << 10
)

// Accept only complete public names. Never return a substring of a certificate
// name or allow an arbitrary server identifier into the evidence.
var serverName = regexp.MustCompile(`^([a-z0-9 -]+)(?:/\d+(?:[.]\d+)*)?$`)

// normalizedValue returns the comparable form of a value, or "" for a value
// that supplies no evidence.
func normalizedValue(signal Signal, raw string) string {
	tokens := signalPolicies[signal].tokens
	if tokens == nil {
		return strings.TrimSpace(raw)
	}
	if len(raw) > maxIdentityBytes || strings.IndexFunc(raw, func(r rune) bool { return r < ' ' || r > '~' }) >= 0 {
		return ""
	}
	name := strings.ToLower(strings.Trim(raw, " "))
	if signal == SignalHTTPServer {
		parts := serverName.FindStringSubmatch(name)
		if parts == nil {
			return ""
		}
		name = parts[1]
	}
	if name == "wiim pro" || name == "wiimpro" {
		name = tokenWiimPro
	}
	if slices.Contains(tokens, name) {
		return name
	}
	return ""
}

// AddCertificateNames compares the complete subject common name and DNS names of
// one certificate against the public vocabulary. A DNS name may end in a root
// dot, but unlike a common name it cannot contain spaces.
func (s Signals) AddCertificateNames(commonName string, dnsNames []string) {
	for _, name := range dnsNames {
		if !strings.Contains(name, " ") {
			s.addToken(SignalTLSProduct, strings.TrimSuffix(name, "."))
		}
	}
	s.addToken(SignalTLSProduct, commonName)
}

// AddHTTPHeaders reads the Server header of one response from the stored JSON
// object. Absent or malformed records supply no evidence.
func (s Signals) AddHTTPHeaders(headers []byte) {
	if len(headers) == 0 || len(headers) > maxHeaderBytes {
		return
	}
	var fields struct {
		Server string `json:"Server"`
	}
	if json.Unmarshal(headers, &fields) == nil {
		s.addToken(SignalHTTPServer, fields.Server)
	}
}

func (s Signals) addToken(signal Signal, raw string) {
	if token := normalizedValue(signal, raw); token != "" && !slices.Contains(s[signal], token) {
		s[signal] = append(s[signal], token)
	}
}
