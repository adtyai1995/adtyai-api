package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func referralDecimalJSONNumber(d decimal.Decimal) common.RawMessage {
	return common.RawMessage(d.String())
}

// ReferralDecimalJSONNumber formats a decimal as an unquoted JSON number token
// for flat referral API DTO serialization without double marshal/unmarshal.
func ReferralDecimalJSONNumber(d decimal.Decimal) common.RawMessage {
	return common.RawMessage(d.String())
}

// 推广返佣的 12 张表（任务 6.1）。金额列统一使用 shopspring/decimal.Decimal（PG numeric(20,6)），
// 并通过 MarshalJSON 保持 JSON 数字输出兼容，彻底消除 float8 精度漂移。

type ReferralAffiliate struct {
	Id                  int                   `json:"id"`
	SiteId              int                   `json:"-" gorm:"not null;default:0;uniqueIndex:ux_referral_affiliate_site_user,priority:1"`
	UserId              int                   `json:"user_id" gorm:"uniqueIndex:ux_referral_affiliate_site_user,priority:2;index"`
	InviteCode          string                `json:"invite_code" gorm:"type:varchar(32);index"`
	Status              string                `json:"status" gorm:"type:varchar(32);index"`
	SourceType          string                `json:"source_type" gorm:"type:varchar(32);default:'register'"`
	PartnerStatus       string                `json:"partner_status" gorm:"type:varchar(16);index"`
	ApplicantNote       string                `json:"applicant_note" gorm:"type:text"`
	RateOverride        *common.DecimalNumber `json:"rate_override" gorm:"type:decimal(10,6)"`
	AcquisitionEnabled  bool                  `json:"acquisition_enabled"`
	SettlementEnabled   bool                  `json:"settlement_enabled"`
	WithdrawalEnabled   bool                  `json:"withdrawal_enabled"`
	RiskReason          string                `json:"risk_reason" gorm:"type:text"`
	RiskNote            string                `json:"risk_note" gorm:"type:text"`
	ApprovedBy          int                   `json:"approved_by" gorm:"index"`
	ApprovedAt          int64                 `json:"approved_at" gorm:"default:0"`
	DisabledBy          int                   `json:"disabled_by" gorm:"index"`
	DisabledAt          int64                 `json:"disabled_at" gorm:"default:0"`
	PendingReviewCursor int64                 `json:"pending_review_cursor" gorm:"default:0;index"`
	// SiteOwnerSince 是开分站的时间（11.1 开站时写入，关站时不清）。大于 0 时邀请返佣停止，
	// 由管理员在推广管理里「恢复邀请返佣」清零（执行层决定 27）。
	SiteOwnerSince int64 `json:"site_owner_since" gorm:"default:0"`
	CreatedAt      int64 `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt      int64 `json:"updated_at" gorm:"autoUpdateTime"`
}

func FromAdtySiteReferralAffiliate(a AdtySiteReferralAffiliate) ReferralAffiliate {
	var rate *common.DecimalNumber
	if a.RateOverride != nil {
		rate = common.NewDecimalNumberPtr(*a.RateOverride)
	}
	status := a.Status
	if status == "" {
		status = AdtySiteAffiliateStatusApproved
	}
	return ReferralAffiliate{
		Id:                int(a.Id),
		SiteId:            a.SiteId,
		UserId:            a.UserId,
		Status:            status,
		SourceType:        "site_referral",
		RateOverride:      rate,
		SettlementEnabled: a.SettlementEnabled,
		WithdrawalEnabled: a.WithdrawalEnabled,
		RiskReason:        a.RiskReason,
		RiskNote:          a.RiskNote,
		DisabledBy:        a.DisabledBy,
		DisabledAt:        a.DisabledAt,
		CreatedAt:         a.CreatedAt,
		UpdatedAt:         a.UpdatedAt,
	}
}

func (a ReferralAffiliate) ToAdtySiteReferralAffiliate() AdtySiteReferralAffiliate {
	var rate *decimal.Decimal
	if a.RateOverride != nil {
		d := a.RateOverride.Decimal
		rate = &d
	}
	return AdtySiteReferralAffiliate{
		Id:                int64(a.Id),
		SiteId:            a.SiteId,
		UserId:            a.UserId,
		RateOverride:      rate,
		Status:            a.Status,
		SettlementEnabled: a.SettlementEnabled,
		WithdrawalEnabled: a.WithdrawalEnabled,
		RiskReason:        a.RiskReason,
		RiskNote:          a.RiskNote,
		DisabledBy:        a.DisabledBy,
		DisabledAt:        a.DisabledAt,
		CreatedAt:         a.CreatedAt,
		UpdatedAt:         a.UpdatedAt,
	}
}

type ReferralBinding struct {
	Id            int             `json:"id"`
	SiteId        int             `json:"-" gorm:"not null;default:0;uniqueIndex:ux_referral_binding_site_invitee,priority:1"`
	InviteeUserId int             `json:"invitee_user_id" gorm:"uniqueIndex:ux_referral_binding_site_invitee,priority:2;index"`
	InviterUserId int             `json:"inviter_user_id" gorm:"index"`
	AffiliateId   int             `json:"affiliate_id" gorm:"index"`
	Rate          decimal.Decimal `json:"-" gorm:"type:decimal(10,6);not null;default:0"`
	BindSource    string          `json:"bind_source" gorm:"type:varchar(32);default:'cookie'"`
	BindCode      string          `json:"bind_code" gorm:"type:varchar(32)"`
	BindIpHash    string          `json:"-" gorm:"type:varchar(64);index"`
	RiskFlag      string          `json:"risk_flag" gorm:"type:varchar(32);index"`
	BoundAt       int64           `json:"bound_at" gorm:"default:0;index"`
	CreatedAt     int64           `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt     int64           `json:"updated_at" gorm:"autoUpdateTime"`
}

