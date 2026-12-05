CREATE TABLE claude_stream_unsettled (
    request_id VARCHAR(255) NOT NULL,
    api_key_id BIGINT NOT NULL,
    account_id BIGINT NOT NULL,
    upstream_model TEXT NOT NULL,
    upstream_request_id VARCHAR(128),
    upstream_request_id_header VARCHAR(64),
    pricing_at TIMESTAMPTZ NOT NULL,
    observed_output_tokens BIGINT NOT NULL CHECK (observed_output_tokens >= 0),
    client_disconnected BOOLEAN NOT NULL,
    observed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (request_id, api_key_id, account_id)
);

CREATE INDEX claude_stream_unsettled_account_time
    ON claude_stream_unsettled (account_id, observed_at DESC);
