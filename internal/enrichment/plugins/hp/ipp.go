package hp

import (
	"bytes"
	"encoding/binary"
	"regexp"
	"strings"
)

// RFC 8010 §3 (binary groups and value tags), RFC 8011 §§4.2.5, 5.4.9
// (printer-make-and-model), PWG 5100.13-2023 §6.6.7 (one textual version
// per component, in order). The similarly named printer-firmware-version
// is an opaque octet string. Never interpret it as text.
const (
	operation           = 0x01
	end                 = 0x03
	printer             = 0x04
	unsupported         = 0x05
	firstValueTag       = 0x10
	textWithLanguage    = 0x35
	textWithoutLanguage = 0x41
	maxModel            = 127
	maxVersions         = 16
)

type attributes struct {
	model        string
	versions     []string
	omitFirmware bool
}

type packet []byte

func (p *packet) field() ([]byte, bool) {
	const size = 2
	if len(*p) < size {
		return nil, false
	}
	n := int(binary.BigEndian.Uint16(*p))
	data := (*p)[size:]
	if n > len(data) {
		return nil, false
	}
	*p = data[n:]
	return data[:n], true
}

func (p *packet) operationField(tag byte, key string) string {
	if len(*p) == 0 || (*p)[0] != tag {
		return ""
	}
	*p = (*p)[1:]
	name, ok := p.field()
	if !ok || string(name) != key {
		return ""
	}
	value, _ := p.field()
	return string(value)
}

func replyBody(data []byte) (packet, bool) {
	// One IPP/1.1 request per connection, request ID 1, successful status.
	const header = 8
	if len(data) <= header || !bytes.HasPrefix(data, []byte{1, 1, 0}) ||
		!bytes.Equal(data[4:header], []byte{0, 0, 0, 1}) || data[header] != operation {
		return nil, false
	}
	const charset, language = 0x47, 0x48
	p := packet(data[header+1:])
	if !strings.EqualFold(p.operationField(charset, "attributes-charset"), "utf-8") ||
		p.operationField(language, "attributes-natural-language") == "" {
		return nil, false
	}
	return p, true
}

// Get-Printer-Attributes returns a single printer group, optionally
// preceded by the unsupported attributes from the request.
func nextGroup(group, tag byte) bool {
	return tag == printer && group != printer || tag == unsupported && group == operation
}

func parseReply(data []byte) (attributes, bool) {
	p, ok := replyBody(data)
	if !ok {
		return attributes{}, false
	}
	var a attributes
	group := byte(operation)
	var name string
	for len(p) > 0 {
		tag := p[0]
		p = p[1:]
		if tag == end {
			return a, group == printer && len(p) == 0
		}
		if tag < firstValueTag {
			if !nextGroup(group, tag) {
				return attributes{}, false
			}
			group, name = tag, ""
			continue
		}
		key, ok := p.field()
		if !ok || len(key) == 0 && name == "" {
			return attributes{}, false
		}
		if len(key) > 0 {
			name = string(key)
		}
		value, ok := p.field()
		if !ok || group == printer && !a.add(tag, name, value, len(key) == 0) {
			return attributes{}, false
		}
	}
	return attributes{}, false
}

// Versions are implementation-defined. Keep short version tokens only,
// never free-form status text, usernames, counters or job descriptions.
var version = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+~-]{0,95}$`)

func (a *attributes) add(tag byte, name string, data []byte, continuation bool) bool {
	const (
		model    = "printer-make-and-model"
		firmware = "printer-firmware-string-version"
	)
	if name != model && name != firmware {
		return true
	}
	value, ok := attributeText(tag, data)
	if name == model {
		if !ok || continuation || a.model != "" || value == "" || len(value) > maxModel {
			return false
		}
		a.model = value
		return true
	}
	// An unusable component invalidates the version list, never the model.
	if a.omitFirmware || !ok || continuation != (len(a.versions) > 0) ||
		len(a.versions) >= maxVersions || !version.MatchString(value) {
		a.omitFirmware = true
		a.versions = nil
		return true
	}
	a.versions = append(a.versions, value)
	return true
}

func attributeText(tag byte, data []byte) (string, bool) {
	if tag == textWithLanguage {
		p := packet(data)
		lang, ok := p.field()
		if !ok || len(lang) == 0 {
			return "", false
		}
		data, ok = p.field()
		if !ok || len(p) != 0 {
			return "", false
		}
	} else if tag != textWithoutLanguage {
		return "", false
	}
	return strings.TrimSpace(string(data)), true
}
