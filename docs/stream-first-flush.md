# HTTP SSE first flush

Chat Completions and Responses record the first successful non-empty SSE flush observed by the gateway, relative to handler entry. This can include queue time or a heartbeat. It is neither an acknowledgement from the client nor model TTFT. Usage records expose `queue_timing.gateway_first_flush_ms` and the optional `stream_prewarmed` flag inside that object. Missing time means unmeasured. No migration is needed. Keep using the original token timing for TPS, scheduling and health checks.

Header-wait warm-up is opt-in. Example for a test group only:

```yaml
gateway:
  responses_warmup_ms: 1500
  chat_warmup_ms: 0
  stream_warmup_groups: "42"
  stream_warmup_accounts: ""
  stream_warmup_models: ""
```

Each delay is independent (350 to 30000 ms, default 0). Missing group allowlist or an out-of-range delay disables early comments. Lists are comma-separated, exact matches; blank account/model lists impose no additional filter. Set both delays to zero and restart to roll back. This does not disable existing keepalives.

Only transports reporting a successful WroteRequest can trigger the early SSE comment while waiting for headers. No synthetic response ID or model event is generated. HTTP status is fixed after the comment; late errors can only be sent in-stream. Clients and proxies may ignore or buffer comments. Verify via a test group before rollout, including 429 failover, terminal errors, disconnect settlement, first-output time and success rate. WebSockets and non-stream requests are outside this feature.
