package model

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R10_02_PaymentOrderViewRedactsGiftReserveChannelNameAndManualProof(t *testing.T) {
	manualOrder := PaymentOrder{
		TradeNo:               "TOPUP-R10-MANUAL",
		UserId:                42,
		SiteId:                7,
		Status:                common.TopUpStatusSuccess,
		ChannelId:             99,
		ChannelName:           "internal-root-bepusdt-prod-01",
		MethodLabel:           "USDT (TRC20)",
		PaidSource:            AdtyPaymentSourceManual,
		PaidTxHash:            "MANUAL_PROOF_OPERATOR_NOTE_999",
		GiftReserveSource:     "earning+margin",
		GiftReserveEarning:    decimal.RequireFromString("12.5"),
		GiftReserveMargin:     decimal.RequireFromString("7.5"),
		GiftFulfillmentStatus: "fulfilled",
		FaceUSD:               decimal.NewFromInt(100),
	}

	raw, err := json.Marshal(manualOrder.View())
	require.NoError(t, err)

	var top map[string]any
	require.NoError(t, json.Unmarshal(raw, &top))
	fields, ok := top["ext"].(map[string]any)
	require.True(t, ok, "PaymentOrderView must serialize ext object")

	// Gift reserve internal split fields MUST never serialize into JSON.
	assert.NotContains(t, fields, "gift_reserve_source")
	assert.NotContains(t, fields, "gift_reserve_earning")
	assert.NotContains(t, fields, "gift_reserve_margin")

	// Internal Root channel name and manual completion proof/source MUST be cleared in View().
	assert.Equal(t, "", fields["channel_name"])
	assert.Equal(t, "", fields["paid_tx_hash"])
	assert.Equal(t, "", fields["paid_source"])
	// Safe customer-facing metadata stays intact.
	assert.Equal(t, "USDT (TRC20)", fields["method_label"])
	assert.Equal(t, "fulfilled", fields["gift_fulfillment_status"])

	// On-chain callback orders retain their blockchain paid_tx_hash while still redacting channel_name.
	chainOrder := PaymentOrder{
		TradeNo:            "TOPUP-R10-CHAIN",
		UserId:             42,
		SiteId:             7,
		Status:             common.TopUpStatusSuccess,
		ChannelId:          99,
		ChannelName:        "internal-root-bepusdt-prod-01",
		PaidSource:         AdtyPaymentSourceCallback,
		PaidTxHash:         "0xabc123onchainhash",
		GiftReserveSource:  "earning",
		GiftReserveEarning: decimal.NewFromInt(5),
	}
	chainRaw, err := json.Marshal(chainOrder.View())
	require.NoError(t, err)
	var chainTop map[string]any
	require.NoError(t, json.Unmarshal(chainRaw, &chainTop))
	chainFields, ok := chainTop["ext"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, chainFields, "gift_reserve_source")
	assert.NotContains(t, chainFields, "gift_reserve_earning")
	assert.NotContains(t, chainFields, "gift_reserve_margin")
	assert.Equal(t, "", chainFields["channel_name"])
	assert.Equal(t, "0xabc123onchainhash", chainFields["paid_tx_hash"])
	assert.Equal(t, AdtyPaymentSourceCallback, chainFields["paid_source"])
}
