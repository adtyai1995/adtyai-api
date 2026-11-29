package model

import "github.com/shopspring/decimal"

const (
	AdtySiteInviteWithdrawPending  = "pending"
	AdtySiteInviteWithdrawApproved = "approved"
	AdtySiteInviteWithdrawRejected = "rejected"
	AdtySiteInviteWithdrawCanceled = "canceled"
	AdtySiteInviteWithdrawPaid     = "paid"

	AdtySiteInviteWithdrawItemFrozen   = "frozen"
	AdtySiteInviteWithdrawItemReleased = "released"
	AdtySiteInviteWithdrawItemPaid     = "paid"
)

// AdtySiteInviteWithdrawal is the DTO projection of one subsite customer
// invite-commission withdrawal stored in unified `adty_withdrawals`
// (domain='site_invite').
type AdtySiteInviteWithdrawal struct {
	Id               int64           `json:"id"`
	SiteId           int             `json:"site_id"`
	UserId           int             `json:"user_id"`
	RequestedUSD     decimal.Decimal `json:"requested_usd"`
	AmountUSD        decimal.Decimal `json:"amount_usd"`
	FeeUSD           decimal.Decimal `json:"fee_usd"`
	NetUSD           decimal.Decimal `json:"net_usd"`
	Method           string          `json:"method"`
	Network          string          `json:"network"`
	AccountNo        string          `json:"account_no"`
	AccountName      string          `json:"account_name"`
	QRImageURL       string          `json:"qr_image_url"`
	Rate             string          `json:"rate"`
	PayoutAmount     string          `json:"payout_amount"`
	PayoutCurrency   string          `json:"payout_currency"`
	Status           string          `json:"status"`
	IdempotencyKey   string          `json:"-"`
	CancelDeadline   int64           `json:"cancel_deadline"`
	QuoteID          string          `json:"-"`
	PaidBy           int             `json:"paid_by"`
	FailureBy        int             `json:"failure_by"`
	FailureAt        int64           `json:"failure_at"`
	LegacyDecisionBy int             `json:"legacy_decision_by,omitempty"`
	LegacyDecisionAt int64           `json:"legacy_decision_at,omitempty"`
	ReviewedBy       int             `json:"reviewed_by"`
	ReviewedAt       int64           `json:"reviewed_at"`
	PaidAt           int64           `json:"paid_at"`
	ReceiptKey       *string         `json:"-"`
	TxID             string          `json:"tx_id"`
	ProofNote        string          `json:"proof_note"`
	RejectReason     string          `json:"reject_reason"`
	CreatedAt        int64           `json:"created_at"`
}

// AdtySiteInviteWithdrawalItem is the DTO projection of one inline allocation
// slice stored inside `adty_withdrawals.items`.
type AdtySiteInviteWithdrawalItem struct {
	Id           int64           `json:"id"`
	ReleasedUSD  decimal.Decimal `json:"released_usd"`
	RefundUSD    decimal.Decimal `json:"refund_usd"`
	WithdrawalId int64           `json:"withdrawal_id"`
	CommissionId int64           `json:"commission_id"`
	AmountUSD    decimal.Decimal `json:"amount_usd"`
	Status       string          `json:"status"`
}
