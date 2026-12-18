package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
)

func createTestScheduleHandler(t *testing.T) *ScheduleHandler {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	registry := metrics.NewRegistry()

	return NewScheduleHandler(nilScheduleServicer{}, logger, registry)
}

func TestNewScheduleHandler(t *testing.T) {
	t.Run("initializes with dependencies", func(t *testing.T) {
		logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
		registry := metrics.NewRegistry()

		handler := NewScheduleHandler(nilScheduleServicer{}, logger, registry)

		assert.NotNil(t, handler)
		assert.NotNil(t, handler.logger)
		assert.Equal(t, registry, handler.metrics)
	})
}

func TestScheduleHandler_validateBasicScheduleFields(t *testing.T) {
	handler := createTestScheduleHandler(t)

	tests := []struct {
		name        string
		request     *ScheduleRequest
		expectError bool
		errorMsg    string
	}{
		{
			name: "valid basic fields",
			request: &ScheduleRequest{
				Name:        "test-schedule",
				Description: "test description",
			},
			expectError: false,
		},
		{
			name: "empty name",
			request: &ScheduleRequest{
				Name:        "",
				Description: "test description",
			},
			expectError: true,
			errorMsg:    "schedule name is required",
		},
		{
			name: "name too long",
			request: &ScheduleRequest{
				Name:        string(make([]byte, maxScheduleNameLength+1)),
				Description: "test description",
			},
			expectError: true,
			errorMsg:    "schedule name too long",
		},
		{
			name: "description too long",
			request: &ScheduleRequest{
				Name:        "test-schedule",
				Description: string(make([]byte, maxScheduleDescLength+1)),
			},
			expectError: true,
			errorMsg:    "description too long",
		},
		{
			name: "maximum valid length fields",
			request: &ScheduleRequest{
				Name:        string(make([]byte, maxScheduleNameLength)),
				Description: string(make([]byte, maxScheduleDescLength)),
			},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.validateBasicScheduleFields(tt.request)

			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestScheduleHandler_validateScheduleCron(t *testing.T) {
	tests := []struct {
		name        string
		cronExpr    string
		expectError bool
		errorMsg    string
	}{
		{
			name:        "valid cron expression - every hour",
			cronExpr:    "0 * * * *",
			expectError: false,
		},
		{
			name:        "valid cron expression - every 6 hours",
			cronExpr:    "0 */6 * * *",
			expectError: false,
		},
		{
			name:        "valid cron expression - daily at midnight",
			cronExpr:    "0 0 * * *",
			expectError: false,
		},
		{
			name:        "valid cron expression - every minute",
			cronExpr:    "* * * * *",
			expectError: false,
		},
		{
			name:        "valid cron expression - weekdays at 9am",
			cronExpr:    "0 9 * * 1-5",
			expectError: false,
		},
		{
			name:        "empty cron expression",
			cronExpr:    "",
			expectError: true,
			errorMsg:    "cron expression is required",
		},
		{
			name:        "invalid cron expression - too few fields",
			cronExpr:    "0 * *",
			expectError: true,
			errorMsg:    "invalid cron expression",
		},
		{
			name:        "invalid cron expression - invalid character",
			cronExpr:    "0 * * * x",
			expectError: true,
			errorMsg:    "invalid cron expression",
		},
		{
			name:        "invalid cron expression - out of range",
			cronExpr:    "0 25 * * *",
			expectError: true,
			errorMsg:    "invalid cron expression",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := services.ValidateCronExpression(tt.cronExpr)

			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestScheduleHandler_validateScheduleType(t *testing.T) {
	handler := createTestScheduleHandler(t)

	tests := []struct {
		name         string
		scheduleType string
		expectError  bool
		errorMsg     string
	}{
		{
			name:         "valid type - scan",
			scheduleType: "scan",
			expectError:  false,
		},
		{
			name:         "valid type - discovery",
			scheduleType: "discovery",
			expectError:  false,
		},
		{
			name:         "invalid type - empty",
			scheduleType: "",
			expectError:  true,
			errorMsg:     "invalid schedule type",
		},
		{
			name:         "invalid type - unknown",
			scheduleType: "unknown",
			expectError:  true,
			errorMsg:     "invalid schedule type",
		},
		{
			name:         "invalid type - wrong case",
			scheduleType: "Scan",
			expectError:  true,
			errorMsg:     "invalid schedule type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.validateScheduleType(tt.scheduleType)

			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestScheduleHandler_validateScheduleOptions(t *testing.T) {
	handler := createTestScheduleHandler(t)

	tests := []struct {
		name        string
		request     *ScheduleRequest
		expectError bool
		errorMsg    string
	}{
		{
			name: "valid options",
			request: &ScheduleRequest{
				NetworkID:    uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				MaxRunTime:   30 * time.Minute,
				MaxRetries:   3,
				RetryDelay:   5 * time.Minute,
				NotifyEmails: []string{"test@example.com"},
			},
			expectError: false,
		},
		{
			name: "nil network ID",
			request: &ScheduleRequest{
				NetworkID: uuid.Nil,
			},
			expectError: true,
			errorMsg:    "network_id is required",
		},
		{
			name: "zero-value network ID",
			request: &ScheduleRequest{
				NetworkID: uuid.Nil,
			},
			expectError: true,
			errorMsg:    "network_id is required",
		},
		{
			name: "negative max run time",
			request: &ScheduleRequest{
				NetworkID:  uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				MaxRunTime: -1 * time.Second,
			},
			expectError: true,
			errorMsg:    "max run time cannot be negative",
		},
		{
			name: "max run time too long",
			request: &ScheduleRequest{
				NetworkID:  uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				MaxRunTime: 25 * time.Hour,
			},
			expectError: true,
			errorMsg:    "max run time too long",
		},
		{
			name: "negative max retries",
			request: &ScheduleRequest{
				NetworkID:  uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				MaxRetries: -1,
			},
			expectError: true,
			errorMsg:    "max retries cannot be negative",
		},
		{
			name: "max retries too high",
			request: &ScheduleRequest{
				NetworkID:  uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				MaxRetries: maxScheduleRetries + 1,
			},
			expectError: true,
			errorMsg:    "max retries too high",
		},
		{
			name: "negative retry delay",
			request: &ScheduleRequest{
				NetworkID:  uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				RetryDelay: -1 * time.Second,
			},
			expectError: true,
			errorMsg:    "retry delay cannot be negative",
		},
		{
			name: "retry delay too long",
			request: &ScheduleRequest{
				NetworkID:  uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				RetryDelay: 2 * time.Hour,
			},
			expectError: true,
			errorMsg:    "retry delay too long",
		},
		{
			name: "empty notification email",
			request: &ScheduleRequest{
				NetworkID:    uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				NotifyEmails: []string{""},
			},
			expectError: true,
			errorMsg:    "notification email 1 is empty",
		},
		{
			name: "notification email too long",
			request: &ScheduleRequest{
				NetworkID:    uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				NotifyEmails: []string{string(make([]byte, maxScheduleNameLength+1)) + "@example.com"},
			},
			expectError: true,
			errorMsg:    "notification email 1 too long",
		},
		{
			name: "invalid email format - no @",
			request: &ScheduleRequest{
				NetworkID:    uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				NotifyEmails: []string{"invalid.email.com"},
			},
			expectError: true,
			errorMsg:    "invalid format",
		},
		{
			name: "invalid email format - no dot",
			request: &ScheduleRequest{
				NetworkID:    uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				NotifyEmails: []string{"invalid@email"},
			},
			expectError: true,
			errorMsg:    "invalid format",
		},
		{
			name: "multiple valid emails",
			request: &ScheduleRequest{
				NetworkID:    uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				NotifyEmails: []string{"user1@example.com", "user2@example.org"},
			},
			expectError: false,
		},
		{
			name: "second email invalid",
			request: &ScheduleRequest{
				NetworkID:    uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				NotifyEmails: []string{"valid@example.com", "invalid"},
			},
			expectError: true,
			errorMsg:    "notification email 2 has invalid format",
		},
		{
			name: "boundary values - max allowed",
			request: &ScheduleRequest{
				NetworkID:  uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				MaxRunTime: 24 * time.Hour,
				MaxRetries: maxScheduleRetries,
				RetryDelay: time.Hour,
			},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.validateScheduleOptions(tt.request)

			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestScheduleHandler_validateScheduleTags(t *testing.T) {
	handler := createTestScheduleHandler(t)

	tests := []struct {
		name        string
		tags        []string
		expectError bool
		errorMsg    string
	}{
		{
			name:        "valid tags",
			tags:        []string{"production", "critical"},
			expectError: false,
		},
		{
			name:        "empty tag list",
			tags:        []string{},
			expectError: false,
		},
		{
			name:        "nil tag list",
			tags:        nil,
			expectError: false,
		},
		{
			name:        "single valid tag",
			tags:        []string{"production"},
			expectError: false,
		},
		{
			name:        "empty tag in list",
			tags:        []string{"production", ""},
			expectError: true,
			errorMsg:    "tag 2 is empty",
		},
		{
			name:        "tag too long",
			tags:        []string{string(make([]byte, maxScheduleTagLength+1))},
			expectError: true,
			errorMsg:    "tag 1 too long",
		},
		{
			name:        "second tag too long",
			tags:        []string{"valid", string(make([]byte, maxScheduleTagLength+1))},
			expectError: true,
			errorMsg:    "tag 2 too long",
		},
		{
			name:        "maximum valid tag length",
			tags:        []string{string(make([]byte, maxScheduleTagLength))},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.validateScheduleTags(tt.tags)

			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestScheduleHandler_validateCronExpression(t *testing.T) {
	tests := []struct {
		name        string
		cronExpr    string
		expectError bool
	}{
		{
			name:        "valid - every minute",
			cronExpr:    "* * * * *",
			expectError: false,
		},
		{
			name:        "valid - hourly",
			cronExpr:    "0 * * * *",
			expectError: false,
		},
		{
			name:        "valid - daily",
			cronExpr:    "0 0 * * *",
			expectError: false,
		},
		{
			name:        "valid - weekly",
			cronExpr:    "0 0 * * 0",
			expectError: false,
		},
		{
			name:        "valid - complex expression",
			cronExpr:    "15,45 9-17 * * 1-5",
			expectError: false,
		},
		{
			name:        "empty expression",
			cronExpr:    "",
			expectError: true,
		},
		{
			name:        "whitespace only",
			cronExpr:    "   ",
			expectError: true,
		},
		{
			name:        "too few fields",
			cronExpr:    "* * *",
			expectError: true,
		},
		{
			name:        "invalid field value",
			cronExpr:    "60 * * * *",
			expectError: true,
		},
		{
			name:        "invalid character",
			cronExpr:    "* * * * x",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := services.ValidateCronExpression(tt.cronExpr)

			if tt.expectError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestScheduleHandler_validateScheduleRequest(t *testing.T) {
	handler := createTestScheduleHandler(t)

	tests := []struct {
		name        string
		request     *ScheduleRequest
		expectError bool
		errorMsg    string
	}{
		{
			name: "valid complete request",
			request: &ScheduleRequest{
				Name:         "test-schedule",
				Description:  "test description",
				CronExpr:     "0 * * * *",
				Type:         "scan",
				NetworkID:    uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				Enabled:      true,
				MaxRunTime:   30 * time.Minute,
				RetryOnError: true,
				MaxRetries:   3,
				RetryDelay:   5 * time.Minute,
				Options:      map[string]string{"opt1": "val1"},
				Tags:         []string{"production"},
				NotifyOnFail: true,
				NotifyEmails: []string{"admin@example.com"},
			},
			expectError: false,
		},
		{
			name: "minimal valid request",
			request: &ScheduleRequest{
				Name:      "test",
				CronExpr:  "* * * * *",
				Type:      "discovery",
				NetworkID: uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
			},
			expectError: false,
		},
		{
			name: "fails on invalid name",
			request: &ScheduleRequest{
				Name:      "",
				CronExpr:  "* * * * *",
				Type:      "scan",
				NetworkID: uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
			},
			expectError: true,
			errorMsg:    "schedule name is required",
		},
		{
			name: "fails on invalid cron",
			request: &ScheduleRequest{
				Name:      "test",
				CronExpr:  "invalid",
				Type:      "scan",
				NetworkID: uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
			},
			expectError: true,
			errorMsg:    "invalid cron expression",
		},
		{
			name: "fails on invalid type",
			request: &ScheduleRequest{
				Name:      "test",
				CronExpr:  "* * * * *",
				Type:      "invalid",
				NetworkID: uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
			},
			expectError: true,
			errorMsg:    "invalid schedule type",
		},
		{
			name: "fails on nil network ID",
			request: &ScheduleRequest{
				Name:      "test",
				CronExpr:  "* * * * *",
				Type:      "scan",
				NetworkID: uuid.Nil,
			},
			expectError: true,
			errorMsg:    "network_id is required",
		},
		{
			name: "fails on invalid tags",
			request: &ScheduleRequest{
				Name:      "test",
				CronExpr:  "* * * * *",
				Type:      "scan",
				NetworkID: uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
				Tags:      []string{""},
			},
			expectError: true,
			errorMsg:    "tag 1 is empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.validateScheduleRequest(tt.request)

			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestScheduleHandler_getScheduleFilters(t *testing.T) {
	handler := createTestScheduleHandler(t)

	tests := []struct {
		name            string
		queryParams     map[string]string
		expectedType    string
		expectedEnabled *bool
	}{
		{
			name:            "no filters",
			queryParams:     map[string]string{},
			expectedType:    "",
			expectedEnabled: nil,
		},
		{
			name:            "type filter only",
			queryParams:     map[string]string{"type": "scan"},
			expectedType:    "scan",
			expectedEnabled: nil,
		},
		{
			name:            "enabled filter true",
			queryParams:     map[string]string{"enabled": "true"},
			expectedType:    "",
			expectedEnabled: boolPtr(true),
		},
		{
			name:            "enabled filter false",
			queryParams:     map[string]string{"enabled": "false"},
			expectedType:    "",
			expectedEnabled: boolPtr(false),
		},
		{
			name:            "both filters",
			queryParams:     map[string]string{"type": "discovery", "enabled": "true"},
			expectedType:    "discovery",
			expectedEnabled: boolPtr(true),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules", nil)
			q := req.URL.Query()
			for k, v := range tt.queryParams {
				q.Set(k, v)
			}
			req.URL.RawQuery = q.Encode()

			filters := handler.getScheduleFilters(req)

			assert.Equal(t, tt.expectedType, filters.JobType)
			assert.Equal(t, tt.expectedEnabled, filters.Enabled)
		})
	}
}

func TestGetScheduleFilters_SortParams(t *testing.T) {
	handler := createTestScheduleHandler(t)

	t.Run("extracts sort_by and sort_order", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/?sort_by=name&sort_order=asc", nil)
		f := handler.getScheduleFilters(req)
		assert.Equal(t, "name", f.SortBy)
		assert.Equal(t, "asc", f.SortOrder)
	})

	t.Run("empty when params absent", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		f := handler.getScheduleFilters(req)
		assert.Empty(t, f.SortBy)
		assert.Empty(t, f.SortOrder)
	})

	t.Run("sort_by=enabled sort_order=desc", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/?sort_by=enabled&sort_order=desc", nil)
		f := handler.getScheduleFilters(req)
		assert.Equal(t, "enabled", f.SortBy)
		assert.Equal(t, "desc", f.SortOrder)
	})

	t.Run("sort_by only, no sort_order", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/?sort_by=created_at", nil)
		f := handler.getScheduleFilters(req)
		assert.Equal(t, "created_at", f.SortBy)
		assert.Empty(t, f.SortOrder)
	})
}

func TestScheduleHandler_requestToDBSchedule(t *testing.T) {
	handler := createTestScheduleHandler(t)

	req := &ScheduleRequest{
		Name:         "test-schedule",
		Description:  "test description",
		CronExpr:     "0 * * * *",
		Type:         "scan",
		NetworkID:    uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
		Enabled:      true,
		MaxRunTime:   30 * time.Minute,
		RetryOnError: true,
		MaxRetries:   3,
		RetryDelay:   5 * time.Minute,
		Options:      map[string]string{"key": "value"},
		Tags:         []string{"tag1", "tag2"},
		NotifyOnFail: true,
		NotifyEmails: []string{"admin@example.com"},
	}

	result := handler.requestToCreateSchedule(req)

	// Top-level fields
	assert.Equal(t, req.Name, result.Name)
	assert.Equal(t, req.CronExpr, result.CronExpression)
	assert.Equal(t, req.Type, result.JobType)
	assert.Equal(t, req.Enabled, result.Enabled)

	// Extra request fields are nested inside JobConfig
	jobConfig := result.JobConfig
	require.NotNil(t, jobConfig, "JobConfig should not be nil")

	assert.Equal(t, "550e8400-e29b-41d4-a716-446655440000", jobConfig["network_id"])
	assert.Equal(t, req.MaxRunTime.String(), jobConfig["max_run_time"])
	assert.Equal(t, req.RetryOnError, jobConfig["retry_on_error"])
	assert.Equal(t, req.MaxRetries, jobConfig["max_retries"])
	assert.Equal(t, req.RetryDelay.String(), jobConfig["retry_delay"])
	assert.Equal(t, req.Options, jobConfig["options"])
	assert.Equal(t, req.Tags, jobConfig["tags"])
	assert.Equal(t, req.NotifyOnFail, jobConfig["notify_on_fail"])
	assert.Equal(t, req.NotifyEmails, jobConfig["notify_emails"])
}

func TestScheduleHandler_scheduleToResponse(t *testing.T) {
	handler := createTestScheduleHandler(t)

	now := time.Now().UTC()
	lastRun := now.Add(-1 * time.Hour)
	nextRun := now.Add(1 * time.Hour)
	scheduleID := uuid.New()

	schedule := &db.Schedule{
		ID:             scheduleID,
		Name:           "test-schedule",
		Description:    "test description",
		CronExpression: "0 * * * *",
		JobType:        "scan",
		JobConfig: map[string]interface{}{
			"network_id":     "550e8400-e29b-41d4-a716-446655440000",
			"retry_on_error": true,
			"max_retries":    float64(3),
			"notify_on_fail": true,
			"notify_emails":  []interface{}{"admin@example.com"},
			"tags":           []interface{}{"tag1", "tag2"},
			"options":        map[string]interface{}{"key": "value"},
		},
		Enabled:   true,
		CreatedAt: now,
		UpdatedAt: now,
		LastRun:   &lastRun,
		NextRun:   &nextRun,
	}

	result := handler.scheduleToResponse(schedule)

	assert.Equal(t, scheduleID, result.ID)
	assert.Equal(t, "test-schedule", result.Name)
	assert.Equal(t, "test description", result.Description)
	assert.Equal(t, "0 * * * *", result.CronExpr)
	assert.Equal(t, "scan", result.Type)
	assert.Equal(t, true, result.Enabled)
	assert.Equal(t, "active", result.Status)
	assert.Equal(t, &lastRun, result.LastRun)
	assert.Equal(t, &nextRun, result.NextRun)
	assert.Equal(t, now, result.CreatedAt)
	assert.Equal(t, now, result.UpdatedAt)

	// Fields extracted from JobConfig
	assert.Equal(t, "550e8400-e29b-41d4-a716-446655440000", result.NetworkID)
	assert.Equal(t, true, result.RetryOnError)
	assert.Equal(t, 3, result.MaxRetries)
	assert.Equal(t, true, result.NotifyOnFail)
	assert.Equal(t, []string{"admin@example.com"}, result.NotifyEmails)
	assert.Equal(t, []string{"tag1", "tag2"}, result.Tags)
	assert.Equal(t, map[string]string{"key": "value"}, result.Options)
}

func TestScheduleHandler_scheduleToResponse_DisabledStatus(t *testing.T) {
	handler := createTestScheduleHandler(t)

	schedule := &db.Schedule{
		ID:             uuid.New(),
		Name:           "disabled-schedule",
		CronExpression: "0 0 * * *",
		JobType:        "discovery",
		Enabled:        false,
		CreatedAt:      time.Now().UTC(),
	}

	result := handler.scheduleToResponse(schedule)
	assert.Equal(t, "disabled", result.Status)
}

func TestScheduleHandler_scheduleToResponse_PendingStatus(t *testing.T) {
	handler := createTestScheduleHandler(t)

	schedule := &db.Schedule{
		ID:             uuid.New(),
		Name:           "pending-schedule",
		CronExpression: "0 0 * * *",
		JobType:        "scan",
		Enabled:        true,
		CreatedAt:      time.Now().UTC(),
	}

	result := handler.scheduleToResponse(schedule)
	assert.Equal(t, "pending", result.Status)
}

func TestScheduleHandler_scheduleToResponse_NilJobConfig(t *testing.T) {
	handler := createTestScheduleHandler(t)

	schedule := &db.Schedule{
		ID:             uuid.New(),
		Name:           "bare-schedule",
		CronExpression: "0 0 * * *",
		JobType:        "scan",
		Enabled:        true,
		CreatedAt:      time.Now().UTC(),
	}

	result := handler.scheduleToResponse(schedule)

	assert.Equal(t, "bare-schedule", result.Name)
	assert.Empty(t, result.NetworkID)
	assert.False(t, result.RetryOnError)
	assert.Equal(t, 0, result.MaxRetries)
	assert.Nil(t, result.Tags)
	assert.Nil(t, result.Options)
}

func TestScheduleHandler_validateSmartScanScheduleRequest(t *testing.T) {
	handler := createTestScheduleHandler(t)

	tests := []struct {
		name        string
		req         SmartScanScheduleRequest
		expectError bool
		errorMsg    string
	}{
		{
			name:        "valid minimal request",
			req:         SmartScanScheduleRequest{Name: "weekly", CronExpr: "0 2 * * 0"},
			expectError: false,
		},
		{
			name: "valid full request",
			req: SmartScanScheduleRequest{
				Name:              "daily smart scan",
				CronExpr:          "0 3 * * *",
				Enabled:           true,
				ScoreThreshold:    75,
				MaxStalenessHours: 24,
				NetworkCIDR:       "10.0.0.0/8",
				Limit:             50,
			},
			expectError: false,
		},
		{
			name:        "missing name",
			req:         SmartScanScheduleRequest{CronExpr: "0 * * * *"},
			expectError: true,
			errorMsg:    "schedule name is required",
		},
		{
			name: "name too long",
			req: SmartScanScheduleRequest{
				Name:     string(make([]byte, maxScheduleNameLength+1)),
				CronExpr: "0 * * * *",
			},
			expectError: true,
			errorMsg:    "schedule name too long",
		},
		{
			name:        "invalid cron expression",
			req:         SmartScanScheduleRequest{Name: "test", CronExpr: "not-a-cron"},
			expectError: true,
			errorMsg:    "invalid cron expression",
		},
		{
			name:        "score threshold below zero",
			req:         SmartScanScheduleRequest{Name: "test", CronExpr: "0 * * * *", ScoreThreshold: -1},
			expectError: true,
			errorMsg:    "score_threshold must be between 0 and 100",
		},
		{
			name:        "score threshold above 100",
			req:         SmartScanScheduleRequest{Name: "test", CronExpr: "0 * * * *", ScoreThreshold: 101},
			expectError: true,
			errorMsg:    "score_threshold must be between 0 and 100",
		},
		{
			name:        "negative max staleness hours",
			req:         SmartScanScheduleRequest{Name: "test", CronExpr: "0 * * * *", MaxStalenessHours: -1},
			expectError: true,
			errorMsg:    "max_staleness_hours cannot be negative",
		},
		{
			name:        "negative limit",
			req:         SmartScanScheduleRequest{Name: "test", CronExpr: "0 * * * *", Limit: -1},
			expectError: true,
			errorMsg:    "limit cannot be negative",
		},
		{
			name: "limit above the batch maximum",
			req: SmartScanScheduleRequest{
				Name: "test", CronExpr: "0 * * * *", Limit: services.MaxBatchLimit + 1,
			},
			expectError: true,
			errorMsg:    "limit too high (max 500)",
		},
		{
			name:        "limit at the batch maximum",
			req:         SmartScanScheduleRequest{Name: "test", CronExpr: "0 * * * *", Limit: services.MaxBatchLimit},
			expectError: false,
		},
		{
			name:        "score threshold boundary 0",
			req:         SmartScanScheduleRequest{Name: "test", CronExpr: "0 * * * *", ScoreThreshold: 0},
			expectError: false,
		},
		{
			name:        "score threshold boundary 100",
			req:         SmartScanScheduleRequest{Name: "test", CronExpr: "0 * * * *", ScoreThreshold: 100},
			expectError: false,
		},
		{
			name:        "invalid network cidr",
			req:         SmartScanScheduleRequest{Name: "test", CronExpr: "0 * * * *", NetworkCIDR: "not-a-cidr"},
			expectError: true,
			errorMsg:    "network_cidr is not a valid CIDR",
		},
		{
			name:        "valid network cidr",
			req:         SmartScanScheduleRequest{Name: "test", CronExpr: "0 * * * *", NetworkCIDR: "192.168.0.0/24"},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.validateSmartScanScheduleRequest(&tt.req)
			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestScheduleHandler_CreateSmartScanSchedule(t *testing.T) {
	now := time.Now().UTC()
	scheduleID := uuid.New()
	createdSchedule := &db.Schedule{
		ID:             scheduleID,
		Name:           "weekly smart scan",
		CronExpression: "0 2 * * 0",
		JobType:        db.ScheduledJobTypeSmartScan,
		JobConfig: map[string]interface{}{
			"score_threshold":     float64(75),
			"max_staleness_hours": float64(168),
			"network_cidr":        "10.0.0.0/8",
			"limit":               float64(50),
		},
		Enabled:   true,
		CreatedAt: now,
		UpdatedAt: now,
	}

	t.Run("creates smart scan schedule successfully", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CreateSchedule(gomock.Any(), gomock.Any()).
			Return(createdSchedule, nil)

		body, _ := json.Marshal(SmartScanScheduleRequest{
			Name:              "weekly smart scan",
			CronExpr:          "0 2 * * 0",
			Enabled:           true,
			ScoreThreshold:    75,
			MaxStalenessHours: 168,
			NetworkCIDR:       "10.0.0.0/8",
			Limit:             50,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules/smart-scan", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		h.CreateSmartScanSchedule(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var resp ScheduleResponse
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		assert.Equal(t, scheduleID, resp.ID)
		assert.Equal(t, db.ScheduledJobTypeSmartScan, resp.Type)
	})

	t.Run("returns 400 on invalid json", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules/smart-scan",
			bytes.NewBufferString("{not-valid-json"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		h.CreateSmartScanSchedule(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 when limit is above the batch maximum", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		body, _ := json.Marshal(SmartScanScheduleRequest{
			Name: "big", CronExpr: "0 * * * *", Limit: services.MaxBatchLimit + 1,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules/smart-scan", bytes.NewReader(body))
		w := httptest.NewRecorder()

		h.CreateSmartScanSchedule(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Equal(t, "limit too high (max 500)", raw["message"])
	})

	t.Run("returns 400 when name is missing", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		body, _ := json.Marshal(SmartScanScheduleRequest{CronExpr: "0 * * * *"})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules/smart-scan", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		h.CreateSmartScanSchedule(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 500 when service fails", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CreateSchedule(gomock.Any(), gomock.Any()).
			Return(nil, fmt.Errorf("db error"))

		body, _ := json.Marshal(SmartScanScheduleRequest{Name: "test", CronExpr: "0 * * * *"})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules/smart-scan", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		h.CreateSmartScanSchedule(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("job_config contains smart scan fields", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		var captured db.CreateScheduleInput
		store.EXPECT().
			CreateSchedule(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, input db.CreateScheduleInput) (*db.Schedule, error) {
				captured = input
				return createdSchedule, nil
			})

		body, _ := json.Marshal(SmartScanScheduleRequest{
			Name:              "cidr scan",
			CronExpr:          "0 4 * * *",
			ScoreThreshold:    80,
			MaxStalenessHours: 48,
			NetworkCIDR:       "192.168.0.0/24",
			Limit:             20,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules/smart-scan", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		h.CreateSmartScanSchedule(w, req)

		require.Equal(t, http.StatusCreated, w.Code)
		assert.Equal(t, db.ScheduledJobTypeSmartScan, captured.JobType)
		assert.Equal(t, "cidr scan", captured.Name)
		assert.Equal(t, 80, captured.JobConfig["score_threshold"])
		assert.Equal(t, 48, captured.JobConfig["max_staleness_hours"])
		assert.Equal(t, "192.168.0.0/24", captured.JobConfig["network_cidr"])
		assert.Equal(t, 20, captured.JobConfig["limit"])
	})
}

func TestScheduleRequest_JSONMarshaling(t *testing.T) {
	req := &ScheduleRequest{
		Name:         "test-schedule",
		Description:  "test description",
		CronExpr:     "0 * * * *",
		Type:         "scan",
		NetworkID:    uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
		Enabled:      true,
		MaxRunTime:   30 * time.Minute,
		RetryOnError: true,
		MaxRetries:   3,
		RetryDelay:   5 * time.Minute,
		Options:      map[string]string{"key": "value"},
		Tags:         []string{"tag1"},
		NotifyOnFail: true,
		NotifyEmails: []string{"admin@example.com"},
	}

	data, err := json.Marshal(req)
	require.NoError(t, err)

	var decoded ScheduleRequest
	err = json.Unmarshal(data, &decoded)
	require.NoError(t, err)

	assert.Equal(t, req.Name, decoded.Name)
	assert.Equal(t, req.Description, decoded.Description)
	assert.Equal(t, req.CronExpr, decoded.CronExpr)
	assert.Equal(t, req.Type, decoded.Type)
	assert.Equal(t, req.NetworkID, decoded.NetworkID)
	assert.Equal(t, req.Enabled, decoded.Enabled)
	assert.Equal(t, req.MaxRunTime, decoded.MaxRunTime)
	assert.Equal(t, req.RetryOnError, decoded.RetryOnError)
	assert.Equal(t, req.MaxRetries, decoded.MaxRetries)
	assert.Equal(t, req.RetryDelay, decoded.RetryDelay)
	assert.Equal(t, req.NotifyOnFail, decoded.NotifyOnFail)
}

func previewRouter(t *testing.T) *mux.Router {
	t.Helper()
	h := createTestScheduleHandler(t)
	r := mux.NewRouter()
	// Registered in the order routes.go uses, ahead of /schedules/{id}.
	r.HandleFunc("/api/v1/schedules/preview", h.PreviewSchedule).Methods(http.MethodGet)
	r.HandleFunc("/api/v1/schedules/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}).Methods(http.MethodGet)
	return r
}

func TestPreviewSchedule(t *testing.T) {
	router := previewRouter(t)
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"", http.StatusBadRequest},
		{"invalid", http.StatusBadRequest},
		{"%40daily", http.StatusBadRequest},
		{"TZ=Europe", http.StatusBadRequest},
		{"CRON_TZ=", http.StatusBadRequest},
		{"TZ=+0+0+*+*+*", http.StatusBadRequest},
		{"0+0+30+2+*", http.StatusBadRequest},
		{"*+*+*+*+*", http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules/preview?cron_expr="+tc.query, nil)
		rec := httptest.NewRecorder()
		before := time.Now()
		router.ServeHTTP(rec, req)
		require.Equal(t, tc.want, rec.Code, tc.query)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		if tc.want != http.StatusOK {
			continue
		}
		var got map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		stamp, ok := got["next_run"].(string)
		require.True(t, ok)
		next, err := time.Parse(time.RFC3339, stamp)
		require.NoError(t, err)
		require.True(t, next.After(before))
		require.False(t, next.After(time.Now().Add(time.Minute)))

		runs, ok := got["next_runs"].([]any)
		require.True(t, ok)
		require.Len(t, runs, services.PreviewRunCount)
		assert.Equal(t, stamp, runs[0])
		assert.NotEmpty(t, got["timezone"])
	}
}

func TestPreviewScheduleTimezoneAndRuns(t *testing.T) {
	router := previewRouter(t)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/schedules/preview?cron_expr=TZ%3DAmerica/New_York+0+2+*+*+*", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var got map[string]any
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, "America/New_York", got["timezone"])
	runs := got["next_runs"].([]any)
	prev := time.Time{}
	for _, r := range runs {
		at, err := time.Parse(time.RFC3339, r.(string))
		require.NoError(t, err)
		assert.Equal(t, 2, at.Hour(), "wall-clock hour stays 02 in the scheduler's zone")
		assert.True(t, at.After(prev))
		prev = at
	}
}

func TestSchedulePreviewRouteNotShadowedByID(t *testing.T) {
	router := previewRouter(t)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/schedules/preview?cron_expr=0+2+*+*+*", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestScheduleResponseTimezoneKey(t *testing.T) {
	h := createTestScheduleHandler(t)
	for expr, want := range map[string]string{
		"TZ=Asia/Tokyo 0 2 * * *": "Asia/Tokyo",
		"0 2 * * *":               services.SchedulerTimezone(time.Now()),
	} {
		resp := h.scheduleToResponse(&db.Schedule{ID: uuid.New(), CronExpression: expr, Enabled: true})
		raw, err := json.Marshal(resp)
		require.NoError(t, err)
		var got map[string]any
		require.NoError(t, json.Unmarshal(raw, &got))
		assert.Equal(t, want, got["timezone"], expr)
	}
}

func TestScheduleHandler_ListSchedules_InvalidEnabledIs400(t *testing.T) {
	handler := createTestScheduleHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules?enabled=abc", nil)
	w := httptest.NewRecorder()
	handler.ListSchedules(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Contains(t, raw["message"], "enabled")
}

func TestScheduleHandler_ListSchedules_InvalidTypeIs400(t *testing.T) {
	handler := createTestScheduleHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules?type=bogus", nil)
	w := httptest.NewRecorder()
	handler.ListSchedules(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Contains(t, raw["message"], "type")
	assert.Contains(t, raw["message"], "smart_scan")
}
