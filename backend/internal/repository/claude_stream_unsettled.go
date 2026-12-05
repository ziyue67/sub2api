package repository

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *usageBillingRepository) RecordClaudeStreamUnsettled(ctx context.Context, entry service.ClaudeStreamUnsettled) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO claude_stream_unsettled
			(request_id, api_key_id, account_id, upstream_model, upstream_request_id,
			 upstream_request_id_header, pricing_at, observed_output_tokens, client_disconnected)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), $7, $8, $9)
		ON CONFLICT (request_id, api_key_id, account_id) DO NOTHING`,
		entry.RequestID, entry.APIKeyID, entry.AccountID, entry.UpstreamModel, entry.UpstreamRequestID,
		entry.UpstreamIDHeader, entry.PricingAt, entry.ObservedOutputTokens, entry.ClientDisconnected)
	return err
}
