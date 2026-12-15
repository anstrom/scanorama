package db

import (
	"database/sql/driver"
	"encoding/json"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNetworkAddr tests the NetworkAddr type for PostgreSQL CIDR
func TestNetworkAddr(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{
			name:    "valid IPv4 CIDR",
			input:   "192.168.1.0/24",
			wantErr: false,
		},
		{
			name:    "valid IPv6 CIDR",
			input:   "2001:db8::/32",
			wantErr: false,
		},
		{
			name:    "invalid CIDR",
			input:   "not-a-cidr",
			wantErr: true,
		},
		{
			name:    "IP without mask",
			input:   "192.168.1.1",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var addr NetworkAddr

			// Test Scan method
			err := addr.Scan(tt.input)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.input, addr.String())

			// Test Value method
			value, err := addr.Value()
			require.NoError(t, err)
			assert.Equal(t, tt.input, value)

			// Test round-trip with bytes
			var addr2 NetworkAddr
			err = addr2.Scan([]byte(tt.input))
			require.NoError(t, err)
			assert.Equal(t, addr.String(), addr2.String())
		})
	}
}

// TestNetworkAddrEdgeCases tests edge cases for NetworkAddr
func TestNetworkAddrEdgeCases(t *testing.T) {
	var addr NetworkAddr

	// Test nil scan
	err := addr.Scan(nil)
	assert.NoError(t, err)

	// Test empty NetworkAddr value
	value, err := addr.Value()
	assert.NoError(t, err)
	assert.Nil(t, value)

	// Test invalid type scan
	err = addr.Scan(123)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "cannot scan")
}

// TestIPAddr tests the IPAddr type for PostgreSQL INET
func TestIPAddr(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{
			name:    "valid IPv4",
			input:   "192.168.1.100",
			wantErr: false,
		},
		{
			name:    "valid IPv6",
			input:   "2001:db8::1",
			wantErr: false,
		},
		{
			name:    "invalid IP",
			input:   "not-an-ip",
			wantErr: true,
		},
		{
			name:    "empty string",
			input:   "",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var addr IPAddr

			// Test Scan method
			err := addr.Scan(tt.input)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.input, addr.String())

			// Test Value method
			value, err := addr.Value()
			require.NoError(t, err)
			assert.Equal(t, tt.input, value)

			// Test round-trip with bytes
			var addr2 IPAddr
			err = addr2.Scan([]byte(tt.input))
			require.NoError(t, err)
			assert.Equal(t, addr.String(), addr2.String())
		})
	}
}

// TestIPAddrEdgeCases tests edge cases for IPAddr
func TestIPAddrEdgeCases(t *testing.T) {
	var addr IPAddr

	// Test nil scan
	err := addr.Scan(nil)
	assert.NoError(t, err)

	// Test empty IPAddr value
	value, err := addr.Value()
	assert.NoError(t, err)
	assert.Nil(t, value)

	// Test string representation of nil IP
	assert.Equal(t, "", addr.String())

	// Test invalid type scan
	err = addr.Scan(123)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "cannot scan")
}

// TestMACAddr tests the MACAddr type for PostgreSQL MACADDR
func TestMACAddr(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{
			name:    "valid MAC with colons",
			input:   "aa:bb:cc:dd:ee:ff",
			wantErr: false,
		},
		{
			name:    "valid MAC with dashes",
			input:   "aa-bb-cc-dd-ee-ff",
			wantErr: false,
		},
		{
			name:    "valid MAC without separators",
			input:   "aabbccddeeff",
			wantErr: false,
		},
		{
			name:    "invalid MAC",
			input:   "not-a-mac",
			wantErr: true,
		},
		{
			name:    "too short",
			input:   "aa:bb:cc",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var addr MACAddr

			// Test Scan method
			err := addr.Scan(tt.input)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}

			require.NoError(t, err)

			// Normalize expected output (Go always uses colons)
			expectedMAC, err := net.ParseMAC(tt.input)
			require.NoError(t, err)
			assert.Equal(t, expectedMAC.String(), addr.String())

			// Test Value method
			value, err := addr.Value()
			require.NoError(t, err)
			assert.Equal(t, expectedMAC.String(), value)

			// Test round-trip with bytes
			var addr2 MACAddr
			err = addr2.Scan([]byte(tt.input))
			require.NoError(t, err)
			assert.Equal(t, addr.String(), addr2.String())
		})
	}
}

