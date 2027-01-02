package service

import (
	"context"
	"errors"
	"html"
	"net/url"
	"strings"
)

type registrationMailLimiter interface {
	ReserveRegistrationMail(context.Context, string, bool) (bool, error)
}

// Only called by the ordinary signup worker, never for OAuth, TOTP or password reset.
func (s *AuthService) sendRegistrationMail(ctx context.Context, email, site, locale string) error {
	if s.emailService == nil {
		return ErrServiceUnavailable
	}
	email = strings.TrimSpace(email)
	user, err := s.userRepo.GetByEmail(ctx, email)
	existing := err == nil
	switch {
	case existing:
		if user == nil || !strings.EqualFold(user.Email, email) || !s.IsEmailVerifyEnabled(ctx) || CheckSubsiteUser(ctx, user) != nil {
			return nil
		}
		email = user.Email
	case errors.Is(err, ErrUserNotFound):
		// A normalized alias is not proof that this address belongs to the account.
		collision, lookupErr := s.userRepo.ExistsByEmailAlias(ctx, email)
		if lookupErr != nil || collision {
			return lookupErr
		}
	default:
		return err
	}
	limiter, ok := s.emailService.cache.(registrationMailLimiter)
	if !ok {
		return ErrServiceUnavailable
	}
	allowed, err := limiter.ReserveRegistrationMail(ctx, email, existing)
	if err != nil || !allowed {
		return err
	}
	if !existing {
		// The queue has already reserved and claimed this code's shared budget.
		return s.emailService.sendReservedVerifyCode(ctx, email, email, site, locale)
	}
	ctx, err = s.emailService.emailContext(ctx, user.ID)
	if err != nil {
		return err
	}
	base := s.settingService.GetFrontendURL(ctx)
	if tenant, ok := SubsiteTenantFromContext(ctx); ok {
		site, base = tenant.SiteName, "https://"+tenant.MatchedDomain
	}
	subject, body, plain := registrationReminder(site, locale, base, s.IsPasswordResetEnabled(ctx))
	return s.emailService.SendEmailAlternative(ctx, email, subject, body, plain)
}

func registrationReminder(site, locale, base string, reset bool) (string, string, string) {
	subject, message, login, forgot, footer := "Your account already exists", "This address is already registered. Sign in with your existing account.", "Sign in", "Forgot password?", "If you did not request this, ignore this email. Your account has not changed."
	if normalizeNotificationLocale(locale) == notificationEmailLocaleChinese {
		subject, message, login, forgot, footer = "您的邮箱已注册", "这个邮箱已经注册过，请直接登录，无需重复注册。", "登录", "忘记密码？", "如果不是您本人操作，请忽略此邮件。您的账号未发生变更。"
	}
	subject = sanitizeEmailHeader(site + " · " + subject)
	body := "<h2>" + html.EscapeString(subject) + "</h2><p>" + html.EscapeString(message) + "</p>"
	plain := subject + "\n\n" + message + "\n"
	// Only use the configured public site, never the registration request's Host.
	if u, err := url.Parse(strings.TrimSpace(base)); err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil {
		u.RawQuery, u.Fragment = "", ""
		link := func(label, path string) {
			target := u.JoinPath(path).String()
			body += "<p><a href=\"" + html.EscapeString(target) + "\">" + html.EscapeString(label) + "</a></p>"
			plain += "\n" + label + ": " + target + "\n"
		}
		link(login, "login")
		if reset {
			link(forgot, "forgot-password")
		}
	}
	return subject, body + "<p>" + html.EscapeString(footer) + "</p>", plain + "\n" + footer
}
