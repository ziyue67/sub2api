//go:build unit

package service

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModerationEvalDigestSeparatesPoliciesAndCleanDecisions(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Engine = ContentModerationEngineTypeSafe
	cfg.APIKeys = []string{"test-credential-a", "test-credential-b"}
	cfg.APIKeyBaseURLs = map[string]string{
		scopedModerationKeyHash(cfg.APIKeys[0], cfg.Engine): "https://audit-a.example",
	}
	cfg.Thresholds["violence"] = 0.8
	cfg.CategorySettings = map[string]ContentModerationCategorySetting{
		"jailbreak": {Enabled: false}, "control_bypass": {Enabled: true},
	}
	proxyID := int64(7)
	cfg.ProxyID = &proxyID
	baseline := computeModerationEvalDigest(cfg)
	for _, test := range []struct {
		name   string
		change func(*ContentModerationConfig)
	}{
		{"adjacent threshold", func(c *ContentModerationConfig) { c.Thresholds["violence"] = math.Nextafter(0.8, 1) }},
		{"category enabled", func(c *ContentModerationConfig) {
			c.CategorySettings["jailbreak"] = ContentModerationCategorySetting{Enabled: true}
		}},
		{"engine", func(c *ContentModerationConfig) { c.Engine = ContentModerationEngineOpenAI }},
		{"model", func(c *ContentModerationConfig) { c.Model += "-changed" }},
		{"base URL", func(c *ContentModerationConfig) { c.BaseURL += "/other" }},
		{"per-key URL", func(c *ContentModerationConfig) {
			c.APIKeyBaseURLs[scopedModerationKeyHash(c.APIKeys[0], c.Engine)] = "https://audit-b.example"
		}},
		{"credential rotation", func(c *ContentModerationConfig) { c.APIKeys[1] = "test-credential-c" }},
		{"credential removal", func(c *ContentModerationConfig) { c.APIKeys = c.APIKeys[:1] }},
		{"proxy profile", func(c *ContentModerationConfig) { id := int64(8); c.ProxyID = &id }},
		{"direct transport", func(c *ContentModerationConfig) { c.ProxyID = nil }},
		{"timeout", func(c *ContentModerationConfig) { c.TimeoutMS++ }},
		{"retry count", func(c *ContentModerationConfig) { c.RetryCount++ }},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := cloneContentModerationConfig(cfg)
			test.change(candidate)
			changed := computeModerationEvalDigest(candidate)
			require.NotEqual(t, baseline, changed, "evaluation identity must isolate changed policies")
			svc := &ContentModerationService{}
			svc.storeCleanInputCache("same-input", baseline)
			require.True(t, svc.lookupCleanInputCache("same-input", baseline))
			require.False(t, svc.lookupCleanInputCache("same-input", changed), "another policy must perform moderation again")
		})
	}
}

func TestModerationEvalDigestDeterministicMapsAndUnambiguousFields(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Thresholds = map[string]float64{"violence": 0.2, "harassment": 0.3}
	cfg.CategorySettings = map[string]ContentModerationCategorySetting{"jailbreak": {Enabled: true}, "control_bypass": {}}
	cfg.APIKeyBaseURLs = map[string]string{"route-a": "https://a.example", "route-b": "https://b.example"}
	other := cloneContentModerationConfig(cfg)
	other.Thresholds = map[string]float64{"harassment": 0.3, "violence": 0.2}
	other.CategorySettings = map[string]ContentModerationCategorySetting{"control_bypass": {}, "jailbreak": {Enabled: true}}
	other.APIKeyBaseURLs = map[string]string{"route-b": "https://b.example", "route-a": "https://a.example"}
	require.Equal(t, computeModerationEvalDigest(cfg), computeModerationEvalDigest(other))

	// These fields collide under a delimiter-only encoding, including the old NUL delimiter.
	cfg.BaseURL, cfg.Model = "endpoint\x00model", "suffix"
	other.BaseURL, other.Model = "endpoint", "model\x00suffix"
	require.NotEqual(t, computeModerationEvalDigest(cfg), computeModerationEvalDigest(other))
	require.NotEqual(t, computeModerationEvalDigest(nil), computeModerationEvalDigest(defaultContentModerationConfig()))
}
