package roon

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

func property(packet []byte, key string, value *string) []byte {
	packet = append(packet, byte(len(key)))
	packet = append(packet, key...)
	if value == nil {
		return binary.BigEndian.AppendUint16(packet, nullLength)
	}
	packet = binary.BigEndian.AppendUint16(packet, uint16(len(*value)))
	return append(packet, *value...)
}

func serverReply() []byte {
	return property([]byte(replyHeader), "service_id", new(serverServiceID))
}

func TestRequest(t *testing.T) {
	p := Plugin()
	assert.EqualValues(t, 9003, p.UDPPort)
	assert.True(t, p.AllowOpenFiltered)
	const question = "SOOD\x02Q\x10query_service_id\x00\x2400720724-5143-4a9b-abac-0e50cba674bb\x04_tid\x00\x24"
	seen := make(map[string]bool)
	for range 3 {
		got, err := p.Request(t.Context(), probe.Target{})
		require.NoError(t, err)
		id, ok := strings.CutPrefix(string(got), question)
		require.True(t, ok, "%q", got)
		assert.Len(t, id, 0x24, "the packet states this length")
		_, err = uuid.Parse(id)
		require.NoError(t, err)
		assert.False(t, seen[id], "a server ignores a repeated transaction ID")
		seen[id] = true
	}
}

func TestDecode(t *testing.T) {
	withVersion := property(serverReply(), "display_version", new("2.0 (build 1234) production"))
	valid := property(withVersion, "name", new("Example server"))
	valid = property(valid, "unique_id", new("example-id"))
	valid = property(valid, "tcp_port", new("9330"))
	valid = property(valid, "http_port", new("9100"))
	valid = property(valid, "https_port", new("9445"))
	portsOnly := []probe.Value{{Capability: source + ".port", Text: "9003"}}
	tests := []struct {
		name   string
		packet []byte
		want   []probe.Value
	}{
		{"valid", valid, []probe.Value{
			{Capability: source + ".port", Text: "9003"},
			{Capability: source + ".version", Text: "2.0"},
			{Capability: source + ".build", Text: "1234"},
			{Capability: source + ".tcp_port", Text: "9330"},
			{Capability: source + ".http_port", Text: "9100"},
			{Capability: source + ".https_port", Text: "9445"},
		}},
		{"null version", property(serverReply(), "display_version", nil), portsOnly},
		{"null service", property([]byte(replyHeader), "service_id", nil), nil},
		{"truncated value", valid[:len(valid)-1], nil},
		{"truncated key", append(serverReply(), 2, 'x'), nil},
		{"truncated length", append(serverReply(), 1, 'x', 0), nil},
		{"wrong service", property([]byte(replyHeader), "service_id", new("playback")), nil},
		{"request echoed", property([]byte(queryHeader), "service_id", new(serverServiceID)), nil},
		{"duplicate key", property(withVersion, "display_version", nil), nil},
		{"duplicate null", property(property(serverReply(), "name", nil), "name", new("Example")), nil},
		{"invalid UTF-8 value", property(serverReply(), "name", new("\xff")), nil},
		{"invalid UTF-8 key", property(serverReply(), "\xff", nil), nil},
		{"trailing byte", append(serverReply(), 0), nil},
		{"no version", serverReply(), portsOnly},
		{"odd version", property(serverReply(), "display_version", new("Example server on 2.0")), portsOnly},
		{"odd port", property(serverReply(), "tcp_port", new("65536")), portsOnly},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Plugin().Decode(t.Context(), probe.Target{}, tt.packet)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func FuzzDecodeReply(f *testing.F) {
	f.Add(serverReply())
	f.Add(property(serverReply(), "name", nil))
	f.Add([]byte(replyHeader))
	f.Fuzz(func(t *testing.T, packet []byte) {
		values, err := decode(t.Context(), probe.Target{}, packet)
		require.NoError(t, err)
		for _, value := range values {
			assert.Contains(t, Plugin().Capabilities, value.Capability)
		}
	})
}
