//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type nonStreamSettlementLoopback struct {
	client *http.Client
	target *url.URL
	calls  int
}

func (u *nonStreamSettlementLoopback) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.calls++
	req = req.Clone(req.Context())
	req.URL = u.target
	return u.client.Do(req)
}

func (u *nonStreamSettlementLoopback) DoWithTLS(req *http.Request, proxy string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, accountID, concurrency)
}

func TestClaudeNonStreamSettlementAfterDisconnect(t *testing.T) {
	for _, tc := range []struct {
		name        string
		passthrough bool
		optedIn     bool
		cancel      bool
		response    string
		wantBilled  bool
		rejectClear bool
	}{
		{"normal_completion", false, true, false, `"usage":{"input_tokens":5,"output_tokens":42}`, true, false},
		{"disconnected", false, true, true, `"usage":{"input_tokens":5,"output_tokens":42}`, true, false},
		{"passthrough_disconnected", true, true, true, `"usage":{"input_tokens":5,"output_tokens":42}`, true, false},
		{"not_opted_in", true, false, true, `"usage":{"input_tokens":5,"output_tokens":42}`, false, false},
		{"missing_final_usage", true, true, true, `"usage":{"input_tokens":5}`, false, false},
		{"clear_thinking_recovery_then_disconnect", false, true, true, `"usage":{"input_tokens":5,"output_tokens":42}`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				if tc.rejectClear && gjson.GetBytes(body, "context_management.edits.0.type").String() == "clear_thinking_20251015" {
					w.Header().Set("X-Request-ID", "fixture-clear-rejected")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = fmt.Fprintf(w, `{"type":"error","error":{"type":"invalid_request_error","message":%q}}`, clearThinkingRejectionForTest)
					return
				}
				if tc.cancel {
					cancel()
					select {
					case <-r.Context().Done():
						return
					case <-time.After(25 * time.Millisecond):
					}
				}
				w.Header().Set("X-Request-ID", "fixture-non-stream")
				_, _ = io.WriteString(w, `{"id":"msg_fixture","type":"message","model":"claude-sonnet-4","stop_reason":"end_turn","content":[],`+tc.response+`}`)
			}))
			defer upstream.Close()
			target, err := url.Parse(upstream.URL)
			require.NoError(t, err)
			transport := &nonStreamSettlementLoopback{client: upstream.Client(), target: target}
			transport.client.Timeout = 3 * time.Second
			svc := newForwardPartialUsageServiceForTest(nil)
			svc.httpUpstream = transport
			gin.SetMode(gin.TestMode)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
			body := `{"model":"claude-sonnet-4","stream":false,"max_tokens":64,"messages":[{"role":"user","content":"fixture"}]}`
			wantCalls := 1
			if tc.rejectClear {
				body = `{"context_management":{"edits":[{"type":"clear_thinking_20251015"}]},` + body[1:]
				c.Request.Header.Set("anthropic-beta", claude.BetaContextManagement)
				wantCalls = 2
			}
			parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(body)), PlatformAnthropic)
			require.NoError(t, err)
			account := newAnthropicAPIKeyAccountForTest()
			if !tc.passthrough {
				account.Extra = nil
			}
			account.Credentials["base_url"] = "https://api.anthropic.com"
			if tc.optedIn {
				ctx = WithClaudeNonStreamSettlement(ctx, nil, time.Time{})
			}
			result, err := svc.Forward(ctx, c, account, parsed)
			require.Equal(t, wantCalls, transport.calls)
			if !tc.wantBilled {
				require.Error(t, err)
				require.Nil(t, result)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, 42, result.Usage.OutputTokens)
			require.Equal(t, tc.cancel, result.ClientDisconnect)
			logs := &openAIRecordUsageLogRepoStub{}
			billing := &simpleModeUsageBillingRepoStub{}
			billingSvc := newGatewayRecordUsageServiceWithBillingRepoForTest(logs, billing, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
			input := &RecordUsageInput{Result: result, APIKey: &APIKey{ID: 501, Quota: 100}, User: &User{ID: 601}, Account: account}
			require.NoError(t, billingSvc.RecordUsage(ctx, input))
			require.NoError(t, billingSvc.RecordUsage(ctx, input))
			require.Len(t, billing.seen, 1)
			require.Positive(t, billing.cmds[0].BalanceCost)
			require.Equal(t, 42, billing.cmds[0].OutputTokens)
		})
	}
}

