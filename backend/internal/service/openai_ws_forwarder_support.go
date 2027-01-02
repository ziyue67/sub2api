package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (s *OpenAIGatewayService) isOpenAIWSGeneratePrewarmEnabled() bool {
	return s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIWS.PrewarmGenerateEnabled
}

// performOpenAIWSGeneratePrewarm 在 WSv2 下执行可选的 generate=false 预热。
// 预热默认关闭，仅在配置开启后生效；失败时按可恢复错误回退到 HTTP。
func (s *OpenAIGatewayService) performOpenAIWSGeneratePrewarm(
	ctx context.Context,
	lease *openAIWSConnLease,
	decision OpenAIWSProtocolDecision,
	payload map[string]any,
	previousResponseID string,
	reqBody map[string]any,
	account *Account,
	stateStore OpenAIWSStateStore,
	groupID int64,
) error {
	if s == nil {
		return nil
	}
	if lease == nil || account == nil {
		logOpenAIWSModeInfo("prewarm_skip reason=invalid_state has_lease=%v has_account=%v", lease != nil, account != nil)
		return nil
	}
	connID := strings.TrimSpace(lease.ConnID())
	if !s.isOpenAIWSGeneratePrewarmEnabled() {
		return nil
	}
	if decision.Transport != OpenAIUpstreamTransportResponsesWebsocketV2 {
		logOpenAIWSModeInfo(
			"prewarm_skip account_id=%d conn_id=%s reason=transport_not_v2 transport=%s",
			account.ID,
			connID,
			normalizeOpenAIWSLogValue(string(decision.Transport)),
		)
		return nil
	}
	if strings.TrimSpace(previousResponseID) != "" {
		logOpenAIWSModeInfo(
			"prewarm_skip account_id=%d conn_id=%s reason=has_previous_response_id previous_response_id=%s",
			account.ID,
			connID,
			truncateOpenAIWSLogValue(previousResponseID, openAIWSIDValueMaxLen),
		)
		return nil
	}
	if lease.IsPrewarmed() {
		logOpenAIWSModeInfo("prewarm_skip account_id=%d conn_id=%s reason=already_prewarmed", account.ID, connID)
		return nil
	}
	if NeedsToolContinuation(reqBody) {
		logOpenAIWSModeInfo("prewarm_skip account_id=%d conn_id=%s reason=tool_continuation", account.ID, connID)
		return nil
	}
	prewarmStart := time.Now()
	logOpenAIWSModeInfo("prewarm_start account_id=%d conn_id=%s", account.ID, connID)

	prewarmPayload := make(map[string]any, len(payload)+1)
	for k, v := range payload {
		prewarmPayload[k] = v
	}
	prewarmPayload["generate"] = false
	prewarmPayloadJSON := payloadAsJSONBytes(prewarmPayload)
	// wsjson.Write adds a newline. The extra generate=false field may exceed
	// the limit even when the validated main request fits exactly.
	if decision.Reason == openAIOAuthWSSSEAccelerationReason && int64(len(prewarmPayloadJSON))+1 > s.openAIWSSSEMaxPayloadBytes() {
		return errOpenAIWSSSEPayloadTooLarge
	}

	if err := s.acquireOpenAIRPMForSend(ctx, account); err != nil {
		return err
	}
	if err := lease.WriteJSONWithContextTimeout(ctx, prewarmPayload, s.openAIWSWriteTimeout()); err != nil {
		lease.MarkBroken()
		logOpenAIWSModeInfo(
			"prewarm_write_fail account_id=%d conn_id=%s cause=%s",
			account.ID,
			connID,
			truncateOpenAIWSLogValue(err.Error(), openAIWSLogValueMaxLen),
		)
		return wrapOpenAIWSFallback("prewarm_write", err)
	}
	logOpenAIWSModeInfo("prewarm_write_sent account_id=%d conn_id=%s payload_bytes=%d", account.ID, connID, len(prewarmPayloadJSON))

	prewarmResponseID := ""
	prewarmEventCount := 0
	prewarmTerminalCount := 0
	for {
		message, readErr := lease.ReadMessageWithContextTimeout(ctx, s.openAIWSReadTimeout())
		if readErr != nil {
			lease.MarkBroken()
			closeStatus, closeReason := summarizeOpenAIWSReadCloseError(readErr)
			logOpenAIWSModeInfo(
				"prewarm_read_fail account_id=%d conn_id=%s close_status=%s close_reason=%s cause=%s events=%d",
				account.ID,
				connID,
				closeStatus,
				closeReason,
				truncateOpenAIWSLogValue(readErr.Error(), openAIWSLogValueMaxLen),
				prewarmEventCount,
			)
			return wrapOpenAIWSFallback("prewarm_"+classifyOpenAIWSReadFallbackReason(readErr), readErr)
		}

		eventType, eventResponseID, _ := parseOpenAIWSEventEnvelope(message)
		if eventType == "" {
			continue
		}
		prewarmEventCount++
		if prewarmResponseID == "" && eventResponseID != "" {
			prewarmResponseID = eventResponseID
		}
		if prewarmEventCount <= openAIWSPrewarmEventLogHead || eventType == "error" || isOpenAIWSTerminalEvent(eventType) {
			logOpenAIWSModeInfo(
				"prewarm_event account_id=%d conn_id=%s idx=%d type=%s bytes=%d",
				account.ID,
				connID,
				prewarmEventCount,
				truncateOpenAIWSLogValue(eventType, openAIWSLogValueMaxLen),
				len(message),
			)
		}

		if openAIWSModelFailureStatus(account, message) != 0 {
			model, _ := payload["model"].(string)
			s.handleOpenAIWSModelFailure(ctx, account, model, message)
			lease.MarkBroken()
			return &openAIWSModelRejectionError{payload: append([]byte(nil), message...)}
		}
		if eventType == "error" {
			errCodeRaw, errTypeRaw, errMsgRaw := parseOpenAIWSErrorEventFields(message)
			prewarmModel, _ := reqBody["model"].(string)
			s.persistOpenAIWSRateLimitSignal(openAI429LeaseObservation(ctx, lease), account, lease.HandshakeHeaders(), message, errCodeRaw, errTypeRaw, errMsgRaw, prewarmModel)
			errMsg := strings.TrimSpace(errMsgRaw)
			if errMsg == "" {
				errMsg = "OpenAI websocket prewarm error"
			}
			fallbackReason, canFallback := classifyOpenAIWSErrorEventFromRaw(errCodeRaw, errTypeRaw, errMsgRaw)
			errCode, errType, errMessage := summarizeOpenAIWSErrorEventFieldsFromRaw(errCodeRaw, errTypeRaw, errMsgRaw)
			logOpenAIWSModeInfo(
				"prewarm_error_event account_id=%d conn_id=%s idx=%d fallback_reason=%s can_fallback=%v err_code=%s err_type=%s err_message=%s",
				account.ID,
				connID,
				prewarmEventCount,
				truncateOpenAIWSLogValue(fallbackReason, openAIWSLogValueMaxLen),
				canFallback,
				errCode,
				errType,
				errMessage,
			)
			lease.MarkBroken()
			if canFallback {
				return wrapOpenAIWSFallback("prewarm_"+fallbackReason, errors.New(errMsg))
			}
			return wrapOpenAIWSFallback("prewarm_error_event", errors.New(errMsg))
		}

		if isOpenAIWSTerminalEvent(eventType) {
			prewarmTerminalCount++
			break
		}
	}

	lease.MarkPrewarmed()
	if prewarmResponseID != "" && stateStore != nil {
		ttl := s.openAIWSResponseStickyTTL()
		logOpenAIWSBindResponseAccountWarn(groupID, account.ID, prewarmResponseID, stateStore.BindResponseAccount(ctx, groupID, prewarmResponseID, account.ID, ttl))
		stateStore.BindResponseConn(prewarmResponseID, lease.ConnID(), ttl)
	}
	logOpenAIWSModeInfo(
		"prewarm_done account_id=%d conn_id=%s response_id=%s events=%d terminal_events=%d duration_ms=%d",
		account.ID,
		connID,
		truncateOpenAIWSLogValue(prewarmResponseID, openAIWSIDValueMaxLen),
		prewarmEventCount,
		prewarmTerminalCount,
		time.Since(prewarmStart).Milliseconds(),
	)
	return nil
}

