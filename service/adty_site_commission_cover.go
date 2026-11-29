package service

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	adtySiteCommissionCapKey  = "adty_site_referral.pending_coverage_cap"
	adtySiteCommissionDaysKey = "adty_site_referral.observation_days"
	adtySiteBatchThresholdKey = "adty_site_referral.batch_register_threshold"
	adtySiteBatchWindowKey    = "adty_site_referral.batch_register_window_hours"
)

type adtySiteCommissionPolicy struct {
	Cap  decimal.Decimal
	Days int64
}

func loadLegacySiteCommissionPolicyTx(tx *gorm.DB) (adtySiteCommissionPolicy, error) {
	var rows []model.Option
	if err := tx.Where(map[string]any{"key": []string{adtySiteCommissionCapKey, adtySiteCommissionDaysKey}}).Find(&rows).Error; err != nil {
		return adtySiteCommissionPolicy{}, err
	}
	values := make(map[string]string, len(rows))
	for _, r := range rows {
		values[r.Key] = strings.TrimSpace(r.Value)
	}
	capRaw, capOK := values[adtySiteCommissionCapKey]
	daysRaw, daysOK := values[adtySiteCommissionDaysKey]
	if !capOK || !daysOK || capRaw == "" || daysRaw == "" {
		return adtySiteCommissionPolicy{}, ErrAdtySiteReferralUnset
	}
	capVal, err := decimal.NewFromString(capRaw)
	if err != nil || !capVal.IsPositive() {
		return adtySiteCommissionPolicy{}, ErrAdtySiteReferralUnset
	}
	days, err := decimal.NewFromString(daysRaw)
	if err != nil || !days.IsInteger() || !days.IsPositive() || days.GreaterThan(decimal.NewFromInt(math.MaxInt32)) {
		return adtySiteCommissionPolicy{}, ErrAdtySiteReferralUnset
	}
	return adtySiteCommissionPolicy{Cap: capVal, Days: days.IntPart()}, nil
}

// isActiveSiteReferrerUserTx verifies that inviterID is a live, enabled,
// non-staff customer belonging to siteID (R4-11).
func isActiveSiteReferrerUserTx(tx *gorm.DB, siteID, inviterID int) (bool, error) {
	if tx == nil || siteID <= 0 || inviterID <= 0 {
		return false, nil
	}
	var inviter model.User
	res := tx.Select("id", "site_id", "staff_site_id", "status").Where("id = ?", inviterID).Limit(1).Find(&inviter)
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	return inviter.SiteId == siteID && inviter.StaffSiteId == 0 && inviter.Status == common.UserStatusEnabled, nil
}

// SaveAdtySiteInviteBatchPolicy stores a separate Root threshold for site invite binds.
// Both values must be positive integers. Empty values clear the policy. No default is written.
func SaveAdtySiteInviteBatchPolicy(thresholdRaw, hoursRaw string) error {
	thresholdRaw = strings.TrimSpace(thresholdRaw)
	hoursRaw = strings.TrimSpace(hoursRaw)
	if thresholdRaw == "" && hoursRaw == "" {
		return model.UpdateOptionsBulk(map[string]string{
			adtySiteBatchThresholdKey: "",
			adtySiteBatchWindowKey:    "",
		})
	}
	threshold, err := strconv.ParseInt(thresholdRaw, 10, 64)
	if err != nil || threshold <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	hours, err := strconv.ParseInt(hoursRaw, 10, 64)
	if err != nil || hours <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	return model.UpdateOptionsBulk(map[string]string{
		adtySiteBatchThresholdKey: strconv.FormatInt(threshold, 10),
		adtySiteBatchWindowKey:    strconv.FormatInt(hours, 10),
	})
}

// AdtySiteInviteBatchPolicyView is blank until Root saves both values.
type AdtySiteInviteBatchPolicyView struct {
	Configured  bool   `json:"configured"`
	Threshold   string `json:"threshold,omitempty"`
	WindowHours string `json:"window_hours,omitempty"`
}

