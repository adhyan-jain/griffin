package httputil

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/storage"
)

// Response represents a standard JSON API envelope.
type Response struct {
	Success bool      `json:"success"`
	Data    any       `json:"data,omitempty"`
	Error   *APIError `json:"error,omitempty"`
}

// APIError encapsulates error details in the JSON envelope.
type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// JSON writes a JSON payload with the specified HTTP status code.
func JSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Response{
		Success: true,
		Data:    data,
	})
}

// ErrorJSON maps domain and standard errors to consistent JSON API error envelopes.
func ErrorJSON(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := "INTERNAL_ERROR"
	msg := "An unexpected internal server error occurred"

	var tooLarge *http.MaxBytesError

	switch {
	case errors.As(err, &tooLarge):
		status = http.StatusRequestEntityTooLarge
		code = "PAYLOAD_TOO_LARGE"
		msg = fmt.Sprintf("Request body too large: the limit is %d bytes", tooLarge.Limit)

	case errors.Is(err, domain.ErrNotFound):
		status = http.StatusNotFound
		code = "NOT_FOUND"
		msg = err.Error()

	case errors.Is(err, domain.ErrUnauthorized):
		status = http.StatusUnauthorized
		code = "UNAUTHORIZED"
		msg = err.Error()

	case errors.Is(err, domain.ErrForbidden):
		status = http.StatusForbidden
		code = "FORBIDDEN"
		msg = err.Error()

	case errors.Is(err, domain.ErrIdempotentConflict):
		status = http.StatusConflict
		code = "IDEMPOTENT_CONFLICT"
		msg = "A task with this idempotency key already exists"

	case errors.Is(err, domain.ErrConflict):
		status = http.StatusConflict
		code = "CONFLICT"
		msg = err.Error()

	case errors.Is(err, domain.ErrRoadblockNotOpen):
		status = http.StatusConflict
		code = "ROADBLOCK_NOT_OPEN"
		msg = err.Error()

	case errors.Is(err, domain.ErrRoadblockNotFound):
		status = http.StatusNotFound
		code = "NOT_FOUND"
		msg = err.Error()

	case errors.Is(err, domain.ErrInvalidAnswer):
		status = http.StatusUnprocessableEntity
		code = "UNPROCESSABLE_ENTITY"
		msg = err.Error()

	case errors.Is(err, domain.ErrValidation), errors.Is(err, domain.ErrRoadblockValidation):
		status = http.StatusBadRequest
		code = "VALIDATION_ERROR"
		msg = err.Error()

	case errors.Is(err, domain.ErrInvalidTransition):
		status = http.StatusBadRequest
		code = "INVALID_STATE_TRANSITION"
		msg = err.Error()

	case errors.Is(err, domain.ErrLeaseExpired):
		status = http.StatusGone
		code = "LEASE_EXPIRED"
		msg = "Task lease has expired or was reclaimed by another worker"

	case errors.Is(err, domain.ErrApprovalNotPending):
		status = http.StatusBadRequest
		code = "APPROVAL_NOT_PENDING"
		msg = "Approval request is no longer pending"

	case errors.Is(err, domain.ErrTaskAlreadyTerminal):
		status = http.StatusBadRequest
		code = "TASK_ALREADY_TERMINAL"
		msg = "Task is already in a terminal state (COMPLETED, FAILED, or CANCELLED)"

	case errors.Is(err, storage.ErrObjectNotFound):
		status = http.StatusNotFound
		code = "NOT_FOUND"
		msg = err.Error()

	case errors.Is(err, storage.ErrPermissionDenied):
		// Access denied by S3 is a server-side IAM problem; do not present it as the caller's fault.
		status = http.StatusBadGateway
		code = "STORAGE_ERROR"
		msg = "Artifact storage access failed"

	case errors.Is(err, storage.ErrInvalidKey):
		status = http.StatusBadRequest
		code = "VALIDATION_ERROR"
		msg = err.Error()

	case errors.Is(err, storage.ErrBucketNotFound):
		// A missing bucket is a server misconfiguration, not a missing client resource.
		status = http.StatusServiceUnavailable
		code = "SERVICE_UNAVAILABLE"
		msg = "Artifact storage is not available"

	case errors.Is(err, storage.ErrDeleteFailed), errors.Is(err, storage.ErrDownloadFailed), errors.Is(err, storage.ErrUploadFailed):
		status = http.StatusBadGateway
		code = "STORAGE_ERROR"
		msg = "Artifact storage operation failed"

	case errors.Is(err, storage.ErrAuthenticationFailed):
		status = http.StatusServiceUnavailable
		code = "SERVICE_UNAVAILABLE"
		msg = "Storage provider authentication failed"

	default:
		// Unclassified errors (e.g. raw AWS SDK or database errors) are never echoed to clients.
		if err != nil {
			slog.Error("unclassified API error", "error", err)
		}
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Response{
		Success: false,
		Error: &APIError{
			Code:    code,
			Message: msg,
		},
	})
}
