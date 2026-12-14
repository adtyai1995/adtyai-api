package model

import (
	"strings"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	AdtyWithdrawalDomainMainReferral          = "main_referral"
	AdtyWithdrawalDomainSiteInvite            = "site_invite"
	AdtyWithdrawalDomainSiteOwner             = "site_owner"
	AdtyWithdrawalDomainSiteOwnerMarginRefund = "site_owner_margin_refund"

	AdtyWithdrawalStatusPending  = "pending"
	AdtyWithdrawalStatusApproved = "approved"
	AdtyWithdrawalStatusPaying   = "paying"
	AdtyWithdrawalStatusPaid     = "paid"
	AdtyWithdrawalStatusRejected = "rejected"
	AdtyWithdrawalStatusCanceled = "canceled"
)

// AdtyWithdrawalItemEntry stores one commission allocation slice inline inside
// adty_withdrawals.items, replacing both referral_withdrawal_items and
// adty_site_invite_withdrawal_items.
type AdtyWithdrawalItemEntry struct {
	Id                    int64           `json:"id"`
	CommissionId          int64           `json:"commission_id"`
	AmountUSD             decimal.Decimal `json:"amount_usd"`
	PendingClawbackAmount decimal.Decimal `json:"pending_clawback_amount,omitempty"`
	ProviderClawbackUSD   decimal.Decimal `json:"provider_clawback_usd,omitempty"`
	ReleasedUSD           decimal.Decimal `json:"released_usd,omitempty"`
	RefundUSD             decimal.Decimal `json:"refund_usd,omitempty"`
	Status                string          `json:"status"`
	CreatedAt             int64           `json:"created_at,omitempty"`
}