// LoadAdtySiteInviteBatchPolicy reports the saved site-invite batch threshold.
func LoadAdtySiteInviteBatchPolicy() (AdtySiteInviteBatchPolicyView, error) {
	thresholdRaw, thresholdOK, err := model.ReadOptionFromDB(adtySiteBatchThresholdKey)
	if err != nil {
		return AdtySiteInviteBatchPolicyView{}, err
	}
	windowRaw, windowOK, err := model.ReadOptionFromDB(adtySiteBatchWindowKey)
	if err != nil {
		return AdtySiteInviteBatchPolicyView{}, err
	}
	threshold, err := strconv.ParseInt(strings.TrimSpace(thresholdRaw), 10, 64)
	hours, err2 := strconv.ParseInt(strings.TrimSpace(windowRaw), 10, 64)
	if !thresholdOK || !windowOK || err != nil || err2 != nil || threshold <= 0 || hours <= 0 {
		return AdtySiteInviteBatchPolicyView{}, nil
	}
	return AdtySiteInviteBatchPolicyView{
		Configured: true, Threshold: strconv.FormatInt(threshold, 10), WindowHours: strconv.FormatInt(hours, 10),
	}, nil
}

func commissionMarginOptionKey(siteID int) string {
	return fmt.Sprintf("adty_site_referral.commission_margin.%d", siteID)
}

// AuthorizeAdtySiteCommissionMargin records Root's permission for this site to
// cover an invite-commission shortfall from its own margin cycle.
// It does not authorize gift margin fill and does not set an amount.
func AuthorizeAdtySiteCommissionMargin(siteID int, allowed bool) error {
	if siteID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	key := commissionMarginOptionKey(siteID)
	value := "0"
	if allowed {
		value = "1"
	}
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		// Lock options row before adty_sites to match canonical options -> adty_sites order.
		if _, err := model.LockOptionValueTx(tx, key); err != nil {
			return err
		}
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Select("id", "status").Where("id = ?", siteID).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting {
			return ErrAdtySiteStatus
		}
		return model.SaveOptionsTx(tx, map[string]string{key: value})
	}); err != nil {
		return err
	}
	return model.ApplyOptionValues(map[string]string{key: value})
}

// SiteCommissionMarginAllowed reports the saved commission-margin authorization.
func SiteCommissionMarginAllowed(siteID int) (bool, error) {
	raw, ok, err := model.ReadOptionFromDB(commissionMarginOptionKey(siteID))
	if err != nil || !ok {
		return false, err
	}
	return strings.TrimSpace(raw) == "1", nil
}

// SiteInviteCommissionWithdrawable is true only after coverage and observation.
func SiteInviteCommissionWithdrawable(row *model.AdtySiteInviteCommission, now time.Time) bool {
	if row == nil || row.Status != model.AdtySiteCommissionAvailable || row.AvailableAt <= 0 || now.Before(time.Unix(row.AvailableAt, 0)) {
		return false
	}
	return siteInviteCommissionFree(row).IsPositive()
}

// SiteInviteCommissionWithdrawableAmount returns the customer-neutral withdrawable
// remainder for one commission row without exposing owner-internal wallet splits.
func SiteInviteCommissionWithdrawableAmount(row *model.AdtySiteInviteCommission, now time.Time) decimal.Decimal {
	if !SiteInviteCommissionWithdrawable(row, now) {
		return decimal.Zero
	}
	return siteInviteCommissionFree(row)
}

// RequireAdtySiteCommissionCustomerTx enforces that only regular customer accounts
// (never admins, subsite staff, or independent team employees) can access subsite
// customer commission lists, quotes, withdrawals, or conversions (R1-036).
func RequireAdtySiteCommissionCustomerTx(tx *gorm.DB, userID int) (*model.User, error) {
	if tx == nil || userID <= 0 {
		return nil, common.NewMessage("No permission to perform this action")
	}
	var user model.User
	if err := tx.Select("id", "site_id", "staff_site_id", "role", "status").First(&user, userID).Error; err != nil {
		return nil, err
	}
	if user.Role >= common.RoleAdminUser || user.StaffSiteId > 0 {
		return nil, common.NewMessage("This feature is only available to regular customer accounts")
	}
	if isEmp, err := adtyIsIndependentTeamEmployeeTx(tx, userID); err != nil {
		return nil, err
	} else if isEmp {
		return nil, common.NewMessage("This feature is only available to regular customer accounts")
	}
	return &user, nil
}

func siteCommissionNetTargetUSD(row *model.AdtySiteInviteCommission) decimal.Decimal {
	if row == nil {
		return decimal.Zero
	}
	target := row.AmountUSD.Sub(row.ClawedUSD).Add(row.RecoveredUSD)
	if target.IsNegative() {
		return decimal.Zero
	}
	return target
}

