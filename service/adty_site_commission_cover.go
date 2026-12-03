package service

import (
	"errors"
	"fmt"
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
	adtySiteBatchThresholdKey = "adty_site_referral.batch_register_threshold"
	adtySiteBatchWindowKey    = "adty_site_referral.batch_register_window_hours"
)

func loadLegacySiteCommissionCapTx(tx *gorm.DB) (*decimal.Decimal, error) {
	var row model.Option
	res := tx.Where(map[string]any{"key": adtySiteCommissionCapKey}).Limit(1).Find(&row)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	capRaw := strings.TrimSpace(row.Value)
	if capRaw == "" {
		return nil, nil
	}
	capVal, err := decimal.NewFromString(capRaw)
	if err != nil || !capVal.IsPositive() {
		return nil, nil
	}
	return &capVal, nil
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
	marginChanged := false
	for _, id := range ids {
		if err := model.DB.Transaction(func(tx *gorm.DB) error {
			mc, err := coverAdtySiteInviteCommissionTx(tx, id, now, true)
			if mc {
				marginChanged = true
			}
			return err
		}); err != nil {
			if marginChanged {
				refreshAdtySiteAutoTierAfterMarginChange(siteID, "site invite resume coverage offset")
			}
			return err
		}
	}
	if marginChanged {
		refreshAdtySiteAutoTierAfterMarginChange(siteID, "site invite resume coverage offset")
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
	marginChanged := false
	for _, id := range ids {
		if err := model.DB.Transaction(func(tx *gorm.DB) error {
			mc, err := coverAdtySiteInviteCommissionTx(tx, id, now, true)
			if mc {
				marginChanged = true
			}
			return err
		}); err != nil {
			runErr = err
			break
		}
		processed++
	}
	if marginChanged {
		refreshAdtySiteAutoTierAfterMarginChange(siteID, "site invite resume coverage audit offset")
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

func coverAdtySiteInviteCommissionTx(tx *gorm.DB, id int64, now time.Time, resume bool) (bool, error) {
	var stub struct {
		SiteId int
	}
	if err := tx.Model(&model.ReferralCommission{}).Select("site_id").Where("id = ? AND program_kind = ?", id, model.ReferralProgramSiteInvite).First(&stub).Error; err != nil {
		return false, err
	}
	var site model.AdtySite
	if err := model.AdtyLockForUpdate(tx).First(&site, stub.SiteId).Error; err != nil {
		return false, err
	}
	var rawRow model.ReferralCommission
	if err := model.AdtyLockForUpdate(tx).Where("id = ? AND program_kind = ?", id, model.ReferralProgramSiteInvite).First(&rawRow).Error; err != nil {
		return false, err
	}
	row := rawRow.ToAdtySiteInviteCommission()
	if row.Status != model.AdtySiteCommissionPendingCoverage {
		return false, nil
	}
	// Preserve each row's snapshotted observation_days (including explicit 0);
	// only negative sentinel values fall back to the site's current policy.
	// An unset pending_coverage_cap means uncapped FIFO coverage.
	cap := row.PendingCoverageCap
	days := row.ObservationDays
	if days < 0 {
		days = effectiveSiteInviteObservationDays(site.MarketingPolicy)
	}
	if cap == nil {
		if site.MarketingPolicy.PendingCoverageCap != nil && site.MarketingPolicy.PendingCoverageCap.IsPositive() {
			cap = site.MarketingPolicy.PendingCoverageCap
		} else {
			legacyCap, err := loadLegacySiteCommissionCapTx(tx)
			if err != nil {
				return false, err
			}
			cap = legacyCap
		}
	}
	initUpdates := map[string]any{}
	if row.PendingCoverageCap == nil && cap != nil {
		initUpdates["pending_coverage_cap"] = cap
		row.PendingCoverageCap = cap
	}
	if days != row.ObservationDays {
		initUpdates["observation_days"] = days
		row.ObservationDays = days
	}
	if len(initUpdates) > 0 {
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(initUpdates).Error; err != nil {
			return false, err
		}
	}
	if !resume && cap != nil && cap.IsPositive() {
		var pending decimal.Decimal
		if err := tx.Model(&model.ReferralCommission{}).
			Where("program_kind = ? AND site_id = ? AND status = ? AND id <> ?", model.ReferralProgramSiteInvite, row.SiteId, model.AdtySiteCommissionPendingCoverage, row.Id).
			Select("COALESCE(SUM(commission_amount - clawed_usd - covered_usd + recovered_usd), 0)").Scan(&pending).Error; err != nil {
			return false, err
		}
		if !pending.LessThan(*cap) {
			return false, nil
		}
	}
	if !row.AmountUSD.Sub(row.ClawedUSD).IsPositive() {
		row.Status = model.AdtySiteCommissionClawedBack
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Update("status", row.Status).Error; err != nil {
			return false, err
		}
		return false, resolveClosedSiteCommissionShortfallAnomalyTx(tx, row.SiteId, row.Id, 0, "Commission net amount zeroed; shortfall resolved")
	}
	// Pre-lock earnings -> margin BEFORE markSiteCommissionCovered / freezeSiteCommissionSourceTx
	// touches AdtyCommissionOffset so canonical Lock Order #3/#8 always holds.
	if err := preLockAdtySiteWalletsTx(tx, row.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
		return false, err
	}
	target := siteCommissionNetTargetUSD(&row)
	need := target.Sub(row.CoveredUSD)
	if !need.IsPositive() {
		mc, err := markSiteCommissionCovered(tx, &row, now, days)
		if err != nil {
			return mc, err
		}
		return mc, resolveClosedSiteCommissionShortfallAnomalyTx(tx, row.SiteId, row.Id, 0, "Commission fully covered; shortfall resolved")
	}
	siteClosed := site.Status == model.AdtySiteStatusClosed
	taken, err := freezeSiteCommissionSourceTx(tx, row.SiteId, model.AdtySiteWalletEarnings, need, row.TradeNo)
	if err != nil {
		return false, err
	}
	row.CoveredUSD = row.CoveredUSD.Add(taken)
	row.EarningsHoldUSD = row.EarningsHoldUSD.Add(taken)
	if row.CoveredUSD.LessThan(target) {
		marginTaken, err := freezeSiteCommissionMarginTx(tx, row.SiteId, target.Sub(row.CoveredUSD), row.TradeNo, siteClosed)
		if err != nil {
			return false, err
		}
		row.CoveredUSD = row.CoveredUSD.Add(marginTaken)
		row.MarginHoldUSD = row.MarginHoldUSD.Add(marginTaken)
	}
	if row.CoveredUSD.LessThan(target) {
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
			"covered_usd": row.CoveredUSD, "earnings_hold_usd": row.EarningsHoldUSD, "margin_hold_usd": row.MarginHoldUSD,
		}).Error; err != nil {
			return false, err
		}
		if siteClosed {
			if hasAnom, anomErr := model.AdtyTableExists(tx, &model.AdtyAnomalyDisposition{}); anomErr != nil {
				return false, anomErr
			} else if hasAnom {
				shortfall := target.Sub(row.CoveredUSD).Round(8)
				if err := upsertOpenAdtyAnomalyDispositionTx(tx, adtyFundAnomalyItem{
					Kind:       "closed_site_commission_shortfall",
					Ref:        fmt.Sprintf("site:%d:comm:%d", site.Id, row.Id),
					OrderRef:   row.TradeNo,
					SiteID:     site.Id,
					AccountID:  row.InviterId,
					Difference: shortfall.String(),
					Evidence: mustAnomalyEvidence(map[string]any{
						"commission_id": row.Id,
						"site_id":       site.Id,
						"inviter_id":    row.InviterId,
						"target_usd":    target.Round(8).String(),
						"covered_usd":   row.CoveredUSD.Round(8).String(),
						"shortfall_usd": shortfall.String(),
					}),
				}); err != nil {
					return false, err
				}
			}
		}
		return false, nil
	}
	mc, err := markSiteCommissionCovered(tx, &row, now, days)
	if err != nil {
		return mc, err
	}
	if siteClosed {
		return mc, resolveClosedSiteCommissionShortfallAnomalyTx(tx, row.SiteId, row.Id, 0, "Closed-site invite commission fully covered")
	}
	return mc, nil
}

func freezeSiteCommissionMarginTx(tx *gorm.DB, siteID int, need decimal.Decimal, tradeNo string, siteClosed bool) (decimal.Decimal, error) {
	if !need.IsPositive() {
		return decimal.Zero, nil
	}
	if err := ReviewAdtyPooledSiteFinance(tx, siteID); errors.Is(err, ErrAdtyOwnerWalletReview) {
		return decimal.Zero, nil
	} else if err != nil {
		return decimal.Zero, err
	}
	if !siteClosed {
		var authorization model.Option
		lookup := tx.Where(&model.Option{Key: commissionMarginOptionKey(siteID)}).Limit(1).Find(&authorization)
		if lookup.Error != nil || strings.TrimSpace(authorization.Value) != "1" {
			return decimal.Zero, lookup.Error
		}
	}
	var wallet model.AdtySiteWallet
	if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletMargin).First(&wallet).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return decimal.Zero, nil
		}
		return decimal.Zero, err
	}
	uncoveredNeg, negErr := adtyMarginUncoveredNegativeTx(tx, siteID, true)
	if negErr != nil {
		return decimal.Zero, negErr
	}
	var room decimal.Decimal
	if siteClosed {
		// Closed sites may use all remaining unoccupied margin (exempt from active-site
		// 0.9T cycle cap and authorization switch) while strictly preserving existing
		// freezes and cross-bucket PendingNegativeUSD.
		room = wallet.Balance.Sub(wallet.FrozenUSD).Sub(wallet.ExcessFrozenUSD).Sub(uncoveredNeg)
		if room.IsNegative() {
			room = decimal.Zero
		}
	} else {
		room = AdtyMarginNewDraw(AdtyMarginDrawInput{
			TierUSD: wallet.CycleTierUSD, Balance: wallet.Balance, Used: wallet.CycleUsedUSD, Frozen: wallet.FrozenUSD, ExcessFrozen: wallet.ExcessFrozenUSD, UncoveredNegative: uncoveredNeg,
		})
	}
	take := decimal.Min(need, room)
	already, err := siteCommissionFrozenHoldTx(tx, siteID, model.AdtySiteWalletMargin, tradeNo)
	if err != nil {
		return decimal.Zero, err
	}
	return applySiteCommissionFreezeTx(tx, siteID, model.AdtySiteWalletMargin, tradeNo, take, already, siteClosed)
}