// AdtyWithdrawal is the unified Layer-B withdrawal state machine table
// consolidating main-site referral withdrawals (domain='main_referral'),
// subsite customer invite withdrawals (domain='site_invite'), and subsite
// owner earnings withdrawals (domain='site_owner').
//
// Canonical internal status always uses "canceled" (single-L); the API adapter
// ToAdtySiteWithdrawal maps "canceled" -> "cancelled" for backward-compatible
// site-owner withdrawal responses.
type AdtyWithdrawal struct {
	OverlapCheckPending bool `json:"-" gorm:"not null;default:false"`

	Id               int64                                  `json:"id" gorm:"primaryKey;autoIncrement"`
	Domain           string                                 `json:"domain" gorm:"type:varchar(24);not null;uniqueIndex:ux_adty_wd_domain_idem,priority:1"`
	SiteId           int                                    `json:"site_id" gorm:"not null;default:0"`
	UserId           int                                    `json:"user_id" gorm:"not null;default:0"`
	AffiliateId      int                                    `json:"affiliate_id" gorm:"not null;default:0;index"`
	Currency         string                                 `json:"currency" gorm:"type:varchar(16);not null;default:'USD'"`
	RequestedUSD     decimal.Decimal                        `json:"requested_usd" gorm:"type:decimal(20,8);not null;default:0"`
	AmountUSD        decimal.Decimal                        `json:"amount_usd" gorm:"type:decimal(20,8);not null;default:0"`
	FeeUSD           decimal.Decimal                        `json:"fee_usd" gorm:"type:decimal(20,8);not null;default:0"`
	NetUSD           decimal.Decimal                        `json:"net_usd" gorm:"type:decimal(20,8);not null;default:0"`
	Method           string                                 `json:"method" gorm:"type:varchar(32);not null;default:''"`
	Network          string                                 `json:"network" gorm:"type:varchar(32);not null;default:''"`
	AccountNo        string                                 `json:"account_no" gorm:"type:text"`
	AccountName      string                                 `json:"account_name" gorm:"type:varchar(128)"`
	QRImageURL       string                                 `json:"qr_image_url" gorm:"column:qr_image_url;type:text"`
	Rate             string                                 `json:"rate" gorm:"type:varchar(32)"`
	PayoutAmount     string                                 `json:"payout_amount" gorm:"type:varchar(32)"`
	PayoutCurrency   string                                 `json:"payout_currency" gorm:"type:varchar(16)"`
	Status           string                                 `json:"status" gorm:"type:varchar(32);not null"`
	IdempotencyKey   *string                                `json:"-" gorm:"type:varchar(128);uniqueIndex:ux_adty_wd_domain_idem,priority:2"`
	ReceiptKey       *string                                `json:"-" gorm:"type:varchar(64);uniqueIndex:ux_adty_wd_receipt"`
	TxID             string                                 `json:"tx_id" gorm:"column:tx_id;type:varchar(128)"`
	ProofNote        string                                 `json:"proof_note" gorm:"type:text"`
	PaymentProofURL  string                                 `json:"payment_proof_url" gorm:"type:text"`
	RejectProofURL   string                                 `json:"reject_proof_url" gorm:"type:text"`
	ApplicantNote    string                                 `json:"applicant_note" gorm:"type:text"`
	AdminNote        string                                 `json:"admin_note" gorm:"type:text"`
	RejectReason     string                                 `json:"reject_reason" gorm:"type:text"`
	QuoteID          string                                 `json:"-" gorm:"column:quote_id;type:varchar(64)"`
	AttemptOpen      bool                                   `json:"attempt_open" gorm:"not null;default:false"`
	AttemptNumber    int                                    `json:"attempt_number" gorm:"not null;default:0"`
	PayoutAttempts   AdtyJSONSlice[AdtySitePayoutAttempt]   `json:"-" gorm:"column:payout_attempts"`
	Items            AdtyJSONSlice[AdtyWithdrawalItemEntry] `json:"-" gorm:"column:items"`
	SubmittedAt      int64                                  `json:"submitted_at" gorm:"not null;default:0;index"`
	ApprovedAt       int64                                  `json:"approved_at" gorm:"not null;default:0"`
	PayoutDeadlineAt int64                                  `json:"payout_deadline_at" gorm:"not null;default:0"`
	CancelDeadline   int64                                  `json:"cancel_deadline" gorm:"not null;default:0"`
	ReviewedBy       int                                    `json:"reviewed_by" gorm:"not null;default:0;index"`
	ReviewedAt       int64                                  `json:"reviewed_at" gorm:"not null;default:0"`
	PaidBy           int                                    `json:"paid_by" gorm:"not null;default:0;index"`
	PaidAt           int64                                  `json:"paid_at" gorm:"not null;default:0"`
	RejectedBy       int                                    `json:"rejected_by" gorm:"not null;default:0"`
	RejectedAt       int64                                  `json:"rejected_at" gorm:"not null;default:0"`
	CanceledBy       int                                    `json:"canceled_by" gorm:"not null;default:0"`
	CanceledAt       int64                                  `json:"canceled_at" gorm:"not null;default:0"`
	FailureBy        int                                    `json:"failure_by" gorm:"not null;default:0"`
	FailureAt        int64                                  `json:"failure_at" gorm:"not null;default:0"`
	LegacyDecisionBy int                                    `json:"legacy_decision_by,omitempty" gorm:"not null;default:0"`
	LegacyDecisionAt int64                                  `json:"legacy_decision_at,omitempty" gorm:"not null;default:0"`
	CreatedAt        int64                                  `json:"created_at" gorm:"autoCreateTime;index"`
	UpdatedAt        int64                                  `json:"updated_at" gorm:"autoUpdateTime"`

	// PlatformSupplementUSD is what the platform adds so a final full clearance is paid in whole
	// six-decimal USDT. AmountUSD stays the exact balance debited; zero on every ordinary order.
	PlatformSupplementUSD decimal.Decimal `json:"platform_supplement_usd" gorm:"type:decimal(20,8);not null;default:0"`
}

func (AdtyWithdrawal) TableName() string { return "adty_withdrawals" }

func (w *AdtyWithdrawal) BeforeCreate(*gorm.DB) error {
	w.Status = NormalizeAdtyWithdrawalStatus(w.Status)
	if w.Currency == "" {
		w.Currency = "USD"
	}
	if w.IdempotencyKey != nil && strings.TrimSpace(*w.IdempotencyKey) == "" {
		w.IdempotencyKey = nil
	}
	if w.ReceiptKey != nil && strings.TrimSpace(*w.ReceiptKey) == "" {
		w.ReceiptKey = nil
	}
	return nil
}

// NormalizeAdtyWithdrawalStatus unifies legacy "cancelled" spelling to canonical "canceled".
func NormalizeAdtyWithdrawalStatus(status string) string {
	s := strings.TrimSpace(status)
	if s == AdtySiteWithdrawCancelled {
		return AdtyWithdrawalStatusCanceled
	}
	return s
}

