// Package errors provides structured error handling for scanorama operations.
// It defines error codes, error types, and provides utilities for creating
// and handling errors with context and structured information.
package errors

import (
	"errors"
	"fmt"
)

// ErrorCode represents different types of errors that can occur.
type ErrorCode string

const (
	// General errors.
	CodeUnknown    ErrorCode = "UNKNOWN"
	CodeValidation ErrorCode = "VALIDATION"
	CodeTimeout    ErrorCode = "TIMEOUT"
	CodeCanceled   ErrorCode = "CANCELED"

	// Scanning errors.
	CodeScanFailed ErrorCode = "SCAN_FAILED"

	// Database errors.
	CodeDatabaseConnection ErrorCode = "DATABASE_CONNECTION"
	CodeDatabaseQuery      ErrorCode = "DATABASE_QUERY"

	// File system errors.
	CodeFileNotFound ErrorCode = "FILE_NOT_FOUND"

	// Generic resource errors.
	CodeNotFound  ErrorCode = "NOT_FOUND"
	CodeConflict  ErrorCode = "CONFLICT"
	CodeForbidden ErrorCode = "FORBIDDEN"
)

// ScanError represents an error that occurred during scanning operations.
type ScanError struct {
	Code      ErrorCode
	Message   string
	Target    string
	Operation string
	Cause     error
	Context   map[string]interface{}
}

// Error implements the error interface.
func (e *ScanError) Error() string {
	if e.Target != "" {
		return fmt.Sprintf("[%s] %s (target: %s)", e.Code, e.Message, e.Target)
	}
	return fmt.Sprintf("[%s] %s", e.Code, e.Message)
}

// Unwrap returns the underlying error for error unwrapping.
func (e *ScanError) Unwrap() error {
	return e.Cause
}

// WithContext adds context information to the error.
func (e *ScanError) WithContext(key string, value interface{}) *ScanError {
	if e.Context == nil {
		e.Context = make(map[string]interface{})
	}
	e.Context[key] = value
	return e
}

// NewScanError creates a new scan error with the specified code and message.
func NewScanError(code ErrorCode, message string) *ScanError {
	return &ScanError{
		Code:    code,
		Message: message,
		Context: make(map[string]interface{}),
	}
}

// WrapScanError wraps an existing error as a scan error.
func WrapScanError(code ErrorCode, message string, err error) *ScanError {
	return &ScanError{
		Code:    code,
		Message: message,
		Cause:   err,
		Context: make(map[string]interface{}),
	}
}

// DatabaseError represents database-related errors.
type DatabaseError struct {
	Code      ErrorCode
	Message   string
	Operation string
	Query     string
	Cause     error
	Context   map[string]interface{}
}

// Error implements the error interface.
func (e *DatabaseError) Error() string {
	if e.Operation != "" {
		return fmt.Sprintf("[%s] %s (operation: %s)", e.Code, e.Message, e.Operation)
	}
	return fmt.Sprintf("[%s] %s", e.Code, e.Message)
}

// Unwrap returns the underlying error.
func (e *DatabaseError) Unwrap() error {
	return e.Cause
}

// WithQuery adds the SQL query that caused the error.
func (e *DatabaseError) WithQuery(query string) *DatabaseError {
	e.Query = query
	return e
}

// NewDatabaseError creates a new database error.
func NewDatabaseError(code ErrorCode, message string) *DatabaseError {
	return &DatabaseError{
		Code:    code,
		Message: message,
		Context: make(map[string]interface{}),
	}
}

// WrapDatabaseError wraps an existing error as a database error.
func WrapDatabaseError(code ErrorCode, message string, err error) *DatabaseError {
	return &DatabaseError{
		Code:    code,
		Message: message,
		Cause:   err,
		Context: make(map[string]interface{}),
	}
}

// Utility functions for common error operations

// IsCode checks if an error has a specific error code, unwrapping through error chains.
func IsCode(err error, code ErrorCode) bool {
	var scanErr *ScanError
	if errors.As(err, &scanErr) {
		return scanErr.Code == code
	}
	var dbErr *DatabaseError
	if errors.As(err, &dbErr) {
		return dbErr.Code == code
	}
	return false
}

// IsNotFound checks if an error indicates a resource was not found.
func IsNotFound(err error) bool {
	return IsCode(err, CodeNotFound) || IsCode(err, CodeFileNotFound)
}

// IsConflict checks if an error indicates a resource conflict.
func IsConflict(err error) bool {
	return IsCode(err, CodeConflict)
}

// IsForbidden checks if an error indicates a forbidden operation.
func IsForbidden(err error) bool {
	return IsCode(err, CodeForbidden)
}

// Common error creation functions

// ErrDatabaseConnection creates an error for database connection failures.
func ErrDatabaseConnection(err error) *DatabaseError {
	return WrapDatabaseError(CodeDatabaseConnection, "Failed to connect to database", err)
}

// ErrNotFound creates a generic not found error.
func ErrNotFound(resource string) *ScanError {
	return NewScanError(CodeNotFound, fmt.Sprintf("%s not found", resource))
}

// ErrNotFoundWithID creates a not found error with specific ID.
func ErrNotFoundWithID(resource, id string) *ScanError {
	return NewScanError(CodeNotFound, fmt.Sprintf("%s with ID %s not found", resource, id))
}

// ErrConflictWithReason creates a conflict error with specific reason.
func ErrConflictWithReason(resource, reason string) *ScanError {
	return NewScanError(CodeConflict, fmt.Sprintf("%s conflict: %s", resource, reason))
}

// ErrForbidden creates a forbidden error.
func ErrForbidden(reason string) *ScanError {
	return NewScanError(CodeForbidden, reason)
}
