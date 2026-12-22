package domain

import (
	"errors"
	"fmt"
)

// UserError is implemented by the errors whose message is written for the user.
// The CLI and the API report them as they are; any other error is a fault.
type UserError interface {
	error
	userError()
}

// IsUserError reports whether err is, or wraps, a UserError.
func IsUserError(err error) bool {
	_, ok := errors.AsType[UserError](err)
	return ok
}

// ConfigError means configuration, or the database it points to, is missing or invalid.
type ConfigError struct {
	Message string
	Err     error // Cause, if any.
}

func (e *ConfigError) Error() string { return e.Message }
func (e *ConfigError) Unwrap() error { return e.Err }
func (e *ConfigError) userError()    {}

// ValidationError means user input or imported data is invalid.
type ValidationError struct {
	Message string
	Err     error // Cause, if any.
}

func (e *ValidationError) Error() string { return e.Message }
func (e *ValidationError) Unwrap() error { return e.Err }
func (e *ValidationError) userError()    {}

// LargeRemovalError means that an import was refused because its workbook leaves out many of the
// records in the library. The user can allow the removal.
type LargeRemovalError struct {
	Removed int64 // Records that the workbook does not list.
	Active  int64 // Records in the library before the import.
}

func (e *LargeRemovalError) Error() string {
	return fmt.Sprintf(
		"The workbook leaves out %d of the %d records in the library, so nothing was imported. "+
			"If the workbook is complete, import it again and allow the removal.", e.Removed, e.Active)
}
func (e *LargeRemovalError) userError() {}

// NotFoundError means a requested record, actor, import, or file does not exist.
type NotFoundError struct {
	Message string
}

func (e *NotFoundError) Error() string { return e.Message }
func (e *NotFoundError) userError()    {}

// ExternalToolError means an external tool is unavailable or failed its preflight check.
type ExternalToolError struct {
	Message string
	Err     error // Cause, if any.
}

func (e *ExternalToolError) Error() string { return e.Message }
func (e *ExternalToolError) Unwrap() error { return e.Err }
func (e *ExternalToolError) userError()    {}

// ImportRowError reports one bad workbook row while the import continues.
type ImportRowError struct {
	ErrorType string // Stable identifier, such as "date_invalid".
	Message   string
	RowNumber *int64
	SourceKey *string
	RawValue  *string
}

func (e *ImportRowError) Error() string { return e.Message }
func (e *ImportRowError) userError()    {}

// DatabaseBusyError means that another process is writing to the database, so that an action could
// not start. Nothing has changed, and the same action can succeed later.
type DatabaseBusyError struct {
	Err error // Cause.
}

func (e *DatabaseBusyError) Error() string {
	return "Another RecordTree process is using the database. Try again when it has finished."
}
func (e *DatabaseBusyError) Unwrap() error { return e.Err }
func (e *DatabaseBusyError) userError()    {}
