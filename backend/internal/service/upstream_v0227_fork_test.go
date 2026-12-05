package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpstreamV0227KeywordFastPathKeepsCurrentUserBoundary(t *testing.T) {
	body := []byte("{\"input\":[{\"role\":\"user\",\"content\":\"historical forbidden\"},{\"role\":\"assistant\",\"content\":\"answer\"},{\"role\":\"user\",\"content\":\"<system-reminder>current marker</system-reminder>\"},{\"type\":\"function_call_output\",\"call_id\":\"call_fixture\",\"output\":\"current tool output\"}]}")
	content, keywords := extractContentModerationInputFast(ContentModerationProtocolOpenAIResponses, body, true, true)
	require.NotContains(t, keywords, "historical forbidden")
	require.Contains(t, keywords, "current marker")
	require.Contains(t, keywords, "current tool output")
	require.NotContains(t, content.Text, "current marker")
	require.Contains(t, content.Text, "current tool output")
}

type upstreamV0227ModerationIdentityRepo struct {
	ContentModerationRepository
	account ContentModerationExcludedAccount
}

func (r *upstreamV0227ModerationIdentityRepo) ListModerationAccountsByIDs(_ context.Context, ids []int64) ([]ContentModerationExcludedAccount, error) {
	for _, id := range ids {
		if id == r.account.ID {
			return []ContentModerationExcludedAccount{r.account}, nil
		}
	}
	return nil, nil
}

func TestUpstreamV0227SelectedAccountExclusion(t *testing.T) {
	svc, settings, calls := categoryFixtureService(t, "jailbreak", 0.99, true)
	identities := &upstreamV0227ModerationIdentityRepo{
		ContentModerationRepository: svc.repo,
		account:                     ContentModerationExcludedAccount{ID: 77, Type: AccountTypeOAuth},
	}
	svc.repo = identities
	var cfg ContentModerationConfig
	require.NoError(t, json.Unmarshal([]byte(settings.values[SettingKeyContentModerationConfig]), &cfg))
	cfg.ExcludedAccountIDs = []int64{77}
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	settings.values[SettingKeyContentModerationConfig] = string(raw)
	input := exemptionInput(false)
	input.UpstreamAccount = &Account{ID: 77, Type: AccountTypeOAuth}
	d, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, d.Allowed)
	require.Zero(t, *calls)
	input.UpstreamAccount = &Account{ID: 78, Type: AccountTypeOAuth}
	d, err = svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, d.Blocked)
	require.Equal(t, 1, *calls)

	for i, tc := range []struct {
		name, selectedType, currentType string
	}{
		{name: "ID-only is not an exemption", currentType: AccountTypeOAuth},
		{name: "API-key remains auditable", selectedType: AccountTypeAPIKey, currentType: AccountTypeAPIKey},
		{name: "current type mutation revokes captured OAuth", selectedType: AccountTypeOAuth, currentType: AccountTypeAPIKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			identities.account.Type = tc.currentType
			input.UpstreamAccount = &Account{ID: 77, Type: tc.selectedType}
			decision, err := svc.Check(context.Background(), input)
			require.NoError(t, err)
			require.True(t, decision.Blocked)
			require.False(t, decision.Allowed)
			require.Equal(t, i+2, *calls)
		})
	}
	identities.account.Type = AccountTypeSetupToken
	input.UpstreamAccount = &Account{ID: 77, Type: AccountTypeSetupToken}
	d, err = svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, d.Allowed)
	require.Equal(t, 4, *calls)
}

func TestUpstreamV0227CategorySwitchInvalidatesCleanCache(t *testing.T) {
	svc, settings, calls := categoryFixtureService(t, "jailbreak", 0.99, false)
	var cfg ContentModerationConfig
	require.NoError(t, json.Unmarshal([]byte(settings.values[SettingKeyContentModerationConfig]), &cfg))
	cfg.RecordNonHits = false
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	settings.values[SettingKeyContentModerationConfig] = string(raw)
	input := exemptionInput(false)
	first, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, first.Allowed)
	again, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, again.Allowed)
	require.Equal(t, 1, *calls)
	categories := map[string]ContentModerationCategorySetting{"jailbreak": {Enabled: true}}
	_, err = svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{CategorySettings: &categories})
	require.NoError(t, err)
	blocked, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, blocked.Blocked)
	require.Equal(t, 2, *calls)
}

func TestUpstreamV0227ProviderEndpointInvalidatesCleanCache(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.APIKeys = []string{"offline-fixture"}
	cfg.APIKeyBaseURLs = map[string]string{"offline-fixture": "https://one.example.invalid"}
	before := computeModerationEvalDigest(cfg)
	svc := &ContentModerationService{}
	svc.storeCleanInputCache("fixture-input", before)
	require.True(t, svc.lookupCleanInputCache("fixture-input", before))
	cfg.APIKeyBaseURLs["offline-fixture"] = "https://two.example.invalid"
	require.False(t, svc.lookupCleanInputCache("fixture-input", computeModerationEvalDigest(cfg)))
}
