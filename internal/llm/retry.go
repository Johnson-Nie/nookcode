package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// APIError is a non-2xx response from the LLM provider. It carries
// the status code (for the retry decision) and the Retry-After
// header (for the backoff), while its Error string is identical to
// the plain error doPostHeaders used to return, so logs and existing
// error strings do not change.
type APIError struct {
	StatusCode int
	Status     string // e.g. "403 Forbidden"
	Body       string // response body, trimmed, capped by the caller
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	return fmt.Sprintf("LLM API %s: %s", e.Status, e.Body)
}

// RetryableTransportError retains a supervisor transport's retry decision
// when its concrete network error cannot cross the investigation pipe.
type RetryableTransportError string

func (e RetryableTransportError) Error() string { return string(e) }

// DNSNotFoundTransportError retains a supervisor transport's DNS not-found
// classification when its concrete net.DNSError cannot cross the investigation
// pipe. agent.streamStep gives it the same bounded retry budget as a direct
// net.DNSError.
type DNSNotFoundTransportError string

func (e DNSNotFoundTransportError) Error() string { return string(e) }

// ConnectionRefusedTransportError retains a supervisor transport's
// connection-refused classification across the investigation pipe, so the
// worker applies the same one-retry budget as a direct refused dial.
type ConnectionRefusedTransportError string

func (e ConnectionRefusedTransportError) Error() string { return string(e) }

// IsDNSNotFound reports whether err is a name-resolution failure for a host
// that does not exist (NXDOMAIN / "no such host"). It is retried with a small
// bounded budget rather than failing fast: on macOS a brief offline period
// (Wi-Fi switch, VPN reconnect, wake from sleep) surfaces as
// net.DNSError{IsNotFound: true} too.
func IsDNSNotFound(err error) bool {
	if err == nil {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return true
	}
	var transport DNSNotFoundTransportError
	return errors.As(err, &transport)
}

// maxRetryAfterHint clamps provider retry hints before they are converted
// to a Duration, so an absurd header value cannot overflow into a negative
// or tiny delay. The effective sleep is capped much lower (60s) by the
// caller's backoff; this only keeps the parsed hint sane.
const maxRetryAfterHint = 10 * time.Minute

// parseRetryAfter reads a Retry-After header as either delta-seconds or an
// RFC 7231 HTTP-date. Past dates and unparsable values return zero duration.
func parseRetryAfter(h string) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	if n, err := strconv.ParseInt(h, 10, 64); err == nil {
		if n < 0 {
			return 0
		}
		if n > int64(maxRetryAfterHint/time.Second) {
			return maxRetryAfterHint
		}
		return time.Duration(n) * time.Second
	} else if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(h, "-") {
		// A positive integer too large for int64 is still a huge hint,
		// not an unparsable one: clamp it like any other absurd value.
		return maxRetryAfterHint
	}
	if t, err := http.ParseTime(h); err == nil {
		d := time.Until(t)
		if d < 0 {
			return 0
		}
		return min(d, maxRetryAfterHint)
	}
	return 0
}

func parseRetryAfterMS(h string) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	n, err := strconv.ParseInt(h, 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(h, "-") {
			return maxRetryAfterHint
		}
		return 0
	}
	if n <= 0 {
		return 0
	}
	if n > int64(maxRetryAfterHint/time.Millisecond) {
		return maxRetryAfterHint
	}
	return time.Duration(n) * time.Millisecond
}

// retryAfterHeaders combines Retry-After (seconds or HTTP date) with
// retry-after-ms, taking the larger positive hint.
func retryAfterHeaders(h http.Header) time.Duration {
	d := parseRetryAfter(h.Get("Retry-After"))
	if ms := parseRetryAfterMS(h.Get("retry-after-ms")); ms > d {
		d = ms
	}
	return d
}