func TestClaudeNonStreamSettlementClearThinkingRetryBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       int
		message      string
		thinking     string
		transportErr error
		passthrough  bool
		wantCalls    int
	}{
		{name: "unrelated 400", status: http.StatusBadRequest, message: "invalid max_tokens", wantCalls: 1},
		{name: "transport error", transportErr: io.ErrUnexpectedEOF, wantCalls: 1},
		{name: "5xx containing the same message", status: http.StatusServiceUnavailable, message: clearThinkingRejectionForTest, wantCalls: 1},
		{name: "passthrough", status: http.StatusBadRequest, message: clearThinkingRejectionForTest, passthrough: true, wantCalls: 1},
		{name: "explicit adaptive", status: http.StatusBadRequest, message: clearThinkingRejectionForTest, thinking: `"thinking":{"type":"adaptive"},`, wantCalls: 1},
		{name: "explicit null", status: http.StatusBadRequest, message: clearThinkingRejectionForTest, thinking: `"thinking":null,`, wantCalls: 1},
		{name: "repeated rejection", status: http.StatusBadRequest, message: clearThinkingRejectionForTest, wantCalls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newGinContextForClearThinkingTest()
			body := []byte(`{"model":"claude-opus-5","max_tokens":64,` + tc.thinking +
				`"context_management":{"edits":[{"type":"clear_thinking_20251015"}]},"messages":[{"role":"user","content":"fixture"}]}`)
			parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
			require.NoError(t, err)
			upstream := &httpUpstreamSequenceRecorder{errs: []error{tc.transportErr}}
			if tc.transportErr == nil {
				upstream.responses = []*http.Response{
					clearThinkingResponseForTest(tc.status, tc.message),
					clearThinkingResponseForTest(tc.status, tc.message),
				}
			}
			svc := newForwardPartialUsageServiceForTest(nil)
			svc.httpUpstream = upstream
			account := newAnthropicAPIKeyAccountForTest()
			delete(account.Credentials, "base_url")
			account.Extra["anthropic_passthrough"] = tc.passthrough
			ctx := WithClaudeNonStreamSettlement(c.Request.Context(), nil, time.Time{})
			result, err := svc.Forward(ctx, c, account, parsed)
			require.Error(t, err)
			require.Nil(t, result)
			require.Equal(t, tc.wantCalls, upstream.callCount)
		})
	}
}

func TestClaudeNonStreamSettlementClaimConcurrent(t *testing.T) {
	repo := newInMemoryIdempotencyRepo()
	coordinator := NewIdempotencyCoordinator(repo, DefaultIdempotencyConfig())
	const callers = 8
	results := make(chan error, callers)
	start := make(chan struct{})
	for range callers {
		go func() {
			<-start
			results <- coordinator.ClaimClaudeNonStreamSettlement(t.Context(), 12, "same-request", []byte("payload"))
		}()
	}
	close(start)
	winners := 0
	for range callers {
		if err := <-results; err == nil {
			winners++
		} else {
			require.ErrorIs(t, err, ErrIdempotencyKeyConflict)
		}
	}
	require.Equal(t, 1, winners)
	restarted := NewIdempotencyCoordinator(repo, DefaultIdempotencyConfig())
	require.ErrorIs(t, restarted.ClaimClaudeNonStreamSettlement(t.Context(), 12, "same-request", []byte("changed payload")), ErrIdempotencyKeyConflict)
	require.NoError(t, restarted.ClaimClaudeNonStreamSettlement(t.Context(), 13, "same-request", []byte("payload")))
	var unavailable *IdempotencyCoordinator
	require.ErrorIs(t, unavailable.ClaimClaudeNonStreamSettlement(t.Context(), 12, "new-request", []byte("payload")), ErrIdempotencyStoreUnavail)
}

func TestClaudeNonStreamSettlementOnlyDetachesLiveDispatch(t *testing.T) {
	parent, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(parent)
	req.Header.Set("Idempotency-Key", "client-claim")
	req.Header.Set("X-Idempotency-Key", "client-claim")
	out, stop, err := prepareClaudeNonStreamSettlementRequest(parent, req)
	require.NoError(t, err)
	defer stop()
	deadline, ok := out.Context().Deadline()
	require.True(t, ok)
	require.WithinDuration(t, time.Now().Add(ClaudeNonStreamSettlementTimeout), deadline, time.Second)
	require.Equal(t, ClaudeNonStreamSettlementTimeout, HTTPUpstreamResponseHeaderTimeoutFromContext(out.Context()))
	require.True(t, HTTPUpstreamRedirectsDisabled(out.Context()))
	require.Empty(t, out.Header.Get("Idempotency-Key"))
	require.Empty(t, out.Header.Get("X-Idempotency-Key"))
	disconnect()
	require.NoError(t, out.Context().Err())
	_, _, err = prepareClaudeNonStreamSettlementRequest(parent, req)
	require.ErrorIs(t, err, context.Canceled)
	stop()
	require.ErrorIs(t, out.Context().Err(), context.Canceled)
}