// ResumeAdtySiteInviteCoverage funds the site's original pending rows in
// creation order. It does not create a commission and does not invent an amount.
func ResumeAdtySiteInviteCoverage(siteID int, now time.Time) error {
	if siteID <= 0 || model.DB == nil {
		return common.NewMessage("Invalid parameters")
	}
	var ids []int64
	if err := model.DB.Model(&model.ReferralCommission{}).
		Where("program_kind = ? AND site_id = ? AND status = ?", model.ReferralProgramSiteInvite, siteID, model.AdtySiteCommissionPendingCoverage).
		Order("created_at, id").Pluck("id", &ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		if err := model.DB.Transaction(func(tx *gorm.DB) error {
			return coverAdtySiteInviteCommissionTx(tx, id, now, true)
		}); err != nil {
			return err
		}
	}
	return nil
}

// ResumeAdtySiteInviteCoverageWithAudit resumes pending coverage and writes a
// site referral audit entry for manual owner triggers.
func ResumeAdtySiteInviteCoverageWithAudit(siteID, operatorID int, now time.Time, ip, ua string) error {
	if siteID <= 0 || model.DB == nil {
		return common.NewMessage("Invalid parameters")
	}
	var ids []int64
	if err := model.DB.Model(&model.ReferralCommission{}).
		Where("program_kind = ? AND site_id = ? AND status = ?", model.ReferralProgramSiteInvite, siteID, model.AdtySiteCommissionPendingCoverage).
		Order("created_at, id").Pluck("id", &ids).Error; err != nil {
		return err
	}
	beforePending := int64(len(ids))
	processed := 0
	var runErr error
	for _, id := range ids {
		if err := model.DB.Transaction(func(tx *gorm.DB) error {
			return coverAdtySiteInviteCommissionTx(tx, id, now, true)
		}); err != nil {
			runErr = err
			break
		}
		processed++
	}
	if runErr != nil && processed == 0 {
		return runErr
	}
	var afterPending int64
	_ = model.DB.Model(&model.ReferralCommission{}).
		Where("program_kind = ? AND site_id = ? AND status = ?", model.ReferralProgramSiteInvite, siteID, model.AdtySiteCommissionPendingCoverage).
		Count(&afterPending).Error
	newSnap := map[string]any{
		"pending_coverage_count": afterPending,
		"processed_count":        processed,
		"partial":                runErr != nil,
	}
	auditErr := recordSiteReferralAuditTx(model.DB, siteID, "coverage_resume", 0, operatorID, "", ip, ua,
		map[string]any{"pending_coverage_count": beforePending},
		newSnap)
	if runErr != nil {
		return runErr
	}
	return auditErr
}

