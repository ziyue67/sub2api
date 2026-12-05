//go:build unit

package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestClaudeNonStreamSettlementGateway(t *testing.T) {
	t.Run("with idempotency key", func(t *testing.T) {
		testClaudeNonStreamSettlementGateway(t, "same-non-stream-request")
	})
	t.Run("without idempotency key", func(t *testing.T) {
		testClaudeNonStreamSettlementGateway(t, "")
	})
}

type claudeNonStreamReconciliationSpy struct {
	*issue985Billing
	entries chan service.ClaudeNonStreamUnsettled
}

func (b *claudeNonStreamReconciliationSpy) RecordClaudeNonStreamUnsettled(ctx context.Context, entry service.ClaudeNonStreamUnsettled) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.entries <- entry
	return nil
}

func TestClaudeNonStreamSettlementRecordsUncertainUsage(t *testing.T) {
	billing := &claudeNonStreamReconciliationSpy{issue985Billing: &issue985Billing{}, entries: make(chan service.ClaudeNonStreamUnsettled, 2)}
	testClaudeNonStreamUncertainUsage(t, billing)
	require.Empty(t, billing.snapshot())
	require.Len(t, billing.entries, 1)
	entry := <-billing.entries
	require.NotEmpty(t, entry.RequestID)
	require.Equal(t, int64(9302), entry.APIKeyID)
	require.Equal(t, int64(9303), entry.UserID)
	require.Equal(t, int64(9300), entry.GroupID)
	require.Equal(t, int64(9301), entry.AccountID)
	require.Equal(t, "claude-sonnet-4", entry.UpstreamModel)
	require.Equal(t, "provider-fixture-delayed-bill", entry.UpstreamRequestID)
	require.Equal(t, "X-Oneapi-Request-Id", entry.UpstreamRequestIDHeader)
	require.Equal(t, http.StatusOK, entry.UpstreamStatus)
	require.WithinDuration(t, time.Now(), entry.PricingAt, 5*time.Second)
	require.Equal(t, "final_usage_unavailable", entry.Reason)
}

func testClaudeNonStreamUncertainUsage(t *testing.T, billing service.UsageBillingRepository) {
	t.Helper()
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Oneapi-Request-Id", "provider-fixture-delayed-bill")
		w.Header().Set("Content-Length", "2048")
		_, _ = io.WriteString(w, `{"id":"msg_fixture","usage":`)
	}))
	t.Cleanup(upstream.Close)
	server, done := issue985Gateway(t, upstream.URL, billing, 9302)
	server.Client().Timeout = 5 * time.Second
	response, err := server.Client().Post(server.URL+"/v1/messages", "application/json", strings.NewReader(`{"model":"claude-sonnet-4","max_tokens":64,"messages":[{"role":"user","content":"fixture"}]}`))
	require.NoError(t, err)
	_ = response.Body.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("gateway did not record the uncertain outcome")
	}
	require.Equal(t, http.StatusBadGateway, response.StatusCode)
	require.Equal(t, int32(1), calls.Load())
}

func testClaudeNonStreamSettlementGateway(t *testing.T, key string) {
	previous := service.DefaultIdempotencyCoordinator()
	service.SetDefaultIdempotencyCoordinator(service.NewIdempotencyCoordinator(newUserMemoryIdempotencyRepoStub(), service.DefaultIdempotencyConfig()))
	t.Cleanup(func() { service.SetDefaultIdempotencyCoordinator(previous) })
	var calls atomic.Int32
	started := make(chan struct{})
	finish := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) != 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		close(started)
		select {
		case <-r.Context().Done():
			return
		case <-finish:
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "provider-fixture-nonstream")
		_, _ = io.WriteString(w, `{"id":"msg_fixture","type":"message","model":"claude-sonnet-4","stop_reason":"end_turn","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":5,"output_tokens":42}}`)
	}))
	t.Cleanup(upstream.Close)
	billing := &issue985Billing{}
	gateway, done := issue985Gateway(t, upstream.URL, billing, 9302)
	var finished bool
	t.Cleanup(func() {
		if !finished {
			close(finish)
		}
	})
	client := gateway.Client()
	client.Timeout = 4 * time.Second
	request := func(ctx context.Context) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, gateway.URL+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4","stream":false,"max_tokens":64,"messages":[{"role":"user","content":"fixture"}]}`))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		return client.Do(req)
	}
	ctx, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	firstError := make(chan error, 1)
	go func() {
		res, err := request(ctx)
		if res != nil {
			_ = res.Body.Close()
		}
		firstError <- err
	}()
	select {
	case <-started:
	case err := <-firstError:
		t.Fatalf("first request did not reach upstream: %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("first request did not reach upstream")
	}
	disconnect()
	require.ErrorIs(t, <-firstError, context.Canceled)
	requestCount := 1
	if key == "" {
		close(finish)
		finished = true
	} else {
		for i := 0; i < 2; i++ {
			response, err := request(t.Context())
			require.NoError(t, err)
			payload, err := io.ReadAll(response.Body)
			_ = response.Body.Close()
			require.NoError(t, err)
			require.Equal(t, http.StatusConflict, response.StatusCode, string(payload))
			requestCount++
			if i == 0 {
				close(finish)
				finished = true
			}
		}
	}
	for range requestCount {
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Fatal("gateway request failed to finish")
		}
	}
	require.Equal(t, int32(1), calls.Load())
	events := billing.snapshot()
	require.Len(t, events, 1)
	require.Equal(t, 42, events[0].Command.OutputTokens)
	require.Positive(t, events[0].Command.BalanceCost)
}
