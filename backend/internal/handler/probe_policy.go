package handler

import (
	"context"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (h *Handlers) HasProbeRecharge(ctx context.Context, uid int64) (bool, error) {
	if h == nil || h.Payment == nil {
		return false, service.ErrServiceUnavailable
	}
	return h.Payment.paymentService.HasProbeRecharge(ctx, uid)
}

func (h *Handlers) VerifyProbeCaptcha(ctx context.Context, proof service.CaptchaProof, remoteIP string) error {
	if h == nil || h.Auth == nil {
		return service.ErrServiceUnavailable
	}
	return h.Auth.authService.VerifyProbeCaptcha(ctx, proof, remoteIP)
}
