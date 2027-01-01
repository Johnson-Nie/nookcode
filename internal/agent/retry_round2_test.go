package agent

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nook/internal/llm"
)

func TestRetryDelayUsesMaxAndCaps60s(t *testing.T) {
	for _, tc := range []struct {
		attempt    int
		retryAfter time.Duration
		want       time.Duration
	}{
		{1, 0, 2 * time.Second},
		{2, 0, 4 * time.Second},
		{3, 0, 8 * time.Second},
		{10, 0, 16 * time.Second},
		{1, time.Second, 2 * time.Second}, // short Retry-After never shortens backoff
		{3, 5 * time.Second, 8 * time.Second},
		{1, 30 * time.Second, 30 * time.Second},
		{1, 120 * time.Second, 60 * time.Second},
		{5, time.Second, 16 * time.Second}, // backoff is capped at 16s before comparing with Retry-After
		{6, time.Second, 16 * time.Second},
		{5, 20 * time.Second, 20 * time.Second},
		{5, 120 * time.Second, 60 * time.Second},
		{100, 0, 16 * time.Second}, // shift must not overflow for huge programmatic budgets
		{0, 0, 2 * time.Second},
	} {
		if got := retryDelay(tc.attempt, tc.retryAfter); got != tc.want {
			t.Errorf("retryDelay(%d, %v) = %v, want %v", tc.attempt, tc.retryAfter, got, tc.want)
		}
	}
}

