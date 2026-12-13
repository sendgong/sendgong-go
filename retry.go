package sendgong

import (
	"net/http"
	"time"
)

// The retry policy, the same in every Sendgong SDK: pure, so it is testable.

const (
	baseDelay     = 500 * time.Millisecond
	maxDelay      = 8 * time.Second
	maxRetryAfter = time.Minute
)

func retryableStatus(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// idempotentMethod: repeating the request cannot do the work twice.
func idempotentMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete:
		return true
	}
	return false
}

// backoff is the wait before retry number attempt (0-based): the server's
// Retry-After when it gave one (capped at a minute), else exponential
// backoff with full jitter.
func backoff(attempt int, retryAfter time.Duration, hasRetryAfter bool, random func() float64) time.Duration {
	if hasRetryAfter {
		return min(retryAfter, maxRetryAfter)
	}
	ceiling := min(maxDelay, baseDelay<<min(attempt, 10))
	return time.Duration(random() * float64(ceiling))
}
