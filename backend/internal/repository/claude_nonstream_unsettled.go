package repository

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *usageBillingRepository) RecordClaudeNonStreamUnsettled(ctx context.Context, entry service.ClaudeNonStreamUnsettled) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO claude_nonstream_unsettled
			(request_id, api_key_id, user_id, group_id, account_id, upstream_model,
			 upstream_request_id, upstream_request_id_header, upstream_status, pricing_at, reason)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''), NULLIF($9, 0), $10, $11)
		ON CONFLICT (request_id, api_key_id) DO NOTHING`,
		entry.RequestID, entry.APIKeyID, entry.UserID, entry.GroupID, entry.AccountID, entry.UpstreamModel,
		entry.UpstreamRequestID, entry.UpstreamRequestIDHeader, entry.UpstreamStatus, entry.PricingAt, entry.Reason)
	return err
}