func payloadAsJSON(payload map[string]any) string {
	return string(payloadAsJSONBytes(payload))
}

func payloadAsJSONBytes(payload map[string]any) []byte {
	if len(payload) == 0 {
		return []byte("{}")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return []byte("{}")
	}
	return body
}

func isOpenAIWSTerminalEvent(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		return true
	default:
		return false
	}
}

func normalizeOpenAIWSTerminalEvent(eventType string) string {
	switch strings.TrimSpace(eventType) {
	case "response.completed":
		return "response.completed"
	case "response.done":
		return "response.done"
	case "response.failed":
		return "response.failed"
	case "response.incomplete":
		return "response.incomplete"
	case "response.cancelled", "response.canceled":
		return "response.cancelled"
	default:
		return ""
	}
}

// markOpenAIWSClientVisibleFailure records only terminal/error protocol events
// that were delivered to the client. Callers invoke it only after any hidden
// failover/recovery decision and a successful downstream write.
func markOpenAIWSClientVisibleFailure(c *gin.Context, eventType string, payload []byte, upstream ...*OpsUpstreamWSFailure) {
	eventType = strings.TrimSpace(eventType)
	if eventType != "error" && eventType != "response.failed" {
		return
	}
	prefix := "error"
	if eventType == "response.failed" {
		prefix = "response.error"
	}
	code := strings.TrimSpace(gjson.GetBytes(payload, prefix+".code").String())
	errType := strings.TrimSpace(gjson.GetBytes(payload, prefix+".type").String())
	message := strings.TrimSpace(gjson.GetBytes(payload, prefix+".message").String())
	if eventType == "response.failed" && code == "" && errType == "" && message == "" {
		prefix = "error"
		code = strings.TrimSpace(gjson.GetBytes(payload, prefix+".code").String())
		errType = strings.TrimSpace(gjson.GetBytes(payload, prefix+".type").String())
		message = strings.TrimSpace(gjson.GetBytes(payload, prefix+".message").String())
	}
	status := int(gjson.GetBytes(payload, prefix+".status_code").Int())
	if status == 0 {
		status = int(gjson.GetBytes(payload, prefix+".status").Int())
	}
	if status == 0 && eventType == "error" {
		status = int(gjson.GetBytes(payload, "status").Int())
	}
	if status == 0 {
		status = openAIWSErrorHTTPStatusFromRaw(code, errType)
	}
	if errType == "" {
		errType = "upstream_error"
	}
	if code == "" {
		code = strings.ReplaceAll(eventType, ".", "_")
	}
	if message == "" {
		message = "upstream websocket request failed"
	}
	requestScoped := IsUpstreamContextRejection(status, payload)
	if requestScoped {
		status, errType, code = http.StatusBadRequest, "invalid_request_error", "context_length_exceeded"
	}
	var origin *OpsUpstreamWSFailure
	if len(upstream) > 0 {
		origin = upstream[0]
	}
	MarkOpsStreamErrorValue(c, OpsStreamError{
		ErrType: errType, Code: code, Message: message, IntendedStatus: status,
		CountTowardsSLA: !requestScoped, RequestScoped: requestScoped, UpstreamWSFailure: origin,
	})
}

func openAIWSPayloadTransientStatus(payload []byte) int {
	if len(payload) == 0 {
		return 0
	}
	status := int(gjson.GetBytes(payload, "response.error.status_code").Int())
	if status == 0 {
		status = int(gjson.GetBytes(payload, "response.error.status").Int())
	}
	if status == 0 {
		status = int(gjson.GetBytes(payload, "error.status_code").Int())
	}
	if status == 0 {
		status = int(gjson.GetBytes(payload, "error.status").Int())
	}
	if IsUpstreamContextRejection(status, payload) {
		return 0
	}
	if shouldCooldownOpenAITransientUpstreamError(status, payload) {
		return status
	}
	if status != 0 {
		return 0
	}
	code := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "response.error.code").String()))
	errType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "response.error.type").String()))
	if code == "" {
		code = strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "error.code").String()))
	}
	if errType == "" {
		errType = strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "error.type").String()))
	}
	switch {
	case code == "server_is_overloaded", code == "slow_down":
		return http.StatusServiceUnavailable
	case strings.Contains(code, "server_error"),
		strings.Contains(code, "internal_error"),
		strings.Contains(code, "upstream_error"),
		strings.Contains(errType, "server_error"),
		strings.Contains(errType, "internal_error"),
		strings.Contains(errType, "upstream_error"):
		return http.StatusInternalServerError
	default:
		return 0
	}
}

