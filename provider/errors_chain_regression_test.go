package provider

import (
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/transport"
)

// issue #262: a comparable struct error holding an unhashable interface value
// (here an any field carrying a slice) must not panic when walkErrorChain
// uses it as a map key. Type.Comparable() is type-level and says true for
// struct{ data any }; reflect.Value.Comparable() checks the dynamic value.
type structWithAnyErr struct{ data any }

func (structWithAnyErr) Error() string { return "x" }

func TestWrap_ComparableStructWithUnhashableInterface_DoesNotPanic(t *testing.T) {
	raw := structWithAnyErr{data: []int{1, 2, 3}}
	wrapped := Wrap(model.PlatformGitHub, "op", raw)
	if wrapped == nil {
		t.Fatal("Wrap returned nil")
	}
	var pe *ProviderError
	if !errors.As(wrapped, &pe) {
		t.Fatalf("expected *ProviderError, got %T", wrapped)
	}
	if pe.StatusCode != 0 {
		t.Errorf("StatusCode = %d, want 0", pe.StatusCode)
	}
	// RateLimitRecovery walks the same chain and previously panicked too.
	if _, _, ok := RateLimitRecovery(wrapped); ok {
		t.Error("RateLimitRecovery unexpectedly reported a window for a plain error")
	}
	// Nested map-valued interface field through WrapStatusError must stay safe.
	nested := WrapStatusError(structWithAnyErr{data: map[string]int{"k": 1}}, http.StatusForbidden)
	got := Wrap(model.PlatformGitHub, "op", nested)
	if !errors.Is(got, ErrForbidden) {
		t.Fatalf("expected ErrForbidden through nested walk, got %v", got)
	}
	_, _, _ = RateLimitRecovery(nested)
}

// probeRateLimitedErr carries an authoritative throttle verdict plus recovery
// hints, standing in for a lower-layer throttled error wrapped by
// WrapStatusError (issue #267).
type probeRateLimitedErr struct {
	retryAfter time.Duration
	resetAt    time.Time
}

func (probeRateLimitedErr) Error() string       { return "throttled" }
func (probeRateLimitedErr) IsRateLimited() bool { return true }
func (e probeRateLimitedErr) RateLimitInfo() (time.Duration, time.Time) {
	return e.retryAfter, e.resetAt
}

func TestWrapStatusError_InnerRateLimitedMarkerSurvives(t *testing.T) {
	reset := time.Unix(1700000000, 0)
	inner := probeRateLimitedErr{retryAfter: 30 * time.Second, resetAt: reset}
	err := Wrap(model.PlatformGitHub, "ListIssues", WrapStatusError(inner, http.StatusForbidden))

	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("errors.Is(err, ErrRateLimited) = false, want true (got %v)", err)
	}
	if errors.Is(err, ErrForbidden) {
		t.Fatalf("throttled 403 must not classify as ErrForbidden: %v", err)
	}
	var pe *ProviderError
	if !errors.As(err, &pe) {
		t.Fatalf("expected *ProviderError, got %T", err)
	}
	if pe.StatusCode != http.StatusForbidden {
		t.Errorf("StatusCode = %d, want 403", pe.StatusCode)
	}
	if pe.RetryAfter != 30*time.Second || !pe.ResetAt.Equal(reset) {
		t.Errorf("ProviderError recovery = (%v, %v), want (30s, %v)", pe.RetryAfter, pe.ResetAt, reset)
	}
	ra, at, ok := RateLimitRecovery(err)
	if !ok || ra != 30*time.Second || !at.Equal(reset) {
		t.Errorf("RateLimitRecovery = (%v, %v, %v), want (30s, %v, true)", ra, at, ok, reset)
	}
}

func TestWrapStatusError_InnerTransportThrottleHintsSurvive(t *testing.T) {
	reset := time.Now().Add(2 * time.Minute).Unix()
	h := http.Header{}
	h.Set("Retry-After", "7")
	h.Set("X-RateLimit-Reset", strconv.FormatInt(reset, 10))
	terr := transport.NewStatusErrorWithHeaders("GET", "/issues", http.StatusForbidden, []byte("rate limited"), h)

	err := Wrap(model.PlatformGitHub, "ListIssues", WrapStatusError(terr, http.StatusForbidden))
	if !errors.Is(err, ErrRateLimited) || errors.Is(err, ErrForbidden) {
		t.Fatalf("nested transport 403 throttle must classify ErrRateLimited only, got %v", err)
	}
	var pe *ProviderError
	if !errors.As(err, &pe) {
		t.Fatalf("expected *ProviderError, got %T", err)
	}
	if pe.RetryAfter != 7*time.Second || pe.ResetAt.Unix() != reset {
		t.Errorf("ProviderError recovery = (%v, unix %d), want (7s, %d)", pe.RetryAfter, pe.ResetAt.Unix(), reset)
	}
}

func TestWrapStatusError_InnerSDKThrottleClassifierSurvives(t *testing.T) {
	p := uniqueTestPlatform("nested-sdk-throttle")
	RegisterStatusExtractor(p, func(err error) (int, bool) {
		if e, ok := err.(*sdkThrottleError); ok && e.response != nil {
			return e.response.StatusCode, true
		}
		return 0, false
	})
	RegisterThrottleClassifier(p, func(err error) (time.Duration, time.Time, bool) {
		if _, ok := err.(*sdkThrottleError); ok {
			return 45 * time.Second, time.Time{}, true
		}
		return 0, time.Time{}, false
	})

	inner := &sdkThrottleError{response: &http.Response{StatusCode: http.StatusForbidden}}
	err := Wrap(p, "ListIssues", WrapStatusError(inner, http.StatusForbidden))
	if !errors.Is(err, ErrRateLimited) || errors.Is(err, ErrForbidden) {
		t.Fatalf("nested SDK throttle error must classify ErrRateLimited only, got %v", err)
	}
	if ra, _, ok := RateLimitRecovery(err); !ok || ra != 45*time.Second {
		t.Errorf("RateLimitRecovery = (%v, ok=%v), want (45s, true)", ra, ok)
	}
}

func TestWrapStatusError_InnerTransport429HintsSurvive(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", "9")
	terr := transport.NewStatusErrorWithHeaders("GET", "/issues", http.StatusTooManyRequests, []byte("slow down"), h)

	err := Wrap(model.PlatformGitHub, "ListIssues", WrapStatusError(terr, http.StatusTooManyRequests))
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("nested 429 must stay ErrRateLimited, got %v", err)
	}
	var pe *ProviderError
	if !errors.As(err, &pe) {
		t.Fatalf("expected *ProviderError, got %T", err)
	}
	if pe.RetryAfter != 9*time.Second {
		t.Errorf("ProviderError.RetryAfter = %v, want 9s", pe.RetryAfter)
	}
}

func TestWrapStatusError_NestedPlain403StaysForbidden(t *testing.T) {
	err := Wrap(model.PlatformGitHub, "ListIssues",
		WrapStatusError(errors.New("forbidden by policy"), http.StatusForbidden))
	if !errors.Is(err, ErrForbidden) || IsRateLimited(err) {
		t.Fatalf("plain nested 403 must stay ErrForbidden, got %v", err)
	}
}
