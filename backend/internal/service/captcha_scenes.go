package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

type CaptchaRule struct {
	Enabled   bool     `json:"enabled"`
	Mode      string   `json:"mode"`
	Providers []string `json:"providers"`
}

var captchaUses = [...]string{"login", "register", "email", "reset", "oauth", "key", "probe", "draw", "redeem"}

func parseCaptchaScenes(raw string, cf, tc, ali bool) (map[string]CaptchaRule, error) {
	if raw == "" {
		return nil, nil
	}
	var rules map[string]CaptchaRule
	if len(raw) > 4096 || json.Unmarshal([]byte(raw), &rules) != nil || len(rules) != len(captchaUses) {
		return nil, errors.New("incomplete captcha scene settings")
	}
	allowed := map[string]bool{"turnstile": cf, "tencent": tc, "aliyun": ali}
	for _, name := range captchaUses {
		rule, ok := rules[name]
		if !ok || (rule.Mode != "all" && rule.Mode != "any") || (rule.Enabled && len(rule.Providers) == 0) {
			return nil, errors.New("invalid captcha rule: " + name)
		}
		seen := map[string]bool{}
		for _, p := range rule.Providers {
			available, known := allowed[p]
			if !known || seen[p] || (rule.Enabled && !available) {
				return nil, errors.New("invalid or disabled captcha provider for " + name)
			}
			seen[p] = true
		}
	}
	return rules, nil
}

func ValidateCaptchaScenes(raw string, cf, tc, ali bool) error {
	_, err := parseCaptchaScenes(raw, cf, tc, ali)
	return err
}

type sceneAnswers struct {
	CF     string `json:"cf"`
	Ticket string `json:"ticket"`
	Rand   string `json:"rand"`
	Ali    string `json:"ali"`
}

// VerifyScene uses the server-selected operation only. The client supplies
// challenge answers, never the operation or the required provider set.
func (s *AuthService) VerifyScene(ctx context.Context, name, encoded, ip string, legacy func() error) error {
	if s == nil || s.settingService == nil {
		if legacy != nil {
			return legacy()
		}
		return ErrServiceUnavailable
	}
	cfg, err := s.settingService.GetCaptchaProviderConfig(ctx)
	if err != nil {
		return ErrServiceUnavailable
	}
	if cfg.Scenes == "" {
		if legacy != nil {
			return legacy()
		}
		return nil
	}
	rules, err := parseCaptchaScenes(cfg.Scenes, cfg.TurnstileEnabled, cfg.Tencent.Enabled, cfg.Aliyun.Enabled)
	if err != nil {
		return ErrServiceUnavailable
	}
	rule, ok := rules[name]
	if !ok {
		return ErrServiceUnavailable
	}
	if !rule.Enabled {
		if s.cfg != nil && s.cfg.Server.Mode == "release" && s.cfg.Turnstile.Required && (name == "login" || name == "register" || name == "email" || name == "reset") {
			return ErrTurnstileNotConfigured
		}
		return nil
	}
	if len(encoded) > 16384 {
		return ErrSceneVerification
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	var answers sceneAnswers
	if err != nil || json.Unmarshal(raw, &answers) != nil {
		return ErrSceneVerification
	}
	return verifySceneAnswers(rule, answers, func(p string, proof CaptchaProof) error {
		one := cfg
		one.TurnstileEnabled = p == "turnstile"
		one.Tencent.Enabled = p == "tencent"
		one.Aliyun.Enabled = p == "aliyun"
		return s.verifyConfiguredCaptcha(ctx, one, proof, ip, true)
	})
}

func verifySceneAnswers(rule CaptchaRule, a sceneAnswers, verify func(string, CaptchaProof) error) error {
	var proofs []CaptchaProof
	var providers []string
	for _, p := range rule.Providers {
		var proof CaptchaProof
		switch p {
		case "turnstile":
			proof.TurnstileToken = strings.TrimSpace(a.CF)
		case "tencent":
			if strings.TrimSpace(a.Rand) != "" && strings.TrimSpace(a.Ticket) != "" {
				proof.TencentTicket = a.Ticket
				proof.TencentRandstr = a.Rand
			}
		case "aliyun":
			proof.TurnstileToken = strings.TrimSpace(a.Ali)
		default:
			return ErrSceneVerification
		}
		if proof.TurnstileToken == "" && proof.TencentTicket == "" {
			if rule.Mode == "all" {
				return ErrSceneVerification
			}
			continue
		}
		proofs = append(proofs, proof)
		providers = append(providers, p)
	}
	if len(proofs) == 0 || rule.Mode == "any" && len(proofs) != 1 {
		return ErrSceneVerification
	}
	for i, p := range providers {
		if err := verify(p, proofs[i]); err != nil {
			return err
		}
	}
	return nil
}