func nullableTrimmedString(raw string) *string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	return &s
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// NextAdtyWithdrawalItemID returns a globally unique, deterministic positive item ID
// scoped under withdrawalID so downstream idempotency keys (e.g. payout-refund:<item_id>)
// never collide across distinct withdrawals.
func NextAdtyWithdrawalItemID(withdrawalID int64, items []AdtyWithdrawalItemEntry) int64 {
	base := withdrawalID * 100000
	if base < 0 {
		base = 0
	}
	maxID := base
	for _, it := range items {
		if it.Id > maxID {
			maxID = it.Id
		}
	}
	return maxID + 1
}

// CloneItems returns a shallow copy of the inline allocation slice safe for mutation.
func (w *AdtyWithdrawal) CloneItems() AdtyJSONSlice[AdtyWithdrawalItemEntry] {
	if w == nil || len(w.Items) == 0 {
		return AdtyJSONSlice[AdtyWithdrawalItemEntry]{}
	}
	out := make(AdtyJSONSlice[AdtyWithdrawalItemEntry], len(w.Items))
	copy(out, w.Items)
	return out
}

// --- Conversions: Main-site ReferralWithdrawal ---

func FromReferralWithdrawal(w *ReferralWithdrawal) AdtyWithdrawal {
	if w == nil {
		return AdtyWithdrawal{Domain: AdtyWithdrawalDomainMainReferral, Currency: "USD"}
	}
	currency := strings.TrimSpace(w.SettlementCurrency)
	if currency == "" {
		currency = "USD"
	}
	payoutCurrency := ""
	switch w.AccountType {
	case ReferralWithdrawToUSDT:
		payoutCurrency = "USDT"
	case ReferralWithdrawToAlipay:
		payoutCurrency = "CNY"
	case ReferralWithdrawToBalance:
		payoutCurrency = currency
	}
	return AdtyWithdrawal{
		Id:               int64(w.Id),
		Domain:           AdtyWithdrawalDomainMainReferral,
		SiteId:           0,
		UserId:           w.UserId,
		AffiliateId:      w.AffiliateId,
		Currency:         currency,
		RequestedUSD:     w.RequestedAmount,
		AmountUSD:        w.Amount,
		FeeUSD:           w.FeeAmount,
		NetUSD:           w.NetAmount,
		Method:           w.AccountType,
		Network:          w.AccountNetwork,
		AccountNo:        w.AccountNo,
		AccountName:      w.AccountName,
		QRImageURL:       w.QRImageURL,
		Rate:             w.CNYRate,
		PayoutAmount:     w.CNYAmount,
		PayoutCurrency:   payoutCurrency,
		Status:           NormalizeAdtyWithdrawalStatus(w.Status),
		IdempotencyKey:   w.IdempotencyKey,
		ReceiptKey:       w.ReceiptKey,
		TxID:             w.PaymentTxnNo,
		PaymentProofURL:  w.PaymentProofURL,
		RejectProofURL:   w.RejectProofURL,
		ApplicantNote:    w.ApplicantNote,
		AdminNote:        w.AdminNote,
		RejectReason:     w.RejectReason,
		SubmittedAt:      w.SubmittedAt,
		ApprovedAt:       w.ApprovedAt,
		PayoutDeadlineAt: w.PayoutDeadlineAt,
		CancelDeadline:   w.CancelDeadline,
		PaidAt:           w.PaidAt,
		RejectedAt:       w.RejectedAt,
		CanceledAt:       w.CanceledAt,
		ReviewedBy:       w.ReviewedBy,
		PaidBy:           w.PaidBy,
		RejectedBy:       w.RejectedBy,
		CanceledBy:       w.CanceledBy,
		CreatedAt:        w.CreatedAt,
		UpdatedAt:        w.UpdatedAt,
	}
}

