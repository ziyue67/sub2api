CREATE TABLE claude_nonstream_unsettled (
    request_id VARCHAR(255) NOT NULL,
    api_key_id BIGINT NOT NULL,
    user_id BIGINT NOT NULL,
    group_id BIGINT NOT NULL,
    account_id BIGINT NOT NULL,
    upstream_model TEXT NOT NULL,
    upstream_request_id VARCHAR(128),
    upstream_request_id_header VARCHAR(64),
    upstream_status INTEGER,
    pricing_at TIMESTAMPTZ NOT NULL,
    observed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    reason TEXT NOT NULL CHECK (reason IN ('upstream_outcome_unknown', 'final_usage_unavailable')),
    PRIMARY KEY (request_id, api_key_id)
);

CREATE INDEX claude_nonstream_unsettled_account_time
    ON claude_nonstream_unsettled (account_id, observed_at DESC);
