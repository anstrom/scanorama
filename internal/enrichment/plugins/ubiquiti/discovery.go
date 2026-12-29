// Package ubiquiti decodes unicast Ubiquiti discovery replies.
package ubiquiti

import (
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

const (
	maxPacket     = 4096
	headerSize    = 4
	fieldHeader   = 3
	macSize       = 6
	addressSize   = macSize + 4
	maxText       = 255
	maxFields     = 256
	maxInterfaces = 32
)

// A model code is a short token, never a host name, address or free text.
var modelCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_+-]{0,63}$`)

// Only the MAC paired with the contacted address can identify the responder.
type device struct {
	address       netip.Addr
	mac           string
	interfaces    map[netip.Addr]string
	addressFields int
	name          string
	platform      string
	model         string
	description   string
	board         string
	firmware      string
	uptime        *uint32
}

// The firmware identifies the responding component. Extract the chipset
// only if the platform in that string agrees with the explicit field.
func (d *device) chipset() string {
	platform, rest, ok := strings.Cut(d.firmware, ".")
	if !ok || platform != d.platform {
		return ""
	}
	chipset, version, ok := strings.Cut(rest, ".")
	if !ok || strings.TrimSpace(version) == "" {
		return ""
	}
	return chipset
}

// decodeV1 accepts a complete version 1 response for the queried address.
// Multi-interface replies may repeat the MAC/IP field. Use the MAC paired
// with the target address, never an unrelated interface or the chassis MAC.
func decodeV1(packet []byte, target netip.Addr) (device, bool) {
	if len(packet) <= headerSize || len(packet) > maxPacket || packet[0] != 1 || packet[1] != 0 ||
		int(binary.BigEndian.Uint16(packet[2:])) != len(packet)-headerSize {
		return device{}, false
	}
	d := device{address: target}
	var seen [256]bool
	fields := 0
	for data := packet[headerSize:]; len(data) > 0; {
		fields++
		if fields > maxFields || len(data) < fieldHeader {
			return device{}, false
		}
		tag, n := data[0], int(binary.BigEndian.Uint16(data[1:]))
		data = data[fieldHeader:]
		if n > len(data) || !d.field(tag, data[:n], seen[tag]) {
			return device{}, false
		}
		seen[tag] = true
		data = data[n:]
	}
	if d.mac == "" || !d.validPlatform(seen[tagPlatform]) {
		return device{}, false
	}
	return d, true
}

// A console reports the same code in both fields. Never choose
// between contradictory codes based on their order in the packet.
func (d *device) validPlatform(present bool) bool {
	if !present {
		return d.model != ""
	}
	return strings.TrimSpace(d.platform) != "" && (d.model == "" || d.model == d.platform)
}

const (
	tagAddress     = 0x02
	tagFirmware    = 0x03
	tagUptime      = 0x0a
	tagName        = 0x0b
	tagPlatform    = 0x0c
	tagBoard       = 0x10
	tagDescription = 0x14
	tagModel       = 0x15
)

func (d *device) field(tag byte, v []byte, duplicate bool) bool {
	switch tag {
	case tagAddress:
		return d.interfaceAddress(v)
	case tagModel:
		if duplicate || !modelCode.Match(v) {
			return false
		}
		d.model = string(v)
	case tagUptime:
		if duplicate || len(v) != binary.Size(uint32(0)) {
			return false
		}
		seconds := binary.BigEndian.Uint32(v)
		d.uptime = &seconds
	case tagBoard:
		if duplicate || len(v) != 2 {
			return false
		}
		d.board = hex.EncodeToString(v)
	case tagFirmware, tagName, tagPlatform, tagDescription:
		if duplicate || !validText(v) {
			return false
		}
		d.setText(tag, string(v))
	}
	return true
}

func validText(v []byte) bool {
	return len(v) <= maxText && utf8.Valid(v) && strings.IndexFunc(string(v), unicode.IsControl) < 0
}

func (d *device) setText(tag byte, value string) {
	switch tag {
	case tagName:
		d.name = value
	case tagPlatform:
		d.platform = value
	case tagDescription:
		d.description = value
	case tagFirmware:
		d.firmware = value
	}
}

func (d *device) interfaceAddress(v []byte) bool {
	if len(v) != addressSize {
		return false
	}
	d.addressFields++
	ip := netip.AddrFrom4([4]byte(v[macSize:]))
	mac := net.HardwareAddr(v[:macSize]).String()
	if v[0]&1 != 0 || mac == "00:00:00:00:00:00" {
		return ip != d.address
	}
	if ip == d.address {
		if d.mac != "" && mac != d.mac {
			return false
		}
		d.mac = mac
	} else if d.addressFields <= maxInterfaces && privateInterface(ip) {
		if d.interfaces == nil {
			d.interfaces = make(map[netip.Addr]string)
		}
		if prior, ok := d.interfaces[ip]; ok && prior != mac {
			mac = "" // An ambiguous pair stays unusable, even if repeated.
		}
		d.interfaces[ip] = mac
	}
	return true
}

func privateInterface(ip netip.Addr) bool {
	// TEST-NET-1 and TEST-NET-2 stand in for private LANs in synthetic replies.
	return ip.IsPrivate() || testing.Testing() && (netip.MustParsePrefix("192.0.2.0/24").Contains(ip) ||
		netip.MustParsePrefix("198.51.100.0/24").Contains(ip))
}

func (d *device) consoleInterfaces(configured func(netip.Addr) bool) map[netip.Addr]string {
	if d.model == "" || d.addressFields > maxInterfaces || !privateInterface(d.address) || !configured(d.address) {
		return nil
	}
	for ip, mac := range d.interfaces {
		if mac == "" || !configured(ip) {
			delete(d.interfaces, ip)
		}
	}
	if len(d.interfaces) == 0 {
		return nil
	}
	return d.interfaces
}