// openAIWSForwardStreamPhaseContext stamps the temp-unsched phase for a websocket
// event. Before any client output, the default pre-stream phase still lets every
// rule match. After output has started, legacy mid-stream statuses keep their
// historical behavior and generic 500/502 failures require an explicit after_stream rule.
func openAIWSForwardStreamPhaseContext(ctx context.Context, outputStarted bool, payload []byte) context.Context {
	if !outputStarted {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return withTempUnschedStreamPhase(ctx, openAIWSOutputStartedStreamPhase(payload))
}

func openAIWSOutputStartedStreamPhase(payload []byte) tempUnschedStreamPhase {
	message := extractOpenAISSEErrorMessage(payload)
	switch openAIStreamFailureStatus(payload, message) {
	case http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusServiceUnavailable, 529:
		return tempUnschedPhaseMidStreamLegacy
	case http.StatusForbidden:
		if openAIStream403AccountFailure(payload, message) {
			return tempUnschedPhaseMidStreamLegacy
		}
	}
	switch openAIWSPayloadTransientStatus(payload) {
	case http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusServiceUnavailable, 529:
		return tempUnschedPhaseMidStreamLegacy
	default:
		return tempUnschedPhaseMidStreamOptIn
	}
}

func (s *OpenAIGatewayService) handleOpenAIWSTerminalTransientFailure(ctx context.Context, account *Account, canonicalModel string, headers http.Header, payload []byte) string {
	eventType, _, _ := parseOpenAIWSEventEnvelope(payload)
	terminalEvent := normalizeOpenAIWSTerminalEvent(eventType)
	if terminalEvent != "response.failed" {
		return terminalEvent
	}
	s.handleOpenAIWSFailureAccountSideEffects(ctx, account, canonicalModel, headers, payload)
	return terminalEvent
}

// The result reports a handled model rejection; other account side effects do
// not authorize the new model-failure replay path.
func (s *OpenAIGatewayService) handleOpenAIWSErrorEventTransientFailure(ctx context.Context, account *Account, canonicalModel string, headers http.Header, payload []byte) bool {
	eventType, _, _ := parseOpenAIWSEventEnvelope(payload)
	if eventType != "error" {
		return false
	}
	if IsUpstreamContextRejection(openAIStreamFailureStatus(payload, extractOpenAISSEErrorMessage(payload)), payload) {
		return false
	}
	if openAIWSModelFailureStatus(account, payload) != 0 {
		return s.handleOpenAIWSModelFailure(ctx, account, canonicalModel, payload)
	}
	s.rateLimitService.observeQualityStatus(ctx, account, openAIStreamFailureStatus(payload, extractOpenAISSEErrorMessage(payload)))
	status := openAIWSPayloadTransientStatus(payload)
	if status != 0 {
		if status == http.StatusTooManyRequests {
			ctx = context.WithValue(ctx, openAI429WeeklyHeadersKey{}, headers)
			headers = openAIWSSemantic429Headers(account, canonicalModel, headers)
		}
		s.handleOpenAIAccountUpstreamError(ctx, account, status, headers, payload, canonicalModel)
	}
	return false
}

// handleOpenAIWSFailureAccountSideEffects applies both structured credential
// failures and transient failures. Its return value lets stream callers avoid
// applying the same transition twice for an error/response.failed pair.
func (s *OpenAIGatewayService) handleOpenAIWSFailureAccountSideEffects(ctx context.Context, account *Account, canonicalModel string, headers http.Header, payload []byte) bool {
	message := extractOpenAISSEErrorMessage(payload)
	status := openAIStreamFailureStatus(payload, message)
	if IsUpstreamContextRejection(status, payload) {
		return false
	}
	if openAIWSModelFailureStatus(account, payload) != 0 {
		return s.handleOpenAIWSModelFailure(ctx, account, canonicalModel, payload)
	}
	s.rateLimitService.observeQualityStatus(ctx, account, status)
	switch status {
	case http.StatusUnauthorized, http.StatusTooManyRequests, 529:
		s.handleOpenAIStreamTerminalAccountSideEffectsWithContext(ctx, account, payload, message, headers, canonicalModel)
		return true
	case http.StatusForbidden:
		if !openAIStream403AccountFailure(payload, message) {
			return false
		}
		s.handleOpenAIStreamTerminalAccountSideEffectsWithContext(ctx, account, payload, message, headers, canonicalModel)
		return true
	}

	status = openAIWSPayloadTransientStatus(payload)
	if status == 0 {
		return false
	}
	s.handleOpenAIAccountUpstreamError(ctx, account, status, headers, payload, canonicalModel)
	return true
}

func (s *OpenAIGatewayService) handleOpenAIWSDialTransientFailure(ctx context.Context, account *Account, canonicalModel string, err error) {
	var dialErr *openAIWSDialError
	if errors.As(err, &dialErr) && dialErr != nil {
		s.rateLimitService.observeQualityStatus(ctx, account, dialErr.StatusCode)
	}
	if !errors.As(err, &dialErr) || dialErr == nil {
		return
	}
	// Credential health is independent of whether this turn can be handed to
	// another account. A bare/proxy/policy 401 is not credential evidence.
	if !isOpenAIExplicitAccountCredential401(dialErr.StatusCode, dialErr.ResponseHeaders, dialErr.ResponseBody) &&
		!shouldCooldownOpenAITransientUpstreamError(dialErr.StatusCode, dialErr.ResponseBody) {
		return
	}
	s.handleOpenAIAccountUpstreamError(ctx, account, dialErr.StatusCode, dialErr.ResponseHeaders, dialErr.ResponseBody, canonicalModel)
}

func recordOpenAIWSDialOpsError(c *gin.Context, account *Account, statusCode int, err error, respHeaders http.Header, respBody []byte, passthrough bool) {
	if c == nil || account == nil || err == nil {
		return
	}
	safeErr := sanitizeUpstreamErrorMessage(err.Error())
	upstreamBody := strings.TrimSpace(string(respBody))
	setOpsUpstreamError(c, statusCode, safeErr, upstreamBody)
	kind := "http_error"
	if statusCode <= 0 {
		kind = "request_error"
	}
	upstreamReqID := ""
	if respHeaders != nil {
		upstreamReqID = strings.TrimSpace(respHeaders.Get("x-request-id"))
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:              opsUpstreamProxyID(account),
		ProxyName:            opsUpstreamProxyName(account),
		Platform:             account.Platform,
		AccountID:            account.ID,
		AccountName:          account.Name,
		UpstreamStatusCode:   statusCode,
		UpstreamRequestID:    upstreamReqID,
		UpstreamResponseBody: upstreamBody,
		Passthrough:          passthrough,
		Kind:                 kind,
		Message:              safeErr,
	})
}

func isOpenAIWSDialUnsupportedStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUpgradeRequired, http.StatusNotImplemented:
		return true
	default:
		return false
	}
}

