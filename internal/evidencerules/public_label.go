package evidencerules

import (
	"regexp"
	"strings"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

const (
	publicLabelMaxLength = 36
	publicLabelMaxWords  = 4
	publicWordMaxLength  = 16
)

var (
	publicLabelShape = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*([ -][A-Za-z0-9]+)*$`)
	longDigitRun     = regexp.MustCompile(`\d{5,}`)
	versionToken     = regexp.MustCompile(`^(v|fw|mac|imei)\d+$`)
	// A MAC address or a long number, in a whole name without its separators.
	joinedNumber = regexp.MustCompile(`[a-f0-9]{12}|\d{8}`)
	// IPv4, a complete IPv6 address, and four groups of one with hyphens or with a
	// usual prefix, whatever stands before or after them. Four short words with
	// spaces can be a name.
	addressLike = regexp.MustCompile(`(?i)\d{1,3}([ .-]+\d{1,3}){3}|[0-9a-f]{1,4}([ :-]+[0-9a-f]{1,4}){7}|` +
		`[0-9a-f]{1,4}(-[0-9a-f]{1,4}){3}|([23][0-9a-f]{3}|f[c-f][0-9a-f]{2})([ :-]+[0-9a-f]{1,4}){3}`)
	// A serial after SN, S/N or serial, in the words of a name. Without a digit
	// next to it, SN can start a name such as Snom, unless groups with digits follow.
	labeledSerial = regexp.MustCompile(`\bserial|\bs ?n( |$|[a-z]*\d|[a-z]*( [a-z]*\d[a-z0-9]*){2})`)
	// Model names switch between letters and digits less often than serials.
	serialLike = regexp.MustCompile(`([a-z]+\d+){2}[a-z]|(\d+[a-z]+){2}\d`)
)

func publicWords(label string) []string {
	return strings.Fields(strings.ReplaceAll(strings.ToLower(label), "-", " "))
}

// validPublicIdentity checks each part, and the title that they form together:
// half of an address in each part would otherwise pass.
func validPublicIdentity(vendor, product string) bool {
	title := publicTitle(vendor, product)
	return validPublicLabel(vendor) && validPublicLabel(product) &&
		!joinedNumber.MatchString(productcatalog.JoinedName(title)) && !addressLike.MatchString(title) &&
		!labeledSerial.MatchString(strings.Join(publicWords(title), " "))
}

// validPublicLabel rejects labels that look like a serial, a version or
// something chosen at one site. It cannot recognize every such label, so a
// person still has to read the draft.
func validPublicLabel(label string) bool {
	if len(label) > publicLabelMaxLength || !publicLabelShape.MatchString(label) || longDigitRun.MatchString(label) {
		return false
	}
	words := publicWords(label)
	if len(words) > publicLabelMaxWords {
		return false
	}
	for _, word := range words {
		if len(word) > publicWordMaxLength || versionToken.MatchString(word) || serialLike.MatchString(word) {
			return false
		}
		switch word {
		case "local", "private", "internal", "firmware", "password", "token", "imei", "ssid", "uuid",
			"key", "secret", "hostname", "fw":
			return false
		}
	}
	return true
}

func genericPublicLabel(label string) bool {
	for _, word := range publicWords(label) {
		switch word {
		case "gateway", "router", "switch", "camera", "printer", "nas", "device", "dashboard", "server",
			"network", "wireless", "web", "setup", "welcome", "heater", "heaters", "linux", "embedded", "controller",
			"generic", "status", "home", "interface", "admin", "manager", "login", "http", "service", "services",
			"ssh", "tcp", "udp", "tls", "ssl", "snmp", "esp", "idf", "system", "default":
			continue
		default:
			return false
		}
	}
	return true
}

func publicTitle(vendor, product string) string {
	if withoutVendor(vendor, product) != product {
		return product
	}
	return vendor + " " + product
}

func withoutVendor(vendor, product string) string {
	if strings.EqualFold(product, vendor) {
		return ""
	}
	if prefix := strings.ToLower(vendor); strings.HasPrefix(strings.ToLower(product), prefix+" ") ||
		strings.HasPrefix(strings.ToLower(product), prefix+"-") {
		return product[len(vendor)+1:]
	}
	return product
}

func publicID(title string) string { return strings.Join(publicWords(title), "-") }
