package model

import (
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	AdtySiteCommissionPendingCoverage = "pending_coverage"
	AdtySiteCommissionRiskHeld        = "risk_held"
	AdtySiteCommissionCovered         = "covered"
	AdtySiteCommissionAvailable       = "available"
	AdtySiteCommissionClawedBack      = "clawed_back"

	// Official DEC-025 display states. A row can be split across several of
	// these at once. They are derived from amount fields and are not a
	// replacement for the recorded status column.
	AdtySiteCommissionStateOnHold              = "on_hold"
	AdtySiteCommissionStatePendingCoverage     = "pending_coverage"
	AdtySiteCommissionStateConverted           = "converted"
	AdtySiteCommissionStateWithdrawalRequested = "withdrawal_requested"
	AdtySiteCommissionStateWithdrawnReleased   = "withdrawn_released"
	AdtySiteCommissionStateNotIssued           = "not_issued"
)

// AdtySiteReferralRate is the one-level invite rate for a site. It is a decimal fraction.
// Stored inline in adty_sites.referral_rate_config.
type AdtySiteReferralRate struct {
	SiteId        int             `json:"site_id"`
	Rate          decimal.Decimal `json:"rate"`
	Enabled       bool            `json:"enabled"`
	LegacyEnabled *bool           `json:"-"`
}

type AdtySiteReferralRateStored struct {
	Rate          decimal.Decimal `json:"rate"`
	Enabled       bool            `json:"enabled"`
	LegacyEnabled *bool           `json:"legacy_enabled,omitempty"`
}

func GetAdtySiteReferralRate(db *gorm.DB, siteID int) (AdtySiteReferralRate, bool, error) {
	if db == nil || siteID <= 0 {
		return AdtySiteReferralRate{SiteId: siteID}, false, nil
	}
	var site AdtySite
	res := db.Select("id", "referral_rate_config").Where("id = ?", siteID).Limit(1).Find(&site)
	if res.Error != nil {
		return AdtySiteReferralRate{SiteId: siteID}, false, res.Error
	}
	if res.RowsAffected == 0 || site.ReferralRateConfig.Data == nil {
		return AdtySiteReferralRate{SiteId: siteID}, false, nil
	}
	return AdtySiteReferralRate{
		SiteId:        siteID,
		Rate:          site.ReferralRateConfig.Data.Rate,
		Enabled:       site.ReferralRateConfig.Data.Enabled,
		LegacyEnabled: site.ReferralRateConfig.Data.LegacyEnabled,
	}, true, nil
}

func SaveAdtySiteReferralRateTx(tx *gorm.DB, rate AdtySiteReferralRate) error {
	stored := AdtySiteReferralRateStored{
		Rate:          rate.Rate,
		Enabled:       rate.Enabled,
		LegacyEnabled: rate.LegacyEnabled,
	}
	return tx.Model(&AdtySite{}).Where("id = ?", rate.SiteId).
		Update("referral_rate_config", AdtyJSONObject[AdtySiteReferralRateStored]{Data: &stored}).Error
}

// AdtySiteInvite is the DTO projection of one direct subsite invitation stored
// in unified `referral_bindings` (site_id > 0).
type AdtySiteInvite struct {
	Id        int64           `json:"id"`
	SiteId    int             `json:"site_id"`
	InviterId int             `json:"inviter_id"`
	InviteeId int             `json:"invitee_id"`
	Rate      decimal.Decimal `json:"rate"`
	IpHash    string          `json:"-"`
	RiskFlag  string          `json:"risk_flag,omitempty"`
	CreatedAt int64           `json:"created_at"`
}

// AdtySiteInviteCommission is the DTO projection of one subsite invite
// commission stored in unified `referral_commissions` (program_kind='site_invite').
type AdtySiteInviteCommission struct {
	Id                    int64                                             `json:"id"`
	SiteId                int                                               `json:"site_id"`
	InviterId             int                                               `json:"inviter_id"`
	InviteeId             int                                               `json:"invitee_id"`
	TradeNo               string                                            `json:"trade_no"`
	FaceUSD               decimal.Decimal                                   `json:"face_usd"`
	Rate                  decimal.Decimal                                   `json:"rate"`
	AmountUSD             decimal.Decimal                                   `json:"amount_usd"`
	PendingPayoutClawUSD  decimal.Decimal                                   `json:"pending_payout_claw_usd"`
	CoveredUSD            decimal.Decimal                                   `json:"covered_usd"`
	EarningsHoldUSD       decimal.Decimal                                   `json:"earnings_hold_usd"`
	MarginHoldUSD         decimal.Decimal                                   `json:"margin_hold_usd"`
	ConvertedClawedUSD    decimal.Decimal                                   `json:"converted_clawed_usd"`
	ClawedUSD             decimal.Decimal                                   `json:"clawed_usd"`
	RecoveredUSD          decimal.Decimal                                   `json:"recovered_usd"`
	ConvertedUSD          decimal.Decimal                                   `json:"converted_usd"`
	WithdrawnUSD          decimal.Decimal                                   `json:"withdrawn_usd"`
	FrozenUSD             decimal.Decimal                                   `json:"frozen_usd"`
	RecoveryUSD           decimal.Decimal                                   `json:"recovery_usd"`
	Status                string                                            `json:"status"`
	PendingCoverageCap    *decimal.Decimal                                  `json:"pending_coverage_cap"`
	ObservationDays       int64                                             `json:"observation_days"`
	CoveredAt             int64                                             `json:"covered_at"`
	AvailableAt           int64                                             `json:"available_at"`
	CreatedAt             int64                                             `json:"created_at"`
	CoverageCancellations AdtyJSONSlice[AdtyCommissionCoverageCancellation] `json:"-"`
}