// handleOpenAIWSIngressDialFailure classifies an upstream WebSocket dial/acquire
// failure, applies account health/cooldown side effects and Ops attribution, and
// returns *UpstreamFailoverError when cross-account failover is safe
// (passthrough dial or ctx_pool turn 1 before any bytes are sent upstream).
func (s *OpenAIGatewayService) handleOpenAIWSIngressDialFailure(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	canonicalModel string,
	err error,
	allowCrossAccountFailover bool,
	passthrough bool,
) (error, bool) {
	if err == nil {
		return nil, false
	}
	if isOpenAIWSSessionPreempted(ctx) {
		return errOpenAIWSSessionPreempted, true
	}
	if isClientCanceledTransportError(ctx, err) || errors.Is(err, context.Canceled) || (ctx != nil && ctx.Err() != nil) {
		var dialErr *openAIWSDialError
		if errors.As(err, &dialErr) && dialErr != nil && isOpenAIExplicitAccountCredential401(dialErr.StatusCode, dialErr.ResponseHeaders, dialErr.ResponseBody) {
			s.handleOpenAIWSDialTransientFailure(ctx, account, canonicalModel, err)
		}
		return err, true
	}
	if errors.Is(err, errOpenAIWSPreferredConnUnavailable) {
		return NewOpenAIWSClientCloseError(
			coderws.StatusPolicyViolation,
			"upstream continuation connection is unavailable; please restart the conversation",
			err,
		), true
	}
	if errors.Is(err, errOpenAIWSConnQueueFull) {
		return NewOpenAIWSClientCloseError(
			coderws.StatusTryAgainLater,
			"upstream websocket is busy, please retry later",
			err,
		), true
	}

	var dialErr *openAIWSDialError
	isDialErr := errors.As(err, &dialErr) && dialErr != nil
	if !isDialErr {
		if errors.Is(err, context.DeadlineExceeded) {
			return NewOpenAIWSClientCloseError(
				coderws.StatusTryAgainLater,
				"upstream websocket is busy, please retry later",
				err,
			), true
		}
		return err, false
	}

	statusCode := dialErr.StatusCode
	respHeaders := dialErr.ResponseHeaders
	respBody := dialErr.ResponseBody

	if statusCode == http.StatusTooManyRequests {
		recordOpenAIWSDialOpsError(c, account, statusCode, err, respHeaders, respBody, passthrough)
		// HTTP 429 during WS handshake carries the real 429 response headers and body;
		// pass both directly to handleOpenAIAccountUpstreamError (do NOT route through
		// persistOpenAIWSRateLimitSignal, which strips headers when responseBody is non-empty).
		shouldDisable := s.handleOpenAIAccountUpstreamError(ctx, account, http.StatusTooManyRequests, respHeaders, respBody, canonicalModel)
		failure := s.newOpenAIAccountFailoverError(account, http.StatusTooManyRequests, respHeaders, respBody, strings.TrimSpace(err.Error()), shouldDisable, false)
		failure.openaiWSExplicitAccountRejection = isOpenAIExplicitQuota429(statusCode, respHeaders, respBody)
		return failure, true
	}

	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		recordOpenAIWSDialOpsError(c, account, statusCode, err, respHeaders, respBody, passthrough)
		if isOpenAIExplicitAccountCredential401(statusCode, respHeaders, respBody) {
			s.handleOpenAIWSDialTransientFailure(ctx, account, canonicalModel, err)
			failure := s.newOpenAIHTTPAccountFailoverError(account, statusCode, respHeaders, respBody, "Upstream account credentials rejected", true, false)
			failure.openaiWSExplicitAccountRejection = true
			return failure, true
		}
		shouldDisable := s.handleOpenAIAccountUpstreamError(ctx, account, statusCode, respHeaders, respBody, canonicalModel)
		if allowCrossAccountFailover {
			return s.newOpenAIAccountFailoverError(account, statusCode, respHeaders, respBody, strings.TrimSpace(err.Error()), shouldDisable, false), true
		}
		return NewOpenAIWSClientCloseError(
			coderws.StatusPolicyViolation,
			"upstream websocket authentication failed",
			err,
		), true
	}

	if isOpenAIWSDialUnsupportedStatus(statusCode) {
		recordOpenAIWSDialOpsError(c, account, statusCode, err, respHeaders, respBody, passthrough)
		if allowCrossAccountFailover {
			return s.newOpenAIAccountFailoverError(account, statusCode, respHeaders, respBody, strings.TrimSpace(err.Error()), false, false), true
		}
		return err, false
	}

	if statusCode >= http.StatusInternalServerError || statusCode == 529 {
		recordOpenAIWSDialOpsError(c, account, statusCode, err, respHeaders, respBody, passthrough)
		shouldDisable := s.handleOpenAIAccountUpstreamError(ctx, account, statusCode, respHeaders, respBody, canonicalModel)
		if allowCrossAccountFailover {
			return s.newOpenAIAccountFailoverError(account, statusCode, respHeaders, respBody, strings.TrimSpace(err.Error()), shouldDisable, false), true
		}
		return err, false
	}

	if statusCode > 0 {
		// Non-retryable 4xx (e.g. 400): apply transient cooldown only if body qualifies,
		// record Ops upstream error, and let caller map to client close without failover.
		recordOpenAIWSDialOpsError(c, account, statusCode, err, respHeaders, respBody, passthrough)
		s.handleOpenAIWSDialTransientFailure(ctx, account, canonicalModel, err)
		return err, false
	}

	// Transport/network/dial-timeout failure (statusCode == 0) while client ctx is alive.
	if allowCrossAccountFailover {
		return s.handleOpenAIUpstreamTransportError(ctx, c, account, err, passthrough), true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return NewOpenAIWSClientCloseError(
			coderws.StatusTryAgainLater,
			"upstream websocket is busy, please retry later",
			err,
		), true
	}
	return err, false
}

func isOpenAIWSTokenEvent(eventType string) bool {
	eventType = strings.TrimSpace(eventType)
	if eventType == "" {
		return false
	}
	switch eventType {
	case "response.created", "response.in_progress", "response.output_item.added", "response.output_item.done":
		return false
	}
	if strings.Contains(eventType, ".delta") {
		return true
	}
	if strings.HasPrefix(eventType, "response.output_text") {
		return true
	}
	if strings.HasPrefix(eventType, "response.output") {
		return true
	}
	// 终止事件（response.completed/done/failed/...）由 isOpenAIWSTerminalEvent 单独处理。
	// 不能把它们当作 token event，否则当上游没有可识别的 delta 时，
	// firstTokenMs 会被填到终止时刻，等于把"总耗时"误报为"首 token 延迟"。
	return false
}

