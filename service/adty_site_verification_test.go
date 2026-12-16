package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAdtyOwnerWithdrawalDigestNormalizes8DecimalExpectedRate(t *testing.T) {
	// With 8-decimal parsing, trailing zeros on an 8-decimal rate canonicalize identically
	// to the stripped decimal representation (matching controller ParseBoundedDecimalString(..., 12, 8)).
	d1 := AdtyOwnerActionRequestDigest(AdtySiteOwnerActionWithdrawalCreate, AdtyOwnerWithdrawalDigestInput{
		AmountUSD:      "100.00",
		Method:         "usdt",
		Network:        "TRC20",
		AccountNo:      "TAddr123",
		ExpectedRate:   "0.99876540",
		IdempotencyKey: "wd-8dec-1",
	})
	d2 := AdtyOwnerActionRequestDigest(AdtySiteOwnerActionWithdrawalCreate, AdtyOwnerWithdrawalDigestInput{
		AmountUSD:      "100",
		Method:         "USDT",
		Network:        "trc20",
		AccountNo:      "TAddr123",
		ExpectedRate:   "0.9987654",
		IdempotencyKey: "wd-8dec-1",
	})
	assert.NotEmpty(t, d1)
	assert.Equal(t, d1, d2, "8-decimal expected_rate must normalize identically between step-up proof and controller")

	// Distinct 8th decimal digit produces a distinct digest.
	d3 := AdtyOwnerActionRequestDigest(AdtySiteOwnerActionWithdrawalCreate, AdtyOwnerWithdrawalDigestInput{
		AmountUSD:      "100",
		Method:         "usdt",
		Network:        "TRC20",
		AccountNo:      "TAddr123",
		ExpectedRate:   "0.99876543",
		IdempotencyKey: "wd-8dec-1",
	})
	assert.NotEqual(t, d1, d3)
}

func TestAdtyOwnerWithdrawalProofBindsConfirmedPayout(t *testing.T) {
	for _, action := range []string{AdtySiteOwnerActionWithdrawalCreate, AdtySiteOwnerActionMarginRefundCreate} {
		input := map[string]string{"amount_usd": "100", "method": "usdt", "network": "TRC20", "account_no": "TAddr123", "idempotency_key": "key", "expected_payout": "99.000000", "expected_fee": "1.00000000"}
		confirmed := AdtyOwnerActionRequestDigest(action, input)
		input["expected_payout"] = "99"
		assert.Equal(t, confirmed, AdtyOwnerActionRequestDigest(action, input))
		input["expected_fee"] = "1"
		assert.Equal(t, confirmed, AdtyOwnerActionRequestDigest(action, input))
		input["expected_fee"] = "1.00000001"
		assert.NotEqual(t, confirmed, AdtyOwnerActionRequestDigest(action, input))
		input["expected_fee"] = "1"
		input["expected_payout"] = "98"
		assert.NotEqual(t, confirmed, AdtyOwnerActionRequestDigest(action, input))
	}
}

func TestLegacyOwnerWithdrawalProofAcceptsOriginalPayoutField(t *testing.T) {
	for _, action := range []string{AdtySiteOwnerActionWithdrawalCreate, AdtySiteOwnerActionMarginRefundCreate} {
		input := map[string]string{"amount_usd": "100", "method": "usdt", "network": "TRC20", "account_no": "TAddr123", "idempotency_key": "key", "expected_rate": "0.95"}
		original := AdtyOwnerActionRequestDigest(action, input)
		input["expected_payout"] = "94.05"
		assert.Equal(t, original, AdtyOwnerActionRequestDigest(action, input))
	}
}

func TestModeF_P2_01_StaffRequestDigestExcludesPlaintextPassword(t *testing.T) {
	withPassword := AdtyStaffInput{
		Username:        "staff_a",
		DisplayName:     "Staff A",
		Password:        "SuperSecretPass123!",
		Role:            "support",
		Status:          "enabled",
		ExpectedVersion: 3,
	}
	withoutPassword := withPassword
	withoutPassword.Password = ""
	assert.Equal(t, AdtyStaffRequestDigest(withoutPassword), AdtyStaffRequestDigest(withPassword))
	assert.Equal(t,
		AdtyStaffRequestDigest(map[string]any{"expected_version": 3}),
		AdtyStaffRequestDigest(AdtyStaffInput{Password: "AnotherSecret999!", ExpectedVersion: 3}),
	)
}
