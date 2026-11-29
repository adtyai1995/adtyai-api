package model

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	AdtyVoucherPurposeMainUser     = "main_user"
	AdtyVoucherPurposeSiteMargin   = "site_margin"
	AdtyVoucherPurposeSiteCustomer = "site_customer"
	AdtyVoucherPurposeSiteOwner    = "site_owner"

	AdtyVoucherStatusPending   = "pending"
	AdtyVoucherStatusFrozen    = "frozen"
	AdtyVoucherStatusRedeemed  = "redeemed"
	AdtyVoucherStatusCancelled = "cancelled"

	AdtyVoucherSourcePlatform = "platform"
	AdtyVoucherSourceEarnings = "earnings"
	AdtyVoucherSourceMargin   = "margin"
	AdtyVoucherSourceMixed    = "mixed"

	AdtyVoucherProvider   = "adty_voucher"
	AdtyLedgerTypeVoucher = "voucher"
)

// AdtyVoucher is the one recharge-quota code. The plaintext is not stored.
type AdtyVoucher struct {
	Id                int64           `json:"id"`
	CodeHash          string          `json:"-" gorm:"uniqueIndex;type:varchar(64);not null"`
	CodeTail          string          `json:"code_tail" gorm:"type:varchar(8);not null"`
	Purpose           string          `json:"purpose" gorm:"type:varchar(32);index;not null"`
	Status            string          `json:"status" gorm:"type:varchar(16);index;not null"`
	AmountUSD         decimal.Decimal `json:"amount_usd" gorm:"type:decimal(20,8);not null"`
	Quota             int64           `json:"quota"`
	SourceKind        string          `json:"source_kind" gorm:"type:varchar(16);not null"`
	FrozenEarningsUSD decimal.Decimal `json:"frozen_earnings_usd" gorm:"type:decimal(20,8);not null;default:0"`
	FrozenMarginUSD   decimal.Decimal `json:"frozen_margin_usd" gorm:"type:decimal(20,8);not null;default:0"`
	SourceSiteId      int             `json:"source_site_id" gorm:"index"`
	TargetSiteId      int             `json:"target_site_id" gorm:"index"`
	DesignatedOwnerId int             `json:"designated_owner_id" gorm:"index"`
	IssuerId          int             `json:"issuer_id" gorm:"uniqueIndex:ux_adty_voucher_issuer_intent"`
	RedeemerId        int             `json:"redeemer_id" gorm:"index"`
	Reason            string          `json:"reason,omitempty" gorm:"type:varchar(200)"`
	BatchNo           string          `json:"batch_no,omitempty" gorm:"type:varchar(48);index"`
	IntentKey         *string         `json:"intent_key,omitempty" gorm:"uniqueIndex:ux_adty_voucher_issuer_intent;type:varchar(128)"`
	InheritedByMain   bool            `json:"inherited_by_main"`
	// TradeNo is empty until redeem. Uniqueness of non-empty values is enforced
	// by ux_adty_vouchers_trade_no, not by a full-column uniqueIndex, so pending
	// codes can share an empty trade number.
	TradeNo    string `json:"trade_no" gorm:"type:varchar(64);index"`
	CreatedAt  int64  `json:"created_at" gorm:"autoCreateTime"`
	RedeemedAt int64  `json:"redeemed_at"`
	UpdatedAt  int64  `json:"updated_at" gorm:"autoUpdateTime"`
}

func (AdtyVoucher) TableName() string { return "adty_vouchers" }

const adtyStoreVoucherLiabilityPrefix = AdtyStoreOptionPrefix + "voucher_liability."

// AdtyVoucherLiability is the Root-configured issuance cap for main-site codes.
// It is an obligation record, not a withdrawable wallet.
type AdtyVoucherLiability struct {
	Id        int64           `json:"id"`
	Scope     string          `json:"scope"`
	LimitUSD  decimal.Decimal `json:"limit_usd"`
	FrozenUSD decimal.Decimal `json:"frozen_usd"`
	SpentUSD  decimal.Decimal `json:"spent_usd"`
}

func adtyVoucherLiabilityKey(scope string) string {
	s := strings.TrimSpace(scope)
	if s == "" {
		s = "main"
	}
	return adtyStoreVoucherLiabilityPrefix + s
}

func GetAdtyVoucherLiability(db *gorm.DB, scope string) (AdtyVoucherLiability, error) {
	row := AdtyVoucherLiability{Scope: scope}
	_, err := ReadOptionStoreJSON(db, adtyVoucherLiabilityKey(scope), &row)
	if row.Scope == "" {
		row.Scope = scope
	}
	return row, err
}

func LockAdtyVoucherLiabilityTx(tx *gorm.DB, scope string) (*AdtyVoucherLiability, error) {
	row := AdtyVoucherLiability{Id: 1, Scope: scope}
	_, err := ReadOptionStoreJSONForUpdate(tx, adtyVoucherLiabilityKey(scope), &row)
	if err != nil {
		return nil, err
	}
	if row.Id == 0 {
		row.Id = 1
	}
	if row.Scope == "" {
		row.Scope = scope
	}
	return &row, nil
}

func SaveAdtyVoucherLiabilityTx(tx *gorm.DB, row *AdtyVoucherLiability) error {
	if row.Id == 0 {
		row.Id = 1
	}
	if row.Scope == "" {
		row.Scope = "main"
	}
	return WriteOptionStoreJSON(tx, adtyVoucherLiabilityKey(row.Scope), row)
}

func AdtyVoucherCodeHash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}
