package errors

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestErrorCodes(t *testing.T) {
	codes := []ErrorCode{
		CodeUnknown,
		CodeValidation,
		CodeTimeout,
		CodeCanceled,
		CodeScanFailed,
		CodeDatabaseConnection,
		CodeDatabaseQuery,
		CodeFileNotFound,
		CodeNotFound,
		CodeConflict,
	}

	for _, code := range codes {
		if string(code) == "" {
			t.Errorf("Error code %v should not be empty", code)
		}
	}
}

func TestScanError(t *testing.T) {
	t.Run("basic error creation", func(t *testing.T) {
		err := NewScanError(CodeScanFailed, "scan failed")
		if err.Code != CodeScanFailed {
			t.Errorf("Expected code %s, got %s", CodeScanFailed, err.Code)
		}
		if err.Message != "scan failed" {
			t.Errorf("Expected message 'scan failed', got '%s'", err.Message)
		}
		if err.Context == nil {
			t.Error("Context should be initialized")
		}
	})

	t.Run("error with target", func(t *testing.T) {
		err := NewScanError(CodeScanFailed, "host down")
		err.Target = "192.168.1.1"
		if err.Target != "192.168.1.1" {
			t.Errorf("Expected target '192.168.1.1', got '%s'", err.Target)
		}
		expected := "[SCAN_FAILED] host down (target: 192.168.1.1)"
		if err.Error() != expected {
			t.Errorf("Expected error message '%s', got '%s'", expected, err.Error())
		}
	})

	t.Run("error without target", func(t *testing.T) {
		err := NewScanError(CodeValidation, "validation failed")
		expected := "[VALIDATION] validation failed"
		if err.Error() != expected {
			t.Errorf("Expected error message '%s', got '%s'", expected, err.Error())
		}
	})

	t.Run("wrapped error", func(t *testing.T) {
		cause := fmt.Errorf("network error")
		err := WrapScanError(CodeScanFailed, "network issue", cause)
		if err.Unwrap() != cause {
			t.Error("Wrapped error should be unwrappable")
		}
		if err.Cause != cause {
			t.Error("Cause should be set correctly")
		}
	})

	t.Run("with context", func(t *testing.T) {
		err := NewScanError(CodeTimeout, "timeout occurred")
		err.WithContext("duration", "30s").WithContext("retries", 3)

		if err.Context["duration"] != "30s" {
			t.Errorf("Expected duration '30s', got %v", err.Context["duration"])
		}
		if err.Context["retries"] != 3 {
			t.Errorf("Expected retries 3, got %v", err.Context["retries"])
		}
	})
}

func TestDatabaseError(t *testing.T) {
	t.Run("basic database error", func(t *testing.T) {
		err := NewDatabaseError(CodeDatabaseConnection, "connection failed")
		if err.Code != CodeDatabaseConnection {
			t.Errorf("Expected code %s, got %s", CodeDatabaseConnection, err.Code)
		}
		expected := "[DATABASE_CONNECTION] connection failed"
		if err.Error() != expected {
			t.Errorf("Expected error message '%s', got '%s'", expected, err.Error())
		}
	})

	t.Run("database error with operation", func(t *testing.T) {
		err := NewDatabaseError(CodeDatabaseQuery, "query failed")
		err.Operation = "SELECT"
		expected := "[DATABASE_QUERY] query failed (operation: SELECT)"
		if err.Error() != expected {
			t.Errorf("Expected error message '%s', got '%s'", expected, err.Error())
		}
	})

	t.Run("wrapped database error", func(t *testing.T) {
		cause := fmt.Errorf("connection timeout")
		err := WrapDatabaseError(CodeDatabaseConnection, "timeout error", cause)
		if err.Unwrap() != cause {
			t.Error("Should unwrap to original error")
		}
	})

	t.Run("with query", func(t *testing.T) {
		err := NewDatabaseError(CodeDatabaseQuery, "query failed")
		query := "SELECT * FROM hosts"
		err.WithQuery(query)
		if err.Query != query {
			t.Errorf("Expected query '%s', got '%s'", query, err.Query)
		}
	})
}