func (w AdtyWithdrawal) ToReferralWithdrawal() ReferralWithdrawal {
	currency := w.Currency
	if currency == "" {
		currency = "USD"
	}
	return ReferralWithdrawal{
		Id:                 int(w.Id),
		AffiliateId:        w.AffiliateId,
		UserId:             w.UserId,
		SettlementCurrency: currency,
		RequestedAmount:    w.RequestedUSD,
		Amount:             w.AmountUSD,
		FeeAmount:          w.FeeUSD,
		NetAmount:          w.NetUSD,
		AccountType:        w.Method,
		AccountName:        w.AccountName,
		AccountNo:          w.AccountNo,
		AccountNetwork:     w.Network,
		QRImageURL:         w.QRImageURL,
		CNYRate:            w.Rate,
		CNYAmount:          w.PayoutAmount,
		ApplicantNote:      w.ApplicantNote,
		AdminNote:          w.AdminNote,
		PaymentProofURL:    w.PaymentProofURL,
		PaymentTxnNo:       w.TxID,
		ReceiptKey:         w.ReceiptKey,
		RejectProofURL:     w.RejectProofURL,
		Status:             w.Status,
		IdempotencyKey:     w.IdempotencyKey,
		SubmittedAt:        w.SubmittedAt,
		ApprovedAt:         w.ApprovedAt,
		PayoutDeadlineAt:   w.PayoutDeadlineAt,
		CancelDeadline:     w.CancelDeadline,
		PaidAt:             w.PaidAt,
		RejectedAt:         w.RejectedAt,
		CanceledAt:         w.CanceledAt,
		ReviewedBy:         w.ReviewedBy,
		PaidBy:             w.PaidBy,
		RejectedBy:         w.RejectedBy,
		CanceledBy:         w.CanceledBy,
		RejectReason:       w.RejectReason,
		CreatedAt:          w.CreatedAt,
		UpdatedAt:          w.UpdatedAt,
	}
}

func (w AdtyWithdrawal) ToReferralWithdrawalItems() []ReferralWithdrawalItem {
	out := make([]ReferralWithdrawalItem, 0, len(w.Items))
	for _, it := range w.Items {
		out = append(out, ReferralWithdrawalItem{
			Id:                    int(it.Id),
			WithdrawalId:          int(w.Id),
			CommissionId:          int(it.CommissionId),
			AllocatedAmount:       it.AmountUSD,
			PendingClawbackAmount: it.PendingClawbackAmount,
			ProviderClawbackUSD:   it.ProviderClawbackUSD,
			Status:                it.Status,
			CreatedAt:             it.CreatedAt,
		})
	}
	return out
}

// --- Conversions: Subsite Invite Withdrawal ---

func FromAdtySiteInviteWithdrawal(w *AdtySiteInviteWithdrawal) AdtyWithdrawal {
	if w == nil {
		return AdtyWithdrawal{Domain: AdtyWithdrawalDomainSiteInvite, Currency: "USD"}
	}
	return AdtyWithdrawal{
		Id:               w.Id,
		Domain:           AdtyWithdrawalDomainSiteInvite,
		SiteId:           w.SiteId,
		UserId:           w.UserId,
		Currency:         "USD",
		RequestedUSD:     w.RequestedUSD,
		AmountUSD:        w.AmountUSD,
		FeeUSD:           w.FeeUSD,
		NetUSD:           w.NetUSD,
		Method:           w.Method,
		Network:          w.Network,
		AccountNo:        w.AccountNo,
		AccountName:      w.AccountName,
		QRImageURL:       w.QRImageURL,
		Rate:             w.Rate,
		PayoutAmount:     w.PayoutAmount,
		PayoutCurrency:   w.PayoutCurrency,
		Status:           NormalizeAdtyWithdrawalStatus(w.Status),
		IdempotencyKey:   nullableTrimmedString(w.IdempotencyKey),
		CancelDeadline:   w.CancelDeadline,
		QuoteID:          w.QuoteID,
		PaidBy:           w.PaidBy,
		FailureBy:        w.FailureBy,
		FailureAt:        w.FailureAt,
		LegacyDecisionBy: w.LegacyDecisionBy,
		LegacyDecisionAt: w.LegacyDecisionAt,
		ReviewedBy:       w.ReviewedBy,
		ReviewedAt:       w.ReviewedAt,
		PaidAt:           w.PaidAt,
		ReceiptKey:       w.ReceiptKey,
		TxID:             w.TxID,
		ProofNote:        w.ProofNote,
		RejectReason:     w.RejectReason,
		CreatedAt:        w.CreatedAt,
	}
}