func replaceOpenAIWSMessageModel(message []byte, fromModel, toModel string) []byte {
	if len(message) == 0 {
		return message
	}
	if strings.TrimSpace(fromModel) == "" || strings.TrimSpace(toModel) == "" || fromModel == toModel {
		return message
	}
	if !bytes.Contains(message, []byte(`"model"`)) || !bytes.Contains(message, []byte(fromModel)) {
		return message
	}
	modelValues := gjson.GetManyBytes(message, "model", "response.model")
	replaceModel := modelValues[0].Exists() && modelValues[0].Str == fromModel
	replaceResponseModel := modelValues[1].Exists() && modelValues[1].Str == fromModel
	if !replaceModel && !replaceResponseModel {
		return message
	}
	updated := message
	if replaceModel {
		if next, err := sjson.SetBytes(updated, "model", toModel); err == nil {
			updated = next
		}
	}
	if replaceResponseModel {
		if next, err := sjson.SetBytes(updated, "response.model", toModel); err == nil {
			updated = next
		}
	}
	return updated
}

func populateOpenAIUsageFromResponseJSON(body []byte, usage *OpenAIUsage) {
	if usage == nil || len(body) == 0 {
		return
	}
	if parsed, ok := extractOpenAIUsageFromJSONBytes(body); ok {
		mergeOpenAIProtectionUsageEvidence(*usage, &parsed)
		*usage = parsed
	}
}

func getOpenAIGroupIDFromContext(c *gin.Context) int64 {
	if c == nil {
		return 0
	}
	value, exists := c.Get("api_key")
	if !exists {
		return 0
	}
	apiKey, ok := value.(*APIKey)
	if !ok || apiKey == nil || apiKey.GroupID == nil {
		return 0
	}
	return *apiKey.GroupID
}

// SelectAccountByPreviousResponseID 按 previous_response_id 命中账号粘连。
// 未命中或账号不可用时返回 (nil, nil)，由调用方继续走常规调度。
func (s *OpenAIGatewayService) SelectAccountByPreviousResponseID(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requireCompact bool,
) (*AccountSelectionResult, error) {
	// 分组利润控制：公共入口装门，保证不经 selectAccountWithScheduler
	// 的调用方也无法绕过利润准入（scheduler 内部路径已在唯一调度入口装门）。
	ctx = s.withOpenAIProfitControlGate(ctx, groupID)
	return s.selectAccountByPreviousResponseIDForCapability(ctx, groupID, previousResponseID, requestedModel, excludedIDs, "", requireCompact)
}

func (s *OpenAIGatewayService) selectAccountByPreviousResponseIDForCapability(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredCapability OpenAIEndpointCapability,
	requireCompact bool,
) (*AccountSelectionResult, error) {
	if s == nil {
		return nil, nil
	}
	if err := s.checkRestrictedPreviousResponseOwner(ctx, groupID, previousResponseID); err != nil {
		return nil, err
	}
	// Direct callers of the previous_response_id helper (outside the central
	// scheduler) do not always carry a session hash.  Use the response ID as a
	// stable fallback so continuation requests still prefer one lane/IP.
	if strings.TrimSpace(AccountProxyLaneSessionFromContext(ctx)) == "" {
		ctx = WithAccountProxyLaneSession(ctx, strings.TrimSpace(previousResponseID))
	}
	accountID, account, responseID, store := s.resolveAccountByPreviousResponseIDForCapability(ctx, groupID, previousResponseID, requestedModel, excludedIDs, requiredCapability, requireCompact)
	if accountID <= 0 || account == nil || store == nil {
		if strings.TrimSpace(previousResponseID) != "" && apiKeyAccountScopeRestricted(ctx) {
			return nil, denyOpenAITurn("group_membership_changed")
		}
		return nil, nil
	}

	// Pass the resolved account into admission so a previous_response_id
	// continuation uses the same lane-aware path as normal scheduling.  The
	// helper projects the selected lane onto the request-local account and
	// returns it on AcquireResult; omitting the account here would silently put
	// this special path back on the legacy aggregate account slot.
	result, acquireErr := s.tryAcquireAccountSlot(ctx, accountID, account.Concurrency, account)
	if acquireErr == nil && result != nil && result.Acquired {
		// previous_response_id is an independent scheduler entry point.  Do not
		// let its request-local lane bypass the normal hydration boundary when a
		// compact scheduler payload contains only ProxyID.
		repo := s.accountRepo
		if repo == nil && s.schedulerSnapshot != nil {
			repo = s.schedulerSnapshot.accountRepo
		}
		validated, validateErr := ensureSelectedAccountProxyLaneHydratedAuthoritative(ctx, account, account, repo)
		if validateErr != nil {
			if result.ReleaseFunc != nil {
				result.ReleaseFunc()
			}
			// A stale previous-response binding should fall back to ordinary
			// scheduling, not forward through a legacy/direct proxy.
			return nil, nil
		}
		account = validated
		logOpenAIWSBindResponseAccountWarn(
			derefGroupID(groupID),
			accountID,
			responseID,
			store.BindResponseAccount(ctx, derefGroupID(groupID), responseID, accountID, s.openAIWSResponseStickyTTL()),
		)
		admissionMax, admissionMaxSet := acquireResultAdmissionMaxConcurrency(result)
		return attachSelectionProfitGate(ctx, &AccountSelectionResult{
			Account:                    account,
			Acquired:                   true,
			ReleaseFunc:                result.ReleaseFunc,
			AdmissionMaxConcurrency:    admissionMax,
			AdmissionMaxConcurrencySet: admissionMaxSet,
		}), nil
	}

	cfg := s.schedulingConfig()
	if s.concurrencyService != nil {
		waitPlan := &AccountWaitPlan{
			AccountID:                  accountID,
			MaxConcurrency:             account.Concurrency,
			AggregateMaxConcurrency:    account.Concurrency,
			AggregateMaxConcurrencySet: true,
			Timeout:                    cfg.StickySessionWaitTimeout,
			MaxWaiting:                 cfg.StickySessionMaxWaiting,
		}
		// During a rolling upgrade, only emit a lane WaitPlan when the cache
		// implements the lane namespace.  Otherwise the handler must retain the
		// legacy account slot; a lane ID against an old cache would be a no-op
		// acquire and bypass the account limit.
		if account.HasProxyLanes() && laneConcurrencySupported(s.concurrencyService) {
			lane := resultLaneForOpenAIWait(account, result, AccountProxyLaneSessionFromContext(ctx))
			if lane == nil {
				// All configured lanes are paused/disabled/cooling down.  Do not
				// wait on the aggregate account bucket and bypass lane state.
				return nil, nil
			}
			account.ApplySelectedProxyLane(lane)
			waitPlan.LaneID = lane.ID
			waitPlan.MaxConcurrency = lane.Concurrency
		}
		repo := s.accountRepo
		if repo == nil && s.schedulerSnapshot != nil {
			repo = s.schedulerSnapshot.accountRepo
		}
		validated, validateErr := ensureSelectedAccountProxyLaneHydratedAuthoritative(ctx, account, account, repo)
		if validateErr != nil {
			return nil, nil
		}
		account = validated
		if account.HasProxyLanes() && account.SelectedProxyLane == nil {
			return nil, nil
		}
		if account.SelectedProxyLane != nil && waitPlan.LaneID > 0 {
			waitPlan.MaxConcurrency = account.SelectedProxyLane.Concurrency
		}
		return attachSelectionProfitGate(ctx, &AccountSelectionResult{
			Account:  account,
			WaitPlan: waitPlan,
			AdmissionMaxConcurrency: func() int {
				if waitPlan.AggregateMaxConcurrencySet {
					return waitPlan.AggregateMaxConcurrency
				}
				return waitPlan.MaxConcurrency
			}(),
			AdmissionMaxConcurrencySet: waitPlan != nil,
		}), nil
	}
	return nil, nil
}