func FromAdtySiteInvite(inv AdtySiteInvite) ReferralBinding {
	return ReferralBinding{
		Id:            int(inv.Id),
		SiteId:        inv.SiteId,
		InviteeUserId: inv.InviteeId,
		InviterUserId: inv.InviterId,
		Rate:          inv.Rate,
		BindSource:    "site_invite",
		BindIpHash:    inv.IpHash,
		RiskFlag:      inv.RiskFlag,
		BoundAt:       inv.CreatedAt,
		CreatedAt:     inv.CreatedAt,
	}
}

func (b ReferralBinding) ToAdtySiteInvite() AdtySiteInvite {
	return AdtySiteInvite{
		Id:        int64(b.Id),
		SiteId:    b.SiteId,
		InviterId: b.InviterUserId,
		InviteeId: b.InviteeUserId,
		Rate:      b.Rate,
		IpHash:    b.BindIpHash,
		RiskFlag:  b.RiskFlag,
		CreatedAt: b.CreatedAt,
	}
}

var (
	referralClickMemMu   sync.Mutex
	referralClickMemByDB = map[*gorm.DB]map[int]int64{}
)

func referralClickRedisKey(affiliateID int) string {
	return "adty:referral_clicks:" + strconv.Itoa(affiliateID)
}

func IncrReferralClickCount(affiliateID int) error {
	if affiliateID <= 0 {
		return nil
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		return common.RDB.Incr(ctx, referralClickRedisKey(affiliateID)).Err()
	}
	referralClickMemMu.Lock()
	defer referralClickMemMu.Unlock()
	m := referralClickMemByDB[DB]
	if m == nil {
		m = make(map[int]int64)
		referralClickMemByDB[DB] = m
	}
	m[affiliateID]++
	return nil
}

func GetReferralClickCount(affiliateID int) (int64, error) {
	if affiliateID <= 0 {
		return 0, nil
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		v, err := common.RDB.Get(ctx, referralClickRedisKey(affiliateID)).Int64()
		if err != nil {
			if err == redis.Nil {
				return 0, nil
			}
			return 0, err
		}
		return v, nil
	}
	referralClickMemMu.Lock()
	defer referralClickMemMu.Unlock()
	if m := referralClickMemByDB[DB]; m != nil {
		return m[affiliateID], nil
	}
	return 0, nil
}

// ReferralCommissionAccount is the DTO projection of a main-site referral commission
// account stored in unified `adty_accounts` (domain='main_referral', kind='commission').
type ReferralCommissionAccount struct {
	Id                 int             `json:"id"`
	AffiliateId        int             `json:"affiliate_id"`
	UserId             int             `json:"user_id"`
	SettlementCurrency string          `json:"settlement_currency"`
	PendingAmount      decimal.Decimal `json:"pending_amount"`
	AvailableAmount    decimal.Decimal `json:"available_amount"`
	FrozenAmount       decimal.Decimal `json:"frozen_amount"`
	WithdrawnAmount    decimal.Decimal `json:"withdrawn_amount"`
	CreatedAt          int64           `json:"created_at"`
	UpdatedAt          int64           `json:"updated_at"`
}