// isQuotaExhausted identifies hard quota/billing exhaustion (as opposed to a
// transient per-minute rate limit), which retrying cannot fix. Matching is
// restricted to typed provider errors with a status that hard quota is
// actually reported with: substring-matching any error text killed
// transient 429s whose body mentioned a per-window "usage limit" (often
// sent with Retry-After), and gateway 5xx bodies quoting upstream quota
// wording. "usage limit" is deliberately not a needle for the same reason.
// In-stream errors usually carry no status_code (StatusCode 0) — e.g. type
// rate_limit_error with code insufficient_quota — so a status-less
// StreamError still matches; an explicit 5xx status does not. Keeping this
// in the quota gate covers every needle, instead of duplicating quota codes
// in StreamError.retryable.
func isQuotaExhausted(err error) bool {
	if err == nil {
		return false
	}
	var status int
	var text string
	var api *APIError
	var stream *StreamError
	switch {
	case errors.As(err, &api):
		status, text = api.StatusCode, api.Body
	case errors.As(err, &stream):
		status, text = stream.StatusCode, stream.Type+" "+stream.Code+" "+stream.Message
	default:
		return false
	}
	switch status {
	case 400, 402, 403, 429:
	case 0:
		if stream == nil {
			return false
		}
	default:
		return false
	}
	text = normalizeQuotaText(text)
	for _, needle := range []string{
		"insufficient_quota", "insufficient-quota", "insufficient quota",
		"billing_hard_limit_reached", "credit balance",
		"insufficient balance",
		"额度已用完", "额度不足", "余额不足",
	} {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

// normalizeQuotaText lower-cases provider error text and decodes JSON
// \uXXXX escapes before needle matching. Some providers' JSON encoders
// escape underscores or all non-ASCII text (e.g. "insufficient\u005fquota"
// or "\u4f59\u989d\u4e0d\u8db3"); matching the raw body would miss those
// hard-quota errors and burn the whole retry budget. Invalid escapes are
// left as-is.
func normalizeQuotaText(text string) string {
	text = strings.ToLower(text)
	if !strings.Contains(text, `\u`) {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		if text[i] == '\\' && i+6 <= len(text) && text[i+1] == 'u' {
			if n, err := strconv.ParseUint(text[i+2:i+6], 16, 32); err == nil {
				r := rune(n)
				i += 6
				// Combine a UTF-16 surrogate pair when present.
				if n >= 0xd800 && n <= 0xdbff && i+6 <= len(text) && text[i] == '\\' && text[i+1] == 'u' {
					if lo, err := strconv.ParseUint(text[i+2:i+6], 16, 32); err == nil && lo >= 0xdc00 && lo <= 0xdfff {
						r = 0x10000 + (rune(n)-0xd800)<<10 + (rune(lo) - 0xdc00)
						i += 6
					}
				}
				b.WriteRune(r)
				continue
			}
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

// IsRetryable reports whether a failed LLM call is worth retrying:
// a transient provider failure, not a bad request or a dead key.
// Context errors are never retryable: a cancelled turn must end,
// not loop. Whether a retryable error is actually retried is the
// caller's decision: agent.streamStep replays a cut-off stream
// only after emitting a step_discard event (so renderers drop the
// partial output first), and never replays a completed message.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	// Quota exhaustion does not recover within a backoff window. A refused
	// TCP port usually does not either (e.g. local proxy not started), but a
	// provider restart or proxy auto-start race recovers in seconds, so
	// refusal is retryable and agent.streamStep caps it at one retry.
	// Refusal is classified from transport errors only: a gateway 502/503
	// response body that mentions "connection refused" is still a transient
	// API error. DNS "no such host" is retryable (see IsDNSNotFound);
	// agent.streamStep caps its attempts too.
	if isQuotaExhausted(err) {
		return false
	}
	if IsConnectionRefused(err) {
		return true
	}
	var runaway *RunawayToolInputError
	var reasoning *ReasoningLoopError
	if errors.As(err, &runaway) || errors.As(err, &reasoning) {
		return false
	}
	var dnsNotFound DNSNotFoundTransportError
	if errors.As(err, &dnsNotFound) {
		return true
	}
	var transport RetryableTransportError
	if errors.As(err, &transport) {
		return true
	}
	// An idle stream is a cut-off, not a cancellation: the model
	// stopped sending data, and replaying the call may succeed (a
	// silent gateway stall is transient, like the 403 waves). The
	// total timeout (context.DeadlineExceeded above) stays
	// non-retryable.
	if errors.Is(err, ErrIdleTimeout) {
		return true
	}
	var protocol *ProtocolError
	if errors.As(err, &protocol) {
		return true
	}
	var stream *StreamError
	if errors.As(err, &stream) {
		return stream.retryable()
	}
	var api *APIError
	if errors.As(err, &api) {
		switch api.StatusCode {
		case 403, 408, 429, 500, 502, 503, 504, 529:
			return true
		}
		return false
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	if strings.HasPrefix(err.Error(), "stream ended without") {
		return true
	}
	return false
}

// RetryAfter returns the Retry-After delay carried by an APIError,
// or 0 when the error carries none.
func RetryAfter(err error) time.Duration {
	var api *APIError
	if errors.As(err, &api) {
		return api.RetryAfter
	}
	return 0
}

// IsContextLengthExceeded reports whether the provider rejected the request
// because the prompt exceeded the model's context window. Callers can treat
// this as a reactive trigger for emergency compaction before retrying.
func IsContextLengthExceeded(err error) bool {
	if err == nil {
		return false
	}
	var text string
	var api *APIError
	if errors.As(err, &api) {
		if api.StatusCode != 400 && api.StatusCode != 413 {
			return false
		}
		text = strings.ToLower(api.Body)
	} else {
		var stream *StreamError
		if !errors.As(err, &stream) {
			return false
		}
		text = strings.ToLower(stream.Code + " " + stream.Message)
	}
	for _, needle := range []string{
		"context_length_exceeded",
		"maximum context length",
		"prompt is too long",
		"input is too long",
		"too many tokens",
		"exceeds the maximum number of tokens",
		"request_too_large",
		"context window",
	} {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}