func (s *OpenAIGatewayService) ResolveAccountIDByPreviousResponseIDForScheduler(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredCapability OpenAIEndpointCapability,
	requireCompact bool,
) int64 {
	accountID, _, _, _ := s.resolveAccountByPreviousResponseIDForCapability(ctx, groupID, previousResponseID, requestedModel, excludedIDs, requiredCapability, requireCompact)
	return accountID
}

// openAICompositePoolHTTPResponsesOwner 报告账号是否可作为 composite account_pool
// 请求的 native HTTP Responses previous_response_id 归属账号。判定口径（已核对
// 实际方法而非名称推论）：池上下文 + OpenAI 兼容族（IsOpenAICompatible = 7 族
// 全集 openai/grok/kimi/zhipu/deepseek/minimax/opencode_go，含 grok——
// IsMultiProtocolAPIKeyProvider 不含 grok，不可用）+ APIKey 类型。
// 这些平台的 HTTP Responses 归属本就经 bindHTTPResponseAccount 写入同一 store；
// 本次请求池外成员与 OpenAI 平台同权——resolve 放行、由 scheduler.Select 的池
// 成员/claims/组复检拒绝并保留绑定，避免绑定仅因非 OpenAI 被误删。
// OAuth/SetupToken 续链状态属 WSv2 session，不在此列；WS 入口不写 active pool
// ctx、单平台无池，范围天然受限。required capability 等门在后续原位校验。
func openAICompositePoolHTTPResponsesOwner(ctx context.Context, account *Account) bool {
	return openAICompositePoolActive(ctx) && account != nil &&
		account.Type == AccountTypeAPIKey && account.IsOpenAICompatible()
}

func (s *OpenAIGatewayService) resolveAccountByPreviousResponseIDForCapability(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredCapability OpenAIEndpointCapability,
	requireCompact bool,
) (int64, *Account, string, OpenAIWSStateStore) {
	if s == nil {
		return 0, nil, "", nil
	}
	responseID := strings.TrimSpace(previousResponseID)
	if responseID == "" {
		return 0, nil, "", nil
	}
	store := s.getOpenAIWSStateStore()
	if store == nil {
		return 0, nil, "", nil
	}

	accountID, err := store.GetResponseAccount(ctx, derefGroupID(groupID), responseID)
	if err != nil || accountID <= 0 {
		return 0, nil, "", nil
	}
	if excludedIDs != nil {
		if _, excluded := excludedIDs[accountID]; excluded {
			return 0, nil, "", nil
		}
	}

	// composite 账号池要求续链必须命中归属账号（handler 池守卫），删除绑定即永久断链：
	// 池上下文中只在归属账号永久不可用时删除（previousResponseOwnerPermanentlyUnusable），
	// 限流、过载、临时不可调度、运行时熔断、调度阈值门等瞬态与配额暂停、利润否决同语义，
	// 只跳过本次复用、保留绑定。非池请求保持原语义：瞬态即删除，会话改锚到新账号。
	keepOnTransient := openAICompositePoolActive(ctx)
	dropTransient := func() {
		if !keepOnTransient && !apiKeyAccountScopeRestricted(ctx) {
			_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		}
	}
	account, err := s.getSchedulableAccount(ctx, accountID)
	if err != nil {
		return 0, nil, "", nil
	}
	if errors.Is(err, ErrAccountNotFound) {
		_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		return 0, nil, "", nil
	}
	if account == nil {
		if !apiKeyAccountScopeRestricted(ctx) {
			_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		}
		return 0, nil, "", nil
	}
	if apiKeyAccountScopeRestricted(ctx) && !s.openAIAccountMatchesRequestGroup(ctx, account, groupID) {
		return 0, nil, "", nil
	}
	if s.cfg.SimpleModeGroupIsolationEnabled() && !account.matchesSchedulingGroup(groupID) {
		_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		return 0, nil, "", nil
	}
	// OAuth/SetupToken continuation state lives on the WSv2 session and cannot
	// survive an HTTP fallback. Official API-key Responses HTTP requests are
	// different: previous_response_id is supported by the provider and scoped to
	// the selected key/project, so the response-id binding must retain that key.
	// composite account_pool 例外：池上下文中的 CN/OpenCode APIKey 账号经
	// bindHTTPResponseAccount 持有同 key 的真实 HTTP 归属，与 OpenAI APIKey 同权。
	if !openAICompositePoolHTTPResponsesOwner(ctx, account) && !account.IsOpenAIApiKey() &&
		s.getOpenAIWSProtocolResolver().Resolve(account).Transport != OpenAIUpstreamTransportResponsesWebsocketV2 {
		return 0, nil, "", nil
	}
	if previousResponseOwnerPermanentlyUnusable(ctx, account) {
		if !apiKeyAccountScopeRestricted(ctx) {
			_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		}
		return 0, nil, "", nil
	}
	if shouldClearStickySession(account, requestedModel) {
		dropTransient()
		return 0, nil, "", nil
	}
	if !parentHealthyForShadow(account, s.parentAccountLookup(ctx)) {
		_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		return 0, nil, "", nil
	}
	if requestedModel != "" && (!openAISchedulingModelSupported(ctx, account, requestedModel, requireCompact) || !account.IsModelAllowedInGroup(groupID, requestedModel)) {
		return 0, nil, "", nil
	}
	if !account.SupportsOpenAIEndpointCapability(requiredCapability) {
		return 0, nil, "", nil
	}
	// Quota auto-pause must also gate the previous_response_id sticky path; otherwise an
	// account over its 5h/7d threshold keeps serving the same response chain even though
	// normal scheduling skips it. Pause is transient, so fall through to normal scheduling
	// without deleting the binding (the window may reset before the next turn).
	if paused, _ := shouldAutoPauseOpenAIAccountByQuota(ctx, account); paused {
		return 0, nil, "", nil
	}
	// 分组利润控制：与 quota auto-pause 同语义——利润不合格是暂时
	// 状态（上游倍率/高峰随时间变化），只跳过本次复用、落回普通调度，不删除
	// 绑定（倍率恢复后可继续按 previous_response_id 粘连）。
	if vetoed, _ := openAIProfitControlVetoReason(ctx, account); vetoed {
		return 0, nil, "", nil
	}
	if s.schedulerSnapshot != nil && (s.accountRepo != nil || s.schedulerSnapshot.localSnapshotReader != nil) {
		var latest *Account
		var latestErr error
		switch {
		case account.gatewayProtocolSource != nil:
			latest, latestErr = s.openAIGatewaySelectionView(ctx, account)
		case s.schedulerSnapshot.localSnapshotReader != nil:
			latest, latestErr = s.schedulerSnapshot.GetAccount(ctx, account.ID)
		default:
			latest, latestErr = s.accountRepo.GetByID(ctx, account.ID)
		}
		if errors.Is(latestErr, ErrAccountNotFound) {
			_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
			return 0, nil, "", nil
		}
		if latestErr != nil {
			dropTransient()
			return 0, nil, "", nil
		}
		if latest == nil {
			_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
			return 0, nil, "", nil
		}
		if previousResponseOwnerPermanentlyUnusable(ctx, latest) {
			_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
			return 0, nil, "", nil
		}
		if shouldClearStickySession(latest, requestedModel) {
			dropTransient()
			return 0, nil, "", nil
		}
		if !s.openAIAccountMatchesRequestGroup(ctx, latest, groupID) {
			return 0, nil, "", nil
		}
		if s.openAIGroupRequiresPrivacySet(ctx, groupID) && !latest.IsPrivacySet() {
			return 0, nil, "", nil
		}
		if !parentHealthyForShadow(latest, s.parentAccountLookup(ctx)) {
			_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
			return 0, nil, "", nil
		}
		if requestedModel != "" && (!openAISchedulingModelSupported(ctx, latest, requestedModel, requireCompact) || !latest.IsModelAllowedInGroup(groupID, requestedModel)) {
			return 0, nil, "", nil
		}
		if !latest.SupportsOpenAIEndpointCapability(requiredCapability) {
			return 0, nil, "", nil
		}
		if paused, _ := shouldAutoPauseOpenAIAccountByQuota(ctx, latest); paused {
			return 0, nil, "", nil
		}
		// 利润门对最新账号状态复检一次，语义同上：跳过复用、不删绑定。
		if vetoed, _ := openAIProfitControlVetoReason(ctx, latest); vetoed {
			return 0, nil, "", nil
		}
		if s.isOpenAIAccountRequestRuntimeBlocked(latest, requestedModel, requireCompact) {
			dropTransient()
			return 0, nil, "", nil
		}
		account = latest
	}
	if requireCompact && openAICompactSupportTier(account) == 0 {
		_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		return 0, nil, "", nil
	}
	return accountID, account, responseID, store
}

