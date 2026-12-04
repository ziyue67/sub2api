package handler

import (
	"net/http"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const pendingAccountModerationContextKey = "sub2api.content_moderation.pending_account"

type pendingAccountModeration struct {
	mu             sync.Mutex
	svc            *service.ContentModerationService
	reqLog         *zap.Logger
	input          service.ContentModerationCheckInput
	checkedNonExcl bool
	cachedDecision *securityaudit.Decision
}

type accountModerationBlockedError struct {
	decision *securityaudit.Decision
}

func (e *accountModerationBlockedError) Error() string {
	if e == nil || e.decision == nil || e.decision.ClientMessage == "" {
		return "Request blocked by content policy"
	}
	return e.decision.ClientMessage
}

func deferAccountModerationIfNeeded(
	c *gin.Context,
	reqLog *zap.Logger,
	svc *service.ContentModerationService,
	input service.ContentModerationCheckInput,
) bool {
	if c == nil || c.Request == nil || svc == nil || input.AccountID > 0 {
		return false
	}
	if !svc.ShouldDeferForAccountExclusion(c.Request.Context(), input) {
		return false
	}
	clonedInput := input
	if input.GroupID != nil {
		gid := *input.GroupID
		clonedInput.GroupID = &gid
	}
	// 复制切片以防止调用方（如异步生图提交阶段）清空外层缓冲引用。
	clonedInput.Body = append([]byte(nil), input.Body...)
	c.Set(pendingAccountModerationContextKey, &pendingAccountModeration{
		svc:    svc,
		reqLog: reqLog,
		input:  clonedInput,
	})
	return true
}

// resetWSRetryAccountModeration 在 WebSocket 后续轮次因故障切换以新 turn 1 重放时，
// 按当前重放载荷重建待审上下文并清空旧轮次缓存；若当前无排除账户则立即同步审计。
func resetWSRetryAccountModeration(
	c *gin.Context,
	reqLog *zap.Logger,
	svc *service.ContentModerationService,
	apiKey *service.APIKey,
	subject middleware2.AuthSubject,
	protocol string,
	model string,
	payload []byte,
) *securityaudit.Decision {
	if c == nil || c.Request == nil {
		return nil
	}
	if c.Keys != nil {
		delete(c.Keys, pendingAccountModerationContextKey)
		delete(c.Keys, securityAuditWSDedupeContextKey)
		delete(c.Keys, opsAccountIDKey)
	}
	if svc == nil {
		return nil
	}
	// A current-turn retry owns fresh content and a fresh decision, while
	// retaining the logical request's immutable upstream scope snapshot.
	if value, ok := c.Get(upstreamAuditStateKey); ok {
		if state, ok := value.(*upstreamAuditState); ok {
			request := buildSecurityAuditRequest(c, apiKey, subject, protocol, model, payload, "first_turn").Clone()
			request.Model = strings.TrimSpace(model)
			turn, _ := securityAuditWSTurn(c)
			c.Set(upstreamAuditStateKey, &upstreamAuditState{request: request, config: state.config, configErr: state.configErr, legacy: state.legacy, coordinator: state.coordinator, log: reqLog, turn: turn})
		}
	}
	input := buildContentModerationInput(c, apiKey, subject, protocol, model, payload)
	if trimmedModel := strings.TrimSpace(model); trimmedModel != "" {
		input.Model = trimmedModel
	}
	input.AccountID = 0
	if deferAccountModerationIfNeeded(c, reqLog, svc, input) {
		return nil
	}
	legacyDecision := runContentModerationWithInput(c.Request.Context(), reqLog, svc, input)
	if legacyDecision == nil || !legacyDecision.Blocked {
		return nil
	}
	return &securityaudit.Decision{
		Kind:           securityaudit.DecisionBlock,
		HTTPStatus:     contentModerationStatus(legacyDecision),
		ErrorCode:      "content_policy_violation",
		ClientMessage:  legacyDecision.Message,
		AllowNextStage: false,
		Legacy: &securityaudit.LegacyDecision{
			Allowed:    legacyDecision.Allowed,
			Blocked:    legacyDecision.Blocked,
			Flagged:    legacyDecision.Flagged,
			Message:    legacyDecision.Message,
			StatusCode: legacyDecision.StatusCode,
			ErrorCode:  "content_policy_violation",
			Action:     legacyDecision.Action,
		},
	}
}

func checkSelectedAccountModeration(c *gin.Context, accountID int64, accounts ...*service.Account) *securityaudit.Decision {
	if c == nil || c.Request == nil || accountID <= 0 {
		return nil
	}
	var account *service.Account
	if len(accounts) > 0 && accounts[0] != nil && accounts[0].ID == accountID {
		account = accounts[0]
	}
	// Selected-scope binding validation always precedes decision reuse.
	if value, ok := c.Get(upstreamAuditStateKey); ok && account != nil {
		if state, ok := value.(*upstreamAuditState); ok && (state.config != nil || state.configErr != nil) {
			return state.check(c.Request.Context(), account)
		}
	}
	raw, exists := c.Get(pendingAccountModerationContextKey)
	if !exists || raw == nil {
		return nil
	}
	pending, ok := raw.(*pendingAccountModeration)
	if !ok || pending == nil || pending.svc == nil {
		return nil
	}

	ctx := c.Request.Context()
	// Exclusions require the actual selected account and a current eligible type.
	if account != nil && (account.Type == service.AccountTypeOAuth || account.Type == service.AccountTypeSetupToken) && pending.svc.IsAccountExcluded(ctx, accountID, account) {
		return nil
	}

	pending.mu.Lock()
	defer pending.mu.Unlock()
	if pending.checkedNonExcl {
		return pending.cachedDecision
	}

	checkInput := pending.input
	checkInput.AccountID = accountID
	checkInput.UpstreamAccount = account
	legacyDecision := runContentModerationWithInput(ctx, pending.reqLog, pending.svc, checkInput)
	pending.checkedNonExcl = true
	if legacyDecision == nil {
		return nil
	}

	decision := securityaudit.Decision{
		Kind:           securityaudit.DecisionAllow,
		HTTPStatus:     http.StatusOK,
		AllowNextStage: true,
		Legacy: &securityaudit.LegacyDecision{
			Allowed:    legacyDecision.Allowed,
			Blocked:    legacyDecision.Blocked,
			Flagged:    legacyDecision.Flagged,
			Message:    legacyDecision.Message,
			StatusCode: legacyDecision.StatusCode,
			ErrorCode:  "content_policy_violation",
			Action:     legacyDecision.Action,
		},
	}
	if legacyDecision.Blocked {
		decision.Kind = securityaudit.DecisionBlock
		decision.HTTPStatus = contentModerationStatus(legacyDecision)
		decision.ErrorCode = "content_policy_violation"
		decision.ClientMessage = legacyDecision.Message
		decision.AllowNextStage = false
	}
	pending.cachedDecision = &decision
	if !decision.AllowNextStage {
		return &decision
	}
	return nil
}

func selectionReleaseFunc(selection *service.AccountSelectionResult) func() {
	if selection != nil && selection.Acquired {
		return selection.ReleaseFunc
	}
	return nil
}

func webSearchSecurityAuditError(c *gin.Context, decision *securityaudit.Decision) {
	if securityAuditStreamCommitted(c) {
		writeGenericSecurityAuditSSEError(c, securityAuditStatus(decision), securityAuditErrorCode(decision), securityAuditErrorCode(decision), securityAuditMessage(decision))
		return
	}
	c.JSON(securityAuditStatus(decision), gin.H{"error": gin.H{
		"type":    securityAuditErrorCode(decision),
		"message": securityAuditMessage(decision),
	}})
}

func rejectSelectedAccountIfModerated(
	c *gin.Context,
	accountID int64,
	releaseFunc func(),
	writeErr func(*gin.Context, *securityaudit.Decision),
	accounts ...*service.Account,
) bool {
	decision := checkSelectedAccountModeration(c, accountID, accounts...)
	if decision == nil || decision.AllowNextStage {
		return false
	}
	if releaseFunc != nil {
		releaseFunc()
	}
	if writeErr != nil {
		writeErr(c, decision)
	}
	return true
}
