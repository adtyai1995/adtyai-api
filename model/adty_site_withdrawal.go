package model

import "github.com/shopspring/decimal"

const (
	AdtySiteWithdrawPending   = "pending"
	AdtySiteWithdrawPaying    = "paying"
	AdtySiteWithdrawPaid      = "paid"
	AdtySiteWithdrawRejected  = "rejected"
	AdtySiteWithdrawCancelled = "cancelled"
)

// AdtySiteWithdrawal is the DTO projection of one subsite owner earning
// withdrawal stored in unified `adty_withdrawals` (domain='site_owner').
// Canonical internal "canceled" is serialized as "cancelled" on this DTO
// for backward-compatible REST API contracts.
type AdtySiteWithdrawal struct {
	Id             int64                                `json:"id"`
	Domain         string                               `json:"domain,omitempty"`
	SiteId         int                                  `json:"site_id"`
	OwnerUserId    int                                  `json:"owner_user_id"`
	AmountUSD      decimal.Decimal                      `json:"amount_usd"`
	FeeUSD         decimal.Decimal                      `json:"fee_usd"`
	NetUSD         decimal.Decimal                      `json:"net_usd"`
	Method         string                               `json:"method"`
	Network        string                               `json:"network"`
	AccountNo      string                               `json:"account_no"`
	AccountName    string                               `json:"account_name"`
	QRImageURL     string                               `json:"qr_image_url"`
	Rate           string                               `json:"rate"`
	PayoutAmount   string                               `json:"payout_amount"`
	PayoutCurrency string                               `json:"payout_currency"`
	Status         string                               `json:"status"`
	IdempotencyKey string                               `json:"-"`
	ReceiptKey     *string                              `json:"-"`
	TxID           string                               `json:"tx_id"`
	ProofNote      string                               `json:"proof_note"`
	AttemptOpen    bool                                 `json:"attempt_open"`
	AttemptNumber  int                                  `json:"attempt_number"`
	PayoutAttempts AdtyJSONSlice[AdtySitePayoutAttempt] `json:"-"`
	ReviewerId     int                                  `json:"reviewer_id"`
	ReviewedAt     int64                                `json:"reviewed_at"`
	PaidAt         int64                                `json:"paid_at"`
	CreatedAt      int64                                `json:"created_at"`

	// PlatformSupplementUSD is the platform-funded top-up that rounds a final full clearance up to
	// whole six-decimal USDT; the debited AmountUSD is unchanged. Zero for ordinary orders.
	PlatformSupplementUSD decimal.Decimal `json:"platform_supplement_usd"`
}

// One attempt stays attached to its withdrawal even when a verified failure is retried.
// Stored inline inside adty_withdrawals.payout_attempts.
type AdtySitePayoutAttempt struct {
	Id                    int64            `json:"id"`
	WithdrawalId          int64            `json:"withdrawal_id"`
	Number                int              `json:"number"`
	Status                string           `json:"status"`
	AmountUSD             decimal.Decimal  `json:"amount_usd"`
	FeeUSD                *decimal.Decimal `json:"fee_usd,omitempty"`
	PayoutAmount          string           `json:"payout_amount,omitempty"`
	PlatformSupplementUSD *decimal.Decimal `json:"platform_supplement_usd,omitempty"`
	StartedBy             int              `json:"started_by"`
	CreatedAt             int64            `json:"created_at"`
	RecalledBy            int              `json:"recalled_by"`
	RecalledAt            int64            `json:"recalled_at"`
	RecallReason          string           `json:"recall_reason"`
	ResolvedBy            int              `json:"resolved_by"`
	ResolvedAt            int64            `json:"resolved_at"`
	Reference             string           `json:"reference"`
	Proof                 string           `json:"proof"`
}