func TestUtilityFunctions(t *testing.T) {
	t.Run("IsCode", func(t *testing.T) {
		tests := []struct {
			name     string
			err      error
			code     ErrorCode
			expected bool
		}{
			{
				name:     "scan error matches",
				err:      NewScanError(CodeTimeout, "timeout"),
				code:     CodeTimeout,
				expected: true,
			},
			{
				name:     "scan error does not match",
				err:      NewScanError(CodeTimeout, "timeout"),
				code:     CodeValidation,
				expected: false,
			},
			{
				name:     "database error matches",
				err:      NewDatabaseError(CodeDatabaseConnection, "connection failed"),
				code:     CodeDatabaseConnection,
				expected: true,
			},
			{
				name:     "standard error",
				err:      fmt.Errorf("standard error"),
				code:     CodeUnknown,
				expected: false,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				result := IsCode(tt.err, tt.code)
				if result != tt.expected {
					t.Errorf("Expected %v, got %v", tt.expected, result)
				}
			})
		}
	})

	t.Run("IsNotFound", func(t *testing.T) {
		tests := []struct {
			name     string
			err      error
			expected bool
		}{
			{
				name:     "not found error",
				err:      NewScanError(CodeNotFound, "not found"),
				expected: true,
			},
			{
				name:     "file not found error",
				err:      NewScanError(CodeFileNotFound, "file not found"),
				expected: true,
			},
			{
				name:     "other error",
				err:      NewScanError(CodeTimeout, "timeout"),
				expected: false,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				result := IsNotFound(tt.err)
				if result != tt.expected {
					t.Errorf("Expected %v, got %v", tt.expected, result)
				}
			})
		}
	})

	t.Run("IsConflict", func(t *testing.T) {
		tests := []struct {
			name     string
			err      error
			expected bool
		}{
			{
				name:     "conflict error",
				err:      NewScanError(CodeConflict, "conflict"),
				expected: true,
			},
			{
				name:     "other error",
				err:      NewScanError(CodeTimeout, "timeout"),
				expected: false,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				result := IsConflict(tt.err)
				if result != tt.expected {
					t.Errorf("Expected %v, got %v", tt.expected, result)
				}
			})
		}
	})
}

func TestCommonErrorCreationFunctions(t *testing.T) {
	t.Run("ErrDatabaseConnection", func(t *testing.T) {
		cause := fmt.Errorf("connection refused")
		err := ErrDatabaseConnection(cause)
		if err.Code != CodeDatabaseConnection {
			t.Errorf("Expected code %s, got %s", CodeDatabaseConnection, err.Code)
		}
		if err.Unwrap() != cause {
			t.Error("Should unwrap to original error")
		}
	})

	t.Run("ErrNotFound", func(t *testing.T) {
		err := ErrNotFound("host")
		if err.Code != CodeNotFound {
			t.Errorf("Expected code %s, got %s", CodeNotFound, err.Code)
		}
		expected := "[NOT_FOUND] host not found"
		if err.Error() != expected {
			t.Errorf("Expected error message '%s', got '%s'", expected, err.Error())
		}
	})

	t.Run("ErrNotFoundWithID", func(t *testing.T) {
		err := ErrNotFoundWithID("host", "123")
		if err.Code != CodeNotFound {
			t.Errorf("Expected code %s, got %s", CodeNotFound, err.Code)
		}
		expected := "[NOT_FOUND] host with ID 123 not found"
		if err.Error() != expected {
			t.Errorf("Expected error message '%s', got '%s'", expected, err.Error())
		}
	})

	t.Run("ErrConflictWithReason", func(t *testing.T) {
		err := ErrConflictWithReason("host", "duplicate IP address")
		if err.Code != CodeConflict {
			t.Errorf("Expected code %s, got %s", CodeConflict, err.Code)
		}
		expected := "[CONFLICT] host conflict: duplicate IP address"
		if err.Error() != expected {
			t.Errorf("Expected error message '%s', got '%s'", expected, err.Error())
		}
	})
}

func TestErrorUnwrapping(t *testing.T) {
	t.Run("nested error unwrapping", func(t *testing.T) {
		baseErr := fmt.Errorf("base error")
		wrappedErr := fmt.Errorf("wrapped: %w", baseErr)
		scanErr := WrapScanError(CodeScanFailed, "scan failed", wrappedErr)

		// Test direct unwrapping
		if scanErr.Unwrap() != wrappedErr {
			t.Error("Should unwrap to wrapped error")
		}

		// Test errors.Is for nested unwrapping
		if !errors.Is(scanErr, baseErr) {
			t.Error("Should be able to find base error using errors.Is")
		}
	})

	t.Run("nil unwrap", func(t *testing.T) {
		err := NewScanError(CodeValidation, "validation error")
		if err.Unwrap() != nil {
			t.Error("Error without cause should unwrap to nil")
		}
	})
}

func TestErrorChaining(t *testing.T) {
	t.Run("multiple context additions", func(t *testing.T) {
		err := NewScanError(CodeTimeout, "timeout occurred")

		// Chain multiple context additions
		err.WithContext("step", "1").
			WithContext("retry", true).
			WithContext("duration", "30s")

		if err.Context["step"] != "1" {
			t.Errorf("Expected step '1', got %v", err.Context["step"])
		}
		if err.Context["retry"] != true {
			t.Errorf("Expected retry true, got %v", err.Context["retry"])
		}
		if err.Context["duration"] != "30s" {
			t.Errorf("Expected duration '30s', got %v", err.Context["duration"])
		}
	})

	t.Run("overwrite context value", func(t *testing.T) {
		err := NewScanError(CodeValidation, "validation error")
		err.WithContext("key", "value1")
		err.WithContext("key", "value2")

		if err.Context["key"] != "value2" {
			t.Errorf("Expected overwritten value 'value2', got %v", err.Context["key"])
		}
	})
}

