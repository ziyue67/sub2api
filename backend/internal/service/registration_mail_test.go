//go:build unit

package service

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type signupMailCache struct {
	emailCacheStub
	allowed bool
}

func (c *signupMailCache) ReserveRegistrationMail(context.Context, string, bool) (bool, error) {
	return c.allowed, nil
}
func (c *signupMailCache) SetVerificationCode(_ context.Context, _ string, d *VerificationCodeData, _ time.Duration) error {
	c.data = d
	return nil
}

func TestRegistrationMail(t *testing.T) {
	const address = "one@example.com"
	for _, kind := range []string{"new", "existing", "alias", "limited"} {
		t.Run(kind, func(t *testing.T) {
			cache := &signupMailCache{allowed: kind != "limited"}
			repo := &userRepoStub{aliasExists: kind == "alias"}
			if kind == "existing" || kind == "limited" {
				repo.user = &User{Email: address}
			}
			svc := newAuthService(repo, map[string]string{
				SettingKeyRegistrationEnabled: "true", SettingKeyEmailVerifyEnabled: "true",
				SettingKeyFrontendURL: "https://example.com", SettingKeyEmailProvider: "resend",
				SettingKeyResendAPIKey: "encrypted:synthetic", SettingKeySMTPFrom: "mail@example.com",
			}, cache, nil)
			svc.emailQueueService = &EmailQueueService{taskChan: make(chan EmailTask, 1)}
			svc.emailService.SetSecretEncryptor(resendTestEncryptor{})
			var out resendSendEmailRequest
			svc.emailService.SetResendHTTPTransport(resendRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				require.NoError(t, json.NewDecoder(req.Body).Decode(&out))
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"fixture"}`))}, nil
			}))
			ctx := context.Background()
			result, err := svc.SendVerifyCodeAsync(ctx, address, "zh-CN")
			require.NoError(t, err)
			require.Equal(t, 60, result.Countdown)
			require.Empty(t, out.To)
			require.Len(t, svc.emailQueueService.taskChan, 1)
			task := <-svc.emailQueueService.taskChan
			require.Equal(t, TaskTypeRegistration, task.TaskType)
			require.NoError(t, task.registration(ctx))
			switch kind {
			case "existing":
				require.Nil(t, cache.data)
				require.Equal(t, []string{address}, out.To)
				require.Contains(t, out.Subject, "已注册")
				require.Contains(t, out.HTML, "https://example.com/login")
				require.NotContains(t, out.HTML, "forgot-password")
			case "new":
				require.NotNil(t, cache.data)
				require.Contains(t, out.HTML, cache.data.Code)
				require.Equal(t, []string{address}, out.To)
			default:
				require.Empty(t, out.To)
				require.Nil(t, cache.data)
			}
		})
	}
}

func TestRegistrationReminderLinks(t *testing.T) {
	_, body, plain := registrationReminder("<site>", "en-US", "https://site.example/app?query=1", true)
	require.Contains(t, body, "&lt;site&gt;")
	require.Contains(t, plain, "https://site.example/app/forgot-password")
	require.NotContains(t, body, "query=")
	_, body, _ = registrationReminder("Site", "zh", "http://example.com", true)
	require.NotContains(t, body, "href=")
}
