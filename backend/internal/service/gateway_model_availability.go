package service

import (
	"context"
	"strings"
	"time"
)

// ModelAvailabilityDiagnosis describes whether the requested model can be
// served by any persistently eligible account in the group (active with its
// schedulable setting enabled), ignoring transient state such as rate limits,
// overload, temporary unschedulability, runtime blocks, and expiring upstream
// model rejection observations. Those observations still block scheduling.
// Handlers use this
// on the "no available accounts" error path to distinguish 404
// model_not_found from 503 service_unavailable.
type ModelAvailabilityDiagnosis struct {
	// HasAccountsInPool is true if the group has at least one persistently
	// eligible account on the queried platform (or, for Anthropic/Gemini, on
	// the platform plus mixed-scheduled Antigravity accounts).
	HasAccountsInPool bool
	// HasModelSupport is true if at least one account's model mapping admits
	// the requested model, regardless of expiring upstream rejection observations.
	HasModelSupport bool
	// HasRetiredSubscriptionModel records a ChatGPT upstream blocked by model
	// retirement, so an unsupported request can include migration guidance.
	HasRetiredSubscriptionModel bool

	// Complete is false when the authority could not be queried. Counts must
	// never be interpreted as an empty group in that case.
	Complete                 bool
	ConfiguredAccounts       int
	ModelSupportedAccounts   int
	ModelRateLimitedAccounts int
	EarliestRateLimitResetAt *time.Time
	// RetryAfterSeconds is the shortest known cooldown among model-capable
	// accounts, rounded up and capped by gateway.retry_after_max_seconds. Zero
	// means no recovery time could be determined, in which case handlers must
	// omit the Retry-After header rather than guess.
	RetryAfterSeconds int
	// AudioInputAccounts counts the model-capable accounts that could take
	// input_audio. Only OpenAIGatewayService fills it in.
	AudioInputAccounts int
}

// AllModelAccountsRateLimited only reports a proven persisted rate-limit
// bottleneck, not inference from the scheduler's reduced candidate pool.
func (d ModelAvailabilityDiagnosis) AllModelAccountsRateLimited() bool {
	return d.Complete && d.ModelSupportedAccounts > 0 &&
		d.ModelRateLimitedAccounts == d.ModelSupportedAccounts && d.EarliestRateLimitResetAt != nil
}

func (d *ModelAvailabilityDiagnosis) recordAccount(account *Account, supported bool, now time.Time) {
	d.HasAccountsInPool = true
	d.ConfiguredAccounts++
	if !supported {
		return
	}
	d.HasModelSupport = true
	d.ModelSupportedAccounts++
	if account.RateLimitResetAt == nil || !account.RateLimitResetAt.After(now) {
		return
	}
	d.ModelRateLimitedAccounts++
	if d.EarliestRateLimitResetAt == nil || account.RateLimitResetAt.Before(*d.EarliestRateLimitResetAt) {
		resetAt := *account.RateLimitResetAt
		d.EarliestRateLimitResetAt = &resetAt
	}
}

// ModelAvailabilityDiagnoser is implemented by gateway services that can
// report whether the requested model is configured to be served by any
// account. Both *GatewayService and *OpenAIGatewayService implement this so
// handlers in either package can share a single classifier.
type ModelAvailabilityDiagnoser interface {
	DiagnoseModelAvailabilityForPlatform(
		ctx context.Context,
		groupID *int64,
		requestedModel string,
		platform string,
	) ModelAvailabilityDiagnosis
}