// previousResponseOwnerPermanentlyUnusable 报告续链归属账号是否已永久不能继续该响应链
// （停用、关闭调度、已过期、平台不符），此时删除绑定；其余不可用状态均为瞬态。
func previousResponseOwnerPermanentlyUnusable(ctx context.Context, account *Account) bool {
	if account == nil || !account.IsActive() || !account.Schedulable {
		return true
	}
	if account.AutoPauseOnExpired && account.ExpiresAt != nil && !time.Now().Before(*account.ExpiresAt) {
		return true
	}
	return !account.IsOpenAI() && !openAICompositePoolHTTPResponsesOwner(ctx, account)
}

// HasPreviousResponseBinding 报告 previous_response_id 是否仍绑定到某个账号（不校验
// 账号当前是否可用）。供 composite 池守卫区分「归属账号暂时不可用」与「无归属」。
func (s *OpenAIGatewayService) HasPreviousResponseBinding(ctx context.Context, groupID *int64, previousResponseID string) bool {
	responseID := strings.TrimSpace(previousResponseID)
	if s == nil || responseID == "" {
		return false
	}
	store := s.getOpenAIWSStateStore()
	if store == nil {
		return false
	}
	accountID, err := store.GetResponseAccount(ctx, derefGroupID(groupID), responseID)
	return err == nil && accountID > 0
}

func classifyOpenAIWSAcquireError(err error) string {
	if err == nil {
		return "acquire_conn"
	}
	var dialErr *openAIWSDialError
	if errors.As(err, &dialErr) {
		switch dialErr.StatusCode {
		case 426:
			return "upgrade_required"
		case 401, 403:
			return "auth_failed"
		case 429:
			return "upstream_rate_limited"
		}
		if dialErr.StatusCode >= 500 {
			return "upstream_5xx"
		}
		return "dial_failed"
	}
	if errors.Is(err, errOpenAIWSConnQueueFull) {
		return "conn_queue_full"
	}
	if errors.Is(err, errOpenAIWSPreferredConnUnavailable) {
		return "preferred_conn_unavailable"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "acquire_timeout"
	}
	return "acquire_conn"
}

func isOpenAIWSRateLimitError(codeRaw, errTypeRaw, msgRaw string) bool {
	code := strings.ToLower(strings.TrimSpace(codeRaw))
	errType := strings.ToLower(strings.TrimSpace(errTypeRaw))
	msg := strings.ToLower(strings.TrimSpace(msgRaw))

	if strings.Contains(errType, "rate_limit") || strings.Contains(errType, "usage_limit") {
		return true
	}
	if strings.Contains(code, "rate_limit") || strings.Contains(code, "usage_limit") || strings.Contains(code, "insufficient_quota") {
		return true
	}
	if strings.Contains(msg, "usage limit") && strings.Contains(msg, "reached") {
		return true
	}
	if strings.Contains(msg, "rate limit") && (strings.Contains(msg, "reached") || strings.Contains(msg, "exceeded")) {
		return true
	}
	return false
}

