//go:build unit

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type moderationAccountDirTestRepo struct {
	contentModerationTestRepo
	accounts   []ContentModerationExcludedAccount
	lastFilter ContentModerationAccountSearchFilter
	listErr    error
}

func (r *moderationAccountDirTestRepo) SearchModerationAccounts(
	_ context.Context,
	filter ContentModerationAccountSearchFilter,
) ([]ContentModerationExcludedAccount, error) {
	r.lastFilter = filter
	var out []ContentModerationExcludedAccount
	for _, acc := range r.accounts {
		out = append(out, acc)
	}
	return out, nil
}

func (r *moderationAccountDirTestRepo) ListModerationAccountsByIDs(
	_ context.Context,
	ids []int64,
) ([]ContentModerationExcludedAccount, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	byID := make(map[int64]ContentModerationExcludedAccount, len(r.accounts))
	for _, acc := range r.accounts {
		byID[acc.ID] = acc
	}
	out := make([]ContentModerationExcludedAccount, 0, len(ids))
	for _, id := range ids {
		if acc, ok := byID[id]; ok {
			out = append(out, acc)
		}
	}
	return out, nil
}

func TestContentModeration_ExcludedAccountSkipsAllStagesWithZeroSideEffects(t *testing.T) {
	var upstreamHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		_ = json.NewEncoder(w).Encode(moderationAPIResponse{
			Results: []moderationAPIResult{{
				Flagged:        true,
				CategoryScores: map[string]float64{"violence": 0.99},
			}},
		})
	}))
	defer server.Close()

	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModePreBlock
	cfg.BaseURL = server.URL
	cfg.APIKeys = []string{"sk-mod-test"}
	cfg.PreHashCheckEnabled = true
	cfg.BlockedKeywords = []string{"forbidden-word"}
	cfg.ExcludedAccountIDs = []int64{101, 202}
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	repo := &moderationAccountDirTestRepo{
		accounts: []ContentModerationExcludedAccount{
			{ID: 101, Name: "Claude-OAuth-Pool-1", Platform: "anthropic", Type: "oauth"},
			{ID: 202, Name: "OpenAI-Key-VIP", Platform: "openai", Type: "apikey"},
			{ID: 303, Name: "New-OAuth", Platform: "anthropic", Type: "oauth"},
		},
	}
	hashCache := &contentModerationTestHashCache{hasResult: true, hasResultUsed: true}
	settingRepo := &contentModerationTestSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled:      "true",
		SettingKeyContentModerationConfig: string(rawCfg),
	}}
	svc := NewContentModerationService(settingRepo, repo, hashCache, nil, nil, nil, nil, nil)
	t.Cleanup(svc.Stop)

	body := []byte(`{"messages":[{"role":"user","content":"forbidden-word violent text"}]}`)

	// 1. 命中最优先排除账户 101：跳过预哈希、关键词、远程 API、日志与事后事件。
	decision, err := svc.Check(context.Background(), ContentModerationCheckInput{
		AccountID:       101,
		UpstreamAccount: &Account{ID: 101, Platform: PlatformAnthropic, Type: AccountTypeOAuth},
		UserID:          88,
		Protocol:        ContentModerationProtocolAnthropicMessages,
		Model:           "claude-sonnet-4-5",
		Body:            body,
	})
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.False(t, decision.Blocked)
	require.False(t, decision.Flagged)
	require.Zero(t, upstreamHits.Load())
	require.Empty(t, hashCache.checked, "排除账户不得查询 Redis 违规哈希")
	require.Empty(t, repo.logs)

	// 事后 image_safety 与 cyber_policy 是上游给出的判定，排除账户不豁免：仍需留证与计数。
	svc.RecordImageSafetyEvent(context.Background(), ImageSafetyRecordInput{
		UserID:         88,
		Model:          "gpt-image-1",
		Prompt:         "unsafe image",
		UpstreamStatus: 400,
	})
	svc.RecordCyberPolicyEvent(context.Background(), CyberPolicyRecordInput{
		UserID:          88,
		Model:           "gpt-5.4",
		UpstreamMessage: "cyber policy violation",
	})
	require.Len(t, repo.logs, 2, "排除账户不得豁免上游安全事件留证")
	repo.logs = nil

	// 2. 非排除账户 303：正常执行拦截。
	hashCache.hasResult = false
	decision, err = svc.Check(context.Background(), ContentModerationCheckInput{
		AccountID:       303,
		UpstreamAccount: &Account{ID: 303, Platform: PlatformAnthropic, Type: AccountTypeOAuth},
		UserID:          88,
		Protocol:        ContentModerationProtocolAnthropicMessages,
		Model:           "claude-sonnet-4-5",
		Body:            body,
	})
	require.NoError(t, err)
	require.True(t, decision.Blocked)
	require.Equal(t, ContentModerationActionKeywordBlock, decision.Action)

	// 3. 旧配置中的 API Key ID 仍不可重新提交为排除项；失败不得写入任何配置。
	invalidIDs := []int64{101, 202, 303}
	beforeConfig := settingRepo.values[SettingKeyContentModerationConfig]
	_, err = svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{
		ExcludedAccountIDs: &invalidIDs,
	})
	require.Error(t, err)
	require.Equal(t, beforeConfig, settingRepo.values[SettingKeyContentModerationConfig])

	// 4. 仅保存当前有效的 OAuth/SetupToken 账户，新增 303 后立即生效。
	updatedIDs := []int64{101, 303}
	view, err := svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{
		ExcludedAccountIDs: &updatedIDs,
	})
	require.NoError(t, err)
	require.Equal(t, []int64{101, 303}, view.ExcludedAccountIDs)
	require.Len(t, view.ExcludedAccounts, 2)
	require.Equal(t, "Claude-OAuth-Pool-1", view.ExcludedAccounts[0].Name)
	require.Equal(t, "New-OAuth", view.ExcludedAccounts[1].Name)

	decision, err = svc.Check(context.Background(), ContentModerationCheckInput{
		AccountID:       303,
		UpstreamAccount: &Account{ID: 303, Platform: PlatformAnthropic, Type: AccountTypeOAuth},
		UserID:          88,
		Protocol:        ContentModerationProtocolAnthropicMessages,
		Model:           "claude-sonnet-4-5",
		Body:            body,
	})
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.False(t, decision.Blocked)
}

