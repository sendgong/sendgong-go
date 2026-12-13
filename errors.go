package sendgong

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrorKind is the stable category of an API error, shared by every
// Sendgong SDK (sdks/conformance).
type ErrorKind string

const (
	KindValidation          ErrorKind = "validation"           // 400 or 422; see APIError.Fields
	KindAuthentication      ErrorKind = "authentication"       // 401
	KindPermissionDenied    ErrorKind = "permission_denied"    // 403
	KindNotFound            ErrorKind = "not_found"            // 404, or not this tenant's
	KindConflict            ErrorKind = "conflict"             // 409
	KindInsufficientBalance ErrorKind = "insufficient_balance" // 402 or code insufficient_balance
	KindRateLimit           ErrorKind = "rate_limit"           // 429; see APIError.RetryAfter
	KindServer              ErrorKind = "server"               // 5xx
	KindAPI                 ErrorKind = "api"                  // any other error status
)

type kindSentinel ErrorKind

func (k kindSentinel) Error() string { return "sendgong: " + string(k) }

// Sentinels for errors.Is: errors.Is(err, sendgong.ErrNotFound).
var (
	ErrValidation          error = kindSentinel(KindValidation)
	ErrAuthentication      error = kindSentinel(KindAuthentication)
	ErrPermissionDenied    error = kindSentinel(KindPermissionDenied)
	ErrNotFound            error = kindSentinel(KindNotFound)
	ErrConflict            error = kindSentinel(KindConflict)
	ErrInsufficientBalance error = kindSentinel(KindInsufficientBalance)
	ErrRateLimit           error = kindSentinel(KindRateLimit)
	ErrServer              error = kindSentinel(KindServer)
)

// FieldError is one field the API refused, by its location (for example
// body.recipient.phone).
type FieldError struct {
	Location string `json:"location,omitempty"`
	Message  string `json:"message,omitempty"`
	Value    any    `json:"value,omitempty"`
}

// APIError is an error status from the API. Code is the stable reason to
// branch on; Detail is English prose for people.
type APIError struct {
	StatusCode int
	Kind       ErrorKind
	Code       string
	Title      string
	Detail     string
	Errors     []FieldError
	// RequestID is the API's X-Request-Id: quote it to support.
	RequestID string
	// RetryAfter is when to try again, when HasRetryAfter.
	RetryAfter    time.Duration
	HasRetryAfter bool
}

func (e *APIError) Error() string {
	msg := e.Detail
	if msg == "" {
		msg = e.Title
	}
	if msg == "" {
		msg = http.StatusText(e.StatusCode)
	}
	if e.Code != "" {
		return fmt.Sprintf("sendgong: %d %s: %s", e.StatusCode, e.Code, msg)
	}
	return fmt.Sprintf("sendgong: %d: %s", e.StatusCode, msg)
}

// Is matches the Err* kind sentinels.
func (e *APIError) Is(target error) bool {
	k, ok := target.(kindSentinel)
	return ok && ErrorKind(k) == e.Kind
}

// Fields are the locations of the refused fields.
func (e *APIError) Fields() []string {
	out := make([]string, 0, len(e.Errors))
	for _, f := range e.Errors {
		if f.Location != "" {
			out = append(out, f.Location)
		}
	}
	return out
}

// ConnectionError means no response arrived: DNS, TLS, a reset connection,
// the caller's context ending (errors.Is(err, context.Canceled) still
// holds), or (Timeout) a deadline passing. Whether the request landed
// is unknown, so retry only what is idempotent.
type ConnectionError struct {
	Err     error
	Timeout bool
}

func (e *ConnectionError) Error() string {
	if e.Timeout {
		return "sendgong: no answer within the timeout: " + e.Err.Error()
	}
	return "sendgong: could not reach the API: " + e.Err.Error()
}

func (e *ConnectionError) Unwrap() error { return e.Err }

// DecodeError is a 2xx answer whose body cannot be read. The request may
// well have taken effect: retry only what is idempotent.
type DecodeError struct {
	StatusCode int
	Err        error
}

func (e *DecodeError) Error() string {
	return fmt.Sprintf("sendgong: the %d answer cannot be read: %v", e.StatusCode, e.Err)
}

func (e *DecodeError) Unwrap() error { return e.Err }

// ConfigurationError is a client or call set up in a way that cannot work
// or is unsafe; nothing was sent.
type ConfigurationError struct{ Msg string }

func (e *ConfigurationError) Error() string { return "sendgong: " + e.Msg }

func kindOf(status int, code string) ErrorKind {
	switch {
	case status == http.StatusPaymentRequired || code == "insufficient_balance":
		return KindInsufficientBalance
	case status == http.StatusTooManyRequests:
		return KindRateLimit
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		return KindValidation
	case status == http.StatusUnauthorized:
		return KindAuthentication
	case status == http.StatusForbidden:
		return KindPermissionDenied
	case status == http.StatusNotFound:
		return KindNotFound
	case status == http.StatusConflict:
		return KindConflict
	case status >= 500:
		return KindServer
	}
	return KindAPI
}

// parseRetryAfter reads delta-seconds or an HTTP date.
func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if s, err := strconv.ParseFloat(v, 64); err == nil && s >= 0 {
		return time.Duration(s * float64(time.Second)), true
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(0, at.Sub(now)), true
	}
	return 0, false
}
