package service

import (
	"context"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

// ClaudeNonStreamUnsettled contains evidence for reconciling a dispatched
// request whose actual usage was unavailable. It is never a billing command.
type ClaudeNonStreamUnsettled struct {
	RequestID               string
	APIKeyID                int64
	UserID                  int64
	GroupID                 int64
	AccountID               int64
	UpstreamModel           string
	UpstreamRequestID       string
	UpstreamRequestIDHeader string
	UpstreamStatus          int
	PricingAt               time.Time
	Reason                  string
}

type claudeNonStreamUnsettledWriter interface {
	RecordClaudeNonStreamUnsettled(context.Context, ClaudeNonStreamUnsettled) error
}

func (s *GatewayService) recordUnsettledClaudeNonStream(ctx context.Context, account *Account, model string, resp *http.Response, reason string) {
	scope, ok := ctx.Value(claudeNonStreamSettlementKey{}).(claudeNonStreamSettlementScope)
	if !ok || scope.apiKeyID <= 0 {
		return
	}
	entry := ClaudeNonStreamUnsettled{
		RequestID:     resolveUsageBillingRequestID(ctx, ""),
		APIKeyID:      scope.apiKeyID,
		UserID:        scope.userID,
		GroupID:       scope.groupID,
		AccountID:     account.ID,
		UpstreamModel: model,
		PricingAt:     scope.pricingAt,
		Reason:        reason,
	}
	if resp != nil {
		entry.UpstreamStatus = resp.StatusCode
		header := UpstreamRequestIDHeaderName(account)
		if header == "" {
			header = "X-Oneapi-Request-Id"
		}
		values := resp.Header.Values(header)
		if len(values) == 1 && ProviderProfitRequestIDUsable(values[0]) {
			entry.UpstreamRequestID, entry.UpstreamRequestIDHeader = values[0], header
		}
	}
	if writer, ok := s.usageBillingRepo.(claudeNonStreamUnsettledWriter); ok {
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := writer.RecordClaudeNonStreamUnsettled(writeCtx, entry); err != nil {
			logger.FromContext(ctx).Error("gateway.claude_nonstream_reconciliation_write_failed",
				zap.String("request_id", entry.RequestID), zap.Int64("account_id", entry.AccountID),
				zap.String("upstream_request_id", entry.UpstreamRequestID), zap.String("reason", entry.Reason), zap.Error(err))
		}
	}
}
