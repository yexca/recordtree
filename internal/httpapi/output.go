package httpapi

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/jobs"
)

// failure is the JSON of an answer that is not a success. The WebUI shows Detail.
type failure struct {
	Detail string `json:"detail"`
	Error  string `json:"error,omitempty"` // The kind of error.
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	// Text from the database need not be valid UTF-8.
	data, err := json.Marshal(value, jsontext.AllowInvalidUTF8(true), json.Deterministic(true))
	if err != nil {
		slog.Error("answer cannot be written as JSON", "error", err)
		status, data = http.StatusInternalServerError, []byte(`{"detail":"Internal Server Error"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(data)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	status, answer := describe(err)
	if answer.Error == "" && !errors.Is(err, context.Canceled) {
		// The cause is not for the user, and the log is the only place that has it.
		slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	}
	writeJSON(w, status, answer)
}

// describe returns the answer to a request that failed.
func describe(err error) (status int, answer failure) {
	if invalid, ok := errors.AsType[*invalidInput](err); ok {
		return http.StatusUnprocessableEntity, failure{invalid.message, "RequestValidationError"}
	}
	if failed, ok := errors.AsType[*domain.ConfigError](err); ok {
		return http.StatusBadRequest, failure{failed.Message, "ConfigError"}
	}
	if failed, ok := errors.AsType[*domain.ValidationError](err); ok {
		return http.StatusBadRequest, failure{failed.Message, "ValidationError"}
	}
	if failed, ok := errors.AsType[*domain.NotFoundError](err); ok {
		return http.StatusNotFound, failure{failed.Message, "NotFoundError"}
	}
	if failed, ok := errors.AsType[*domain.ExternalToolError](err); ok {
		return http.StatusInternalServerError, failure{failed.Message, "ExternalToolError"}
	}
	if failed, ok := errors.AsType[*domain.DatabaseBusyError](err); ok {
		return http.StatusServiceUnavailable, failure{failed.Error(), "DatabaseBusyError"}
	}
	if errors.Is(err, jobs.ErrShutdown) {
		return http.StatusServiceUnavailable, failure{jobs.ErrShutdown.Error() + ".", "ShutdownError"}
	}
	return http.StatusInternalServerError, failure{Detail: "Internal Server Error"}
}
