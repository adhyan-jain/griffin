package antigravity

import (
	"errors"
	"fmt"

	"github.com/griffin/core/internal/domain"
)

var (
	ErrAuthenticationRequired = domain.ErrAuthenticationRequired
	ErrBinaryNotFound         = errors.New("antigravity CLI binary not found")
	ErrProcessTimeout         = errors.New("antigravity process execution timed out")
	ErrProcessCancelled       = errors.New("antigravity process execution was cancelled")
	ErrInvalidOutput          = errors.New("malformed or unparseable JSON output from antigravity CLI")
	ErrWorkspacePathTraversal = errors.New("workspace path traversal attempt detected")
	ErrRateLimitExceeded      = fmt.Errorf("%w: antigravity rate limit or quota exceeded", domain.ErrProviderUnavailable)
	ErrExecutionFailed        = errors.New("antigravity execution returned an error")
	ErrEmptyResult            = errors.New("agy exited 0 but returned no result")
	ErrToolPermissionDenied   = errors.New("antigravity model attempted a tool the headless runner cannot approve")
)
