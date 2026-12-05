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
		req.Header.Set("Idempotency-Key", "same-non-stream-request")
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
	for i := 0; i < 2; i++ {
		response, err := request(t.Context())
		require.NoError(t, err)
		payload, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusConflict, response.StatusCode, string(payload))
		if i == 0 {
			close(finish)
			finished = true
		}
	}
	for range 3 {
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
