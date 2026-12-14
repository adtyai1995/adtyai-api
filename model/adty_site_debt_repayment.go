package model

import (
	"errors"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type AdtySiteDebtRepaymentAllocation struct {
	OffsetID  int64           `json:"offset_id"`
	Scope     string          `json:"scope"`
	OwnerKey  string          `json:"owner_key"`
	AmountUSD decimal.Decimal `json:"amount_usd"`
	BeforeUSD decimal.Decimal `json:"before_usd"`
	AfterUSD  decimal.Decimal `json:"after_usd"`
}

// AdtySiteDebtRepayment records verified offline cash applied directly to
// existing closed-site debt. It never credits a spendable wallet.
type AdtySiteDebtRepayment struct {
	ID                 int64                                          `json:"id" gorm:"primaryKey"`
	SiteID             int                                            `json:"site_id" gorm:"not null;index"`
	OperatorID         int                                            `json:"operator_id" gorm:"not null"`
	AmountUSD          decimal.Decimal                                `json:"amount_usd" gorm:"type:decimal(20,8);not null"`
	Proof              string                                         `json:"proof" gorm:"type:text;not null"`
	Reason             string                                         `json:"reason" gorm:"type:text;not null"`
	IdempotencyKey     string                                         `json:"idempotency_key" gorm:"type:varchar(64);not null;uniqueIndex"`
	EvidenceKey        string                                         `json:"-" gorm:"type:varchar(64);not null;uniqueIndex"`
	RequestFingerprint string                                         `json:"-" gorm:"type:varchar(64);not null"`
	Allocations        AdtyJSONSlice[AdtySiteDebtRepaymentAllocation] `json:"allocations"`
	AuditEventID       string                                         `json:"audit_event_id" gorm:"type:varchar(64);not null"`
	CreatedAt          int64                                          `json:"created_at" gorm:"autoCreateTime"`
}

func (AdtySiteDebtRepayment) TableName() string { return "adty_site_debt_repayments" }

var ErrAdtySiteDebtRepaymentImmutable = errors.New("site debt repayment is immutable")

func (AdtySiteDebtRepayment) BeforeUpdate(*gorm.DB) error { return ErrAdtySiteDebtRepaymentImmutable }
func (AdtySiteDebtRepayment) BeforeDelete(*gorm.DB) error { return ErrAdtySiteDebtRepaymentImmutable }