// DiagnoseModelAvailabilityForPlatform inspects accounts enabled for scheduling
// by persistent configuration and returns whether the requested model is
// configured to be served by any of them. The dedicated repository query
// bypasses scheduler snapshots and deliberately ignores transient rate-limit,
// overload, temporary-unschedulable, expiry, quota, and runtime-block state when
// deciding persistent eligibility; those transient cooldowns are instead
// reported as the earliest recovery time callers can turn into Retry-After.
//
// Safe to call on the error path: returns {true,true} on any internal failure
// or when the inputs preclude meaningful diagnosis (empty model, etc.), so
// callers stay on the 503 fallback branch.
func (s *GatewayService) DiagnoseModelAvailabilityForPlatform(
	ctx context.Context,
	groupID *int64,
	requestedModel string,
	platform string,
) ModelAvailabilityDiagnosis {
	if s == nil {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" {
		// No model specified — cannot decide model_not_found. Caller falls back to 503.
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	poolActive := GenericCompositePoolActive(ctx)
	if !poolActive && strings.TrimSpace(platform) == "" {
		// Without a platform we cannot scope the lookup; bail out to the
		// 503 branch rather than make an unscoped scan.
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}

	if s.accountRepo == nil {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}

	useMixed := false
	var platforms []string
	cachePlatform := platform
	if poolActive {
		platforms = activeCompositePoolPlatformsForDiagnosis(ctx)
		if len(platforms) == 0 {
			return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
		}
		cachePlatform = "pool:" + strings.Join(platforms, ",")
	} else {
		useMixed = platform == PlatformAnthropic || platform == PlatformGemini
		platforms = []string{platform}
		if useMixed {
			platforms = append(platforms, PlatformAntigravity)
		}
	}

	queryGroupID := groupID
	if primary, restricted := primaryOnlyGroupFromContext(ctx); restricted {
		if groupID != nil && *groupID != primary {
			return ModelAvailabilityDiagnosis{Complete: true}
		}
		queryGroupID = &primary
	}
	includeGrouped := false
	if useMixed {
		// Preserve the generic scheduler's scope rules: an explicit group wins
		// for mixed scheduling, while group-less simple mode scans all accounts.
		if groupID == nil && (simpleModeAccountScope(ctx, s.cfg) && s.cfg.UsesSharedSimpleModePool()) {
			includeGrouped = true
		}
	} else if simpleModeAccountScope(ctx, s.cfg) && s.cfg.UsesSharedSimpleModePool() {
		queryGroupID = nil
		includeGrouped = true
	}

	key := modelAvailabilityDiagnosisCacheKey{
		platform:   cachePlatform,
		model:      requestedModel,
		noGroup:    queryGroupID == nil,
		grouped:    includeGrouped,
		contextKey: modelAvailabilityDiagnosisContextKey(ctx),
	}
	if queryGroupID != nil {
		key.groupID = *queryGroupID
	}
	if groupID != nil {
		key.requestGroupID = *groupID
	}
	key.primaryOnlyGroupID, _ = primaryOnlyGroupFromContext(ctx)
	snapshot := s.modelAvailabilityDiagCache.getOrLoadSnapshot(key, func() (modelAvailabilityDiagnosisSnapshot, bool) {
		accounts, err := s.accountRepo.ListModelAvailabilityCandidates(ctx, queryGroupID, platforms, includeGrouped)
		if err != nil {
			// Conservative fallback: pretend everything is fine so the caller
			// returns 503 (we don't want to flip to 404 just because a lookup
			// hiccup'd). Do not cache the failure: the next request retries.
			return modelAvailabilityDiagnosisSnapshot{
				diagnosis: ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true},
			}, false
		}

		diag := ModelAvailabilityDiagnosis{Complete: true}
		supporting := make([]cachedModelAvailabilityAccountCooldown, 0, len(accounts))
		now := time.Now()
		for i := range accounts {
			if !accountAllowedByAPIKeyGroup(ctx, &accounts[i]) {
				continue
			}
			if useMixed && accounts[i].Platform == PlatformAntigravity && !accounts[i].IsMixedSchedulingEnabled() {
				continue
			}
			if poolActive && !genericCompositePoolAccountServable(&accounts[i]) {
				continue
			}
			supported := false
			if poolActive {
				supported = s.gatewaySchedulingModelSupportedInGroup(ctx, groupID, &accounts[i], requestedModel)
			} else {
				supported = s.isModelSupportedByAccountInGroup(ctx, &accounts[i], groupID, requestedModel)
			}
			diag.recordAccount(&accounts[i], supported, now)
			if supported {
				supporting = append(supporting, cachedModelAvailabilityAccountCooldown{
					accountID:      accounts[i].ID,
					persistedUntil: accountCooldownUntil(ctx, &accounts[i], requestedModel, now),
				})
			}
		}
		return modelAvailabilityDiagnosisSnapshot{
			diagnosis:          diag,
			supportingAccounts: supporting,
			liveCooldowns:      true,
		}, true
	})
	return snapshot.resolve(time.Now(), DownstreamRetryAfterMaxSeconds(s.cfg), nil)
}

// accountCooldownUntil computes the latest persisted cooldown end time for an
// account (account-level rate limit, overload, temporary unschedulability, plus
// per-model rate limits). Returns zero time when no persisted cooldown is active.
func accountCooldownUntil(ctx context.Context, account *Account, requestedModel string, now time.Time) time.Time {
	if account == nil {
		return time.Time{}
	}
	var latest time.Time
	if remaining := account.GetModelRateLimitRemainingTimeWithContext(ctx, requestedModel); remaining > 0 {
		latest = now.Add(remaining)
	}
	for _, until := range []*time.Time{
		account.RateLimitResetAt,
		account.OverloadUntil,
		account.TempUnschedulableUntil,
	} {
		if until == nil || !now.Before(*until) {
			continue
		}
		if until.After(latest) {
			latest = *until
		}
	}
	return latest
}

// accountCooldownRemaining reports how long an account stays unschedulable
// because of persisted cooldown state: account-level rate limit, overload, or
// temporary unschedulability windows plus per-model rate limits. Returns 0 when
// the account is not cooling down. When several windows overlap, the latest
// end wins because the account becomes schedulable only after all of them.
func accountCooldownRemaining(ctx context.Context, account *Account, requestedModel string) time.Duration {
	now := time.Now()
	until := accountCooldownUntil(ctx, account, requestedModel, now)
	if until.IsZero() || !now.Before(until) {
		return 0
	}
	return until.Sub(now)
}