func freezeSiteCommissionSourceTx(tx *gorm.DB, siteID int, kind string, need decimal.Decimal, tradeNo string) (decimal.Decimal, error) {
	var wallet model.AdtySiteWallet
	if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", siteID, kind).First(&wallet).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return decimal.Zero, nil
		}
		return decimal.Zero, err
	}
	// Always deduct FrozenUSD, ExcessFrozenUSD, and (for earnings) cross-bucket PendingNegativeUSD.
	var take decimal.Decimal
	if kind == model.AdtySiteWalletEarnings {
		available, _, err := ownerEarningsWalletTx(tx, siteID, 0, &wallet)
		if err != nil {
			return decimal.Zero, err
		}
		take = available
	} else {
		take = wallet.Balance.Sub(wallet.FrozenUSD).Sub(wallet.ExcessFrozenUSD)
		if take.IsNegative() {
			take = decimal.Zero
		}
	}
	if take.GreaterThan(need) {
		take = need
	}
	already, err := siteCommissionFrozenHoldTx(tx, siteID, kind, tradeNo)
	if err != nil {
		return decimal.Zero, err
	}
	return applySiteCommissionFreezeTx(tx, siteID, kind, tradeNo, take, already, false)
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
func applySiteCommissionFreezeTx(tx *gorm.DB, siteID int, kind, tradeNo string, take, already decimal.Decimal, skipMarginCycle bool) (decimal.Decimal, error) {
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
		SkipMarginCycleCheck: skipMarginCycle && kind == model.AdtySiteWalletMargin,
	}); err != nil {
		if errors.Is(err, ErrAdtySiteWalletInsufficient) {
			return decimal.Zero, nil
		}
		return decimal.Zero, err
	}
	return take, nil
}