func coverAdtySiteInviteCommissionTx(tx *gorm.DB, id int64, now time.Time, resume bool) error {
	var stub struct {
		SiteId int
	}
	if err := tx.Model(&model.ReferralCommission{}).Select("site_id").Where("id = ? AND program_kind = ?", id, model.ReferralProgramSiteInvite).First(&stub).Error; err != nil {
		return err
	}
	var site model.AdtySite
	if err := model.AdtyLockForUpdate(tx).First(&site, stub.SiteId).Error; err != nil {
		return err
	}
	var rawRow model.ReferralCommission
	if err := model.AdtyLockForUpdate(tx).Where("id = ? AND program_kind = ?", id, model.ReferralProgramSiteInvite).First(&rawRow).Error; err != nil {
		return err
	}
	row := rawRow.ToAdtySiteInviteCommission()
	if row.Status != model.AdtySiteCommissionPendingCoverage {
		return nil
	}
	cap := row.PendingCoverageCap
	days := row.ObservationDays
	if cap == nil {
		legacy, err := loadLegacySiteCommissionPolicyTx(tx)
		if err == nil {
			cap = &legacy.Cap
			if days == 0 {
				days = legacy.Days
			}
		} else if errors.Is(err, ErrAdtySiteReferralUnset) {
			cap = site.MarketingPolicy.PendingCoverageCap
			if cap == nil {
				return nil
			}
			if days == 0 && site.MarketingPolicy.ObservationDays != nil {
				days = *site.MarketingPolicy.ObservationDays
			}
		} else {
			return err
		}
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{"pending_coverage_cap": cap, "observation_days": days}).Error; err != nil {
			return err
		}
	}
	if !resume {
		var pending decimal.Decimal
		if err := tx.Model(&model.ReferralCommission{}).
			Where("program_kind = ? AND site_id = ? AND status = ? AND id <> ?", model.ReferralProgramSiteInvite, row.SiteId, model.AdtySiteCommissionPendingCoverage, row.Id).
			Select("COALESCE(SUM(commission_amount - clawed_usd - covered_usd + recovered_usd), 0)").Scan(&pending).Error; err != nil {
			return err
		}
		if !pending.LessThan(*cap) {
			return nil
		}
	}
	if !row.AmountUSD.Sub(row.ClawedUSD).IsPositive() {
		row.Status = model.AdtySiteCommissionClawedBack
		return tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Update("status", row.Status).Error
	}
	target := siteCommissionNetTargetUSD(&row)
	need := target.Sub(row.CoveredUSD)
	if !need.IsPositive() {
		return markSiteCommissionCovered(tx, &row, now, days)
	}
	taken, err := freezeSiteCommissionSourceTx(tx, row.SiteId, model.AdtySiteWalletEarnings, need, row.TradeNo)
	if err != nil {
		return err
	}
	row.CoveredUSD = row.CoveredUSD.Add(taken)
	row.EarningsHoldUSD = row.EarningsHoldUSD.Add(taken)
	if row.CoveredUSD.LessThan(target) {
		marginTaken, err := freezeSiteCommissionMarginTx(tx, row.SiteId, target.Sub(row.CoveredUSD), row.TradeNo)
		if err != nil {
			return err
		}
		row.CoveredUSD = row.CoveredUSD.Add(marginTaken)
		row.MarginHoldUSD = row.MarginHoldUSD.Add(marginTaken)
	}
	if row.CoveredUSD.LessThan(target) {
		return tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
			"covered_usd": row.CoveredUSD, "earnings_hold_usd": row.EarningsHoldUSD, "margin_hold_usd": row.MarginHoldUSD,
		}).Error
	}
	return markSiteCommissionCovered(tx, &row, now, days)
}

func freezeSiteCommissionMarginTx(tx *gorm.DB, siteID int, need decimal.Decimal, tradeNo string) (decimal.Decimal, error) {
	if !need.IsPositive() {
		return decimal.Zero, nil
	}
	if err := ReviewAdtyPooledSiteFinance(tx, siteID); errors.Is(err, ErrAdtyOwnerWalletReview) {
		return decimal.Zero, nil
	} else if err != nil {
		return decimal.Zero, err
	}
	var authorization model.Option
	lookup := tx.Where(&model.Option{Key: commissionMarginOptionKey(siteID)}).Limit(1).Find(&authorization)
	if lookup.Error != nil || strings.TrimSpace(authorization.Value) != "1" {
		return decimal.Zero, lookup.Error
	}
	var wallet model.AdtySiteWallet
	if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletMargin).First(&wallet).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return decimal.Zero, nil
		}
		return decimal.Zero, err
	}
	room := AdtyMarginNewDraw(AdtyMarginDrawInput{
		TierUSD: wallet.CycleTierUSD, Balance: wallet.Balance, Used: wallet.CycleUsedUSD, Frozen: wallet.FrozenUSD, ExcessFrozen: wallet.ExcessFrozenUSD,
	})
	take := decimal.Min(need, room)
	already, err := siteCommissionFrozenHoldTx(tx, siteID, model.AdtySiteWalletMargin, tradeNo)
	if err != nil {
		return decimal.Zero, err
	}
	return applySiteCommissionFreezeTx(tx, siteID, model.AdtySiteWalletMargin, tradeNo, take, already)
}

