package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPaymentOrphanAutoClosesOnVerifiedCredit(t *testing.T) {
	require.False(t, PaymentOrphanAutoClosesOnVerifiedCredit(PaymentOrphanEvent{
		EventType: "payment_callback",
		Error:     ErrPaymentAmountMismatch.Error(),
	}))
	require.True(t, PaymentOrphanAutoClosesOnVerifiedCredit(PaymentOrphanEvent{
		EventType: "payment_query",
		Error:     "temporary gateway timeout",
	}))
	require.True(t, PaymentOrphanAutoClosesOnVerifiedCredit(PaymentOrphanEvent{
		EventType: "channel_deleted_unknown",
		Error:     "temporary",
	}))
	require.False(t, PaymentOrphanAutoClosesOnVerifiedCredit(PaymentOrphanEvent{
		EventType: "channel_deleted_unknown",
		Error:     ErrPaymentAmountMismatch.Error(),
	}))
	require.False(t, PaymentOrphanAutoClosesOnVerifiedCredit(PaymentOrphanEvent{
		EventType: "cross_channel_callback",
	}))
	require.False(t, PaymentOrphanAutoClosesOnVerifiedCredit(PaymentOrphanEvent{
		EventType: "team_payment_query",
		Error:     ErrPaymentMethodMismatch.Error(),
	}))
	require.False(t, PaymentOrphanAutoClosesOnVerifiedCredit(PaymentOrphanEvent{
		EventType: "PAYMENT_CALLBACK",
		Error:     ErrTopUpStatusInvalid.Error(),
	}))
}