func markSiteCommissionCovered(tx *gorm.DB, row *model.AdtySiteInviteCommission, now time.Time, days int64) (bool, error) {
	if days < 0 {
		days = 0
	}
	nowUnix := now.Unix()
	// Observation starts when coverage completes, not when the row was created.
	// days == 0 is immediately withdrawable; days > 0 stays covered until the
	// hourly release job reaches available_at.
	targetAvailableAt := nowUnix + days*86400
	row.Status = model.AdtySiteCommissionCovered
	row.ObservationDays = days
	row.CoveredAt = nowUnix
	row.AvailableAt = targetAvailableAt
	row.CoveredUSD = siteCommissionNetTargetUSD(row)
	if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
		"status": row.Status, "observation_days": row.ObservationDays, "covered_at": row.CoveredAt, "available_at": row.AvailableAt, "covered_usd": row.CoveredUSD,
		"earnings_hold_usd": row.EarningsHoldUSD, "margin_hold_usd": row.MarginHoldUSD,
	}).Error; err != nil {
		return false, err
	}
	if targetAvailableAt <= nowUnix {
		aff, found, err := loadSiteReferralAffiliateTx(tx, row.SiteId, row.InviterId)
		if err != nil {
			return false, err
		}
		if !found || aff.SettlementEnabled {
			var rawRow model.ReferralCommission
			if err := tx.First(&rawRow, row.Id).Error; err != nil {
				return false, err
			}
			// ModeF-R6-P1-01: Matured coverage transition MUST net cross-bucket
			// PendingNegativeUSD and release the offset portion of owner holds atomically.
			finalStatus, _, marginChanged, relErr := releaseMaturedSiteInviteCoveredRowTx(tx, row.SiteId, &rawRow, nowUnix, "cover")
			if relErr != nil {
				return marginChanged, relErr
			}
			row.Status = finalStatus
			return marginChanged, nil
		}
	}
	return false, nil
}