func TestErrorTypes(t *testing.T) {
	t.Run("scan error implements error interface", func(t *testing.T) {
		var err error = NewScanError(CodeValidation, "test")
		if err.Error() == "" {
			t.Error("Error should implement error interface")
		}
	})

	t.Run("database error implements error interface", func(t *testing.T) {
		var err error = NewDatabaseError(CodeDatabaseConnection, "test")
		if err.Error() == "" {
			t.Error("DatabaseError should implement error interface")
		}
	})
}

func TestNilErrorHandling(t *testing.T) {
	t.Run("IsCode with nil error", func(t *testing.T) {
		result := IsCode(nil, CodeTimeout)
		if result {
			t.Error("IsCode should return false for nil error")
		}
	})

	t.Run("IsNotFound with nil error", func(t *testing.T) {
		result := IsNotFound(nil)
		if result {
			t.Error("IsNotFound should return false for nil error")
		}
	})

	t.Run("IsConflict with nil error", func(t *testing.T) {
		result := IsConflict(nil)
		if result {
			t.Error("IsConflict should return false for nil error")
		}
	})
}

func TestErrorFormatting(t *testing.T) {
	t.Run("scan error with all fields", func(t *testing.T) {
		cause := fmt.Errorf("network timeout")
		err := WrapScanError(CodeTimeout, "operation timed out", cause)
		err.Target = "192.168.1.1"
		err.Operation = "port_scan"
		err.WithContext("duration", "30s")

		errorStr := err.Error()
		expected := "[TIMEOUT] operation timed out (target: 192.168.1.1)"
		if errorStr != expected {
			t.Errorf("Expected '%s', got '%s'", expected, errorStr)
		}
	})

	t.Run("database error formatting", func(t *testing.T) {
		err := NewDatabaseError(CodeDatabaseQuery, "syntax error in query")
		err.Operation = "SELECT"
		err.WithQuery("SELECT * FROM invalid_table")

		errorStr := err.Error()
		expected := "[DATABASE_QUERY] syntax error in query (operation: SELECT)"
		if errorStr != expected {
			t.Errorf("Expected '%s', got '%s'", expected, errorStr)
		}
	})
}

func TestIsForbidden_ErrorsPackage(t *testing.T) {
	t.Run("true for ErrForbidden", func(t *testing.T) {
		err := ErrForbidden("cannot delete built-in profile")
		if !IsForbidden(err) {
			t.Error("expected IsForbidden to return true for ErrForbidden error")
		}
	})

	t.Run("false for nil", func(t *testing.T) {
		if IsForbidden(nil) {
			t.Error("expected IsForbidden to return false for nil")
		}
	})

	t.Run("false for plain error", func(t *testing.T) {
		if IsForbidden(fmt.Errorf("something went wrong")) {
			t.Error("expected IsForbidden to return false for plain error")
		}
	})

	t.Run("false for not-found error", func(t *testing.T) {
		err := ErrNotFoundWithID("profile", "abc")
		if IsForbidden(err) {
			t.Error("expected IsForbidden to return false for not-found error")
		}
	})

	t.Run("false for conflict error", func(t *testing.T) {
		err := ErrConflictWithReason("profile", "duplicate")
		if IsForbidden(err) {
			t.Error("expected IsForbidden to return false for conflict error")
		}
	})
}

func TestErrForbidden_ErrorsPackage(t *testing.T) {
	err := ErrForbidden("cannot update built-in profile")
	if err == nil {
		t.Fatal("expected non-nil error from ErrForbidden")
	}
	if !IsForbidden(err) {
		t.Error("expected IsForbidden to return true for ErrForbidden result")
	}
	if !IsCode(err, CodeForbidden) {
		t.Errorf("expected code %q", CodeForbidden)
	}
	if !strings.Contains(err.Error(), "cannot update built-in profile") {
		t.Errorf("expected error message to contain reason, got: %s", err.Error())
	}
}

func TestBenchmarkErrorCreation(t *testing.T) {
	b := testing.Benchmark(func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			err := NewScanError(CodeTimeout, "benchmark test")
			err.WithContext("iteration", i)
		}
	})

	if b.NsPerOp() > 1000 { // Should be very fast
		t.Logf("Error creation took %d ns/op", b.NsPerOp())
	}
}