// TestMACAddrEdgeCases tests edge cases for MACAddr
func TestMACAddrEdgeCases(t *testing.T) {
	var addr MACAddr

	// Test nil scan
	err := addr.Scan(nil)
	assert.NoError(t, err)

	// Test empty MACAddr value
	value, err := addr.Value()
	assert.NoError(t, err)
	assert.Nil(t, value)

	// Test string representation of nil MAC
	assert.Equal(t, "", addr.String())

	// Test invalid type scan
	err = addr.Scan(123)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "cannot scan")
}

// TestJSONB tests the JSONB type for PostgreSQL JSONB
func TestJSONB(t *testing.T) {
	tests := []struct {
		name     string
		input    interface{}
		expected string
	}{
		{
			name:     "simple object",
			input:    `{"key": "value"}`,
			expected: `{"key": "value"}`,
		},
		{
			name:     "array",
			input:    `[1, 2, 3]`,
			expected: `[1, 2, 3]`,
		},
		{
			name:     "complex object",
			input:    `{"users": [{"name": "John", "age": 30}], "count": 1}`,
			expected: `{"users": [{"name": "John", "age": 30}], "count": 1}`,
		},
		{
			name:     "null",
			input:    `null`,
			expected: `null`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var j JSONB

			// Test Scan with string
			err := j.Scan(tt.input)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, j.String())

			// Test Value method — must return string, not []byte, so that pq uses
			// the text wire protocol and avoids binary JSONB format corruption.
			value, err := j.Value()
			require.NoError(t, err)
			assert.Equal(t, tt.expected, value)

			// Test Scan with bytes
			var j2 JSONB
			err = j2.Scan([]byte(tt.input.(string)))
			require.NoError(t, err)
			assert.Equal(t, j.String(), j2.String())

			// Test JSON marshaling
			marshaled, err := j.MarshalJSON()
			require.NoError(t, err)
			assert.Equal(t, []byte(tt.expected), marshaled)

			// Test JSON unmarshaling
			var j3 JSONB
			err = j3.UnmarshalJSON(marshaled)
			require.NoError(t, err)
			assert.Equal(t, j.String(), j3.String())
		})
	}
}

// TestJSONBEdgeCases tests edge cases for JSONB
func TestJSONBEdgeCases(t *testing.T) {
	var j JSONB

	// Test nil scan
	err := j.Scan(nil)
	assert.NoError(t, err)
	assert.Nil(t, j)

	// Test nil value
	value, err := j.Value()
	assert.NoError(t, err)
	assert.Nil(t, value)

	// Test nil marshal
	marshaled, err := j.MarshalJSON()
	assert.NoError(t, err)
	assert.Equal(t, []byte("null"), marshaled)

	// Test invalid type scan
	err = j.Scan(123)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "cannot scan")
}

// TestJSONBBinaryFormat tests that JSONB.Scan handles the PostgreSQL binary
// wire format correctly.  When pq reads a JSONB column over the binary protocol
// it prepends a version byte (0x01) before the JSON text.  Scan must strip the
// prefix and return only valid JSON — so MarshalJSON never emits garbage.
func TestJSONBBinaryFormat(t *testing.T) {
	t.Run("binary JSONB with 0x01 version prefix is stripped", func(t *testing.T) {
		jsonText := `{"Server":"Apache","Content-Type":"text/html"}`
		binary := append([]byte{0x01}, []byte(jsonText)...)

		var j JSONB
		require.NoError(t, j.Scan(binary))
		assert.Equal(t, jsonText, j.String())

		// MarshalJSON must succeed and produce the plain JSON text.
		out, err := j.MarshalJSON()
		require.NoError(t, err)
		assert.JSONEq(t, jsonText, string(out))
	})

	t.Run("binary JSONB via Scan copies bytes, not aliasing driver buffer", func(t *testing.T) {
		buf := []byte{0x01, '{', '"', 'k', '"', ':', '1', '}'}
		var j JSONB
		require.NoError(t, j.Scan(buf))

		// Mutate the original buffer.
		buf[2] = 'X'

		// JSONB must still hold the original value.
		assert.Equal(t, `{"k":1}`, j.String())
	})

	t.Run("corrupt binary bytes scan to nil without error", func(t *testing.T) {
		// Simulate the corrupt bytes observed in the wild: not valid JSON,
		// not a 0x01-prefixed JSONB.
		corrupt := []byte{0x06, 0x00, 0x00, 0x04, 0xa0, 0x00, 0x08, 0xff}

		var j JSONB
		require.NoError(t, j.Scan(corrupt), "Scan must not error on invalid JSON")
		assert.Nil(t, j, "corrupt bytes must produce a nil JSONB")

		// MarshalJSON of nil must be "null", never an error.
		out, err := j.MarshalJSON()
		require.NoError(t, err)
		assert.Equal(t, "null", string(out))
	})

	t.Run("Value returns string not []byte", func(t *testing.T) {
		var j JSONB
		require.NoError(t, j.Scan(`{"x":1}`))

		v, err := j.Value()
		require.NoError(t, err)
		_, isString := v.(string)
		assert.True(t, isString, "Value() must return a string so pq uses text protocol")
	})
}