// SiteInviteCommissionThisClaw is the claw for this refund ratio, minus what was already clawed.
// The ratio is refunded principal over the original principal, capped at 1.
func SiteInviteCommissionThisClaw(amount, already decimal.Decimal, refundQuota, faceQuota int64) decimal.Decimal {
	ratio := decimal.NewFromInt(1)
	if faceQuota > 0 {
		ratio = decimal.NewFromInt(refundQuota).Div(decimal.NewFromInt(faceQuota))
		if ratio.IsNegative() {
			ratio = decimal.Zero
		}
		if ratio.GreaterThan(decimal.NewFromInt(1)) {
			ratio = decimal.NewFromInt(1)
		}
	}
	target := amount.Mul(ratio).Round(8)
	if !ratio.LessThan(decimal.NewFromInt(1)) || target.GreaterThan(amount) {
		target = amount
	}
	thisClaw := target.Sub(already)
	if thisClaw.IsNegative() {
		return decimal.Zero
	}
	return thisClaw
}

// SiteInviteCommissionRefundPreview reports issued commission, withdrawn commission,
// and the clawback this refund ratio would record. It does not move money.
func SiteInviteCommissionRefundPreview(amount, withdrawn, already decimal.Decimal, refundQuota, faceQuota int64) (issued, withdrawnOut, expected string) {
	return amount.String(), withdrawn.String(), SiteInviteCommissionThisClaw(amount, already, refundQuota, faceQuota).String()
}

// AdtySiteCommissionStateAmount is one official lifecycle state and its live amount.
type AdtySiteCommissionStateAmount struct {
	State     string `json:"state"`
	AmountUSD string `json:"amount_usd"`
}

// AdtySiteCommissionRefundPreview is the official commission view for a refund
// preview or refund page. Expected amounts follow the after-refund splitter:
// release of remaining hold, clawback of converted balance, recovery of
// withdrawn payout, and cancellation of pending-coverage remainder.
type AdtySiteCommissionRefundPreview struct {
	IssuedUSD                        string                          `json:"issued_usd"`
	States                           []AdtySiteCommissionStateAmount `json:"states"`
	AmountUSD                        string                          `json:"amount_usd"`
	EarningsHoldUSD                  string                          `json:"earnings_hold_usd,omitempty"`
	MarginHoldUSD                    string                          `json:"margin_hold_usd,omitempty"`
	FrozenUSD                        string                          `json:"frozen_usd,omitempty"`
	ConvertedUSD                     string                          `json:"converted_usd,omitempty"`
	ConvertedClawedUSD               string                          `json:"converted_clawed_usd,omitempty"`
	WithdrawnUSD                     string                          `json:"withdrawn_usd,omitempty"`
	ClawedUSD                        string                          `json:"clawed_usd,omitempty"`
	RecoveredUSD                     string                          `json:"recovered_usd,omitempty"`
	RecoveryUSD                      string                          `json:"recovery_usd,omitempty"`
	RecordedStatus                   string                          `json:"recorded_status,omitempty"`
	ExpectedReleaseUSD               string                          `json:"expected_release_usd"`
	ExpectedConvertedClawbackUSD     string                          `json:"expected_converted_clawback_usd"`
	ExpectedWithdrawnRecoveryUSD     string                          `json:"expected_withdrawn_recovery_usd"`
	ExpectedPendingCoverageCancelUSD string                          `json:"expected_pending_coverage_cancel_usd"`
	WithdrawnRecoveryLiable          string                          `json:"withdrawn_recovery_liable,omitempty"`
	ExpectedClawbackUSD              string                          `json:"expected_clawback_usd,omitempty"`
}

// AdtySiteInviteCommissionView is a commission row plus its official state breakdown.
type AdtySiteInviteCommissionView struct {
	AdtySiteInviteCommission
	OfficialStates []AdtySiteCommissionStateAmount `json:"official_states"`
}