func TestContentModeration_CleanCacheAndSingleflightOptimization(t *testing.T) {
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		time.Sleep(25 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(moderationAPIResponse{
			Results: []moderationAPIResult{{
				CategoryScores: map[string]float64{"harassment": 0.40},
			}},
		})
	}))
	defer server.Close()

	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModePreBlock
	cfg.BaseURL = server.URL
	cfg.APIKeys = []string{"sk-fast-1", "sk-fast-2"}
	cfg.Thresholds["harassment"] = 0.80
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	settingRepo := &contentModerationTestSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled:      "true",
		SettingKeyContentModerationConfig: string(rawCfg),
	}}
	svc := NewContentModerationService(settingRepo, &contentModerationTestRepo{}, nil, nil, nil, nil, nil, nil)
	t.Cleanup(svc.Stop)

	body := []byte(`{"messages":[{"role":"user","content":"continue with the implementation"}]}`)

	// 16 个并发相同请求通过 singleflight 合并为 1 次上游审计调用。
	const concurrency = 16
	var wg sync.WaitGroup
	wg.Add(concurrency)
	for range concurrency {
		go func() {
			defer wg.Done()
			d, checkErr := svc.Check(context.Background(), ContentModerationCheckInput{
				UserID:   10,
				Protocol: ContentModerationProtocolOpenAIChat,
				Model:    "gpt-5.4",
				Body:     body,
			})
			require.NoError(t, checkErr)
			require.True(t, d.Allowed)
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), upstreamCalls.Load(), "并发相同安全输入应合并为单次上游调用")

	// 后续重复相同输入直接命中进程内 Clean Cache，不再产生网络调用。
	for range 5 {
		d, checkErr := svc.Check(context.Background(), ContentModerationCheckInput{
			UserID:   10,
			Protocol: ContentModerationProtocolOpenAIChat,
			Model:    "gpt-5.4",
			Body:     body,
		})
		require.NoError(t, checkErr)
		require.True(t, d.Allowed)
	}
	require.Equal(t, int32(1), upstreamCalls.Load(), "Clean Cache 命中不得再请求上游")

	// 修改风险阈值后 evalDigest 变化，旧 Clean Cache 立即失效并按新阈值拦截。
	newThresholds := cfg.Thresholds
	newThresholds["harassment"] = 0.30
	_, err = svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{
		Thresholds: &newThresholds,
	})
	require.NoError(t, err)

	d, err := svc.Check(context.Background(), ContentModerationCheckInput{
		UserID:   10,
		Protocol: ContentModerationProtocolOpenAIChat,
		Model:    "gpt-5.4",
		Body:     body,
	})
	require.NoError(t, err)
	require.True(t, d.Blocked)
	require.Equal(t, int32(2), upstreamCalls.Load())
}

