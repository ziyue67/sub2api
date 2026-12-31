package service

import (
	"context"
	"github.com/Wei-Shaw/sub2api/ent/paymentorder"
	"github.com/Wei-Shaw/sub2api/internal/payment"
)

func (s *PaymentService) HasProbeRecharge(ctx context.Context, uid int64) (bool, error) {
	if s == nil || s.entClient == nil {
		return false, ErrServiceUnavailable
	}
	return s.entClient.PaymentOrder.Query().Where(
		paymentorder.UserIDEQ(uid),
		paymentorder.OrderTypeEQ(payment.OrderTypeBalance),
		paymentorder.StatusEQ(OrderStatusCompleted),
		paymentorder.PaidAtNotNil(),
		paymentorder.PayAmountGT(0),
	).Exist(ctx)
}
