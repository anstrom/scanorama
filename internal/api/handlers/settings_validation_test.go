package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func putSetting(t *testing.T, h *SettingsHandler, key, value string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]string{"key": key, "value": value})
	require.NoError(t, err)
	rr := httptest.NewRecorder()
	h.UpdateSettings(rr, httptest.NewRequest(http.MethodPut, "/admin/settings", bytes.NewReader(body)))
	return rr
}

func TestSettingsHandler_UpdateSettings_RejectsOutOfRange(t *testing.T) {
	tests := []struct{ key, value, message string }{
		{"discovery.auto_scan_max_hosts", "-1", "must be a whole number of at least 0"},
		{"retention.auto_purge_days", "-1", "must be a whole number of at least 0"},
		{"retention.max_scan_history", `"ten"`, "must be a whole number of at least 0"},
		{"smartscan.full_tcp_cooldown_days", "null", "must be a whole number from 0 to 3650"},
		{"smartscan.full_tcp_cooldown_days", "2.5", "must be a whole number from 0 to 3650"},
		{"smartscan.full_tcp_cooldown_days", "-1", "must be a whole number from 0 to 3650"},
		{"smartscan.full_tcp_cooldown_days", "3651", "must be a whole number from 0 to 3650"},
		{"smartscan.full_tcp_max_ms_per_port", "-1", "must be a whole number of at least 0"},
		{"smartscan.full_tcp_min_sample_ports", "-1", "must be a whole number from 0 to 1024"},
		{"smartscan.full_tcp_min_sample_ports", "1025", "must be a whole number from 0 to 1024"},
		{"smartscan.top_ports_limit", "-1", "must be a whole number of at least 0"},
		{"smartscan.auto_full_tcp", "null", "must be true or false"},
		{"discovery.auto_scan_new_hosts", "1", "must be true or false"},
		{"discovery.auto_enrich_new_hosts", `""`, "must be true or false"},
		{"identity.rank_order", "[]", "must be a non-empty list of"},
		{"identity.rank_order", `["guess"]`, "must be a non-empty list of"},
		{"identity.rank_order", `["custom","ptr"]`, "must be a non-empty list of"},
		{"identity.rank_order", `"ptr"`, "must be a non-empty list of"},
		{"identity.rank_order", `["ptr","cert","ptr"]`, "must list ptr only once"},
		{"smartscan.os_detection.ports", `""`, "must be a non-empty port list"},
		{"smartscan.identity_enrichment.ports", `",,"`, "must be a non-empty port list"},
		{"smartscan.refresh.ports", `"70000"`, "must be a non-empty port list"},
		{"smartscan.refresh.ports", "80", "must be a non-empty port list"},
		{"smartscan.refresh.ports", `"22,,80"`,
			`must be a non-empty port list such as "22,80,1000-2000": port list entry 2 is empty`},
	}
	for _, tt := range tests {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			// No expectations: a rejected value never reaches the database.
			h, mock := newSettingsHandlerWithMock(t)

			rr := putSetting(t, h, tt.key, tt.value)

			assert.Equal(t, http.StatusBadRequest, rr.Code)
			var resp map[string]any
			require.NoError(t, json.NewDecoder(rr.Body).Decode(&resp))
			assert.Contains(t, resp["message"], tt.key+" "+tt.message)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSettingsHandler_UpdateSettings_AcceptsBounds(t *testing.T) {
	tests := []struct{ key, value string }{
		{"smartscan.full_tcp_cooldown_days", "0"},
		{"smartscan.full_tcp_cooldown_days", "3650"},
		{"retention.auto_purge_days", "0"},
		{"identity.rank_order", `["cert","mdns","snmp","dns_zone","ptr"]`},
		{"identity.rank_order", `["ptr","snmp"]`},
		{"smartscan.refresh.ports", `"T:80,U:53,1024-9999"`},
		{"smartscan.refresh.ports", `"22,80,"`},
	}
	for _, tt := range tests {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			h, mock := newSettingsHandlerWithMock(t)
			mock.ExpectExec("UPDATE settings").WithArgs(tt.key, tt.value).
				WillReturnResult(sqlmock.NewResult(0, 1))

			rr := putSetting(t, h, tt.key, tt.value)

			assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSettingsHandler_UpdateSettings_RemovedKeys(t *testing.T) {
	for _, key := range []string{
		"scan.default_timing", "scan.max_concurrent", "discovery.ping_timeout_ms", "discovery.methods",
		"notifications.scan_complete", "notifications.host_down", "notifications.new_host",
	} {
		t.Run(key, func(t *testing.T) {
			h, mock := newSettingsHandlerWithMock(t)
			// null would fail each former validation rule before reaching the database.
			mock.ExpectExec("UPDATE settings").WithArgs(key, "null").WillReturnResult(sqlmock.NewResult(0, 0))
			rr := putSetting(t, h, key, "null")
			assert.Equal(t, http.StatusNotFound, rr.Code)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