func (w AdtyWithdrawal) ToAdtySiteInviteWithdrawal() AdtySiteInviteWithdrawal {
	return AdtySiteInviteWithdrawal{
		Id:               w.Id,
		SiteId:           w.SiteId,
		UserId:           w.UserId,
		RequestedUSD:     w.RequestedUSD,
		AmountUSD:        w.AmountUSD,
		FeeUSD:           w.FeeUSD,
		NetUSD:           w.NetUSD,
		Method:           w.Method,
		Network:          w.Network,
		AccountNo:        w.AccountNo,
		AccountName:      w.AccountName,
		QRImageURL:       w.QRImageURL,
		Rate:             w.Rate,
		PayoutAmount:     w.PayoutAmount,
		PayoutCurrency:   w.PayoutCurrency,
		Status:           w.Status,
		IdempotencyKey:   derefString(w.IdempotencyKey),
		CancelDeadline:   w.CancelDeadline,
		QuoteID:          w.QuoteID,
		PaidBy:           w.PaidBy,
		FailureBy:        w.FailureBy,
		FailureAt:        w.FailureAt,
		LegacyDecisionBy: w.LegacyDecisionBy,
		LegacyDecisionAt: w.LegacyDecisionAt,
		ReviewedBy:       w.ReviewedBy,
		ReviewedAt:       w.ReviewedAt,
		PaidAt:           w.PaidAt,
		ReceiptKey:       w.ReceiptKey,
		TxID:             w.TxID,
		ProofNote:        w.ProofNote,
		RejectReason:     w.RejectReason,
		CreatedAt:        w.CreatedAt,
	}
}

// --- Conversions: Subsite Owner Earnings Withdrawal ---

func FromAdtySiteWithdrawal(w *AdtySiteWithdrawal) AdtyWithdrawal {
	if w == nil {
		return AdtyWithdrawal{Domain: AdtyWithdrawalDomainSiteOwner, Currency: "USD"}
	}
	domain := strings.TrimSpace(w.Domain)
	if domain == "" {
		domain = AdtyWithdrawalDomainSiteOwner
	}
	return AdtyWithdrawal{
		Id:             w.Id,
		Domain:         domain,
		SiteId:         w.SiteId,
		UserId:         w.OwnerUserId,
		Currency:       "USD",
		RequestedUSD:   w.AmountUSD,
		AmountUSD:      w.AmountUSD,
		FeeUSD:         w.FeeUSD,
		NetUSD:         w.NetUSD,
		Method:         w.Method,
		Network:        w.Network,
		AccountNo:      w.AccountNo,
		AccountName:    w.AccountName,
		QRImageURL:     w.QRImageURL,
		Rate:           w.Rate,
		PayoutAmount:   w.PayoutAmount,
		PayoutCurrency: w.PayoutCurrency,
		Status:         NormalizeAdtyWithdrawalStatus(w.Status),
		IdempotencyKey: nullableTrimmedString(w.IdempotencyKey),
		ReceiptKey:     w.ReceiptKey,
		TxID:           w.TxID,
		ProofNote:      w.ProofNote,
		AttemptOpen:    w.AttemptOpen,
		AttemptNumber:  w.AttemptNumber,
		PayoutAttempts: w.PayoutAttempts,
		ReviewedBy:     w.ReviewerId,
		ReviewedAt:     w.ReviewedAt,
		PaidAt:         w.PaidAt,
		CreatedAt:      w.CreatedAt,

		PlatformSupplementUSD: w.PlatformSupplementUSD,
	}
}

func (w AdtyWithdrawal) ToAdtySiteWithdrawal() AdtySiteWithdrawal {
	status := w.Status
	if status == AdtyWithdrawalStatusCanceled {
		status = AdtySiteWithdrawCancelled
	}
	return AdtySiteWithdrawal{
		Id:             w.Id,
		Domain:         w.Domain,
		SiteId:         w.SiteId,
		OwnerUserId:    w.UserId,
		AmountUSD:      w.AmountUSD,
		FeeUSD:         w.FeeUSD,
		NetUSD:         w.NetUSD,
		Method:         w.Method,
		Network:        w.Network,
		AccountNo:      w.AccountNo,
		AccountName:    w.AccountName,
		QRImageURL:     w.QRImageURL,
		Rate:           w.Rate,
		PayoutAmount:   w.PayoutAmount,
		PayoutCurrency: w.PayoutCurrency,
		Status:         status,
		IdempotencyKey: derefString(w.IdempotencyKey),
		ReceiptKey:     w.ReceiptKey,
		TxID:           w.TxID,
		ProofNote:      w.ProofNote,
		AttemptOpen:    w.AttemptOpen,
		AttemptNumber:  w.AttemptNumber,
		PayoutAttempts: w.PayoutAttempts,
		ReviewerId:     w.ReviewedBy,
		ReviewedAt:     w.ReviewedAt,
		PaidAt:         w.PaidAt,
		CreatedAt:      w.CreatedAt,

		PlatformSupplementUSD: w.PlatformSupplementUSD,
	}
}
