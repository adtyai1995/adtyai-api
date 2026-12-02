package model

import (
	"errors"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	AdtySiteWalletOperating = "operating"
	AdtySiteWalletEarnings  = "earnings"
	AdtySiteWalletMargin    = "margin"
)

var ErrAdtySiteWalletLedgerImmutable = errors.New("site wallet ledger is immutable")
var ErrAdtySiteTierPrincipalAdjustmentImmutable = errors.New("site tier principal adjustment is immutable")

const (
	AdtyTierPrincipalAdjustModeDelta    = "delta"
	AdtyTierPrincipalAdjustModeSetTotal = "set_total"
)

// AdtySiteTier is a root-managed, data-driven site level definition.
// Monetary values are USD and remain configurable instead of being embedded
// in code so the same table can support future commercial policies.
type AdtySiteTier struct {
	MaxMarkup           *decimal.Decimal `json:"-" gorm:"type:decimal(10,4);->"` // historical metadata
	Id                  int64            `json:"id"`
	Code                string           `json:"code" gorm:"uniqueIndex;type:varchar(32)"`
	Name                string           `json:"name" gorm:"type:varchar(128)"`
	MinMonthlyUSD       decimal.Decimal  `json:"min_monthly_usd" gorm:"type:decimal(20,8);not null;default:0"` // retained for compatibility; auto evaluation ignores it
	MinEffectiveUsers   int64            `json:"min_effective_users" gorm:"not null;default:0"`
	MinPrincipalUSD     decimal.Decimal  `json:"min_principal_usd" gorm:"type:decimal(20,8);not null;default:0"`
	MinConsumptionUSD   decimal.Decimal  `json:"min_consumption_usd" gorm:"type:decimal(20,8);not null;default:0"`
	CostFactor          *decimal.Decimal `json:"cost_factor" gorm:"type:decimal(10,6)"`
	DepositUSD          decimal.Decimal  `json:"deposit_usd" gorm:"type:decimal(20,8);not null;default:0"`
	PartnerReferralRate *decimal.Decimal `json:"partner_referral_rate" gorm:"type:decimal(10,6)"`
	Enabled             bool             `json:"enabled"`
	SortOrder           int              `json:"sort_order"`
	CreatedAt           int64            `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt           int64            `json:"updated_at" gorm:"autoUpdateTime"`
}

func (AdtySiteTier) TableName() string { return "adty_site_tiers" }

// LockReadyAdtySiteTiersForShareTx acquires FOR SHARE locks on all ready enabled
// site tiers in canonical code ASC order (Lock Order #2: AdtySiteTier -> AdtySite -> AdtySiteWallet).
func LockReadyAdtySiteTiersForShareTx(tx *gorm.DB) ([]AdtySiteTier, error) {
	hasTierTable, err := AdtyTableExists(tx, &AdtySiteTier{})
	if err != nil || !hasTierTable {
		return nil, err
	}
	var tiers []AdtySiteTier
	if err := AdtyLockForShare(tx).
		Where("enabled = ? AND cost_factor IS NOT NULL AND cost_factor > 0", true).
		Order("code ASC").
		Find(&tiers).Error; err != nil {
		return nil, err
	}
	return tiers, nil
}

// AdtySiteTierEvaluation is one idempotent auto-evaluation of a site's lifetime grade.
// Period idempotency is tracked in adty_sites.tier_eval_periods and records are written to audit_logs.
type AdtySiteTierEvaluation struct {
	Id               int64           `json:"id"`
	SiteId           int             `json:"site_id"`
	PeriodId         string          `json:"period_id"`
	StatAt           int64           `json:"stat_at"`
	EffectiveUsers   int64           `json:"effective_users"`
	PrincipalUSD     decimal.Decimal `json:"principal_usd"`
	ConsumptionUSD   decimal.Decimal `json:"consumption_usd"`
	TierCode         string          `json:"tier_code"`
	PreviousTierCode string          `json:"previous_tier_code"`
	Warned           bool            `json:"warned"`
	CreatedAt        int64           `json:"created_at"`
}

// AdtySiteTierPrincipalAdjustment is an immutable Root adjustment to a site's
// tier-evaluation cumulative customer recharge total (stored in adty_operating_principal_events
// with event_type='tier_adjust').
type AdtySiteTierPrincipalAdjustment struct {
	Id                int64           `json:"id"`
	SiteId            int             `json:"site_id"`
	Mode              string          `json:"mode"`
	DeltaUSD          decimal.Decimal `json:"delta_usd"`
	OnlineBeforeUSD   decimal.Decimal `json:"online_before_usd"`
	AdjustBeforeUSD   decimal.Decimal `json:"adjust_before_usd"`
	AdjustAfterUSD    decimal.Decimal `json:"adjust_after_usd"`
	EffectiveAfterUSD decimal.Decimal `json:"effective_after_usd"`
	TierBefore        string          `json:"tier_before"`
	TierAfter         string          `json:"tier_after"`
	Reason            string          `json:"reason"`
	OperatorId        int             `json:"operator_id"`
	IdempotencyKey    string          `json:"-"`
	CreatedAt         int64           `json:"created_at"`
}

// AdtySiteWallet is aliased to the Layer-A unified AdtyAccount (`adty_accounts`, domain='site_owner').
type AdtySiteWallet = AdtyAccount

// AdtySiteWalletLedger is aliased to the Layer-A unified AdtyAccountLedger (`adty_account_ledgers`, domain='site_owner').
type AdtySiteWalletLedger = AdtyAccountLedger

// AdtyPriceRevision records one price change (stored in official audit_logs as object_type='price_revision').
type AdtyPriceRevision struct {
	UserId      int    `json:"user_id"`
	Group       string `json:"group"`
	Model       string `json:"model"`
	Action      string `json:"action"`
	Version     int64  `json:"version"`
	EffectiveAt int64  `json:"effective_at"`
	BeforeState string `json:"before_state"`
	AfterState  string `json:"after_state"`
	Id          int64  `json:"id"`
	SiteId      int    `json:"site_id"`
	ActorId     int    `json:"actor_id"`
	Kind        string `json:"kind"`
	Before      string `json:"before"`
	After       string `json:"after"`
	CreatedAt   int64  `json:"created_at"`
}
