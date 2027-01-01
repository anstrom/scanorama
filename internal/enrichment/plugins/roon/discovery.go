package roon

import (
	"bytes"
	"encoding/binary"
	"regexp"
	"unicode/utf8"
)

const (
	queryHeader     = "SOOD\x02Q"
	replyHeader     = "SOOD\x02R"
	serverServiceID = "00720724-5143-4a9b-abac-0e50cba674bb"
	valueLengthSize = 2
	nullLength      = 0xffff
	// question asks for Roon Server and ends with the length of the
	// transaction ID that must follow. Both values are 36-byte UUIDs.
	question = queryHeader + "\x10query_service_id\x00\x24" + serverServiceID + "\x04_tid\x00\x24"
)

var displayVersion = regexp.MustCompile(
	`^([0-9]{1,9}(?:\.[0-9]{1,9}){1,3}) \(build ([0-9]{1,9})\)(?: [a-zA-Z0-9_-]+)?$`,
)

func decodeReply(packet []byte) (map[string]string, bool) {
	data, ok := bytes.CutPrefix(packet, []byte(replyHeader))
	if !ok {
		return nil, false
	}
	fields := make(map[string]string)
	for len(data) > 0 {
		keySize := int(data[0])
		data = data[1:]
		if keySize == 0 || len(data) < keySize+valueLengthSize || !utf8.Valid(data[:keySize]) {
			return nil, false
		}
		key := string(data[:keySize])
		if _, duplicate := fields[key]; duplicate {
			return nil, false
		}
		size := int(binary.BigEndian.Uint16(data[keySize:]))
		data = data[keySize+valueLengthSize:]
		if size == nullLength {
			size = 0
		}
		if len(data) < size || !utf8.Valid(data[:size]) {
			return nil, false
		}
		fields[key] = string(data[:size])
		data = data[size:]
	}
	return fields, fields["service_id"] == serverServiceID
}
