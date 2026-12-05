package service

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/tidwall/gjson"
)

const ClaudeNonStreamSettlementTimeout = 12 * time.Minute

const claudeNonStreamClaimTTL = 24 * time.Hour

type claudeNonStreamSettlementKey struct{}

type claudeNonStreamSettlementScope struct {
	apiKeyID, userID, groupID int64
	pricingAt                 time.Time
}

var ErrClaudeNonStreamFinalUsage = errors.New("final Anthropic non-stream response lacks output usage")

// ClaimClaudeNonStreamSettlement reserves one upstream dispatch per API key and
// client idempotency key. Never reclaim an ambiguous dispatch during the TTL.
// In particular, a server restart cannot turn a lost result into another charge.
func (c *IdempotencyCoordinator) ClaimClaudeNonStreamSettlement(ctx context.Context, apiKeyID int64, key string, body []byte) error {
	if c == nil || c.repo == nil {
		return ErrIdempotencyStoreUnavail
	}
	expires := time.Now().Add(claudeNonStreamClaimTTL)
	created, err := c.repo.CreateProcessing(ctx, &IdempotencyRecord{
		Scope:              "gateway.claude.nonstream." + strconv.FormatInt(apiKeyID, 10),
		IdempotencyKeyHash: HashIdempotencyKey(key),
		RequestFingerprint: HashUsageRequestPayload(body),
		Status:             IdempotencyStatusProcessing,
		LockedUntil:        &expires,
		ExpiresAt:          expires,
	})
	if err != nil {
		return ErrIdempotencyStoreUnavail.WithCause(err)
	}
	if !created {
		return ErrIdempotencyKeyConflict
	}
	return nil
}

// WithClaudeNonStreamSettlement marks an opted-in native Claude request.
func WithClaudeNonStreamSettlement(ctx context.Context, key *APIKey, pricingAt time.Time) context.Context {
	scope := claudeNonStreamSettlementScope{pricingAt: pricingAt}
	if key != nil {
		scope.apiKeyID, scope.userID = key.ID, key.UserID
		if key.GroupID != nil {
			scope.groupID = *key.GroupID
		}
	}
	return context.WithValue(ctx, claudeNonStreamSettlementKey{}, scope)
}

func claudeNonStreamSettlementEnabled(ctx context.Context, stream bool) bool {
	_, enabled := ctx.Value(claudeNonStreamSettlementKey{}).(claudeNonStreamSettlementScope)
	return !stream && enabled
}

// Detach only the outbound request, immediately before dispatch. Scheduling,
// local policy and callers that have already disconnected stay cancellable.
func prepareClaudeNonStreamSettlementRequest(ctx context.Context, req *http.Request) (*http.Request, context.CancelFunc, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	upstreamCtx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), ClaudeNonStreamSettlementTimeout)
	upstreamCtx = WithHTTPUpstreamResponseHeaderTimeout(upstreamCtx, ClaudeNonStreamSettlementTimeout)
	out := req.Clone(WithHTTPUpstreamRedirectsDisabled(upstreamCtx))
	// The client's key is for our reservation, not the upstream transport.
	out.Header.Del("Idempotency-Key")
	out.Header.Del("X-Idempotency-Key")
	out.GetBody = nil
	return out, cancel, nil
}

func validateClaudeNonStreamSettlementUsage(ctx context.Context, status int, body []byte) error {
	if !claudeNonStreamSettlementEnabled(ctx, false) {
		return nil
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return ErrClaudeNonStreamFinalUsage
	}
	usage := gjson.GetBytes(body, "usage")
	for _, field := range []string{"output_tokens", "input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens",
		"prompt_tokens", "prompt_cache_miss_tokens", "prompt_cache_hit_tokens", "cached_tokens",
		"cache_creation.ephemeral_5m_input_tokens", "cache_creation.ephemeral_1h_input_tokens", "server_tool_use.web_search_requests"} {
		tokenCount := usage.Get(field)
		if field != "output_tokens" && !tokenCount.Exists() {
			continue
		}
		if value, err := strconv.ParseInt(tokenCount.Raw, 10, strconv.IntSize); tokenCount.Type != gjson.Number || err != nil || value < 0 {
			return ErrClaudeNonStreamFinalUsage
		}
	}
	return nil
}