func (s *OpenAIGatewayService) persistOpenAIWSRateLimitSignal(ctx context.Context, account *Account, headers http.Header, responseBody []byte, codeRaw, errTypeRaw, msgRaw string, canonicalModel ...string) {
	if s == nil || s.rateLimitService == nil || account == nil || account.Platform != PlatformOpenAI {
		return
	}
	if !isOpenAIWSRateLimitError(codeRaw, errTypeRaw, msgRaw) {
		return
	}
	model := firstNonEmpty(canonicalModel...)
	if model == "" {
		model = firstNonEmpty(gjson.GetBytes(responseBody, "model").String(), gjson.GetBytes(responseBody, "response.model").String())
	}
	// 非空 responseBody 表示已建立连接后收到的语义错误事件；握手响应头
	// 可能只是成功连接时的全局快照，不能用于普通模型的 429 账号级限流。
	// 实际拨号 HTTP 429 使用 nil responseBody，必须保留响应头。
	// 保留调用方从真实输出状态传入的 stream phase；有事件体并不代表已输出
	// （例如 prewarm），不能在此把所有语义 429 一律视为流前或流中。
	if len(responseBody) > 0 {
		ctx = context.WithValue(ctx, openAI429WeeklyHeadersKey{}, headers)
		headers = openAIWSSemantic429Headers(account, model, headers)
	}
	s.handleOpenAIAccountUpstreamError(ctx, account, http.StatusTooManyRequests, headers, responseBody, model)
}

func openAIWSSemantic429Headers(account *Account, model string, headers http.Header) http.Header {
	if isCodexSparkModel(model) && isOpenAIOAuthAccount(account) {
		return headers
	}
	return nil
}

func (s *OpenAIGatewayService) newOpenAIWSRateLimitFailoverError(account *Account, headers http.Header, responseBody []byte, message string) *UpstreamFailoverError {
	return s.newOpenAIAccountFailoverError(
		account,
		http.StatusTooManyRequests,
		headers,
		responseBody,
		strings.TrimSpace(message),
		false,
		false,
	)
}

func classifyOpenAIWSErrorEventFromRaw(codeRaw, errTypeRaw, msgRaw string) (string, bool) {
	code := strings.ToLower(strings.TrimSpace(codeRaw))
	errType := strings.ToLower(strings.TrimSpace(errTypeRaw))
	msg := strings.ToLower(strings.TrimSpace(msgRaw))

	switch code {
	case "upgrade_required":
		return "upgrade_required", true
	case "websocket_not_supported", "websocket_unsupported":
		return "ws_unsupported", true
	case "websocket_connection_limit_reached":
		return "ws_connection_limit_reached", true
	case "invalid_encrypted_content":
		return "invalid_encrypted_content", true
	case "previous_response_not_found":
		return "previous_response_not_found", true
	}
	if isOpenAIWSRateLimitError(codeRaw, errTypeRaw, msgRaw) {
		return "upstream_rate_limited", false
	}
	if strings.Contains(msg, "upgrade required") || strings.Contains(msg, "status 426") {
		return "upgrade_required", true
	}
	if strings.Contains(errType, "upgrade") {
		return "upgrade_required", true
	}
	if strings.Contains(msg, "websocket") && strings.Contains(msg, "unsupported") {
		return "ws_unsupported", true
	}
	if strings.Contains(msg, "connection limit") && strings.Contains(msg, "websocket") {
		return "ws_connection_limit_reached", true
	}
	if strings.Contains(msg, "invalid_encrypted_content") ||
		(strings.Contains(msg, "encrypted content") && strings.Contains(msg, "could not be verified")) {
		return "invalid_encrypted_content", true
	}
	if strings.Contains(msg, "previous_response_not_found") ||
		(strings.Contains(msg, "previous response") && strings.Contains(msg, "not found")) {
		return "previous_response_not_found", true
	}
	if strings.Contains(errType, "server_error") || strings.Contains(code, "server_error") {
		return "upstream_error_event", true
	}
	return "event_error", false
}

func classifyOpenAIWSErrorEvent(message []byte) (string, bool) {
	if len(message) == 0 {
		return "event_error", false
	}
	return classifyOpenAIWSErrorEventFromRaw(parseOpenAIWSErrorEventFields(message))
}

func openAIWSErrorHTTPStatusFromRaw(codeRaw, errTypeRaw string) int {
	code := strings.ToLower(strings.TrimSpace(codeRaw))
	errType := strings.ToLower(strings.TrimSpace(errTypeRaw))
	switch {
	case code == "encrypted_agent_recovery_owner_unavailable":
		return http.StatusConflict
	case strings.Contains(errType, "invalid_request"),
		strings.Contains(code, "invalid_request"),
		strings.Contains(code, "bad_request"),
		code == "invalid_encrypted_content",
		code == "previous_response_not_found":
		return http.StatusBadRequest
	case strings.Contains(errType, "authentication"),
		strings.Contains(code, "invalid_api_key"),
		strings.Contains(code, "unauthorized"):
		return http.StatusUnauthorized
	case strings.Contains(errType, "permission"),
		strings.Contains(code, "forbidden"):
		return http.StatusForbidden
	case isOpenAIWSRateLimitError(codeRaw, errTypeRaw, ""):
		return http.StatusTooManyRequests
	case code == "context_length_exceeded", code == "context_too_large":
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}

func openAIWSErrorHTTPStatus(message []byte) int {
	if len(message) == 0 {
		return http.StatusBadGateway
	}
	codeRaw, errTypeRaw, _ := parseOpenAIWSErrorEventFields(message)
	return openAIWSErrorHTTPStatusFromRaw(codeRaw, errTypeRaw)
}

func (s *OpenAIGatewayService) openAIWSFallbackCooldown() time.Duration {
	if s == nil || s.cfg == nil {
		return 30 * time.Second
	}
	seconds := s.cfg.Gateway.OpenAIWS.FallbackCooldownSeconds
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func (s *OpenAIGatewayService) isOpenAIWSFallbackCooling(accountID int64) bool {
	if s == nil || accountID <= 0 {
		return false
	}
	cooldown := s.openAIWSFallbackCooldown()
	if cooldown <= 0 {
		return false
	}
	rawUntil, ok := s.openaiWSFallbackUntil.Load(accountID)
	if !ok || rawUntil == nil {
		return false
	}
	until, ok := rawUntil.(time.Time)
	if !ok || until.IsZero() {
		s.openaiWSFallbackUntil.Delete(accountID)
		return false
	}
	if time.Now().Before(until) {
		return true
	}
	s.openaiWSFallbackUntil.Delete(accountID)
	return false
}

func (s *OpenAIGatewayService) markOpenAIWSFallbackCooling(accountID int64, _ string) {
	if s == nil || accountID <= 0 {
		return
	}
	cooldown := s.openAIWSFallbackCooldown()
	if cooldown <= 0 {
		return
	}
	s.openaiWSFallbackUntil.Store(accountID, time.Now().Add(cooldown))
}

func (s *OpenAIGatewayService) clearOpenAIWSFallbackCooling(accountID int64) {
	if s == nil || accountID <= 0 {
		return
	}
	s.openaiWSFallbackUntil.Delete(accountID)
}
