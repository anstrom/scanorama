// Package scanning — NSE script output parsing for nmap XML results.
package scanning

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	nmap "github.com/Ullaakut/nmap/v4"
	"github.com/anstrom/scanorama/internal/osfamily"
)

const (
	nseScriptBanner    = "banner"
	nseScriptHTTPTitle = "http-title"
	nseScriptSSLCert   = "ssl-cert"
	nseScriptSMBOSDisc = "smb-os-discovery"
	nseScriptNBStat    = "nbstat"
)

// parsePortScripts extracts structured NSE data from nmap port-level scripts.
// Returns nil when no scripts are present or none contain actionable data.
func parsePortScripts(scripts []nmap.Script) *NSEData {
	if len(scripts) == 0 {
		return nil
	}
	out := &NSEData{}
	for i := range scripts {
		s := &scripts[i]
		switch s.ID {
		case nseScriptBanner:
			out.Banner = strings.TrimSpace(s.Output)
		case nseScriptHTTPTitle:
			out.HTTPTitle = extractHTTPTitle(s)
			out.titleURL = findElem(s.Elements, "redirect_url")
		case "ssh-hostkey":
			out.SSHKeyFingerprint = extractSSHFingerprint(s)
		case nseScriptSSLCert:
			out.SSLCert = parseSSLCert(s)
		}
	}
	if out.isEmpty() {
		return nil
	}
	return out
}

// parseHostScripts processes nmap host-level scripts and updates the host in place.
// Host-level scripts (smb-os-discovery, nbstat) appear in the <hostscript> element
// rather than under individual ports.
func parseHostScripts(scripts []nmap.Script, host *Host) {
	for i := range scripts {
		s := &scripts[i]
		switch s.ID {
		case nseScriptSMBOSDisc:
			applySSBOSDiscovery(s, host)
		case nseScriptNBStat:
			if name := findElem(s.Elements, "NetBIOS_Computer_Name"); name != "" && host.SMBHostname == "" {
				host.SMBHostname = name
			}
		}
	}
}

// extractHTTPTitle returns the page title from an http-title script output.
func extractHTTPTitle(s *nmap.Script) string {
	title := strings.TrimSpace(s.Output)
	// Filter out nmap error messages that aren't real titles.
	if strings.HasPrefix(title, "ERROR:") ||
		strings.HasPrefix(title, "Did not follow redirect") {
		return ""
	}
	return title
}

// dropForeignTitles removes the titles of pages that nmap found at another host or
// port by following a redirect. nmap follows one to any host in the domain of the
// target's name, and does not report the address it reached.
func dropForeignTitles(host *Host) {
	for i := range host.Ports {
		port := &host.Ports[i]
		if port.NSE == nil || port.NSE.titleURL == "" || ownURL(port.NSE.titleURL, host.Address, port.Number) {
			continue
		}
		port.NSE.HTTPTitle = ""
		if port.NSE.isEmpty() {
			port.NSE = nil
		}
	}
}

// ownURL reports whether a redirect stayed on the scanned address and port. A URL
// without a host did. A name proves nothing: it can have any address.
func ownURL(raw, address string, port uint16) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Host == "" {
		return true
	}
	target := u.Port()
	switch {
	case target != "":
	case strings.EqualFold(u.Scheme, "https"):
		target = "443"
	default:
		target = "80"
	}
	reached := net.ParseIP(u.Hostname())
	return target == strconv.Itoa(int(port)) && reached != nil && reached.Equal(net.ParseIP(address))
}

// extractSSHFingerprint returns the first key fingerprint line from ssh-hostkey output.
func extractSSHFingerprint(s *nmap.Script) string {
	line := strings.SplitN(strings.TrimSpace(s.Output), "\n", 2)[0]
	return strings.TrimSpace(line)
}

// parseSSLCert extracts TLS certificate fields from an ssl-cert NSE script.
// nmap XML structure:
//
//	<script id="ssl-cert">
//	  <table key="subject"><elem key="commonName">example.com</elem></table>
//	  <table key="issuer"><elem key="commonName">Let's Encrypt</elem></table>
//	  <table key="validity">
//	    <elem key="notBefore">2024-01-01T00:00:00</elem>
//	    <elem key="notAfter">2024-04-01T00:00:00</elem>
//	  </table>
//	  <elem key="sig_algo">sha256WithRSAEncryption</elem>
//	</script>
func parseSSLCert(s *nmap.Script) *NSECertData {
	subjectTable := findTable(s.Tables, "subject")
	cert := &NSECertData{SANs: scriptDNSNames(s)}
	if subjectTable != nil {
		cert.SubjectCN = findElem(subjectTable.Elements, "commonName")
		for _, element := range subjectTable.Elements {
			value := strings.TrimSpace(element.Value)
			if value == "" {
				continue
			}
			switch element.Key {
			case "organizationName":
				cert.SubjectOrganizations = append(cert.SubjectOrganizations, value)
			case "organizationalUnitName":
				cert.SubjectUnits = append(cert.SubjectUnits, value)
			}
		}
	} else if len(cert.SANs) == 0 {
		return nil
	}
	if issuerTable := findTable(s.Tables, "issuer"); issuerTable != nil {
		cert.Issuer = findElem(issuerTable.Elements, "commonName")
	}
	if validityTable := findTable(s.Tables, "validity"); validityTable != nil {
		if nb := findElem(validityTable.Elements, "notBefore"); nb != "" {
			cert.NotBefore, _ = parseNmapTime(nb)
		}
		if na := findElem(validityTable.Elements, "notAfter"); na != "" {
			cert.NotAfter, _ = parseNmapTime(na)
		}
	}
	cert.KeyType = findElem(s.Elements, "sig_algo")
	cert.Fingerprint = scriptFingerprint(s, cert)
	return cert
}

