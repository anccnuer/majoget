package netx

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"legado-tui/internal/retrypolicy"
)

type HTTPError struct {
	Status     int
	URL        string
	Body       string
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string {
	body := strings.TrimSpace(e.Body)
	if len(body) > 160 {
		body = body[:160] + "..."
	}
	if body == "" {
		return fmt.Sprintf("HTTP %d: %s", e.Status, e.URL)
	}
	return fmt.Sprintf("HTTP %d: %s: %s", e.Status, e.URL, body)
}

func (e *HTTPError) FailureKind() retrypolicy.Kind {
	if e == nil {
		return retrypolicy.KindUnknown
	}
	if e.Status == http.StatusForbidden || retrypolicy.LooksLikeChallenge(e.Body) {
		return retrypolicy.KindBlocked
	}
	switch e.Status {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		return retrypolicy.KindRateLimited
	}
	if e.Status >= 500 {
		return retrypolicy.KindServer
	}
	if e.Status >= 400 {
		return retrypolicy.KindPermanent
	}
	return retrypolicy.KindUnknown
}

func IsRetryableStatus(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}