// TestConstantValues checks the actual string values of every constant.
// This acts as a change-detector: if a constant value is accidentally renamed
// or changed, this test will catch it.
func TestConstantValues(t *testing.T) {
	assert.Equal(t, "up", HostStatusUp)
	assert.Equal(t, "down", HostStatusDown)
	assert.Equal(t, "unknown", HostStatusUnknown)
	assert.Equal(t, "open", PortStateOpen)
	assert.Equal(t, "closed", PortStateClosed)
	assert.Equal(t, "filtered", PortStateFiltered)
	assert.Equal(t, "unknown", PortStateUnknown)
	assert.Equal(t, "connect", ScanTypeConnect)
	assert.Equal(t, "syn", ScanTypeSYN)
	assert.Equal(t, "ack", ScanTypeACK)
	assert.Equal(t, "udp", ScanTypeUDP)
	assert.Equal(t, "aggressive", ScanTypeAggressive)
	assert.Equal(t, "comprehensive", ScanTypeComprehensive)
	assert.Equal(t, "tcp", ProtocolTCP)
	assert.Equal(t, "udp", ProtocolUDP)
	assert.Equal(t, "pending", ScanJobStatusPending)
	assert.Equal(t, "running", ScanJobStatusRunning)
	assert.Equal(t, "completed", ScanJobStatusCompleted)
	assert.Equal(t, "failed", ScanJobStatusFailed)
	assert.Equal(t, "discovered", HostEventDiscovered)
	assert.Equal(t, "status_change", HostEventStatusChange)
	assert.Equal(t, "ports_changed", HostEventPortsChanged)
	assert.Equal(t, "service_found", HostEventServiceFound)
}

// TestConstantUniqueness verifies that constants within each group are distinct.
func TestConstantUniqueness(t *testing.T) {
	t.Run("host statuses are unique", func(t *testing.T) {
		assertUnique(t, []string{HostStatusUp, HostStatusDown, HostStatusUnknown})
	})
	t.Run("port states are unique", func(t *testing.T) {
		assertUnique(t, []string{PortStateOpen, PortStateClosed, PortStateFiltered, PortStateUnknown})
	})
	t.Run("scan types are unique", func(t *testing.T) {
		assertUnique(t, []string{
			ScanTypeConnect, ScanTypeSYN, ScanTypeACK,
			ScanTypeUDP, ScanTypeAggressive, ScanTypeComprehensive,
		})
	})
	t.Run("protocols are unique", func(t *testing.T) {
		assertUnique(t, []string{ProtocolTCP, ProtocolUDP})
	})
	t.Run("scan job statuses are unique", func(t *testing.T) {
		assertUnique(t, []string{
			ScanJobStatusPending, ScanJobStatusRunning,
			ScanJobStatusCompleted, ScanJobStatusFailed,
		})
	})
	t.Run("host history events are unique", func(t *testing.T) {
		assertUnique(t, []string{
			HostEventDiscovered, HostEventStatusChange,
			HostEventPortsChanged, HostEventServiceFound,
		})
	})
}

func assertUnique(t *testing.T, values []string) {
	t.Helper()
	seen := make(map[string]bool)
	for _, v := range values {
		assert.False(t, seen[v], "duplicate value: %q", v)
		seen[v] = true
	}
}

// Compile-time interface satisfaction checks.
var (
	_ driver.Valuer = (*NetworkAddr)(nil)
	_ driver.Valuer = (*IPAddr)(nil)
	_ driver.Valuer = (*MACAddr)(nil)
	_ driver.Valuer = (*JSONB)(nil)

	// NetworkAddr must satisfy both JSON interfaces.
	_ json.Marshaler   = NetworkAddr{}
	_ json.Unmarshaler = (*NetworkAddr)(nil)
)

