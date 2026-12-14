package model

import (
	"errors"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AdtyAccountDomainSiteOwner    = "site_owner"
	AdtyAccountDomainMainReferral = "main_referral"

	AdtyAccountKindCommission = "commission"
)

// AdtySpreadMaturity records the remaining part of a site spread credit with a
// common withdrawal date. Ledger entries store signed changes to these amounts.
type AdtySpreadMaturity struct {
	UnlockAt  int64           `json:"unlock_at"`
	AmountUSD decimal.Decimal `json:"amount_usd"`
}

// AdtyAccount is the Layer-A unified fund account table (`adty_accounts`) with
// strict physical row-domain isolation on (domain, site_id, owner_id, kind):
//   - site_owner:    (domain='site_owner',    site_id=S, owner_id=S,           kind IN ('earnings','margin','operating'))
//   - main_referral: (domain='main_referral', site_id=0, owner_id=affiliate_id, kind='commission')
type AdtyAccount struct {
	SpreadMaturities           AdtyJSONSlice[AdtySpreadMaturity] `json:"-" gorm:"default:null"`
	Id                         int64                             `json:"id" gorm:"primaryKey"`
	Domain                     string                            `json:"-" gorm:"type:varchar(24);not null;default:'site_owner';uniqueIndex:ux_adty_account_domain_key,priority:1"`
	SiteId                     int                               `json:"site_id" gorm:"not null;default:0;uniqueIndex:ux_adty_account_domain_key,priority:2;index"`
	OwnerId                    int64                             `json:"-" gorm:"not null;default:0;uniqueIndex:ux_adty_account_domain_key,priority:3;index"`
	Kind                       string                            `json:"kind" gorm:"type:varchar(16);not null;default:'';uniqueIndex:ux_adty_account_domain_key,priority:4"`
	UserId                     int                               `json:"-" gorm:"not null;default:0;index"`
	Currency                   string                            `json:"currency" gorm:"type:varchar(16);default:'USD'"`
	PendingUSD                 decimal.Decimal                   `json:"-" gorm:"type:decimal(28,8);not null;default:0"`
	Balance                    decimal.Decimal                   `json:"balance" gorm:"type:decimal(28,8);not null;default:0"`
	FrozenUSD                  decimal.Decimal                   `json:"frozen_usd" gorm:"type:decimal(28,8);not null;default:0"`
	WithdrawnUSD               decimal.Decimal                   `json:"-" gorm:"type:decimal(28,8);not null;default:0"`
	ExcessFrozenUSD            decimal.Decimal                   `json:"excess_frozen_usd" gorm:"type:decimal(28,8);not null;default:0"`
	RequiredBalance            decimal.Decimal                   `json:"required_balance" gorm:"type:decimal(28,8);not null;default:0"`
	CycleTierUSD               decimal.Decimal                   `json:"cycle_tier_usd" gorm:"type:decimal(20,8);not null;default:0"`
	CycleUsedUSD               decimal.Decimal                   `json:"cycle_used_usd" gorm:"type:decimal(20,8);not null;default:0"`
	CycleCarryFrozenUSD        decimal.Decimal                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	CycleExternalTopupAccumUSD decimal.Decimal                   `json:"cycle_external_topup_accum_usd" gorm:"column:cycle_external_topup_accum_usd;type:decimal(20,8);not null;default:0"`
	CycleNumber                int64                             `json:"cycle_number" gorm:"not null;default:0"`
	CycleStartedAt             int64                             `json:"cycle_started_at" gorm:"not null;default:0"`
	CycleInitialUSD            *decimal.Decimal                  `json:"cycle_initial_usd" gorm:"type:decimal(28,8)"`
	CreatedAt                  int64                             `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt                  int64                             `json:"updated_at" gorm:"autoUpdateTime"`
}

func (AdtyAccount) TableName() string { return "adty_accounts" }

func (a *AdtyAccount) BeforeCreate(*gorm.DB) error {
	if a.Domain == "" {
		a.Domain = AdtyAccountDomainSiteOwner
	}
	if a.Domain == AdtyAccountDomainSiteOwner && a.OwnerId == 0 && a.SiteId > 0 {
		a.OwnerId = int64(a.SiteId)
	}
	if a.Currency == "" {
		a.Currency = "USD"
	}
	return nil
}

// FilterAdtyAccountsForRole enforces Red Line #2: operating wallets are permanently
// hidden from non-Root actors.
func FilterAdtyAccountsForRole(accounts []AdtyAccount, isRoot bool) []AdtyAccount {
	if isRoot {
		return accounts
	}
	out := make([]AdtyAccount, 0, len(accounts))
	for _, a := range accounts {
		if a.Kind == AdtySiteWalletOperating {
			continue
		}
		out = append(out, a)
	}
	return out
}

func FromReferralCommissionAccount(a ReferralCommissionAccount) AdtyAccount {
	cur := a.SettlementCurrency
	if cur == "" {
		cur = "USD"
	}
	return AdtyAccount{
		Id:           int64(a.Id),
		Domain:       AdtyAccountDomainMainReferral,
		SiteId:       0,
		OwnerId:      int64(a.AffiliateId),
		Kind:         AdtyAccountKindCommission,
		UserId:       a.UserId,
		Currency:     cur,
		PendingUSD:   a.PendingAmount,
		Balance:      a.AvailableAmount,
		FrozenUSD:    a.FrozenAmount,
		WithdrawnUSD: a.WithdrawnAmount,
		CreatedAt:    a.CreatedAt,
		UpdatedAt:    a.UpdatedAt,
	}
}

func (a AdtyAccount) ToReferralCommissionAccount() ReferralCommissionAccount {
	cur := a.Currency
	if cur == "" {
		cur = "USD"
	}
	return ReferralCommissionAccount{
		Id:                 int(a.Id),
		AffiliateId:        int(a.OwnerId),
		UserId:             a.UserId,
		SettlementCurrency: cur,
		PendingAmount:      a.PendingUSD,
		AvailableAmount:    a.Balance,
		FrozenAmount:       a.FrozenUSD,
		WithdrawnAmount:    a.WithdrawnUSD,
		CreatedAt:          a.CreatedAt,
		UpdatedAt:          a.UpdatedAt,
	}
}

func CreateReferralCommissionAccountTx(tx *gorm.DB, a *ReferralCommissionAccount, ignoreConflict ...bool) error {
	if a == nil {
		return nil
	}
	row := FromReferralCommissionAccount(*a)
	q := tx
	if len(ignoreConflict) > 0 && ignoreConflict[0] {
		q = q.Clauses(clause.OnConflict{DoNothing: true})
	}
	if err := q.Create(&row).Error; err != nil {
		return err
	}
	a.Id = int(row.Id)
	a.CreatedAt = row.CreatedAt
	a.UpdatedAt = row.UpdatedAt
	return nil
}

func FindReferralCommissionAccount(db *gorm.DB, affiliateID int) (*ReferralCommissionAccount, error) {
	var row AdtyAccount
	if err := db.Where("domain = ? AND site_id = 0 AND owner_id = ? AND kind = ?",
		AdtyAccountDomainMainReferral, int64(affiliateID), AdtyAccountKindCommission).First(&row).Error; err != nil {
		return nil, err
	}
	acc := row.ToReferralCommissionAccount()
	return &acc, nil
}

func LockReferralCommissionAccountTx(tx *gorm.DB, affiliateID int) (*ReferralCommissionAccount, error) {
	var row AdtyAccount
	if err := AdtyLockForUpdate(tx).Where("domain = ? AND site_id = 0 AND owner_id = ? AND kind = ?",
		AdtyAccountDomainMainReferral, int64(affiliateID), AdtyAccountKindCommission).First(&row).Error; err != nil {
		return nil, err
	}
	acc := row.ToReferralCommissionAccount()
	return &acc, nil
}

// AdtyAccountLedger is the Layer-A unified immutable ledger table (`adty_account_ledgers`),
// storing append-only movements for site_owner wallets and main_referral commission accounts.
type AdtyAccountLedger struct {
	SpreadMaturities  AdtyJSONSlice[AdtySpreadMaturity] `json:"-" gorm:"default:null"`
	Id                int64                             `json:"id" gorm:"primaryKey"`
	Domain            string                            `json:"-" gorm:"type:varchar(24);not null;default:'site_owner';index:idx_adty_acc_ledger_domain,priority:1"`
	SiteId            int                               `json:"site_id" gorm:"not null;default:0;index:idx_adty_acc_ledger_domain,priority:2;index"`
	WalletId          int64                             `json:"wallet_id" gorm:"index"`
	OwnerId           int64                             `json:"-" gorm:"not null;default:0;index"`
	UserId            int                               `json:"-" gorm:"not null;default:0;index"`
	WalletKind        string                            `json:"wallet_kind" gorm:"type:varchar(16);index"`
	Currency          string                            `json:"-" gorm:"type:varchar(16);not null;default:'USD'"`
	Delta             decimal.Decimal                   `json:"delta" gorm:"type:decimal(28,8);not null;default:0"`
	HoldDelta         decimal.Decimal                   `json:"hold_delta" gorm:"type:decimal(28,8);not null;default:0"`
	DeltaPending      decimal.Decimal                   `json:"-" gorm:"type:decimal(28,8);not null;default:0"`
	DeltaWithdrawn    decimal.Decimal                   `json:"-" gorm:"type:decimal(28,8);not null;default:0"`
	BalanceBefore     decimal.Decimal                   `json:"balance_before" gorm:"type:decimal(28,8);not null;default:0"`
	BalanceAfter      decimal.Decimal                   `json:"balance_after" gorm:"type:decimal(28,8);not null;default:0"`
	Type              string                            `json:"type" gorm:"type:varchar(32);index"`
	RefType           string                            `json:"ref_type" gorm:"type:varchar(32)"`
	RefId             string                            `json:"ref_id" gorm:"type:varchar(128);index"`
	CommissionId      int64                             `json:"-" gorm:"not null;default:0;index"`
	WithdrawalId      int64                             `json:"-" gorm:"not null;default:0;index"`
	Reason            string                            `json:"reason" gorm:"type:text"`
	OperatorId        int                               `json:"operator_id"`
	Operator          string                            `json:"-" gorm:"type:varchar(64);not null;default:''"`
	AllowOverdraft    bool                              `json:"allow_overdraft"`
	IdempotencyKey    string                            `json:"-" gorm:"uniqueIndex;type:varchar(191)"`
	MarginCycleBefore *string                           `json:"margin_cycle_before,omitempty" gorm:"type:text"`
	MarginCycleAfter  *string                           `json:"margin_cycle_after,omitempty" gorm:"type:text"`
	CreatedAt         int64                             `json:"created_at" gorm:"autoCreateTime;index"`

	// PlatformSupplementUSD is set only on a withdraw_platform_supplement line: the platform-funded
	// top-up paid out beyond the debited balance. The wallet does not move (Delta and HoldDelta stay zero).
	PlatformSupplementUSD decimal.Decimal `json:"-" gorm:"type:decimal(28,8);not null;default:0"`
	// Gift funding retains the consumption identity and signed quota alongside
	// the actual wallet split and margin-cycle snapshots. Historical rows keep
	// empty/zero attribution; a refund must not guess their original cycle.
	GiftOperationID string `json:"-" gorm:"type:varchar(191);not null;default:''"`
	GiftQuotaDelta  int64  `json:"-" gorm:"not null;default:0"`
}

func (AdtyAccountLedger) TableName() string { return "adty_account_ledgers" }

func (l *AdtyAccountLedger) BeforeCreate(*gorm.DB) error {
	if l.Domain == "" {
		l.Domain = AdtyAccountDomainSiteOwner
	}
	if l.Domain == AdtyAccountDomainSiteOwner && l.OwnerId == 0 && l.SiteId > 0 {
		l.OwnerId = int64(l.SiteId)
	}
	if l.Currency == "" {
		l.Currency = "USD"
	}
	return nil
}

func (l AdtyAccountLedger) immutableErr() error {
	if l.Domain == AdtyAccountDomainMainReferral {
		return ErrReferralLedgerImmutable
	}
	return ErrAdtySiteWalletLedgerImmutable
}

func (l AdtyAccountLedger) BeforeUpdate(*gorm.DB) error { return l.immutableErr() }
func (l AdtyAccountLedger) BeforeDelete(*gorm.DB) error { return l.immutableErr() }

func FromReferralCommissionLedger(l ReferralCommissionLedger) AdtyAccountLedger {
	cur := l.SettlementCurrency
	if cur == "" {
		cur = "USD"
	}
	op := l.Operator
	if op == "" {
		op = "system"
	}
	return AdtyAccountLedger{
		Id:             int64(l.Id),
		Domain:         AdtyAccountDomainMainReferral,
		SiteId:         0,
		OwnerId:        int64(l.AffiliateId),
		UserId:         l.UserId,
		WalletKind:     AdtyAccountKindCommission,
		Currency:       cur,
		Delta:          l.DeltaAvailable,
		HoldDelta:      l.DeltaFrozen,
		DeltaPending:   l.DeltaPending,
		DeltaWithdrawn: l.DeltaWithdrawn,
		Type:           l.Type,
		RefType:        l.RefType,
		RefId:          l.RefId,
		CommissionId:   int64(l.CommissionId),
		WithdrawalId:   int64(l.WithdrawalId),
		Reason:         l.Remark,
		Operator:       op,
		IdempotencyKey: l.ExternalRefId,
		CreatedAt:      l.CreatedAt,
	}
}

func (l AdtyAccountLedger) ToReferralCommissionLedger() ReferralCommissionLedger {
	cur := l.Currency
	if cur == "" {
		cur = "USD"
	}
	op := l.Operator
	if op == "" {
		op = "system"
	}
	return ReferralCommissionLedger{
		Id:                 int(l.Id),
		AffiliateId:        int(l.OwnerId),
		UserId:             l.UserId,
		CommissionId:       int(l.CommissionId),
		WithdrawalId:       int(l.WithdrawalId),
		Type:               l.Type,
		RefType:            l.RefType,
		RefId:              l.RefId,
		ExternalRefId:      l.IdempotencyKey,
		SettlementCurrency: cur,
		DeltaPending:       l.DeltaPending,
		DeltaAvailable:     l.Delta,
		DeltaFrozen:        l.HoldDelta,
		DeltaWithdrawn:     l.DeltaWithdrawn,
		Remark:             l.Reason,
		Operator:           op,
		CreatedAt:          l.CreatedAt,
	}
}

func CreateReferralCommissionLedgerTx(tx *gorm.DB, l *ReferralCommissionLedger) error {
	if l == nil {
		return errors.New("ledger entry is required")
	}
	row := FromReferralCommissionLedger(*l)
	if err := tx.Create(&row).Error; err != nil {
		return err
	}
	l.Id = int(row.Id)
	l.CreatedAt = row.CreatedAt
	return nil
}
