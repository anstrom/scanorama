// Package ubiquiti decodes unicast Ubiquiti discovery replies.
package ubiquiti

import (
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxPacket   = 4096
	headerSize  = 4
	fieldHeader = 3
	macSize     = 6
	addressSize = macSize + 4
	maxText     = 255
)

// One reply can describe several interfaces. Keep only the MAC associated
// with the IPv4 address the engine contacted.
type device struct {
	address     netip.Addr
	mac         string
	name        string
	platform    string
	description string
	board       string
	firmware    string
	uptime      *uint32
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
	for data := packet[headerSize:]; len(data) > 0; {
		if len(data) < fieldHeader {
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
	if d.mac == "" || strings.TrimSpace(d.platform) == "" {
		return device{}, false
	}
	return d, true
}

const (
	tagAddress     = 0x02
	tagFirmware    = 0x03
	tagUptime      = 0x0a
	tagName        = 0x0b
	tagPlatform    = 0x0c
	tagBoard       = 0x10
	tagDescription = 0x14
)

func (d *device) field(tag byte, v []byte, duplicate bool) bool {
	switch tag {
	case tagAddress:
		return d.interfaceAddress(v)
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
		if duplicate || len(v) > maxText || !utf8.Valid(v) || strings.IndexFunc(string(v), unicode.IsControl) >= 0 {
			return false
		}
		d.setText(tag, string(v))
	}
	return true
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
	if netip.AddrFrom4([4]byte(v[macSize:])) != d.address {
		return true
	}
	mac := net.HardwareAddr(v[:macSize]).String()
	if v[0]&1 != 0 || mac == "00:00:00:00:00:00" || (d.mac != "" && mac != d.mac) {
		return false
	}
	d.mac = mac
	return true
}