// TestNetworkAddrJSON tests MarshalJSON and UnmarshalJSON for NetworkAddr.
func TestNetworkAddrJSON(t *testing.T) {
	t.Run("marshal_valid_cidr", func(t *testing.T) {
		// Build a NetworkAddr from a known CIDR.
		var addr NetworkAddr
		require.NoError(t, addr.Scan("192.168.1.0/24"))

		data, err := addr.MarshalJSON()
		require.NoError(t, err)
		// The result must be a JSON-quoted CIDR string.
		assert.Equal(t, `"192.168.1.0/24"`, string(data))
	})

	t.Run("marshal_zero_value_returns_nil", func(t *testing.T) {
		var addr NetworkAddr // zero value — IP is nil/empty

		data, err := addr.MarshalJSON()
		assert.NoError(t, err)
		assert.Nil(t, data, "MarshalJSON of zero NetworkAddr should return nil, nil")
	})

	t.Run("unmarshal_valid_cidr", func(t *testing.T) {
		var addr NetworkAddr
		err := addr.UnmarshalJSON([]byte(`"10.0.0.0/8"`))
		require.NoError(t, err)
		assert.Equal(t, "10.0.0.0/8", addr.String())
	})

	t.Run("unmarshal_invalid_json_not_a_string", func(t *testing.T) {
		var addr NetworkAddr
		err := addr.UnmarshalJSON([]byte(`123`))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected a string")
	})

	t.Run("unmarshal_non_cidr_string", func(t *testing.T) {
		var addr NetworkAddr
		err := addr.UnmarshalJSON([]byte(`"not-a-cidr"`))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to parse CIDR")
	})

	t.Run("json_round_trip_in_struct", func(t *testing.T) {
		type wrapper struct {
			Network NetworkAddr `json:"network"`
		}

		// Build a source struct with a known CIDR.
		var src wrapper
		require.NoError(t, src.Network.Scan("172.16.0.0/12"))

		// Marshal to JSON.
		raw, err := json.Marshal(src)
		require.NoError(t, err)

		// Unmarshal back into a fresh struct.
		var dst wrapper
		require.NoError(t, json.Unmarshal(raw, &dst))

		assert.Equal(t, src.Network.String(), dst.Network.String())
	})

	t.Run("unmarshal_ipv6_cidr", func(t *testing.T) {
		var addr NetworkAddr
		err := addr.UnmarshalJSON([]byte(`"2001:db8::/32"`))
		require.NoError(t, err)
		assert.Equal(t, "2001:db8::/32", addr.String())
	})
}

// Benchmark tests for performance-critical operations
func BenchmarkNetworkAddrScan(b *testing.B) {
	cidr := "192.168.1.0/24"
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		var addr NetworkAddr
		_ = addr.Scan(cidr)
	}
}

func BenchmarkIPAddrScan(b *testing.B) {
	ip := "192.168.1.100"
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		var addr IPAddr
		_ = addr.Scan(ip)
	}
}

func BenchmarkJSONBScan(b *testing.B) {
	jsonData := `{"key": "value", "number": 42, "array": [1,2,3]}`
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		var j JSONB
		_ = j.Scan(jsonData)
	}
}

func TestMACAddr_JSON(t *testing.T) {
	hw, err := net.ParseMAC("aa:bb:cc:dd:ee:ff")
	require.NoError(t, err)

	type row struct {
		MAC *MACAddr `json:"mac_address,omitempty"`
	}

	out, err := json.Marshal(row{MAC: &MACAddr{HardwareAddr: hw}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"mac_address":"aa:bb:cc:dd:ee:ff"}`, string(out))

	var back row
	require.NoError(t, json.Unmarshal(out, &back))
	require.NotNil(t, back.MAC)
	assert.Equal(t, hw, back.MAC.HardwareAddr)

	var bad row
	require.Error(t, json.Unmarshal([]byte(`{"mac_address":"not-a-mac"}`), &bad))

	empty := row{MAC: &MACAddr{HardwareAddr: hw}}
	require.NoError(t, json.Unmarshal([]byte(`{"mac_address":""}`), &empty))
	assert.Nil(t, empty.MAC.HardwareAddr)
}

func TestNormalizeDiscoveryMethod(t *testing.T) {
	for _, method := range DiscoveryMethods {
		got, ok := NormalizeDiscoveryMethod(method)
		assert.True(t, ok, method)
		assert.Equal(t, method, got)
	}

	got, ok := NormalizeDiscoveryMethod("tcp_connect")
	assert.True(t, ok)
	assert.Equal(t, DiscoveryMethodTCP, got, "tcp_connect is an alias for tcp")

	for _, bad := range []string{"", "udp", "TCP", "syn"} {
		_, ok := NormalizeDiscoveryMethod(bad)
		assert.False(t, ok, bad)
	}
}
