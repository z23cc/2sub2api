package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/tidwall/gjson"
)

// chatgptWebMaxErrorBodyBytes bounds how much of a failed response we keep.
// Upstream error bodies are small; this only stops a pathological one from
// being held in memory and echoed into logs.
const chatgptWebMaxErrorBodyBytes = 64 << 10

// chatgptWebUpstreamError is a non-2xx response from the web interface, kept
// whole so callers can read upstream's own fields instead of matching on the
// message text.
//
// Error() reproduces the exact strings this backend produced before the type
// existed, so the message-fragment classifiers keep working unchanged while
// new code can use errors.As.
type chatgptWebUpstreamError struct {
	StatusCode int
	Path       string
	Body       []byte
	// message overrides the rendered text where the old code had a fixed one.
	message string
}

func (e *chatgptWebUpstreamError) Error() string {
	if e == nil {
		return ""
	}
	if e.message != "" {
		return e.message
	}
	return fmt.Sprintf("chatgpt_web: HTTP %d on %s: %s", e.StatusCode, e.Path, string(e.Body))
}

// chatgptWebUpstreamErrorFrom unwraps the upstream error from any of the
// layers generateImage wraps it in, or returns nil.
func chatgptWebUpstreamErrorFrom(err error) *chatgptWebUpstreamError {
	var upstreamErr *chatgptWebUpstreamError
	if errors.As(err, &upstreamErr) {
		return upstreamErr
	}
	return nil
}

// ErrorCode returns upstream's own machine-readable code, such as
// "model_cap_exceeded". It is the honest signal for classifying a failure;
// message fragments are not.
func (e *chatgptWebUpstreamError) ErrorCode() string {
	if e == nil {
		return ""
	}
	for _, path := range []string{"detail.code", "code", "error.code"} {
		if value := gjson.GetBytes(e.Body, path).String(); value != "" {
			return value
		}
	}
	return ""
}

// QuotaClearsIn reports how long upstream says the cap lasts. A 429 for the
// image cap carries `detail.clears_in` in seconds; production samples ran
// 2320-6667s, i.e. far longer than the hour this backend used to assume.
func (e *chatgptWebUpstreamError) QuotaClearsIn() (time.Duration, bool) {
	if e == nil {
		return 0, false
	}
	for _, path := range []string{"detail.clears_in", "clears_in", "error.clears_in"} {
		value := gjson.GetBytes(e.Body, path)
		if !value.Exists() || value.Type != gjson.Number {
			continue
		}
		if seconds := value.Float(); seconds > 0 {
			return time.Duration(seconds * float64(time.Second)), true
		}
	}
	return 0, false
}