// SplitDecimalByWeights assigns total across positive weights at 1e-8 unit
// precision using G.9.5 largest-remainder allocation: floor each bucket to 1e-8,
// then distribute remaining 1e-8 units by descending fractional remainder and
// ascending bucket index. Zero weights stay zero and no bucket exceeds its weight.
func SplitDecimalByWeights(total decimal.Decimal, weights []decimal.Decimal) []decimal.Decimal {
	out := make([]decimal.Decimal, len(weights))
	sum := decimal.Zero
	for _, weight := range weights {
		if weight.IsPositive() {
			sum = sum.Add(weight)
		}
	}
	if !total.IsPositive() || !sum.IsPositive() {
		return out
	}
	if total.GreaterThan(sum) {
		total = sum
	}
	scale := decimal.New(1, 8)
	totalUnits := total.Mul(scale).Floor().IntPart()
	if totalUnits <= 0 {
		return out
	}
	type bucket struct {
		idx      int
		units    int64
		capUnits int64
		rem      decimal.Decimal
	}
	buckets := make([]bucket, 0, len(weights))
	var assigned int64
	for i, weight := range weights {
		if !weight.IsPositive() {
			continue
		}
		capUnits := weight.Mul(scale).Floor().IntPart()
		raw := decimal.NewFromInt(totalUnits).Mul(weight).Div(sum)
		floored := raw.Floor().IntPart()
		if floored > capUnits {
			floored = capUnits
		}
		rem := raw.Sub(decimal.NewFromInt(floored))
		assigned += floored
		buckets = append(buckets, bucket{idx: i, units: floored, capUnits: capUnits, rem: rem})
	}
	leftover := totalUnits - assigned
	// Sort by descending fractional remainder, tie-breaking by ascending bucket index (G.9.5).
	for i := 1; i < len(buckets); i++ {
		for j := i; j > 0; j-- {
			cmp := buckets[j].rem.Cmp(buckets[j-1].rem)
			if cmp > 0 || (cmp == 0 && buckets[j].idx < buckets[j-1].idx) {
				buckets[j], buckets[j-1] = buckets[j-1], buckets[j]
			} else {
				break
			}
		}
	}
	for leftover > 0 {
		progressed := false
		for i := range buckets {
			if leftover <= 0 {
				break
			}
			if buckets[i].units < buckets[i].capUnits {
				buckets[i].units++
				leftover--
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
	for _, b := range buckets {
		out[b.idx] = decimal.NewFromInt(b.units).Div(scale)
	}
	return out
}

func siteInviteCommissionConvertedLive(row AdtySiteInviteCommission) decimal.Decimal {
	live := row.ConvertedUSD.Sub(row.ConvertedClawedUSD)
	if live.IsNegative() {
		return decimal.Zero
	}
	return live
}

func siteInviteCommissionHoldUSD(row AdtySiteInviteCommission) decimal.Decimal {
	hold := row.EarningsHoldUSD.Add(row.MarginHoldUSD).Sub(row.PendingPayoutClawUSD)
	if hold.IsNegative() {
		return decimal.Zero
	}
	return hold
}

func siteInviteCommissionUncoveredUSD(row AdtySiteInviteCommission, withdrawnLive decimal.Decimal) decimal.Decimal {
	if row.Status == ReferralCommissionStatusVoid || row.Status == AdtySiteCommissionClawedBack {
		return decimal.Zero
	}
	if withdrawnLive.IsNegative() {
		withdrawnLive = decimal.Zero
	}
	uncovered := row.AmountUSD.Sub(row.ClawedUSD).Sub(siteInviteCommissionHoldUSD(row)).Sub(siteInviteCommissionConvertedLive(row)).Sub(withdrawnLive)
	if uncovered.IsNegative() {
		return decimal.Zero
	}
	return uncovered
}

// SiteInviteCommissionRefundParts splits this refund's claw the same way
// adtySiteInviteCommissionAfterRefundTx does. It does not move money.
func SiteInviteCommissionRefundParts(row AdtySiteInviteCommission, withdrawnLive decimal.Decimal, refundQuota, faceQuota int64) (release, convertedClaw, withdrawnRecovery, pendingCancel, thisClaw decimal.Decimal) {
	thisClaw = SiteInviteCommissionThisClaw(row.AmountUSD, row.ClawedUSD, refundQuota, faceQuota)
	return SiteInviteCommissionReversalParts(row, withdrawnLive, thisClaw, ReferralReversalSettledConsumeRefund)
}

// SiteInviteCommissionReversalParts applies the verified-provider ordering to
// an explicit already-authorized USD amount. Ordinary refunds keep the ratio
// splitter above; callers must not turn an external reversal into a payment
// order ratio.
func SiteInviteCommissionReversalParts(row AdtySiteInviteCommission, withdrawnLive, wanted decimal.Decimal, cause ReferralReversalCause) (release, convertedClaw, withdrawnRecovery, pendingCancel, thisClaw decimal.Decimal) {
	if row.Status == ReferralCommissionStatusVoid || row.Status == AdtySiteCommissionClawedBack || wanted.IsNegative() {
		return decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero
	}
	remaining := decimal.Max(row.AmountUSD.Sub(row.ClawedUSD), decimal.Zero)
	thisClaw = decimal.Min(wanted, remaining)
	withdrawnLive = decimal.Max(withdrawnLive, decimal.Zero)
	hold := siteInviteCommissionHoldUSD(row)
	uncovered := siteInviteCommissionUncoveredUSD(row, withdrawnLive)
	if cause != ReferralReversalVerifiedProvider {
		parts := SplitDecimalByWeights(thisClaw, []decimal.Decimal{hold, siteInviteCommissionConvertedLive(row), withdrawnLive, uncovered})
		return parts[0], parts[1], parts[2], parts[3], thisClaw
	}
	undelivered := hold.Add(uncovered)
	undeliveredTake := decimal.Min(thisClaw, undelivered)
	release = decimal.Min(undeliveredTake, hold)
	pendingCancel = decimal.Min(undeliveredTake.Sub(release), uncovered)
	tail := thisClaw.Sub(release).Sub(pendingCancel)
	if tail.IsPositive() {
		tailParts := SplitDecimalByWeights(tail, []decimal.Decimal{
			siteInviteCommissionConvertedLive(row), withdrawnLive,
		})
		convertedClaw, withdrawnRecovery = tailParts[0], tailParts[1]
	}
	return
}

// SiteInviteCommissionOfficialStates lists live amounts under official DEC-025
// names. It does not use covered, available, or clawed_back as product states.
func SiteInviteCommissionOfficialStates(row AdtySiteInviteCommission, withdrawnLive decimal.Decimal) []AdtySiteCommissionStateAmount {
	totalHold := row.EarningsHoldUSD.Add(row.MarginHoldUSD)
	if totalHold.IsNegative() {
		totalHold = decimal.Zero
	}
	frozen := row.FrozenUSD
	if frozen.IsNegative() {
		frozen = decimal.Zero
	}
	// PendingPayoutClawUSD is a subset of FrozenUSD awaiting approved-payout reconciliation.
	// Do not subtract it twice from on_hold.
	onHold := totalHold.Sub(frozen)
	if onHold.IsNegative() {
		onHold = decimal.Zero
	}
	pendingWithdrawal := frozen.Sub(row.PendingPayoutClawUSD)
	if pendingWithdrawal.IsNegative() {
		pendingWithdrawal = decimal.Zero
	}
	states := make([]AdtySiteCommissionStateAmount, 0, 5)
	appendPositive := func(state string, amount decimal.Decimal) {
		if amount.IsPositive() {
			states = append(states, AdtySiteCommissionStateAmount{State: state, AmountUSD: amount.String()})
		}
	}
	appendPositive(AdtySiteCommissionStateOnHold, onHold)
	appendPositive(AdtySiteCommissionStatePendingCoverage, siteInviteCommissionUncoveredUSD(row, withdrawnLive))
	appendPositive(AdtySiteCommissionStateConverted, siteInviteCommissionConvertedLive(row))
	appendPositive(AdtySiteCommissionStateWithdrawalRequested, pendingWithdrawal)
	appendPositive(AdtySiteCommissionStateWithdrawnReleased, row.WithdrawnUSD)
	return states
}

// SiteInviteCommissionWithdrawnLive is the withdrawn amount that has not yet
// been recorded as an open or historical withdrawn recovery.
func SiteInviteCommissionWithdrawnLive(db *gorm.DB, commissionID int64, withdrawn decimal.Decimal) (decimal.Decimal, error) {
	if db == nil || !withdrawn.IsPositive() {
		return decimal.Zero, nil
	}
	var rawRows []ReferralCommission
	if err := db.Select("commission_amount").
		Where("program_kind = ? AND parent_commission_id = ? AND source_type = ?", ReferralProgramRecovery, commissionID, "withdrawn").
		Find(&rawRows).Error; err != nil {
		return decimal.Zero, err
	}
	recorded := decimal.Zero
	for _, row := range rawRows {
		recorded = recorded.Add(row.CommissionAmount)
	}
	left := withdrawn.Sub(recorded)
	if left.IsNegative() {
		return decimal.Zero, nil
	}
	return left, nil
}

// BuildSiteInviteCommissionRefundPreview fills official states and the four
// expected refund amounts. It does not move money.
func BuildSiteInviteCommissionRefundPreview(row AdtySiteInviteCommission, withdrawnLive decimal.Decimal, refundQuota, faceQuota int64) *AdtySiteCommissionRefundPreview {
	wanted := SiteInviteCommissionThisClaw(row.AmountUSD, row.ClawedUSD, refundQuota, faceQuota)
	return BuildSiteInviteCommissionReversalPreview(row, withdrawnLive, wanted, ReferralReversalSettledConsumeRefund)
}

// The caller supplies an amount already limited by the original source and
// relationship allowances. Previewing never consumes either allowance.
func BuildSiteInviteCommissionReversalPreview(row AdtySiteInviteCommission, withdrawnLive, wanted decimal.Decimal, cause ReferralReversalCause) *AdtySiteCommissionRefundPreview {
	release, convertedClaw, withdrawnRecovery, pendingCancel, thisClaw := SiteInviteCommissionReversalParts(row, withdrawnLive, wanted, cause)
	view := &AdtySiteCommissionRefundPreview{
		IssuedUSD:                        row.AmountUSD.String(),
		States:                           SiteInviteCommissionOfficialStates(row, withdrawnLive),
		AmountUSD:                        row.AmountUSD.String(),
		EarningsHoldUSD:                  row.EarningsHoldUSD.String(),
		MarginHoldUSD:                    row.MarginHoldUSD.String(),
		FrozenUSD:                        row.FrozenUSD.String(),
		ConvertedUSD:                     row.ConvertedUSD.String(),
		ConvertedClawedUSD:               row.ConvertedClawedUSD.String(),
		WithdrawnUSD:                     row.WithdrawnUSD.String(),
		ClawedUSD:                        row.ClawedUSD.String(),
		RecoveredUSD:                     row.RecoveredUSD.String(),
		RecoveryUSD:                      row.RecoveryUSD.String(),
		RecordedStatus:                   row.Status,
		ExpectedReleaseUSD:               release.String(),
		ExpectedConvertedClawbackUSD:     convertedClaw.String(),
		ExpectedWithdrawnRecoveryUSD:     withdrawnRecovery.String(),
		ExpectedPendingCoverageCancelUSD: pendingCancel.String(),
		ExpectedClawbackUSD:              thisClaw.String(),
	}
	if withdrawnRecovery.IsPositive() {
		view.WithdrawnRecoveryLiable = "inviter"
	}
	return view
}

// LoadSiteInviteCommissionRefundPreview reads the commission for one top-up
// (checking subsite referral_commissions with program_kind='site_invite' first, then falling back to
// main-site referral_commissions) and builds the official refund preview.
// It returns nil when none was issued.
func LoadSiteInviteCommissionRefundPreview(db *gorm.DB, tradeNo string, refundQuota, faceQuota int64) (*AdtySiteCommissionRefundPreview, error) {
	if db == nil || strings.TrimSpace(tradeNo) == "" {
		return nil, nil
	}
	var raw ReferralCommission
	if err := db.Where("program_kind = ? AND source_trade_no = ?", ReferralProgramSiteInvite, tradeNo).Limit(1).Find(&raw).Error; err != nil {
		return nil, err
	}
	if raw.Id > 0 && raw.CommissionAmount.IsPositive() {
		row := raw.ToAdtySiteInviteCommission()
		withdrawnLive, err := SiteInviteCommissionWithdrawnLive(db, row.Id, row.WithdrawnUSD)
		if err != nil {
			return nil, err
		}
		return BuildSiteInviteCommissionRefundPreview(row, withdrawnLive, refundQuota, faceQuota), nil
	}
	return loadMainSiteReferralCommissionRefundPreview(db, tradeNo, refundQuota, faceQuota)
}

func loadMainSiteReferralCommissionRefundPreview(db *gorm.DB, tradeNo string, refundQuota, faceQuota int64) (*AdtySiteCommissionRefundPreview, error) {
	hasRefTable, err := AdtyTableExists(db, &ReferralCommission{})
	if err != nil || !hasRefTable {
		return nil, err
	}
	var commissions []ReferralCommission
	if err := db.Where("program_kind IN ? AND source_type = ? AND source_trade_no = ?", []string{"", ReferralProgramMain}, ReferralSourceTopup, tradeNo).Order("id ASC").Find(&commissions).Error; err != nil {
		return nil, err
	}
	if len(commissions) == 0 {
		return nil, nil
	}
	var ext PaymentOrder
	hasExt := false
	if ok, tblErr := AdtyTableExists(db, &PaymentOrder{}); tblErr != nil {
		return nil, tblErr
	} else if ok {
		res := db.Where("trade_no = ?", tradeNo).Limit(1).Find(&ext)
		if res.Error != nil {
			return nil, res.Error
		}
		hasExt = res.RowsAffected > 0
	}
	ratio := decimal.NewFromInt(1)
	if faceQuota > 0 {
		ratio = decimal.NewFromInt(refundQuota).Div(decimal.NewFromInt(faceQuota))
		if ratio.IsNegative() {
			ratio = decimal.Zero
		}
		if ratio.GreaterThan(decimal.NewFromInt(1)) {
			ratio = decimal.NewFromInt(1)
		}
	}
	hasLedgerTable, err := AdtyTableExists(db, &AdtyAccountLedger{})
	if err != nil {
		return nil, err
	}
	hasRecoveryTable := hasRefTable
	hasBalanceLedgerTable, err := AdtyTableExists(db, &AdtyBalanceLedger{})
	if err != nil {
		return nil, err
	}
	hasWithdrawTable, err := AdtyTableExists(db, &AdtyWithdrawal{})
	if err != nil {
		return nil, err
	}

	var (
		totalIssued            decimal.Decimal
		totalFrozen            decimal.Decimal
		totalConverted         decimal.Decimal
		totalConvertedClawed   decimal.Decimal
		totalConvertedLive     decimal.Decimal
		totalExternalWithdrawn decimal.Decimal
		totalOnHold            decimal.Decimal
		totalClawed            decimal.Decimal
		totalRecovery          decimal.Decimal
		totalExpectedRelease   decimal.Decimal
		totalExpectedConverted decimal.Decimal
		totalExpectedWithdrawn decimal.Decimal
		totalExpectedClawback  decimal.Decimal
		recordedStatus         string
	)
	for _, comm := range commissions {
		recordedStatus = comm.Status
		accrued := comm.CommissionAmount.Round(6)
		ledgerDelta := decimal.Zero
		if hasLedgerTable {
			var rawEntries []AdtyAccountLedger
			if err := db.Where("domain = ? AND commission_id = ? AND type IN ?", AdtyAccountDomainMainReferral, comm.Id,
				[]string{"commission_accrue", "commission_clawback_partial", "commission_clawback", "commission_void", "withdraw_reject_clawback"}).
				Order("id ASC").Find(&rawEntries).Error; err != nil {
				return nil, err
			}
			entries := make([]ReferralCommissionLedger, 0, len(rawEntries))
			for _, raw := range rawEntries {
				entries = append(entries, raw.ToReferralCommissionLedger())
			}
			for _, entry := range entries {
				if entry.Type == "commission_accrue" {
					accrued = entry.DeltaPending.Round(6)
					break
				}
			}
			for _, entry := range entries {
				if entry.Type != "commission_accrue" {
					ledgerDelta = ledgerDelta.Add(entry.DeltaPending.Round(6)).
						Add(entry.DeltaAvailable.Round(6)).
						Add(entry.DeltaFrozen.Round(6))
				}
			}
		}
		if !accrued.IsPositive() {
			continue
		}
		extRecovered := decimal.Zero
		cvtRecovered := decimal.Zero
		if hasRecoveryTable {
			var recRows []ReferralCommission
			if err := db.Select("source_type", "commission_amount").
				Where("program_kind = ? AND parent_commission_id = ? AND source_type IN ?", ReferralProgramRecovery, comm.Id, []string{"ref_withdrawn", "ref_converted"}).
				Find(&recRows).Error; err != nil {
				return nil, err
			}
			for _, r := range recRows {
				if r.SourceType == "ref_converted" {
					cvtRecovered = cvtRecovered.Add(r.CommissionAmount)
				} else {
					extRecovered = extRecovered.Add(r.CommissionAmount)
				}
			}
		}
		cvtClawed := decimal.Zero
		if hasBalanceLedgerTable {
			var sumQuota int64
			if err := db.Model(&AdtyBalanceLedger{}).
				Select("COALESCE(SUM(-delta_quota), 0)").
				Where("type = ? AND ref_type = ? AND ref_id = ? AND delta_quota < 0",
					AdtyLedgerTypeCommissionTransfer, "referral_commission_clawback", strconv.Itoa(comm.Id)).
				Scan(&sumQuota).Error; err != nil {
				return nil, err
			}
			if sumQuota > 0 {
				cvtClawed = decimal.NewFromInt(sumQuota).Div(common.QuotaPerUnitDecimal())
			}
		}
		frozenAlloc := decimal.Zero
		pendingClaw := decimal.Zero
		convertedAlloc := decimal.Zero
		externalAlloc := decimal.Zero
		if hasWithdrawTable {
			var wRows []AdtyWithdrawal
			wq := db.Select("id", "method", "items").Where("domain = ?", AdtyWithdrawalDomainMainReferral)
			if comm.AffiliateId > 0 || comm.AffiliateUserId > 0 {
				wq = wq.Where("affiliate_id = ? OR user_id = ?", comm.AffiliateId, comm.AffiliateUserId)
			}
			if err := wq.Order("id ASC").Find(&wRows).Error; err != nil {
				return nil, err
			}
			for _, w := range wRows {
				for _, item := range w.Items {
					if int(item.CommissionId) != comm.Id {
						continue
					}
					amt := item.AmountUSD.Round(6)
					pc := item.PendingClawbackAmount.Round(6)
					switch item.Status {
					case ReferralWithdrawalItemStatusFrozen:
						if pc.IsPositive() {
							pendingClaw = pendingClaw.Add(pc)
						}
						frozenAlloc = frozenAlloc.Add(decimal.Max(amt.Sub(pc), decimal.Zero))
					case ReferralWithdrawalItemStatusWithdrawn:
						if w.Method == ReferralWithdrawToBalance {
							convertedAlloc = convertedAlloc.Add(amt)
						} else {
							externalAlloc = externalAlloc.Add(amt)
						}
					}
				}
			}
		}
		recovered := extRecovered.Add(cvtRecovered).Add(cvtClawed).Add(pendingClaw)
		remaining := decimal.Max(accrued.Add(ledgerDelta).Sub(recovered), decimal.Zero)
		alreadyClawed := decimal.Max(accrued.Sub(remaining), decimal.Zero)

		gross := accrued
		if hasExt && ext.FaceUSD.IsPositive() && ext.ReferralRate.IsPositive() {
			gross = ext.FaceUSD.Mul(ext.ReferralRate).Div(decimal.NewFromInt(100)).Round(8)
		}
		targetClaw := decimal.Zero
		if ratio.IsPositive() && gross.IsPositive() {
			targetClaw = gross.Mul(ratio).RoundFloor(8)
		}
		kept := gross.Sub(targetClaw)
		thisClaw := decimal.Max(remaining.Sub(kept), decimal.Zero)

		convertedLive := decimal.Max(convertedAlloc.Sub(cvtClawed).Sub(cvtRecovered), decimal.Zero)
		externalLive := decimal.Max(externalAlloc.Sub(extRecovered), decimal.Zero)

		var expectedRelease, expectedConverted, expectedWithdrawn, onHold decimal.Decimal
		switch comm.Status {
		case ReferralCommissionStatusPending:
			onHold = remaining
			expectedRelease = decimal.Min(thisClaw, remaining)
		case ReferralCommissionStatusPaid:
			if !convertedLive.IsPositive() && !externalLive.IsPositive() {
				externalLive = remaining
				if !externalAlloc.IsPositive() {
					externalAlloc = remaining
				}
			}
			paidParts := SplitDecimalByWeights(thisClaw, []decimal.Decimal{convertedLive, externalLive})
			expectedConverted = paidParts[0]
			expectedWithdrawn = paidParts[1]
		case ReferralCommissionStatusAvailable, ReferralCommissionStatusFrozen:
			free := decimal.Max(remaining.Sub(frozenAlloc).Sub(convertedLive).Sub(externalLive), decimal.Zero)
			onHold = free
			parts := MainReferralCommissionReversalParts(thisClaw, convertedLive, externalLive, frozenAlloc, free, ReferralReversalSettledConsumeRefund)
			expectedConverted = parts[0]
			expectedWithdrawn = parts[1]
			expectedRelease = parts[2].Add(parts[3])
		default:
			thisClaw = decimal.Zero
		}

		totalIssued = totalIssued.Add(accrued)
		totalFrozen = totalFrozen.Add(frozenAlloc)
		totalConverted = totalConverted.Add(convertedAlloc)
		totalConvertedClawed = totalConvertedClawed.Add(cvtClawed)
		totalConvertedLive = totalConvertedLive.Add(convertedLive)
		totalExternalWithdrawn = totalExternalWithdrawn.Add(externalAlloc)
		totalOnHold = totalOnHold.Add(onHold)
		totalClawed = totalClawed.Add(alreadyClawed)
		totalRecovery = totalRecovery.Add(extRecovered).Add(cvtRecovered)
		totalExpectedRelease = totalExpectedRelease.Add(expectedRelease)
		totalExpectedConverted = totalExpectedConverted.Add(expectedConverted)
		totalExpectedWithdrawn = totalExpectedWithdrawn.Add(expectedWithdrawn)
		totalExpectedClawback = totalExpectedClawback.Add(thisClaw)
	}
	if !totalIssued.IsPositive() {
		return nil, nil
	}
	states := make([]AdtySiteCommissionStateAmount, 0, 4)
	appendPositive := func(state string, amount decimal.Decimal) {
		if amount.IsPositive() {
			states = append(states, AdtySiteCommissionStateAmount{State: state, AmountUSD: amount.String()})
		}
	}
	appendPositive(AdtySiteCommissionStateOnHold, totalOnHold)
	appendPositive(AdtySiteCommissionStateConverted, totalConvertedLive)
	appendPositive(AdtySiteCommissionStateWithdrawalRequested, totalFrozen)
	appendPositive(AdtySiteCommissionStateWithdrawnReleased, totalExternalWithdrawn)

	view := &AdtySiteCommissionRefundPreview{
		IssuedUSD:                        totalIssued.String(),
		States:                           states,
		AmountUSD:                        totalIssued.String(),
		FrozenUSD:                        totalFrozen.String(),
		ConvertedUSD:                     totalConverted.String(),
		ConvertedClawedUSD:               totalConvertedClawed.String(),
		WithdrawnUSD:                     totalExternalWithdrawn.String(),
		ClawedUSD:                        totalClawed.String(),
		RecoveryUSD:                      totalRecovery.String(),
		RecordedStatus:                   recordedStatus,
		ExpectedReleaseUSD:               totalExpectedRelease.String(),
		ExpectedConvertedClawbackUSD:     totalExpectedConverted.String(),
		ExpectedWithdrawnRecoveryUSD:     totalExpectedWithdrawn.String(),
		ExpectedPendingCoverageCancelUSD: "0",
		ExpectedClawbackUSD:              totalExpectedClawback.String(),
	}
	if totalExpectedWithdrawn.IsPositive() {
		view.WithdrawnRecoveryLiable = "inviter"
	}
	return view, nil
}

// PresentSiteInviteCommissions attaches official state amounts to each row.
func PresentSiteInviteCommissions(db *gorm.DB, rows []AdtySiteInviteCommission) ([]AdtySiteInviteCommissionView, error) {
	views := make([]AdtySiteInviteCommissionView, 0, len(rows))
	if len(rows) == 0 {
		return views, nil
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.Id)
	}
	recorded := map[int64]decimal.Decimal{}
	if db != nil {
		var recoveries []ReferralCommission
		if err := db.Select("parent_commission_id", "commission_amount").
			Where("program_kind = ? AND parent_commission_id IN ? AND source_type = ?", ReferralProgramRecovery, ids, "withdrawn").
			Find(&recoveries).Error; err != nil {
			return nil, err
		}
		for _, recovery := range recoveries {
			recorded[recovery.ParentCommissionId] = recorded[recovery.ParentCommissionId].Add(recovery.CommissionAmount)
		}
	}
	for _, row := range rows {
		withdrawnLive := row.WithdrawnUSD.Sub(recorded[row.Id])
		if withdrawnLive.IsNegative() || !row.WithdrawnUSD.IsPositive() {
			withdrawnLive = decimal.Zero
		}
		views = append(views, AdtySiteInviteCommissionView{
			AdtySiteInviteCommission: row,
			OfficialStates:           SiteInviteCommissionOfficialStates(row, withdrawnLive),
		})
	}
	return views, nil
}

// AdtyCommissionRecovery is the DTO projection of a commission recovery
// liability stored in unified `referral_commissions` (program_kind='recovery').
type AdtyCommissionRecovery struct {
	Id             int64           `json:"id"`
	SiteId         int             `json:"site_id"`
	CommissionId   int64           `json:"commission_id"`
	TradeNo        string          `json:"trade_no"`
	AmountUSD      decimal.Decimal `json:"amount_usd"`
	Kind           string          `json:"kind"`
	Status         string          `json:"status"`
	IdempotencyKey string          `json:"-"`
	CreatedAt      int64           `json:"created_at"`
}

// This part of a refund cancels uncovered commission and has no wallet movement.
// Stored inline in referral_commissions.coverage_cancellations.
type AdtyCommissionCoverageCancellation struct {
	Id           int64           `json:"id"`
	CommissionId int64           `json:"commission_id"`
	SiteId       int             `json:"site_id"`
	AmountUSD    decimal.Decimal `json:"amount_usd"`
	ClawedAfter  decimal.Decimal `json:"clawed_after"`
	Undated      bool            `json:"undated"`
	CreatedAt    int64           `json:"created_at"`
}

func (c *AdtySiteInviteCommission) AppendCoverageCancellation(event AdtyCommissionCoverageCancellation) bool {
	if c == nil || !event.AmountUSD.IsPositive() {
		return false
	}
	for _, existing := range c.CoverageCancellations {
		if existing.ClawedAfter.Equal(event.ClawedAfter) {
			return false
		}
	}
	if event.CommissionId == 0 {
		event.CommissionId = c.Id
	}
	if event.SiteId == 0 {
		event.SiteId = c.SiteId
	}
	if event.CreatedAt == 0 {
		event.CreatedAt = time.Now().Unix()
	}
	if event.Id == 0 {
		event.Id = c.Id*1000 + int64(len(c.CoverageCancellations)+1)
	}
	c.CoverageCancellations = append(c.CoverageCancellations, event)
	return true
}