func TestZeroCopyModerationInputHash_MatchesLegacyEncoding(t *testing.T) {
	in := ContentModerationInput{
		Text:   "hello moderation",
		Images: []string{"data:image/png;base64,iVBORw0KGgo=", "https://example.com/a.png"},
	}
	legacy := sha256.New()
	_, _ = legacy.Write([]byte("text:" + in.Text))
	for _, img := range in.Images {
		sum := sha256.Sum256([]byte(img))
		_, _ = legacy.Write([]byte("\nimage:" + hex.EncodeToString(sum[:])))
	}
	want := hex.EncodeToString(legacy.Sum(nil))
	require.Equal(t, want, in.Hash())
}

type moderationReviewStubProxyRepo struct {
	ProxyRepository
}

func (moderationReviewStubProxyRepo) GetByID(_ context.Context, id int64) (*Proxy, error) {
	return &Proxy{
		ID:       id,
		Name:     "audit-proxy",
		Protocol: "http",
		Host:     "127.0.0.1",
		Port:     18080,
		Status:   StatusActive,
	}, nil
}

func TestContentModeration_ExternalImageURLNotCachedInCleanCache(t *testing.T) {
	var upstreamCalls atomic.Int32
	var flagNext atomic.Bool

	proxyID := int64(1)
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModePreBlock
	cfg.BaseURL = "https://api.openai.com"
	cfg.ProxyID = &proxyID
	cfg.APIKeys = []string{"sk-img-test"}
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	settingRepo := &contentModerationTestSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled:      "true",
		SettingKeyContentModerationConfig: string(rawCfg),
	}}
	svc := NewContentModerationService(settingRepo, &contentModerationTestRepo{}, nil, nil, nil, moderationReviewStubProxyRepo{}, nil, nil)
	t.Cleanup(svc.Stop)
	mockClient := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			upstreamCalls.Add(1)
			score := 0.01
			if flagNext.Load() {
				score = 0.99
			}
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rec).Encode(moderationAPIResponse{
				Model: "omni-moderation-latest",
				Results: []moderationAPIResult{{
					Flagged:        score >= 0.5,
					CategoryScores: map[string]float64{"sexual": score},
				}},
			})
			return rec.Result(), nil
		}),
	}
	svc.moderationProxyCache.Store(&moderationProxyURLCacheEntry{
		proxyID:   proxyID,
		url:       "http://127.0.0.1:18080",
		client:    mockClient,
		expiresAt: time.Now().Add(time.Hour),
	})

	// 1. 可变外部图片 URL：首次返回安全，随后远端替换为违规图，第二次必须重新请求上游并拦截。
	extBody := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"https://93.184.216.34/mutable.png"}}]}]}`)
	d1, err := svc.Check(context.Background(), ContentModerationCheckInput{
		UserID:   1,
		Protocol: ContentModerationProtocolOpenAIChat,
		Model:    "gpt-5.4",
		Body:     extBody,
	})
	require.NoError(t, err)
	require.True(t, d1.Allowed)
	require.Equal(t, int32(1), upstreamCalls.Load())

	flagNext.Store(true)
	d2, err := svc.Check(context.Background(), ContentModerationCheckInput{
		UserID:   1,
		Protocol: ContentModerationProtocolOpenAIChat,
		Model:    "gpt-5.4",
		Body:     extBody,
	})
	require.NoError(t, err)
	require.True(t, d2.Blocked, "可变外部图片 URL 不得命中 Clean Cache 跳过复审")
	require.Equal(t, int32(2), upstreamCalls.Load())

	// 2. 不可变内联 data: Base64 图片：内容绑定于哈希本身，仍正常命中 Clean Cache。
	flagNext.Store(false)
	inlineBody := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"inline"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}]}`)
	dInline1, err := svc.Check(context.Background(), ContentModerationCheckInput{
		UserID:   1,
		Protocol: ContentModerationProtocolOpenAIChat,
		Model:    "gpt-5.4",
		Body:     inlineBody,
	})
	require.NoError(t, err)
	require.True(t, dInline1.Allowed)
	require.Equal(t, int32(3), upstreamCalls.Load())

	dInline2, err := svc.Check(context.Background(), ContentModerationCheckInput{
		UserID:   1,
		Protocol: ContentModerationProtocolOpenAIChat,
		Model:    "gpt-5.4",
		Body:     inlineBody,
	})
	require.NoError(t, err)
	require.True(t, dInline2.Allowed)
	require.Equal(t, int32(3), upstreamCalls.Load(), "内联 Base64 图片应继续命中 Clean Cache")

	// 3. 超过上限的多张内联图片每次只随机抽检一张：放行结论不得缓存，后续请求必须重新抽检。
	multiBody := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"multi"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}},{"type":"image_url","image_url":{"url":"data:image/png;base64,BBBB"}}]}]}`)
	for i := range 2 {
		dMulti, checkErr := svc.Check(context.Background(), ContentModerationCheckInput{
			UserID:   1,
			Protocol: ContentModerationProtocolOpenAIChat,
			Model:    "gpt-5.4",
			Body:     multiBody,
		})
		require.NoError(t, checkErr)
		require.True(t, dMulti.Allowed)
		require.Equal(t, int32(4+i), upstreamCalls.Load(), "抽检的多图输入不得命中 Clean Cache")
	}
}

func TestContentModeration_ConfigChangeInvalidatesCleanCacheEvalDigest(t *testing.T) {
	var upstreamCalls atomic.Int32

	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModePreBlock
	cfg.BaseURL = "https://api.openai.com"
	cfg.APIKeys = []string{"sk-threshold-switch"}
	cfg.Thresholds["violence"] = 0.90
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	settingRepo := &contentModerationTestSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled:      "true",
		SettingKeyContentModerationConfig: string(rawCfg),
	}}
	svc := NewContentModerationService(settingRepo, &contentModerationTestRepo{}, nil, nil, nil, nil, nil, nil)
	t.Cleanup(svc.Stop)
	svc.httpClient = &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			upstreamCalls.Add(1)
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rec).Encode(moderationAPIResponse{
				Model: "omni-moderation-latest",
				Results: []moderationAPIResult{{
					Flagged:        false,
					CategoryScores: map[string]float64{"violence": 0.60},
				}},
			})
			return rec.Result(), nil
		}),
	}

	body := []byte(`{"messages":[{"role":"user","content":"borderline text"}]}`)

	// 阈值 0.90 时分数 0.60 判定安全并写入 Clean Cache。
	d1, err := svc.Check(context.Background(), ContentModerationCheckInput{
		UserID:   2,
		Protocol: ContentModerationProtocolOpenAIChat,
		Model:    "gpt-5.4",
		Body:     body,
	})
	require.NoError(t, err)
	require.True(t, d1.Allowed)
	require.Equal(t, int32(1), upstreamCalls.Load())

	// 下调阈值至 0.50 后 evalDigest 改变，旧 Clean Cache 立即失效，同一输入重新送审并触发拦截。
	newThresholds := ContentModerationDefaultThresholds()
	newThresholds["violence"] = 0.50
	_, err = svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{
		Thresholds: &newThresholds,
	})
	require.NoError(t, err)

	d2, err := svc.Check(context.Background(), ContentModerationCheckInput{
		UserID:   2,
		Protocol: ContentModerationProtocolOpenAIChat,
		Model:    "gpt-5.4",
		Body:     body,
	})
	require.NoError(t, err)
	require.True(t, d2.Blocked, "阈值收紧后不得命中旧 evalDigest 放行缓存")
	require.Equal(t, int32(2), upstreamCalls.Load())
}

func moderationExclusionFixture(t *testing.T, cfg *ContentModerationConfig, repo *moderationAccountDirTestRepo) *ContentModerationService {
	t.Helper()
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	svc := &ContentModerationService{
		settingRepo: &contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyRiskControlEnabled: "true", SettingKeyContentModerationConfig: string(raw),
		}},
		repo: repo, httpClient: sharedModerationDirectHTTPClient(),
		runtimeCacheTTL: time.Hour, keyHealth: make(map[string]*contentModerationKeyHealth),
		asyncQueue: make(chan contentModerationTask, 8), asyncWake: make(chan struct{}), stopCh: make(chan struct{}),
	}
	_, err = svc.loadRuntimeSnapshot(context.Background())
	require.NoError(t, err)
	return svc
}

func TestModerationExclusionsRequireSelectedAndCurrentEligibleType(t *testing.T) {
	ctx := context.Background()
	cfg := defaultContentModerationConfig()
	cfg.Enabled, cfg.Mode, cfg.ExcludedAccountIDs = true, ContentModerationModePreBlock, []int64{101}
	cfg.BlockedKeywords = []string{"forbidden-word"}
	repo := &moderationAccountDirTestRepo{accounts: []ContentModerationExcludedAccount{{ID: 101, Type: AccountTypeOAuth}}}
	svc := moderationExclusionFixture(t, cfg, repo)
	selected := &Account{ID: 101, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	require.True(t, svc.IsAccountExcluded(ctx, 101, selected))
	require.False(t, svc.IsAccountExcluded(ctx, 101), "ID-only calls cannot prove an eligible selection")
	require.False(t, svc.IsAccountExcluded(ctx, 101, nil))
	require.False(t, svc.IsAccountExcluded(ctx, 202, selected))
	require.False(t, svc.IsAccountExcluded(ctx, 101, &Account{ID: 101, Type: AccountTypeAPIKey}))

	input := ContentModerationCheckInput{AccountID: 101, UpstreamAccount: selected,
		Protocol: ContentModerationProtocolOpenAIChat, Body: []byte(`{"messages":[{"role":"user","content":"forbidden-word"}]}`)}
	decision, err := svc.Check(ctx, input)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	for _, unverified := range []*Account{nil, {ID: 101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}} {
		unverifiedInput := input
		unverifiedInput.UpstreamAccount = unverified
		checked, checkErr := svc.Check(ctx, unverifiedInput)
		require.NoError(t, checkErr)
		require.True(t, checked.Blocked, "ID-only or API-key selections must still undergo content audit")
		require.Equal(t, ContentModerationActionKeywordBlock, checked.Action)
	}
	frozen := svc.runtimeSnapshot.Load()
	// The selection and settings stay unchanged; only the current database type changes.
	repo.accounts[0].Type = AccountTypeAPIKey
	require.False(t, svc.IsAccountExcluded(ctx, 101, selected))
	require.True(t, ModerationUpstreamAccountEligible(&Account{ID: 101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}), "API keys remain in the positive audit scope")
	decision, err = svc.Check(ctx, input)
	require.NoError(t, err)
	require.True(t, decision.Blocked, "stale selected OAuth must not bypass keyword moderation after type mutation")
	require.Equal(t, ContentModerationActionKeywordBlock, decision.Action)
	require.Same(t, frozen, svc.runtimeSnapshot.Load(), "type changes must revoke exemptions without a config refresh")

	repo.accounts[0].Type = AccountTypeSetupToken
	require.False(t, svc.IsAccountExcluded(ctx, 101, selected), "a different selected identity must be reselected")
	require.True(t, svc.IsAccountExcluded(ctx, 101, &Account{ID: 101, Type: AccountTypeSetupToken}))
	repo.listErr = errors.New("directory unavailable")
	require.False(t, svc.IsAccountExcluded(ctx, 101, &Account{ID: 101, Type: AccountTypeSetupToken}))
	repo.listErr, repo.accounts = nil, nil
	require.False(t, svc.IsAccountExcluded(ctx, 101, selected), "deleted accounts cannot retain an exemption")
	view, err := svc.resolveExcludedAccountsView(ctx, []int64{101})
	require.NoError(t, err)
	require.Equal(t, "#101", view[0].Name, "stale exclusions remain visible for removal")
}

func TestModerationExclusionCandidatesAndUpdatesRejectNonOAuth(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name        string
		accountType string
		missing     bool
		lookupErr   error
	}{
		{name: "API key", accountType: AccountTypeAPIKey},
		{name: "service account", accountType: AccountTypeServiceAccount},
		{name: "unknown type", accountType: "unknown"},
		{name: "deleted or missing", missing: true},
		{name: "lookup failure", accountType: AccountTypeOAuth, lookupErr: errors.New("unavailable")},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := defaultContentModerationConfig()
			cfg.ExcludedAccountIDs = []int64{1}
			repo := &moderationAccountDirTestRepo{accounts: []ContentModerationExcludedAccount{{ID: 1, Type: AccountTypeOAuth}}}
			if !test.missing {
				repo.accounts = append(repo.accounts, ContentModerationExcludedAccount{ID: 2, Type: test.accountType})
			}
			svc := moderationExclusionFixture(t, cfg, repo)
			settings := svc.settingRepo.(*contentModerationTestSettingRepo)
			before := settings.values[SettingKeyContentModerationConfig]
			frozen := svc.runtimeSnapshot.Load()
			repo.listErr = test.lookupErr
			ids := []int64{1, 2}
			changedMessage := "must not persist on failure"
			_, err := svc.UpdateConfig(ctx, UpdateContentModerationConfigInput{ExcludedAccountIDs: &ids, BlockMessage: &changedMessage})
			require.Error(t, err)
			require.Equal(t, before, settings.values[SettingKeyContentModerationConfig], "failed exclusion validation must reject the entire update")
			require.Same(t, frozen, svc.runtimeSnapshot.Load())
		})
	}
	repo := &moderationAccountDirTestRepo{accounts: []ContentModerationExcludedAccount{
		{ID: 1, Type: AccountTypeOAuth}, {ID: 2, Type: AccountTypeAPIKey}, {ID: 3, Type: AccountTypeSetupToken},
	}}
	svc := moderationExclusionFixture(t, defaultContentModerationConfig(), repo)
	candidates, err := svc.SearchAccounts(ctx, ContentModerationAccountSearchFilter{AllGroups: true})
	require.NoError(t, err)
	require.Equal(t, []ContentModerationExcludedAccount{repo.accounts[0], repo.accounts[2]}, candidates)
	ids := []int64{1, 3}
	view, err := svc.UpdateConfig(ctx, UpdateContentModerationConfigInput{ExcludedAccountIDs: &ids})
	require.NoError(t, err)
	require.Equal(t, ids, view.ExcludedAccountIDs)
	ids = nil
	view, err = svc.UpdateConfig(ctx, UpdateContentModerationConfigInput{ExcludedAccountIDs: &ids})
	require.NoError(t, err)
	require.Empty(t, view.ExcludedAccountIDs, "clearing the list must remain possible")
}

func TestModerationObserveRechecksTypeAfterQueueing(t *testing.T) {
	hits := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits <- struct{}{}
		_ = json.NewEncoder(w).Encode(moderationAPIResponse{Results: []moderationAPIResult{{CategoryScores: map[string]float64{"violence": 0.01}}}})
	}))
	defer server.Close()
	cfg := defaultContentModerationConfig()
	cfg.Enabled, cfg.Mode = true, ContentModerationModeObserve
	cfg.BaseURL, cfg.APIKeys, cfg.ExcludedAccountIDs = server.URL, []string{"test-observe-credential"}, []int64{101}
	repo := &moderationAccountDirTestRepo{accounts: []ContentModerationExcludedAccount{{ID: 101, Type: AccountTypeOAuth}}}
	svc := moderationExclusionFixture(t, cfg, repo)
	selected := &Account{ID: 101, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	content := ContentModerationInput{Text: "queued content"}
	svc.enqueueAsync(ContentModerationCheckInput{AccountID: 101, UpstreamAccount: selected, Protocol: ContentModerationProtocolOpenAIChat}, cfg, content, content.Hash())
	require.Equal(t, 1, len(svc.asyncQueueOf()))
	repo.accounts[0].Type = AccountTypeAPIKey
	startContentModerationTestWorkers(t, svc, 0)
	select {
	case <-hits:
	case <-time.After(2 * time.Second):
		t.Fatal("queued stale OAuth exemption skipped required moderation after type mutation")
	}
}

func BenchmarkContentModerationExcludedAccount(b *testing.B) {
	cfg := defaultContentModerationModelFilterTestConfig()
	cfg.ExcludedAccountIDs = []int64{101, 202, 303, 404}
	raw, err := json.Marshal(cfg)
	require.NoError(b, err)
	svc := NewContentModerationService(&contentModerationTestSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled:      "true",
		SettingKeyContentModerationConfig: string(raw),
	}}, &moderationAccountDirTestRepo{accounts: []ContentModerationExcludedAccount{{ID: 202, Platform: PlatformOpenAI, Type: AccountTypeOAuth}}}, nil, nil, nil, nil, nil, nil)
	b.Cleanup(svc.Stop)
	_, err = svc.loadRuntimeSnapshot(context.Background())
	require.NoError(b, err)

	largeText := strings.Repeat("safe history turn ", 8*1024)
	input := ContentModerationCheckInput{
		AccountID:       202,
		UpstreamAccount: &Account{ID: 202, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		Protocol:        ContentModerationProtocolOpenAIChat,
		Body:            []byte(`{"messages":[{"role":"user","content":"` + largeText + `"},{"role":"assistant","content":"ok"},{"role":"user","content":"hello"}]}`),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = svc.Check(context.Background(), input)
	}
}