// scriptFingerprint returns the SHA-256 of the certificate in an ssl-cert script.
// Only recent versions of nmap report it, but all include the certificate.
func scriptFingerprint(s *nmap.Script, cert *NSECertData) string {
	if block, _ := pem.Decode([]byte(findElem(s.Elements, "pem"))); block != nil {
		if leaf, err := x509.ParseCertificate(block.Bytes); err == nil {
			cert.SubjectOrganizations, cert.SubjectUnits = leaf.Subject.Organization, leaf.Subject.OrganizationalUnit
			cert.IPSANs = leaf.IPAddresses
			cert.AuthorityKeyID = hex.EncodeToString(leaf.AuthorityKeyId)
			cert.SANs = leaf.DNSNames
		}
		sum := sha256.Sum256(block.Bytes)
		return hex.EncodeToString(sum[:])
	}
	return strings.ToLower(findElem(s.Elements, "sha256"))
}

var windowsName = regexp.MustCompile(`(?i)\bwindows\b`)

// applySSBOSDiscovery updates the host with OS information from smb-os-discovery.
// Preserve both reports when the same read also supplied a fingerprint.
func applySSBOSDiscovery(s *nmap.Script, host *Host) {
	samba := strings.Contains(strings.ToLower(findElem(s.Elements, "lanmanager")), "samba")
	for _, e := range s.Elements {
		switch e.Key {
		case "os":
			if samba || !windowsName.MatchString(e.Value) {
				continue
			}
			family := osfamily.Refine(osfamily.Windows, e.Value)
			if host.OSMethod == osMethodNmap {
				host.smbOS, host.smbFamily = e.Value, family
			} else if host.OSAccuracy == 0 && host.OSName == "" {
				host.OSName = e.Value
				host.OSAccuracy = 60 // SMB OS is reliable but not fingerprint-grade
				host.OSFamily = family
				host.OSMethod = osMethodSMB
			}
		case "domain":
			host.SMBDomain = e.Value
		case "FQDN", "fqdn":
			if host.SMBHostname == "" {
				host.SMBHostname = e.Value
			}
		}
	}
}

// findElem returns the value of the first Element with the given key.
func findElem(elems []nmap.Element, key string) string {
	for _, e := range elems {
		if e.Key == key {
			return strings.TrimSpace(e.Value)
		}
	}
	return ""
}

// findTable returns a pointer to the first Table with the given key.
func findTable(tables []nmap.Table, key string) *nmap.Table {
	for i := range tables {
		if tables[i].Key == key {
			return &tables[i]
		}
	}
	return nil
}

// nmapTimeFormats are the timestamp formats nmap uses in cert validity fields.
var nmapTimeFormats = []string{
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	time.RFC3339,
}

// parseNmapTime parses a timestamp string from nmap XML (assumed UTC).
func parseNmapTime(s string) (time.Time, error) {
	for _, f := range nmapTimeFormats {
		if t, err := time.Parse(f, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized nmap time format: %q", s)
}

// Nmap emits both keyed SAN tables and name/value extension pairs.
// Only DNS identities belong in Certificate.SANs, never IPs, URIs or email.
func scriptDNSNames(s *nmap.Script) []string {
	ext := findTable(s.Tables, "extensions")
	if ext == nil {
		return nil
	}
	var names []string
	seen := map[string]bool{}
	for _, sub := range ext.Tables {
		title := strings.TrimPrefix(strings.TrimSpace(findElem(sub.Elements, "name")), "X509v3 ")
		keyed := strings.TrimPrefix(sub.Key, "X509v3 ") == "Subject Alternative Name"
		if !keyed && title != "Subject Alternative Name" {
			continue
		}
		for _, e := range sub.Elements {
			isDNS := keyed && (e.Key == "" || e.Key == "DNS")
			if e.Key != "value" && !isDNS {
				continue
			}
			for _, part := range strings.Split(e.Value, ",") {
				name, ok := scriptDNSName(part, keyed)
				if ok && !seen[name] {
					names = append(names, name)
					seen[name] = true
				}
			}
		}
	}
	return names
}

var dnsSANPattern = regexp.MustCompile(`^(?:\*\.)?[a-z0-9_-]+(?:\.[a-z0-9_-]+)*$`)

func scriptDNSName(raw string, bare bool) (string, bool) {
	v := strings.ToLower(strings.TrimSpace(raw))
	name, tagged := strings.CutPrefix(v, "dns:")
	name = strings.TrimSuffix(strings.TrimSpace(name), ".")
	return name, (bare || tagged) && net.ParseIP(name) == nil && dnsSANPattern.MatchString(name)
}
