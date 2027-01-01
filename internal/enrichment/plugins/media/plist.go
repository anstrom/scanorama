package media

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"strings"
	"unicode/utf16"
)

const (
	maxPlistBytes  = 32 << 10
	maxStringUnits = 120
	binaryHeader   = "bplist00"
)

func parsePlist(data []byte) (details, bool) {
	if len(data) > maxPlistBytes {
		return details{}, false
	}
	if bytes.HasPrefix(data, []byte(binaryHeader)) {
		return parseBinaryPlist(data)
	}
	return parseXMLPlist(data)
}

func (d *details) field(key string) *string {
	switch key {
	case "name":
		return &d.name
	case "manufacturer":
		return &d.manufacturer
	case "model":
		return &d.model
	case "firmwareRevision":
		return &d.firmware
	default:
		return nil
	}
}

func plistTag(d *xml.Decoder) (xml.Token, bool) {
	for {
		token, err := d.Token()
		if err != nil {
			return nil, false
		}
		switch t := token.(type) {
		case xml.StartElement, xml.EndElement:
			return token, true
		case xml.CharData:
			if strings.TrimSpace(string(t)) != "" {
				return nil, false
			}
		}
	}
}

func parseXMLPlist(data []byte) (details, bool) {
	d := xml.NewDecoder(bytes.NewReader(data))
	for _, name := range []string{"plist", "dict"} {
		token, _ := plistTag(d)
		if start, ok := token.(xml.StartElement); !ok || start.Name.Local != name {
			return details{}, false
		}
	}
	fields, ok := readXMLFields(d)
	end, _ := plistTag(d)
	if e, closed := end.(xml.EndElement); !ok || !closed || e.Name.Local != "plist" {
		return details{}, false
	}
	return fields, true
}

func readXMLFields(d *xml.Decoder) (details, bool) {
	var out details
	for {
		token, ok := plistTag(d)
		if !ok {
			return details{}, false
		}
		if _, ok := token.(xml.EndElement); ok {
			return out, true
		}
		key, ok := token.(xml.StartElement)
		var name string
		if !ok || key.Name.Local != "key" || d.DecodeElement(&name, &key) != nil {
			return details{}, false
		}
		token, _ = plistTag(d)
		value, ok := token.(xml.StartElement)
		if !ok {
			return details{}, false
		}
		// Skip unknown values without unmarshaling them, including nested containers.
		if field := out.field(name); field != nil && value.Name.Local == "string" {
			if err := d.DecodeElement(field, &value); err != nil {
				return details{}, false
			}
		} else if err := d.Skip(); err != nil {
			return details{}, false
		}
	}
}

// Read just the root dictionary and the named string objects it references.
// Counts and offsets are checked against the input before indexing or allocating.
type binaryPlist struct {
	objects, offsets    []byte
	offsetSize, refSize int
}

func parseBinaryPlist(data []byte) (details, bool) {
	const trailerSize = 32
	if len(data) <= len(binaryHeader)+trailerSize {
		return details{}, false
	}
	end := len(data) - trailerSize
	trailer := data[end:]
	offsetSize, refSize := int(trailer[6]), int(trailer[7])
	if !validPlistWidth(offsetSize) || !validPlistWidth(refSize) {
		return details{}, false
	}
	count := plistUint(trailer[8:16])
	root := plistUint(trailer[16:24])
	table := plistUint(trailer[24:])
	if table < len(binaryHeader) || table >= end ||
		count > (end-table)/offsetSize || root >= count {
		return details{}, false
	}
	p := binaryPlist{data[:table], data[table : table+count*offsetSize], offsetSize, refSize}
	return p.dictionary(root)
}

func validPlistWidth(n int) bool { return n > 0 && n <= 8 }

func (p binaryPlist) dictionary(root int) (details, bool) {
	tag, count, data := p.object(root)
	if tag != 0xd || count > len(data)/(2*p.refSize) {
		return details{}, false
	}
	var out details
	for i := range count {
		key := p.text(plistUint(data[i*p.refSize:][:p.refSize]))
		if field := out.field(key); field != nil {
			j := (i + count) * p.refSize
			*field = p.text(plistUint(data[j:][:p.refSize]))
		}
	}
	return out, true
}

func (p binaryPlist) object(ref int) (tag byte, count int, data []byte) {
	if ref >= len(p.offsets)/p.offsetSize {
		return 0, 0, nil
	}
	offset := plistUint(p.offsets[ref*p.offsetSize:][:p.offsetSize])
	if offset < len(binaryHeader) || offset >= len(p.objects) {
		return 0, 0, nil
	}
	b := p.objects[offset:]
	const nibble = 4
	const extended = 0xf
	tag, count, data = b[0]>>nibble, int(b[0]&extended), b[1:]
	if count != extended {
		return tag, count, data
	}
	if len(data) == 0 || data[0]>>nibble != 1 || data[0]&extended > 3 {
		return 0, 0, nil
	}
	width := 1 << (data[0] & extended)
	if width > len(data)-1 {
		return 0, 0, nil
	}
	return tag, plistUint(data[1 : 1+width]), data[1+width:]
}

func (p binaryPlist) text(ref int) string {
	const ascii, utf16BE, utf8 = 5, 6, 7
	tag, count, data := p.object(ref)
	if count > maxStringUnits || count > len(data) {
		return ""
	}
	switch tag {
	case ascii, utf8:
		return string(data[:count])
	case utf16BE:
		if count > len(data)/2 {
			return ""
		}
		units := make([]uint16, count)
		for i := range units {
			units[i] = binary.BigEndian.Uint16(data[i*2:])
		}
		return string(utf16.Decode(units))
	default:
		return ""
	}
}

// No length, offset or reference in a valid reply can exceed its maximum size.
func plistUint(data []byte) int {
	var n int
	for _, b := range data {
		n = n<<8 | int(b)
		if n > maxPlistBytes {
			return maxPlistBytes + 1
		}
	}
	return n
}
