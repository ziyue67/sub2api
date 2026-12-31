//go:build unit

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCaptchaSceneIsolation(t *testing.T) {
	rules := make(map[string]CaptchaRule)
	for _, name := range captchaUses {
		rules[name] = CaptchaRule{Mode: "all"}
	}
	rules["login"] = CaptchaRule{Enabled: true, Mode: "all", Providers: []string{"tencent"}}
	rules["probe"] = CaptchaRule{Enabled: true, Mode: "all", Providers: []string{"turnstile", "tencent"}}
	raw, err := json.Marshal(rules)
	require.NoError(t, err)
	require.NoError(t, ValidateCaptchaScenes(string(raw), true, true, false))
	require.Error(t, ValidateCaptchaScenes(string(raw), false, true, false))
	require.Error(t, ValidateCaptchaScenes("{}", true, true, false))
	cfg := tencentCaptchaSettings()
	cfg[SettingKeyTurnstileEnabled] = "true"
	cfg[SettingKeyTurnstileSecretKey] = "test-secret"
	cfg[SettingKeyCaptchaScenes] = string(raw)
	cf := &turnstileVerifierSpy{}
	tc := &tencentCaptchaVerifierStub{response: &TencentCaptchaVerifyResponse{CaptchaCode: 1}}
	svc := newAuthServiceForCaptchaTest(cfg, false, cf, tc)
	verify := func(scene, body string) error {
		return svc.VerifyScene(context.Background(), scene, base64.StdEncoding.EncodeToString([]byte(body)), "192.0.2.1", func() error { t.Fatal("unexpected legacy call"); return nil })
	}
	const ticket = `{"ticket":"ticket","rand":"@rand"}`
	require.NoError(t, verify("login", ticket))
	require.Zero(t, cf.called)
	require.Equal(t, 1, tc.calls)
	require.Error(t, verify("probe", ticket))
	require.Error(t, verify("probe", `{"cf":"test"}`))
	require.Equal(t, 1, tc.calls)
	require.Zero(t, cf.called)
	require.NoError(t, verify("probe", `{"cf":"test","ticket":"ticket","rand":"@rand"}`))
	require.Equal(t, 2, tc.calls)
	require.Equal(t, 1, cf.called)
	require.NoError(t, verify("key", ""))
	require.Error(t, verify("unknown", ""))
}

func TestCaptchaAnySelectedOnly(t *testing.T) {
	rule := CaptchaRule{Enabled: true, Mode: "any", Providers: []string{"turnstile", "tencent"}}
	calls := 0
	verify := func(provider string, proof CaptchaProof) error {
		calls++
		require.Equal(t, "turnstile", provider)
		require.Equal(t, "cf", proof.TurnstileToken)
		return nil
	}
	require.NoError(t, verifySceneAnswers(rule, sceneAnswers{CF: "cf"}, verify))
	require.Error(t, verifySceneAnswers(rule, sceneAnswers{Ali: "other"}, verify))
	require.Error(t, verifySceneAnswers(rule, sceneAnswers{CF: "cf", Ticket: "tc", Rand: "r"}, verify))
	require.Equal(t, 1, calls)
}
