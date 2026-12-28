// Package ubnt decodes unicast Ubiquiti discovery replies.
package ubnt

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
	Port        = 10001
	Service     = "ubiquiti-discovery"
	MaxPacket   = 4096
	headerSize  = 4
	fieldHeader = 3
	macSize     = 6
	addressSize = macSize + 4
	maxText     = 255
)

// Device holds only the fields used for inventory. The firmware can belong
// to the Protect bridge service running on an AP. It is not a host OS version.
type Device struct {
	Address     netip.Addr `json:"address"`
	MAC         string     `json:"mac"`
	Name        string     `json:"name,omitempty"`
	Platform    string     `json:"platform"`
	Description string     `json:"description,omitempty"`
	Board       string     `json:"board,omitempty"`
	Firmware    string     `json:"firmware,omitempty"`
	Uptime      *uint32    `json:"uptime_seconds,omitempty"`
}

// APBridge recognizes the Protect service independently of its hardware model.
func (d *Device) APBridge() bool {
	return d.Platform == "UFP-UAP-B" && d.Description == "Unifi-Protect-UAP-Bridge"
}

// BoardKey keeps the SoC and platform with the board code. The bridge alone
// is shared by several models. Only the catalog can turn this into a model.
func (d *Device) BoardKey() string {
	if !d.APBridge() || d.Board == "" {
		return ""
	}
	const firmwareParts = 3
	parts := strings.SplitN(d.Firmware, ".", firmwareParts)
	if len(parts) != firmwareParts || parts[0] != d.Platform || parts[1] == "" {
		return ""
	}
	return d.Platform + "." + parts[1] + "." + d.Board
}

// DecodeV1 accepts a complete version 1 response for the queried address.
// Multi-interface replies may repeat the MAC/IP field. Use the MAC paired
// with the target address, never an unrelated interface or the chassis MAC.
func DecodeV1(packet []byte, target netip.Addr) (Device, bool) {
	if len(packet) <= headerSize || len(packet) > MaxPacket || packet[0] != 1 || packet[1] != 0 ||
		int(binary.BigEndian.Uint16(packet[2:])) != len(packet)-headerSize {
		return Device{}, false
	}
	d := Device{Address: target}
	var seen [256]bool
	for data := packet[headerSize:]; len(data) > 0; {
		if len(data) < fieldHeader {
			return Device{}, false
		}
		tag, n := data[0], int(binary.BigEndian.Uint16(data[1:]))
		data = data[fieldHeader:]
		if n > len(data) || !d.field(tag, data[:n], seen[tag]) {
			return Device{}, false
		}
		seen[tag] = true
		data = data[n:]
	}
	if d.MAC == "" || d.Platform == "" {
		return Device{}, false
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

func (d *Device) field(tag byte, v []byte, duplicate bool) bool {
	switch tag {
	case tagAddress:
		return d.interfaceAddress(v)
	case tagUptime:
		if duplicate || len(v) != binary.Size(uint32(0)) {
			return false
		}
		seconds := binary.BigEndian.Uint32(v)
		d.Uptime = &seconds
	case tagBoard:
		if duplicate || len(v) != 2 {
			return false
		}
		d.Board = hex.EncodeToString(v)
	case tagFirmware, tagName, tagPlatform, tagDescription:
		if duplicate || len(v) > maxText || !utf8.Valid(v) || strings.IndexFunc(string(v), unicode.IsControl) >= 0 {
			return false
		}
		d.setText(tag, string(v))
	}
	return true
}

func (d *Device) setText(tag byte, value string) {
	switch tag {
	case tagName:
		d.Name = value
	case tagPlatform:
		d.Platform = value
	case tagDescription:
		d.Description = value
	case tagFirmware:
		d.Firmware = value
	}
}

func (d *Device) interfaceAddress(v []byte) bool {
	if len(v) != addressSize {
		return false
	}
	if netip.AddrFrom4([4]byte(v[macSize:])) != d.Address {
		return true
	}
	mac := net.HardwareAddr(v[:macSize]).String()
	if v[0]&1 != 0 || mac == "00:00:00:00:00:00" || (d.MAC != "" && mac != d.MAC) {
		return false
	}
	d.MAC = mac
	return true
}