func TestStreamStepDoesNotRetryQuotaAndRetriesRefusedOnce(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"code":"insufficient_quota","message":"quota exhausted"}}`)
	}))
	defer srv.Close()

	slept := 0
	sleep := func(context.Context, time.Duration) bool { slept++; return true }
	c := &Config{Client: &llm.Client{API: "chat", BaseURL: srv.URL, APIKey: "k", Model: "m", MaxTokens: 64}, MaxLLMAttempts: 4, Sleep: sleep}
	attempts, _, err := c.streamStep(context.Background(), "LLM call", 4, []llm.Message{{Role: "user", Content: "hi"}}, nil, nil, nil, nil, nil)
	if err == nil || attempts != 1 || calls.Load() != 1 {
		t.Fatalf("quota 429 retried: attempts=%d httpCalls=%d err=%v", attempts, calls.Load(), err)
	}
	if slept != 0 {
		t.Fatalf("quota 429 slept %d times, want 0", slept)
	}

	// Connection refused (ECONNREFUSED) gets exactly one retry (a
	// provider restart / proxy auto-start race), then fails. Injected
	// transport error instead of dialing a real port, which can flake
	// in sandboxes (EPERM/EACCES, or the port being bound).
	slept = 0
	var refusedCalls atomic.Int32
	refusedErr := &net.OpError{Op: "dial", Net: "tcp", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}
	cRefused := &Config{
		Client: fakeBudgetClient(testRoundTripper(func(*http.Request) (*http.Response, error) {
			refusedCalls.Add(1)
			return nil, refusedErr
		})),
		MaxLLMAttempts: 4,
		Sleep:          sleep,
	}
	attempts, _, err = cRefused.streamStep(context.Background(), "LLM call", 4, []llm.Message{{Role: "user", Content: "hi"}}, nil, nil, nil, nil, nil)
	if err == nil || attempts != connectionRefusedMaxAttempts || refusedCalls.Load() != int32(connectionRefusedMaxAttempts) || slept != 1 {
		t.Fatalf("ECONNREFUSED: attempts=%d calls=%d slept=%d err=%v, want %d attempts and 1 sleep", attempts, refusedCalls.Load(), slept, err, connectionRefusedMaxAttempts)
	}
}

func TestStreamStepRetries503BodyWithConnectionRefused(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `upstream connect error or disconnect/reset before headers. reset reason: Connection refused`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, textSSE("recovered"))
	}))
	defer srv.Close()
	var delays []time.Duration
	c := &Config{
		Client:         &llm.Client{API: "chat", BaseURL: srv.URL, APIKey: "k", Model: "m", MaxTokens: 64},
		MaxLLMAttempts: 4,
		Sleep: func(_ context.Context, d time.Duration) bool {
			delays = append(delays, d)
			return true
		},
	}
	attempts, _, err := c.streamStep(context.Background(), "LLM call", 4, []llm.Message{{Role: "user", Content: "hi"}}, nil, nil, nil, nil, nil)
	if err != nil || attempts != 2 || calls.Load() != 2 {
		t.Fatalf("503 with refusal body: attempts=%d calls=%d err=%v, want 2 attempts", attempts, calls.Load(), err)
	}
	if len(delays) != 1 || delays[0] != 2*time.Second {
		t.Fatalf("sleep delays = %v, want [2s]", delays)
	}
}

func TestStreamStepBoundsDNSNotFoundRetries(t *testing.T) {
	dnsErr := &net.DNSError{Err: "no such host", Name: "api.example.invalid", IsNotFound: true}
	var calls atomic.Int32
	var delays []time.Duration
	c := &Config{
		Client: fakeBudgetClient(testRoundTripper(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, dnsErr
		})),
		MaxLLMAttempts: 20,
		Sleep: func(_ context.Context, d time.Duration) bool {
			delays = append(delays, d)
			return true
		},
	}
	attempts, _, err := c.streamStep(context.Background(), "LLM call", 0, []llm.Message{{Role: "user", Content: "hi"}}, nil, nil, nil, nil, nil)
	if err == nil || attempts != dnsNotFoundMaxAttempts || calls.Load() != int32(dnsNotFoundMaxAttempts) {
		t.Fatalf("DNS not-found attempts=%d calls=%d err=%v, want %d attempts", attempts, calls.Load(), err, dnsNotFoundMaxAttempts)
	}
	if want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}; !slices.Equal(delays, want) {
		t.Fatalf("DNS not-found delays = %v, want %v", delays, want)
	}

	// A smaller configured budget still wins over the DNS cap.
	calls.Store(0)
	delays = nil
	c.MaxLLMAttempts = 2
	attempts, _, err = c.streamStep(context.Background(), "LLM call", 0, []llm.Message{{Role: "user", Content: "hi"}}, nil, nil, nil, nil, nil)
	if err == nil || attempts != 2 || calls.Load() != 2 {
		t.Fatalf("DNS not-found with MaxLLMAttempts=2: attempts=%d calls=%d err=%v, want 2 attempts", attempts, calls.Load(), err)
	}
	if want := []time.Duration{2 * time.Second}; !slices.Equal(delays, want) {
		t.Fatalf("DNS not-found delays with MaxLLMAttempts=2 = %v, want %v", delays, want)
	}
}

func TestStreamStepRecoversFromBriefDNSOutage(t *testing.T) {
	dnsErr := &net.DNSError{Err: "no such host", Name: "api.example.invalid", IsNotFound: true}
	var calls atomic.Int32
	var delays []time.Duration
	c := &Config{
		Client: fakeBudgetClient(testRoundTripper(func(*http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				return nil, dnsErr
			}
			return budgetResponse(textSSE("recovered")), nil
		})),
		MaxLLMAttempts: 4,
		Sleep: func(_ context.Context, d time.Duration) bool {
			delays = append(delays, d)
			return true
		},
	}
	attempts, _, err := c.streamStep(context.Background(), "LLM call", 0, []llm.Message{{Role: "user", Content: "hi"}}, nil, nil, nil, nil, nil)
	if err != nil || attempts != 2 || calls.Load() != 2 {
		t.Fatalf("brief DNS outage: attempts=%d calls=%d err=%v, want recovery on attempt 2", attempts, calls.Load(), err)
	}
	if want := []time.Duration{2 * time.Second}; !slices.Equal(delays, want) {
		t.Fatalf("brief DNS outage delays = %v, want %v", delays, want)
	}
}

func TestMaxLLMAttemptsConfigCapsLLMRetries(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	c := &Config{Client: &llm.Client{BaseURL: srv.URL, APIKey: "fake", Model: "test"}, MaxLLMAttempts: 1}
	attempts, _, err := c.streamStep(context.Background(), "LLM call", 0, []llm.Message{{Role: "user", Content: "hi"}}, nil, nil, nil, nil, nil)
	if err == nil || attempts != 1 || calls.Load() != 1 {
		t.Fatalf("MaxLLMAttempts=1 still retried: attempts=%d calls=%d err=%v", attempts, calls.Load(), err)
	}
}