func freezeSiteCommissionSourceTx(tx *gorm.DB, siteID int, kind string, need decimal.Decimal, tradeNo string) (decimal.Decimal, error) {
	var wallet model.AdtySiteWallet
	if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", siteID, kind).First(&wallet).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return decimal.Zero, nil
		}
		return decimal.Zero, err
	}
	// B2-P2-02: Deduct both FrozenUSD and ExcessFrozenUSD (clamped at 0) to match
	// AdtySiteWallet availability semantics in adty_site_finance.go and step1 settlement.
	take := wallet.Balance.Sub(wallet.FrozenUSD).Sub(wallet.ExcessFrozenUSD)
	if take.IsNegative() {
		take = decimal.Zero
	}
	if err := ReviewAdtyPooledSiteFinance(tx, siteID); errors.Is(err, ErrAdtyOwnerWalletReview) {
		var order model.PaymentOrder
		result := tx.Where("site_id = ? AND trade_no = ?", siteID, tradeNo).Limit(1).Find(&order)
		if result.Error != nil {
			return decimal.Zero, result.Error
		}
		if result.RowsAffected == 0 {
			return decimal.Zero, nil
		}
		owner, err := model.ResolveAdtySiteFinancialOwnerTx(tx, siteID, order.SiteOwnerUserId)
		if err != nil {
			return decimal.Zero, err
		}
		available, _, err := ownerEarningsWalletTx(tx, siteID, owner, &wallet)
		if errors.Is(err, ErrAdtyOwnerWalletReview) {
			return decimal.Zero, nil
		}
		if err != nil {
			return decimal.Zero, err
		}
		take = decimal.Min(take, available)
	} else if err != nil {
		return decimal.Zero, err
	}
	if take.GreaterThan(need) {
		take = need
	}
	already, err := siteCommissionFrozenHoldTx(tx, siteID, kind, tradeNo)
	if err != nil {
		return decimal.Zero, err
	}
	return applySiteCommissionFreezeTx(tx, siteID, kind, tradeNo, take, already)
}

// siteCommissionFrozenHoldTx sums commission_freeze holds already booked for
// this order and wallet. Resume uses that total so a later increment can
// take a new idempotency key instead of treating a partial freeze as done.
func siteCommissionFrozenHoldTx(tx *gorm.DB, siteID int, kind, tradeNo string) (decimal.Decimal, error) {
	var entries []model.AdtySiteWalletLedger
	if err := tx.Where("site_id = ? AND wallet_kind = ? AND type = ? AND ref_type = ? AND ref_id = ?",
		siteID, kind, "commission_freeze", "site_invite", tradeNo).Find(&entries).Error; err != nil {
		return decimal.Zero, err
	}
	held := decimal.Zero
	for _, entry := range entries {
		held = held.Add(entry.HoldDelta)
	}
	return held, nil
}

// applySiteCommissionFreezeTx books one freeze increment. The first increment
// keeps commission:<tradeNo>:<kind> so a completed one-shot freeze stays
// uniquely keyed. Later increments append the cumulative hold so a partial
// freeze can be resumed after a top-up. A replay of the same increment is a
// no-op and must not be added to CoveredUSD again.
func applySiteCommissionFreezeTx(tx *gorm.DB, siteID int, kind, tradeNo string, take, already decimal.Decimal) (decimal.Decimal, error) {
	if !take.IsPositive() {
		return decimal.Zero, nil
	}
	key := "commission:" + tradeNo + ":" + kind
	if already.IsPositive() {
		key += ":" + already.Add(take).String()
	}
	if len(key) > 128 {
		return decimal.Zero, common.NewMessage("Invalid parameters")
	}
	var existing model.AdtySiteWalletLedger
	lookup := tx.Where("idempotency_key = ?", key).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return decimal.Zero, lookup.Error
	}
	if lookup.RowsAffected > 0 {
		return decimal.Zero, nil
	}
	if _, err := applyAdtySiteWalletChangeTx(tx, siteID, kind, decimal.Zero, AdtySiteWalletChange{
		Type: "commission_freeze", RefType: "site_invite", RefID: tradeNo, IdempotencyKey: key, HoldDelta: take,
	}); err != nil {
		if errors.Is(err, ErrAdtySiteWalletInsufficient) {
			return decimal.Zero, nil
		}
		return decimal.Zero, err
	}
	return take, nil
}

func markSiteCommissionCovered(tx *gorm.DB, row *model.AdtySiteInviteCommission, now time.Time, days int64) error {
	row.Status = model.AdtySiteCommissionCovered
	if days == 0 {
		aff, found, err := loadSiteReferralAffiliateTx(tx, row.SiteId, row.InviterId)
		if err != nil {
			return err
		}
		if !found || aff.SettlementEnabled {
			row.Status = model.AdtySiteCommissionAvailable
		}
	}
	row.CoveredAt = now.Unix()
	row.AvailableAt = now.Unix() + days*86400
	row.CoveredUSD = siteCommissionNetTargetUSD(row)
	return tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
		"status": row.Status, "covered_at": row.CoveredAt, "available_at": row.AvailableAt, "covered_usd": row.CoveredUSD,
		"earnings_hold_usd": row.EarningsHoldUSD, "margin_hold_usd": row.MarginHoldUSD,
	}).Error
}