func (a ReferralCommissionAccount) MarshalJSON() ([]byte, error) {
	type alias ReferralCommissionAccount
	return common.Marshal(struct {
		alias
		PendingAmount   common.RawMessage `json:"pending_amount"`
		AvailableAmount common.RawMessage `json:"available_amount"`
		FrozenAmount    common.RawMessage `json:"frozen_amount"`
		WithdrawnAmount common.RawMessage `json:"withdrawn_amount"`
	}{
		alias:           alias(a),
		PendingAmount:   referralDecimalJSONNumber(a.PendingAmount),
		AvailableAmount: referralDecimalJSONNumber(a.AvailableAmount),
		FrozenAmount:    referralDecimalJSONNumber(a.FrozenAmount),
		WithdrawnAmount: referralDecimalJSONNumber(a.WithdrawnAmount),
	})
}

const (
	ReferralProgramMain        = "main_referral"
	ReferralProgramSiteInvite  = "site_invite"
	ReferralProgramSitePartner = "site_partner"
	ReferralProgramRecovery    = "recovery"
)

// ReferralReversalCause distinguishes a genuine consumption refund from a
// Root-verified provider reversal. The latter must consume undelivered
// commission responsibility before touching delivered balances.
type ReferralReversalCause string

const (
	ReferralReversalSettledConsumeRefund ReferralReversalCause = "settled_consume_refund"
	ReferralReversalVerifiedProvider     ReferralReversalCause = "verified_provider_reversal"
)

// Direct provider reversals can leave paid or deferred cash in the book.
// Keep their economic responsibility separate from that cash balance and
// from the original debt offset which the commission had already repaid.
type ReferralCommissionReversalAccounting struct {
	TotalUSD       decimal.Decimal `json:"total_usd"`
	DebtUSD        decimal.Decimal `json:"debt_usd"`
	BookReducedUSD decimal.Decimal `json:"book_reduced_usd"`
}

// MainReferralCommissionReversalParts is shared by read-only previews and
// execution. Its result is converted, externally paid, frozen, available.
func MainReferralCommissionReversalParts(wanted, converted, external, frozen, available decimal.Decimal, cause ReferralReversalCause) []decimal.Decimal {
	if cause != ReferralReversalVerifiedProvider {
		return SplitDecimalByWeights(wanted, []decimal.Decimal{converted, external, frozen, available})
	}
	fromFrozen := decimal.Min(wanted, frozen)
	fromAvailable := decimal.Min(wanted.Sub(fromFrozen), available)
	paid := SplitDecimalByWeights(wanted.Sub(fromFrozen).Sub(fromAvailable), []decimal.Decimal{converted, external})
	return []decimal.Decimal{paid[0], paid[1], fromFrozen, fromAvailable}
}

