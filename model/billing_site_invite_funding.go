package model

import (
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// SiteInviteFundingSnapshot separates an explicit decision not to promise
// commission from a legacy operation accepted before the funded cutover.
type SiteInviteFundingSnapshot struct {
	Version            int              `json:"version"`
	Reason             string           `json:"reason,omitempty"`
	TermsCaptured      bool             `json:"terms_captured,omitempty"`
	Eligible           bool             `json:"eligible,omitempty"`
	EligibilityReason  string           `json:"eligibility_reason,omitempty"`
	InviterID          int              `json:"inviter_id,omitempty"`
	Rate               decimal.Decimal  `json:"rate"`
	ObservationDays    int64            `json:"observation_days"`
	PendingCoverageCap *decimal.Decimal `json:"pending_coverage_cap,omitempty"`
	RiskHeld           bool             `json:"risk_held,omitempty"`
	QuotaCeiling       int64            `json:"quota_ceiling,omitempty"`
	EarningsUSD        decimal.Decimal  `json:"earnings_usd"`
	MarginUSD          decimal.Decimal  `json:"margin_usd"`
	Posted             bool             `json:"posted,omitempty"`
}

const (
	SiteInviteFundingLegacy = 0
	SiteInviteFundingV1     = 1
)

// The site row is locked before the operation, payer and wallet locks. The
// reserve hook runs only for a newly inserted request, after payer validation.
var AdtyReserveSiteInviteFundingTx func(tx *gorm.DB, site *AdtySite, op *BillingOperation, quotaCeiling int64) error

// Called after the request's final principal allocation in the billing transaction.
var AdtyFinalizeSiteInviteFundingTx func(tx *gorm.DB, op *BillingOperation) error
