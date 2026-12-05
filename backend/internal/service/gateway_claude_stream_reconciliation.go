package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

func (st *anthropicCompatStream) missingFinalOutputUsage() bool {
	if st.endingUsageSeen || (st.sawTerminal && st.finalUsageSeen) {
		return false
	}
	return st.usageSeen
}

// recoverBufferedEndingUsage uses a complete usage object from a frame whose
// trailing blank line was lost. It only updates billing and never relays the frame.
func (st *anthropicCompatStream) recoverBufferedEndingUsage(lines []string, usage *ClaudeUsage) {
	if len(lines) == 0 || st.endingUsageSeen || usage == nil {
		return
	}
	var data []string
	for _, line := range lines {
		if strings.HasPrefix(line, "event:") && strings.TrimSpace(strings.TrimPrefix(line, "event:")) != "message_delta" {
			return
		}
		if value, ok := extractAnthropicSSEDataLine(line); ok {
			data = append(data, value)
		}
	}
	raw := strings.Join(data, "\n")
	var event struct {
		Type  string `json:"type"`
		Delta struct {
			StopReason string `json:"stop_reason"`
		} `json:"delta"`
		Usage struct {
			OutputTokens *int `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal([]byte(raw), &event) != nil || event.Type != "message_delta" ||
		strings.TrimSpace(event.Delta.StopReason) == "" || event.Usage.OutputTokens == nil || *event.Usage.OutputTokens < 0 {
		return
	}
	parseSSEUsagePassthrough(raw, usage)
	usage.OutputTokens = *event.Usage.OutputTokens
	st.usageSeen, st.outputUsageSeen, st.finalUsageSeen, st.endingUsageSeen = true, true, true, true
}

// ClaudeStreamUnsettled links a partial usage bill to the provider's later receipt.
type ClaudeStreamUnsettled struct {
	RequestID, UpstreamModel            string
	UpstreamRequestID, UpstreamIDHeader string
	APIKeyID, AccountID                 int64
	PricingAt                           time.Time
	ObservedOutputTokens                int
	ClientDisconnected                  bool
}

type claudeStreamUnsettledWriter interface {
	RecordClaudeStreamUnsettled(context.Context, ClaudeStreamUnsettled) error
}

func (s *GatewayService) recordUnsettledClaudeStream(ctx context.Context, account *Account, result *ForwardResult, log *UsageLog, pricingAt time.Time) {
	if !result.Stream || !result.claudeStreamUsageIncomplete {
		return
	}
	writer, ok := s.usageBillingRepo.(claudeStreamUnsettledWriter)
	if !ok {
		return
	}
	upstreamModel := result.UpstreamModel
	if upstreamModel == "" {
		upstreamModel = result.Model
	}
	id, header := claudeStreamReceiptID(account, result.UpstreamHeaders)
	entry := ClaudeStreamUnsettled{
		RequestID: log.RequestID, APIKeyID: log.APIKeyID, AccountID: account.ID,
		UpstreamModel: upstreamModel, UpstreamRequestID: id, UpstreamIDHeader: header,
		PricingAt: pricingAt, ObservedOutputTokens: log.OutputTokens, ClientDisconnected: result.ClientDisconnect,
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := writer.RecordClaudeStreamUnsettled(writeCtx, entry); err != nil {
		logger.FromContext(ctx).Error("gateway.claude_stream_reconciliation_write_failed",
			zap.String("request_id", entry.RequestID), zap.Int64("account_id", entry.AccountID), zap.Error(err))
	}
}

func claudeStreamReceiptID(account *Account, headers http.Header) (string, string) {
	name := UpstreamRequestIDHeaderName(account)
	if name != "" {
		if values := headers.Values(name); len(values) == 1 && ProviderProfitRequestIDUsable(values[0]) {
			return values[0], name
		}
		return "", ""
	}
	// Only use known provider response IDs for pending reconciliation. This
	// does not change the ID used to deduplicate customer charges.
	for _, name := range []string{"X-Oneapi-Request-Id", "New-Api-Request-Id", ProviderUsageIDHeader, "Request-Id", "X-Request-Id"} {
		if values := headers.Values(name); len(values) == 1 && ProviderProfitRequestIDUsable(values[0]) {
			return values[0], name
		}
	}
	return "", ""
}