type ReferralCommission struct {
	Id                   int             `json:"id"`
	ProgramKind          string          `json:"-" gorm:"type:varchar(24);not null;default:'main_referral';uniqueIndex:idx_referral_commission_source,priority:1;index:idx_ref_comm_prog_site_status,priority:1"`
	SiteId               int             `json:"-" gorm:"not null;default:0;uniqueIndex:idx_referral_commission_source,priority:2;index:idx_ref_comm_prog_site_status,priority:2"`
	AffiliateId          int             `json:"affiliate_id" gorm:"index"`
	AffiliateUserId      int             `json:"affiliate_user_id" gorm:"index"`
	InviteeUserId        int             `json:"invitee_user_id" gorm:"index"`
	SourceType           string          `json:"source_type" gorm:"type:varchar(32);uniqueIndex:idx_referral_commission_source,priority:3"`
	SourceOrderId        int             `json:"source_order_id" gorm:"index"`
	SourceTradeNo        string          `json:"source_trade_no" gorm:"type:varchar(255);uniqueIndex:idx_referral_commission_source,priority:4;index"`
	OrderType            string          `json:"order_type" gorm:"type:varchar(32);index"`
	BaseAmount           decimal.Decimal `json:"base_amount" gorm:"type:numeric(20,8);not null;default:0"`
	PaidAmount           decimal.Decimal `json:"paid_amount" gorm:"type:numeric(20,8);not null;default:0"`
	PaidCurrency         string          `json:"paid_currency" gorm:"type:varchar(16);default:''"`
	SettlementCurrency   string          `json:"settlement_currency" gorm:"type:varchar(16);default:'USD';index"`
	SettlementFxRate     decimal.Decimal `json:"settlement_fx_rate" gorm:"type:numeric(20,6);not null;default:1"`
	SettlementBaseAmount decimal.Decimal `json:"settlement_base_amount" gorm:"type:numeric(20,8);not null;default:0"`
	Rate                 decimal.Decimal `json:"rate" gorm:"type:numeric(10,6);not null;default:0"`
	CommissionAmount     decimal.Decimal `json:"commission_amount" gorm:"type:numeric(20,8);not null;default:0"`
	Status               string          `json:"status" gorm:"type:varchar(32);index:idx_ref_comm_prog_site_status,priority:3"`
	SettleAt             int64           `json:"settle_at" gorm:"default:0;index"`
	AvailableAt          int64           `json:"available_at" gorm:"default:0"`
	FrozenAt             int64           `json:"frozen_at" gorm:"default:0"`
	WithdrawalId         int             `json:"withdrawal_id" gorm:"index"`
	CreatedAt            int64           `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt            int64           `json:"updated_at" gorm:"autoUpdateTime"`

	// Unified subsite invite-commission hold/claw/coverage fields (program_kind='site_invite').
	PendingPayoutClawUSD  decimal.Decimal                                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	CoveredUSD            decimal.Decimal                                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	EarningsHoldUSD       decimal.Decimal                                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	MarginHoldUSD         decimal.Decimal                                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	ConvertedClawedUSD    decimal.Decimal                                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	ClawedUSD             decimal.Decimal                                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	RecoveredUSD          decimal.Decimal                                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	ConvertedUSD          decimal.Decimal                                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	WithdrawnUSD          decimal.Decimal                                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	FrozenUSD             decimal.Decimal                                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	RecoveryUSD           decimal.Decimal                                   `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	PendingCoverageCap    *decimal.Decimal                                  `json:"-" gorm:"type:decimal(20,8)"`
	ObservationDays       int64                                             `json:"-" gorm:"not null;default:0"`
	CoveredAt             int64                                             `json:"-" gorm:"not null;default:0"`
	CoverageCancellations AdtyJSONSlice[AdtyCommissionCoverageCancellation] `json:"-" gorm:"column:coverage_cancellations"`

	// Original consumption commission still reversible by refunds or verified provider reversals.
	// Wallet holds can also pay a different charge's refund within the pair.
	RefundableCommissionUSD *decimal.Decimal                                     `json:"-" gorm:"type:numeric(20,8)"`
	ExternalReversal        AdtyJSONObject[ReferralCommissionReversalAccounting] `json:"-"`

	// Unified partner referral hourly settlement fields (program_kind='site_partner').
	HourSlot         string          `json:"-" gorm:"type:varchar(48);index"`
	ReferredSiteId   int             `json:"-" gorm:"not null;default:0;index"`
	OffsetAppliedUSD decimal.Decimal `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	CreditedUSD      decimal.Decimal `json:"-" gorm:"type:decimal(20,8);not null;default:0"`

	// Unified commission recovery liability fields (program_kind='recovery').
	ParentCommissionId int64  `json:"-" gorm:"not null;default:0;index"`
	RefTradeNo         string `json:"-" gorm:"type:varchar(128);index"`
}

func (c *ReferralCommission) BeforeCreate(*gorm.DB) error {
	if c.ProgramKind == "" {
		c.ProgramKind = ReferralProgramMain
	}
	return nil
}

func FromAdtySiteInviteCommission(c AdtySiteInviteCommission) ReferralCommission {
	return ReferralCommission{
		Id:                    int(c.Id),
		ProgramKind:           ReferralProgramSiteInvite,
		SiteId:                c.SiteId,
		AffiliateUserId:       c.InviterId,
		InviteeUserId:         c.InviteeId,
		SourceType:            ReferralProgramSiteInvite,
		SourceTradeNo:         c.TradeNo,
		BaseAmount:            c.FaceUSD,
		Rate:                  c.Rate,
		CommissionAmount:      c.AmountUSD,
		Status:                c.Status,
		AvailableAt:           c.AvailableAt,
		CreatedAt:             c.CreatedAt,
		PendingPayoutClawUSD:  c.PendingPayoutClawUSD,
		CoveredUSD:            c.CoveredUSD,
		EarningsHoldUSD:       c.EarningsHoldUSD,
		MarginHoldUSD:         c.MarginHoldUSD,
		ConvertedClawedUSD:    c.ConvertedClawedUSD,
		ClawedUSD:             c.ClawedUSD,
		RecoveredUSD:          c.RecoveredUSD,
		ConvertedUSD:          c.ConvertedUSD,
		WithdrawnUSD:          c.WithdrawnUSD,
		FrozenUSD:             c.FrozenUSD,
		RecoveryUSD:           c.RecoveryUSD,
		PendingCoverageCap:    c.PendingCoverageCap,
		ObservationDays:       c.ObservationDays,
		CoveredAt:             c.CoveredAt,
		CoverageCancellations: c.CoverageCancellations,
	}
}

func (c ReferralCommission) ToAdtySiteInviteCommission() AdtySiteInviteCommission {
	return AdtySiteInviteCommission{
		Id:                    int64(c.Id),
		SiteId:                c.SiteId,
		InviterId:             c.AffiliateUserId,
		InviteeId:             c.InviteeUserId,
		TradeNo:               c.SourceTradeNo,
		FaceUSD:               c.BaseAmount,
		Rate:                  c.Rate,
		AmountUSD:             c.CommissionAmount,
		PendingPayoutClawUSD:  c.PendingPayoutClawUSD,
		CoveredUSD:            c.CoveredUSD,
		EarningsHoldUSD:       c.EarningsHoldUSD,
		MarginHoldUSD:         c.MarginHoldUSD,
		ConvertedClawedUSD:    c.ConvertedClawedUSD,
		ClawedUSD:             c.ClawedUSD,
		RecoveredUSD:          c.RecoveredUSD,
		ConvertedUSD:          c.ConvertedUSD,
		WithdrawnUSD:          c.WithdrawnUSD,
		FrozenUSD:             c.FrozenUSD,
		RecoveryUSD:           c.RecoveryUSD,
		Status:                c.Status,
		PendingCoverageCap:    c.PendingCoverageCap,
		ObservationDays:       c.ObservationDays,
		CoveredAt:             c.CoveredAt,
		AvailableAt:           c.AvailableAt,
		CreatedAt:             c.CreatedAt,
		CoverageCancellations: c.CoverageCancellations,
	}
}

func FromAdtyCommissionRecovery(r AdtyCommissionRecovery) ReferralCommission {
	return ReferralCommission{
		Id:                 int(r.Id),
		ProgramKind:        ReferralProgramRecovery,
		SiteId:             r.SiteId,
		ParentCommissionId: r.CommissionId,
		RefTradeNo:         r.TradeNo,
		SourceType:         r.Kind,
		SourceTradeNo:      r.IdempotencyKey,
		CommissionAmount:   r.AmountUSD,
		Status:             r.Status,
		CreatedAt:          r.CreatedAt,
	}
}

func (c ReferralCommission) ToAdtyCommissionRecovery() AdtyCommissionRecovery {
	return AdtyCommissionRecovery{
		Id:             int64(c.Id),
		SiteId:         c.SiteId,
		CommissionId:   c.ParentCommissionId,
		TradeNo:        c.RefTradeNo,
		AmountUSD:      c.CommissionAmount,
		Kind:           c.SourceType,
		Status:         c.Status,
		IdempotencyKey: c.SourceTradeNo,
		CreatedAt:      c.CreatedAt,
	}
}

func FromAdtySitePartnerEarning(e AdtySitePartnerEarning) ReferralCommission {
	status := strings.TrimSpace(e.Status)
	if status == "" {
		status = "settled"
	}
	return ReferralCommission{
		Id:               int(e.Id),
		ProgramKind:      ReferralProgramSitePartner,
		SiteId:           e.ReferrerSiteId,
		ReferredSiteId:   e.ReferredSiteId,
		HourSlot:         e.HourSlot,
		SourceType:       "partner_hourly",
		SourceTradeNo:    fmt.Sprintf("%s:%d:%d", e.HourSlot, e.ReferrerSiteId, e.ReferredSiteId),
		BaseAmount:       e.SupplyNetUSD,
		Rate:             e.RatePercent,
		CommissionAmount: e.GrossCommissionUSD,
		ClawedUSD:        e.ClawedUSD,
		OffsetAppliedUSD: e.OffsetAppliedUSD,
		CreditedUSD:      e.CreditedUSD,
		Status:           status,
		AvailableAt:      e.AvailableAt,
		SettleAt:         e.SettledAt,
		CreatedAt:        e.CreatedAt,
	}
}

func (c ReferralCommission) ToAdtySitePartnerEarning() AdtySitePartnerEarning {
	status := strings.TrimSpace(c.Status)
	if status == "" || status == ReferralCommissionStatusAvailable {
		status = "settled"
	}
	return AdtySitePartnerEarning{
		Id:                 int64(c.Id),
		HourSlot:           c.HourSlot,
		ReferrerSiteId:     c.SiteId,
		ReferredSiteId:     c.ReferredSiteId,
		SupplyNetUSD:       c.BaseAmount,
		RatePercent:        c.Rate,
		GrossCommissionUSD: c.CommissionAmount,
		ClawedUSD:          c.ClawedUSD,
		OffsetAppliedUSD:   c.OffsetAppliedUSD,
		CreditedUSD:        c.CreditedUSD,
		Status:             status,
		AvailableAt:        c.AvailableAt,
		SettledAt:          c.SettleAt,
		CreatedAt:          c.CreatedAt,
	}
}

func (c ReferralCommission) MarshalJSON() ([]byte, error) {
	type alias ReferralCommission
	return common.Marshal(struct {
		alias
		BaseAmount           common.RawMessage `json:"base_amount"`
		PaidAmount           common.RawMessage `json:"paid_amount"`
		SettlementFxRate     common.RawMessage `json:"settlement_fx_rate"`
		SettlementBaseAmount common.RawMessage `json:"settlement_base_amount"`
		Rate                 common.RawMessage `json:"rate"`
		CommissionAmount     common.RawMessage `json:"commission_amount"`
	}{
		alias:                alias(c),
		BaseAmount:           referralDecimalJSONNumber(c.BaseAmount),
		PaidAmount:           referralDecimalJSONNumber(c.PaidAmount),
		SettlementFxRate:     referralDecimalJSONNumber(c.SettlementFxRate),
		SettlementBaseAmount: referralDecimalJSONNumber(c.SettlementBaseAmount),
		Rate:                 referralDecimalJSONNumber(c.Rate),
		CommissionAmount:     referralDecimalJSONNumber(c.CommissionAmount),
	})
}

// ReferralCommissionLedger is the DTO projection of a main-site referral ledger
// entry stored in unified `adty_account_ledgers` (domain='main_referral').
type ReferralCommissionLedger struct {
	Id                 int             `json:"id"`
	AffiliateId        int             `json:"affiliate_id"`
	UserId             int             `json:"user_id"`
	CommissionId       int             `json:"commission_id"`
	WithdrawalId       int             `json:"withdrawal_id"`
	Type               string          `json:"type"`
	RefType            string          `json:"ref_type"`
	RefId              string          `json:"ref_id"`
	ExternalRefId      string          `json:"external_ref_id"`
	SettlementCurrency string          `json:"settlement_currency"`
	DeltaPending       decimal.Decimal `json:"delta_pending"`
	DeltaAvailable     decimal.Decimal `json:"delta_available"`
	DeltaFrozen        decimal.Decimal `json:"delta_frozen"`
	DeltaWithdrawn     decimal.Decimal `json:"delta_withdrawn"`
	Remark             string          `json:"remark"`
	Operator           string          `json:"operator"`
	CreatedAt          int64           `json:"created_at"`
}

// ErrReferralLedgerImmutable prevents updates or deletes on referral commission ledgers.
var ErrReferralLedgerImmutable = errors.New("referral commission ledger is immutable")

func (l ReferralCommissionLedger) MarshalJSON() ([]byte, error) {
	type alias ReferralCommissionLedger
	return common.Marshal(struct {
		alias
		DeltaPending   common.RawMessage `json:"delta_pending"`
		DeltaAvailable common.RawMessage `json:"delta_available"`
		DeltaFrozen    common.RawMessage `json:"delta_frozen"`
		DeltaWithdrawn common.RawMessage `json:"delta_withdrawn"`
	}{
		alias:          alias(l),
		DeltaPending:   referralDecimalJSONNumber(l.DeltaPending),
		DeltaAvailable: referralDecimalJSONNumber(l.DeltaAvailable),
		DeltaFrozen:    referralDecimalJSONNumber(l.DeltaFrozen),
		DeltaWithdrawn: referralDecimalJSONNumber(l.DeltaWithdrawn),
	})
}

type ReferralAsset struct {
	Id          int    `json:"id"`
	OwnerUserId int    `json:"owner_user_id" gorm:"index"`
	Purpose     string `json:"purpose" gorm:"type:varchar(32);index"`
	StoragePath string `json:"storage_path" gorm:"type:varchar(255);uniqueIndex"`
	ContentType string `json:"content_type" gorm:"type:varchar(128)"`
	Size        int64  `json:"size" gorm:"default:0"`
	CreatedBy   string `json:"created_by" gorm:"type:varchar(32);index"`
	CreatedAt   int64  `json:"created_at" gorm:"autoCreateTime;index"`
}

// ReferralWithdrawal is the DTO projection of a main-site referral withdrawal
// stored in unified `adty_withdrawals` (domain='main_referral').
type ReferralWithdrawal struct {
	Id                 int             `json:"id"`
	AffiliateId        int             `json:"affiliate_id"`
	UserId             int             `json:"user_id"`
	SettlementCurrency string          `json:"settlement_currency"`
	RequestedAmount    decimal.Decimal `json:"requested_amount"`
	Amount             decimal.Decimal `json:"amount"`
	FeeAmount          decimal.Decimal `json:"fee_amount"`
	NetAmount          decimal.Decimal `json:"net_amount"`
	AccountType        string          `json:"account_type"`
	AccountName        string          `json:"account_name"`
	AccountNo          string          `json:"account_no"`
	AccountNetwork     string          `json:"account_network"`
	QRImageURL         string          `json:"qr_image_url"`
	CNYRate            string          `json:"cny_rate"`
	CNYAmount          string          `json:"cny_amount"`
	ApplicantNote      string          `json:"applicant_note"`
	AdminNote          string          `json:"admin_note"`
	PaymentProofURL    string          `json:"payment_proof_url"`
	PaymentTxnNo       string          `json:"payment_txn_no"`
	ReceiptKey         *string         `json:"-"`
	RejectProofURL     string          `json:"reject_proof_url"`
	Status             string          `json:"status"`
	IdempotencyKey     *string         `json:"-"`
	SubmittedAt        int64           `json:"submitted_at"`
	ApprovedAt         int64           `json:"approved_at"`
	PayoutDeadlineAt   int64           `json:"payout_deadline_at"`
	CancelDeadline     int64           `json:"cancel_deadline"`
	PaidAt             int64           `json:"paid_at"`
	RejectedAt         int64           `json:"rejected_at"`
	CanceledAt         int64           `json:"canceled_at"`
	ReviewedBy         int             `json:"reviewed_by"`
	PaidBy             int             `json:"paid_by"`
	RejectedBy         int             `json:"rejected_by"`
	CanceledBy         int             `json:"canceled_by"`
	RejectReason       string          `json:"reject_reason"`
	CreatedAt          int64           `json:"created_at"`
	UpdatedAt          int64           `json:"updated_at"`
}

func (w ReferralWithdrawal) MarshalJSON() ([]byte, error) {
	type alias ReferralWithdrawal
	return common.Marshal(struct {
		alias
		RequestedAmount common.RawMessage `json:"requested_amount"`
		Amount          common.RawMessage `json:"amount"`
		FeeAmount       common.RawMessage `json:"fee_amount"`
		NetAmount       common.RawMessage `json:"net_amount"`
	}{
		alias:           alias(w),
		RequestedAmount: referralDecimalJSONNumber(w.RequestedAmount),
		Amount:          referralDecimalJSONNumber(w.Amount),
		FeeAmount:       referralDecimalJSONNumber(w.FeeAmount),
		NetAmount:       referralDecimalJSONNumber(w.NetAmount),
	})
}

// ReferralWithdrawalItem is the DTO projection of one inline allocation item
// inside `adty_withdrawals.items`.
type ReferralWithdrawalItem struct {
	Id                    int             `json:"id"`
	WithdrawalId          int             `json:"withdrawal_id"`
	CommissionId          int             `json:"commission_id"`
	AllocatedAmount       decimal.Decimal `json:"allocated_amount"`
	PendingClawbackAmount decimal.Decimal `json:"pending_clawback_amount"`
	ProviderClawbackUSD   decimal.Decimal `json:"-"`
	Status                string          `json:"status"`
	CreatedAt             int64           `json:"created_at"`
}

func (i ReferralWithdrawalItem) MarshalJSON() ([]byte, error) {
	type alias ReferralWithdrawalItem
	return common.Marshal(struct {
		alias
		AllocatedAmount       common.RawMessage `json:"allocated_amount"`
		PendingClawbackAmount common.RawMessage `json:"pending_clawback_amount"`
	}{
		alias:                 alias(i),
		AllocatedAmount:       referralDecimalJSONNumber(i.AllocatedAmount),
		PendingClawbackAmount: referralDecimalJSONNumber(i.PendingClawbackAmount),
	})
}

type ReferralCommissionJob struct {
	Id            int    `json:"id"`
	SourceType    string `json:"source_type" gorm:"type:varchar(32);uniqueIndex:idx_referral_job_source,priority:1"`
	SourceTradeNo string `json:"source_trade_no" gorm:"type:varchar(255);uniqueIndex:idx_referral_job_source,priority:2;index"`
	AffiliateId   int    `json:"affiliate_id" gorm:"index"`
	Status        string `json:"status" gorm:"type:varchar(32);index"`
	AttemptCount  int    `json:"attempt_count" gorm:"default:0"`
	LastError     string `json:"last_error" gorm:"type:text"`
	LockedAt      int64  `json:"locked_at" gorm:"default:0"`
	SucceededAt   int64  `json:"succeeded_at" gorm:"default:0"`
	FailedAt      int64  `json:"failed_at" gorm:"default:0"`
	CreatedAt     int64  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt     int64  `json:"updated_at" gorm:"autoUpdateTime"`
}

type ReferralAdminAuditLog struct {
	Id           int    `json:"id"`
	Action       string `json:"action" gorm:"type:varchar(64);index"`
	TargetUserId int    `json:"target_user_id" gorm:"index"`
	AffiliateId  int    `json:"affiliate_id" gorm:"index"`
	AdminUserId  int    `json:"admin_user_id" gorm:"index"`
	Reason       string `json:"reason" gorm:"type:text"`
	Ip           string `json:"ip" gorm:"type:varchar(64)"`
	UserAgent    string `json:"user_agent" gorm:"type:text"`
	OldValue     string `json:"old_value" gorm:"type:text"`
	NewValue     string `json:"new_value" gorm:"type:text"`
	CreatedAt    int64  `json:"created_at" gorm:"autoCreateTime;index"`
}

func (a *ReferralAdminAuditLog) BeforeCreate(*gorm.DB) error {
	a.Reason = RedactAuditText(a.Reason)
	a.UserAgent = RedactAuditText(a.UserAgent)
	a.OldValue = RedactAuditText(a.OldValue)
	a.NewValue = RedactAuditText(a.NewValue)
	return nil
}

const (
	ReferralAffiliateStatusApproved = "approved"
	ReferralAffiliateStatusDisabled = "disabled"

	ReferralCommissionStatusPending    = "pending"
	ReferralCommissionStatusRiskHeld   = "risk_held"
	ReferralCommissionStatusAvailable  = "available"
	ReferralCommissionStatusFrozen     = "frozen"
	ReferralCommissionStatusPaid       = "paid"
	ReferralCommissionStatusVoid       = "void"
	ReferralCommissionStatusClawedBack = "clawed_back"

	ReferralWithdrawalStatusPending  = "pending"
	ReferralWithdrawalStatusApproved = "approved"
	ReferralWithdrawalStatusPaid     = "paid"
	ReferralWithdrawalStatusRejected = "rejected"
	ReferralWithdrawalStatusCanceled = "canceled"

	ReferralWithdrawalItemStatusFrozen    = "frozen"
	ReferralWithdrawalItemStatusReleased  = "released"
	ReferralWithdrawalItemStatusWithdrawn = "withdrawn"

	ReferralCommissionJobStatusPending    = "pending"
	ReferralCommissionJobStatusProcessing = "processing"
	ReferralCommissionJobStatusSkipped    = "skipped"
	ReferralCommissionJobStatusSucceeded  = "succeeded"
	ReferralCommissionJobStatusFailed     = "failed"

	ReferralAssetPurposeWithdrawalQR = "withdrawal_qr"
	ReferralAssetPurposePaymentProof = "payment_proof"

	ReferralRiskSelfInvite    = "self_invite"
	ReferralRiskBatchRegister = "batch_register"

	ReferralSourceTopup   = "topup"
	ReferralSourceConsume = "consume_hourly"

	ReferralWithdrawToBalance = "balance"
	ReferralWithdrawToUSDT    = "usdt"
	ReferralWithdrawToAlipay  = "alipay"
	ReferralWithdrawToWechat  = "wechat"
)

// ReferralTables 是推广返佣相关数据表，迁移和测试共用。
func ReferralTables() []any {
	return []any{
		&ReferralAffiliate{}, &ReferralBinding{}, &AdtyAccount{},
		&ReferralCommission{}, &AdtyAccountLedger{}, &ReferralAsset{}, &AdtyWithdrawal{},
	}
}
