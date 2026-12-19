package service

import (
	"crypto/sha256"
	"encoding/hex"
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

// ListAdtySiteInviteCommissions returns the inviter's commission rows and their status.
// It does not mark a row withdrawable.
func ListAdtySiteInviteCommissions(inviterID int, now time.Time) ([]model.AdtySiteInviteCommission, error) {
	if inviterID <= 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	if _, err := RequireAdtySiteCommissionCustomerTx(model.DB, inviterID); err != nil {
		return nil, err
	}
	var rawRows []model.ReferralCommission
	if err := model.DB.Where("program_kind = ? AND affiliate_user_id = ?", model.ReferralProgramSiteInvite, inviterID).Order("id").Find(&rawRows).Error; err != nil {
		return nil, err
	}
	rows := make([]model.AdtySiteInviteCommission, 0, len(rawRows))
	for _, r := range rawRows {
		rows = append(rows, r.ToAdtySiteInviteCommission())
	}
	return rows, nil
}

// ConvertAdtySiteInviteCommission moves an available remainder into the inviter's
// consumption quota and deducts the matching site hold in the same transaction.
func ConvertAdtySiteInviteCommission(inviterID int, commissionID int64, amount decimal.Decimal, key string) error {
	key = strings.TrimSpace(key)
	if inviterID <= 0 || commissionID <= 0 || !amount.IsPositive() || !amount.Equal(amount.Round(8)) || key == "" || len(key) > 40 {
		return common.NewMessage("Invalid parameters")
	}
	exact := amount.Mul(common.QuotaPerUnitDecimal())
	if !exact.Equal(exact.Floor()) {
		return common.NewMessage("Invalid parameters")
	}
	quota, err := common.WalletQuotaFromDecimalStrict(exact)
	if err != nil || quota <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	ref := siteCommissionConversionKey(commissionID, key)
	if len(ref) > 64 {
		return common.NewMessage("Invalid parameters")
	}
	var peekSiteRow struct {
		SiteId int
	}
	peekRes := model.DB.Model(&model.ReferralCommission{}).
		Select("site_id").
		Where("id = ? AND program_kind = ? AND affiliate_user_id = ?", commissionID, model.ReferralProgramSiteInvite, inviterID).
		Limit(1).Find(&peekSiteRow)
	if peekRes.Error != nil {
		return peekRes.Error
	}
	if peekRes.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	credited := false
	marginChangedSiteID := 0
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		credited = false
		marginChangedSiteID = 0
		// Serialize with owner freezes and close migration before locking the user.
		if peekSiteRow.SiteId > 0 {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Select("id").First(&site, peekSiteRow.SiteId).Error; err != nil {
				return err
			}
		}
		// AdtySite -> User -> ReferralAffiliate -> ReferralCommission -> wallets.
		var inviter model.User
		if err := model.AdtyLockForUpdate(tx).Select("id", "site_id", "staff_site_id", "role", "status").First(&inviter, inviterID).Error; err != nil {
			return err
		}
		if inviter.Role >= common.RoleAdminUser || inviter.StaffSiteId > 0 {
			return common.NewMessage("This feature is only available to regular customer accounts")
		}
		if err := checkSiteReferralAccounting(tx, inviterID); err != nil {
			return err
		}
		blocked, err := isSiteReferralAffiliateWithdrawalBlockedTx(tx, peekSiteRow.SiteId, inviterID)
		if err != nil {
			return err
		}
		var allRawRows []model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).
			Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ?", model.ReferralProgramSiteInvite, peekSiteRow.SiteId, inviterID).
			Order("id ASC").
			Find(&allRawRows).Error; err != nil {
			return err
		}
		var rawRow *model.ReferralCommission
		now := time.Now()
		totalFree := decimal.Zero
		for i := range allRawRows {
			conv := allRawRows[i].ToAdtySiteInviteCommission()
			if SiteInviteCommissionWithdrawable(&conv, now) {
				if free := siteInviteCommissionFree(&conv); free.IsPositive() {
					totalFree = totalFree.Add(free)
				}
			}
			if int64(allRawRows[i].Id) == commissionID {
				cp := allRawRows[i]
				rawRow = &cp
			}
		}
		if rawRow == nil {
			return gorm.ErrRecordNotFound
		}
		row := rawRow.ToAdtySiteInviteCommission()
		existing, err := model.FindAdtyLedgerByIdemKeyTx(tx, ref)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.UserId != inviterID || existing.DeltaQuota != int64(quota) || existing.Type != model.AdtyLedgerTypeCommissionTransfer {
				return model.ErrAdtyIdempotencyConflict
			}
			return nil
		}
		if err := requirePersonalCommissionBalance(tx, inviterID); err != nil {
			return err
		}
		if !SiteInviteCommissionWithdrawable(&row, now) {
			return common.NewMessage("No permission to perform this action")
		}
		if err := checkReferralCommissionFundWriteTx(tx, rawRow); err != nil {
			return err
		}
		if blocked {
			return common.NewMessage("Withdrawals are paused for this account")
		}
		remaining := siteInviteCommissionFree(&row)
		if amount.GreaterThan(remaining) {
			return common.NewMessage("Invalid parameters")
		}
		if row.SiteId > 0 {
			if err := preLockAdtySiteWalletsTx(tx, row.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin, model.AdtySiteWalletOperating); err != nil {
				return err
			}
		}
		pendingNeg, negErr := adtySiteInvitePendingNegativeTx(tx, row.SiteId, inviterID, true)
		if negErr != nil {
			return negErr
		}
		netWithdrawable := totalFree.Sub(pendingNeg)
		if netWithdrawable.IsNegative() {
			netWithdrawable = decimal.Zero
		}
		if amount.GreaterThan(netWithdrawable) {
			return common.NewMessage("Not enough withdrawable commission")
		}
		beforeMarginHold := row.MarginHoldUSD
		if err := consumeSiteCommissionHoldTx(tx, &row, amount, false, "cvt:"+key); err != nil {
			return err
		}
		if row.SiteId > 0 && row.MarginHoldUSD.LessThan(beforeMarginHold) {
			marginChangedSiteID = row.SiteId
		}
		before, err := model.AdtyCreditUserQuotaTx(tx, inviterID, int64(quota))
		if err != nil {
			return err
		}
		if err := model.InsertAdtyLedgerTx(tx, &model.AdtyBalanceLedger{
			UserId: inviterID, DeltaQuota: int64(quota), BalanceBefore: before, BalanceAfter: before + int64(quota),
			Type: model.AdtyLedgerTypeCommissionTransfer, RefType: "site_invite", RefId: row.TradeNo,
			Reason: "site invite commission to balance", IdempotencyKey: &ref,
		}); err != nil {
			return err
		}
		// R2-024: Closed sites migrated their customers to site_id=0; tag converted batches
		// to site_id=0 and never credit a closed site's operating wallet.
		siteClosed, err := adtySiteIsClosedTx(tx, row.SiteId)
		if err != nil {
			return err
		}
		batchSiteID := row.SiteId
		if siteClosed {
			batchSiteID = 0
		}
		if err := model.CreateAdtyFundBatchesWithSiteTx(tx, inviterID, model.AdtyFundBatchSiteID(batchSiteID), ref, int64(quota), 0); err != nil {
			return err
		}
		if batchSiteID > 0 {
			if err := adtyMoveOperatingPrincipalTx(tx, batchSiteID, int64(quota), "principal_credit", "site_invite", row.TradeNo, "operating:"+ref, false); err != nil {
				return err
			}
		}
		credited = true
		return tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
			"converted_usd":     row.ConvertedUSD.Add(amount),
			"earnings_hold_usd": row.EarningsHoldUSD, "margin_hold_usd": row.MarginHoldUSD,
		}).Error
	})
	if err != nil {
		return err
	}
	if credited {
		model.AdtySyncCreditUserQuotaCache(inviterID, int64(quota), "site invite commission")
		if marginChangedSiteID > 0 {
			refreshAdtySiteAutoTierAfterMarginChange(marginChangedSiteID, "site invite commission convert")
		}
	}
	return nil
}

// AdtyUserHasLegacySiteCommissions reports whether a main-site user (including
// customers migrated from a closed sub-site) has any closed-site invite
// commissions or non-terminal closed-site invite withdrawals to manage.
func AdtyUserHasLegacySiteCommissions(userID int) bool {
	if userID <= 0 || model.DB == nil {
		return false
	}
	hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
	if err != nil {
		common.SysError(common.LogText("check legacy site commissions site table: %s", err.Error()))
		return false
	}
	if !hasSiteTable {
		return false
	}
	hasCommTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{})
	if err != nil {
		common.SysError(common.LogText("check legacy site commissions table: %s", err.Error()))
		return false
	}
	if hasCommTable {
		var count int64
		if err := model.DB.Table("referral_commissions AS c").
			Joins("JOIN adty_sites s ON s.id = c.site_id").
			Where("c.program_kind = ? AND c.affiliate_user_id = ? AND s.status = ?", model.ReferralProgramSiteInvite, userID, model.AdtySiteStatusClosed).
			Limit(1).Count(&count).Error; err == nil && count > 0 {
			return true
		}
	}
	hasWithdrawTable, err := model.AdtyTableExists(model.DB, &model.AdtyWithdrawal{})
	if err != nil {
		common.SysError(common.LogText("check legacy site withdrawals table: %s", err.Error()))
		return false
	}
	if hasWithdrawTable {
		var count int64
		if err := model.DB.Table("adty_withdrawals AS w").
			Joins("JOIN adty_sites s ON s.id = w.site_id").
			Where("w.domain = ? AND w.user_id = ? AND s.status = ?", model.AdtyWithdrawalDomainSiteInvite, userID, model.AdtySiteStatusClosed).
			Limit(1).Count(&count).Error; err == nil && count > 0 {
			return true
		}
	}
	return false
}

// settleSiteInviteConsumeHourTx settles subsite customer invite commissions for one closed hour window
// based on real paid personal principal consumption (configurable observation_days, Option A live rate, risk_held on frozen settlement).
func settleSiteInviteConsumeHourTx(hourSlot string, windowEnd int64, now int64, onlySiteID int) (int, error) {
	if model.DB == nil {
		return 0, nil
	}
	hasTable, err := model.AdtyTableExists(model.DB, &model.AdtyOperatingPrincipalEvent{})
	if err != nil || !hasTable {
		return 0, err
	}
	type siteUserPair struct {
		SiteId int
		UserId int
	}
	q := model.DB.Model(&model.AdtyOperatingPrincipalEvent{}).
		Select("DISTINCT site_id, user_id").
		Where("event_type = ? AND site_id > 0 AND settled = ? AND created_at < ?", model.AdtyPrincipalEventTypeConsume, false, windowEnd)
	if onlySiteID > 0 {
		q = q.Where("site_id = ?", onlySiteID)
	}
	var pairs []siteUserPair
	if err := q.Order("site_id ASC, user_id ASC").Scan(&pairs).Error; err != nil {
		return 0, err
	}
	settledCount := 0
	var firstErr error
	for _, pair := range pairs {
		siteID := pair.SiteId
		inviteeID := pair.UserId
		var effects referralPostingEffects
		var review error
		var extraLockKeys []string
		var txErr error
		for attempt := 0; attempt < 3; attempt++ {
			effects = referralPostingEffects{}
			review = nil
			var missingLockKeys []string
			txErr = model.DB.Transaction(func(tx *gorm.DB) error {
				// Canonical lock order: AdtySite -> BillingOperation(operation_key ASC) ->
				// migrated Users -> AdtyOperatingPrincipalEvent(id ASC) ->
				// ReferralCommission(id ASC) -> AdtySiteWallet(earnings -> margin) -> AdtyCommissionOffset.
				var site model.AdtySite
				siteExists := true
				if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteID).First(&site).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						siteExists = false
					} else {
						return err
					}
				}
				lockedOps, err := preLockSiteInviteFundingOperationsTx(tx, siteID, inviteeID, windowEnd, extraLockKeys)
				if err != nil {
					return err
				}
				var binding model.ReferralBinding
				if err := tx.Where("site_id = ? AND invitee_user_id = ?", siteID, inviteeID).Limit(1).Find(&binding).Error; err != nil {
					return err
				}
				// Main-site team writers for migrated users no longer lock this site.
				if site.Status == model.AdtySiteStatusClosed && binding.Id != 0 {
					if err := lockReferralSettlementUsers(tx, binding.InviterUserId, inviteeID); err != nil {
						return err
					}
				}
				events, err := referralDeliveredEventsTx(tx, siteID, inviteeID, windowEnd, hourSlot)
				if err != nil || len(events) == 0 {
					return err
				}
				legacy, funded, err := splitSiteInviteFundingTx(tx, &site, inviteeID, events)
				if err != nil {
					return err
				}
				if missing := unprelockedSiteInviteFundingRoots(funded, lockedOps); len(missing) > 0 {
					missingLockKeys = missing
					return errRetrySiteInviteFundingPreLock
				}
				eligible, err := eligibleTeamReferralEvents(tx, legacy, hourSlot, binding.InviterUserId)
				if err != nil {
					return err
				}
				for _, event := range events {
					if _, ok := funded[event.OperationKey]; ok && event.Direction == "spend" {
						eligible = append(eligible, event.AdtyOperatingPrincipalEvent)
					}
				}
				// Canonical lock order: pre-lock all site_invite ReferralCommission rows
				// for (siteID, inviteeID) in ascending id ASC order BEFORE refund savepoints
				// or AdtySiteWallet locks so multi-refund hours never lock commissions in
				// descending order or after acquiring AdtySiteWallet.
				hasSiteInviteRefund := false
				for _, ev := range eligible {
					if ev.Direction == "refund" {
						hasSiteInviteRefund = true
						break
					}
				}
				if hasSiteInviteRefund {
					var prelockedComms []model.ReferralCommission
					if err := model.AdtyLockForUpdate(tx).
						Where("program_kind = ? AND site_id = ? AND invitee_user_id = ?", model.ReferralProgramSiteInvite, siteID, inviteeID).
						Order("id ASC").
						Find(&prelockedComms).Error; err != nil {
						return err
					}
				}
				return settleEligibleReferralBatchesTx(tx, eligible, hourSlot, &effects, &review, func(inner *gorm.DB, batch *referralConsumeBatch, result *referralPostingEffects) error {
					return settleSiteInviteBatchTx(inner, batch, &site, siteExists, siteID, inviteeID, binding, hourSlot, now, &result.settled, &result.marginChanged)
				}, func(inner *gorm.DB, spends []model.AdtyOperatingPrincipalEvent, result *referralPostingEffects) ([]model.AdtyOperatingPrincipalEvent, error) {
					return postFundedSiteInviteSpendsTx(inner, spends, funded, hourSlot, now, result)
				})
			})
			if errors.Is(txErr, errRetrySiteInviteFundingPreLock) && len(missingLockKeys) > 0 {
				extraLockKeys = append(extraLockKeys, missingLockKeys...)
				continue
			}
			break
		}
		if txErr == nil {
			if effects.marginChanged && siteID > 0 {
				refreshAdtySiteAutoTierAfterMarginChange(siteID, "site invite refund clawback")
			}
			if effects.settled {
				settledCount++
			}
			txErr = review
		}
		if txErr != nil {
			common.SysError(common.LogText("site invite hourly settle site=%d user=%d slot=%s: %s", siteID, inviteeID, hourSlot, txErr.Error()))
			firstErr = mergeHourlySettleErr(firstErr, txErr)
			continue
		}
	}
	return settledCount, firstErr
}

func settleSiteInviteBatchTx(tx *gorm.DB, batch *referralConsumeBatch, site *model.AdtySite, siteExists bool, siteID, inviteeID int, binding model.ReferralBinding, hourSlot string, now int64, didSettle, marginChanged *bool) error {
	if !siteExists {
		return nil
	}
	isNegative := batch.base.IsNegative()
	if isNegative && site.InviteFundingStartedAtUS > 0 && batch.byTrade != nil {
		var err error
		batch, err = reverseFundedSiteInviteCommissionsTx(tx, siteID, inviteeID, batch, marginChanged)
		if err != nil || len(batch.byTrade) == 0 {
			return err
		}
	}
	siteRate, rateFound, rateErr := model.GetAdtySiteReferralRate(tx, siteID)
	if rateErr != nil {
		return rateErr
	}
	if !isNegative && (!rateFound || !siteRate.Enabled) {
		return nil
	}
	invite := binding.ToAdtySiteInvite()
	if binding.Id == 0 || invite.InviterId <= 0 || invite.InviterId == inviteeID || invite.RiskFlag == model.ReferralRiskSelfInvite {
		return nil
	}
	activeReferrer, err := isActiveSiteReferrerUserTx(tx, siteID, invite.InviterId)
	if err != nil {
		return err
	}
	if !activeReferrer && site.Status == model.AdtySiteStatusClosed && (site.ClosedAt == 0 || batch.latest <= site.ClosedAt) {
		// Allow archived subsite members to settle pre-close consumption events after
		// ExecuteAdtySiteClose has already migrated User.SiteId to 0 (R1-P1-7).
		var inviter model.User
		invRes := tx.Select("id", "staff_site_id", "status").Where("id = ?", invite.InviterId).Limit(1).Find(&inviter)
		if invRes.Error != nil {
			return invRes.Error
		}
		if invRes.RowsAffected > 0 && inviter.StaffSiteId == 0 && inviter.Status == common.UserStatusEnabled {
			hasCustTable, tblErr := model.AdtyTableExists(tx, &model.AdtySiteCustomer{})
			if tblErr != nil {
				return tblErr
			}
			if hasCustTable {
				var archivedCount int64
				if err := tx.Model(&model.AdtySiteCustomer{}).
					Where("site_id = ? AND user_id = ? AND archived_at > 0", siteID, invite.InviterId).
					Count(&archivedCount).Error; err != nil {
					return err
				}
				activeReferrer = archivedCount > 0
			}
		}
	}
	aff, affFound, err := loadSiteReferralAffiliateTx(tx, siteID, invite.InviterId)
	if err != nil {
		return err
	}
	liveEligible := rateFound && siteRate.Enabled && activeReferrer && !(affFound && aff.Status == model.AdtySiteAffiliateStatusDisabled)
	// Option A live rate (fraction 0..0.30).
	rate := decimal.Zero
	var lockedPriorComms []model.ReferralCommission
	var remainingCap decimal.Decimal
	if liveEligible {
		rate = siteRate.Rate
		if affFound && aff.RateOverride != nil {
			override := *aff.RateOverride
			if override.IsNegative() {
				override = decimal.Zero
			} else if override.GreaterThan(adtySiteMaxReferralRate) {
				override = adtySiteMaxReferralRate
			}
			rate = override
		}
		rate = rate.Round(6) // Match the persisted grouping key.
	}
	if isNegative {
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
			SiteID:    siteID,
			AccountID: invite.InviterId,
		}); err != nil {
			return err
		}
		// Lock all commissions for this pair (including offset-settled clawed_back rows)
		// in ascending id order BEFORE locking site wallets or commission offsets so
		// lifetime net-commission cap preserves cross-invitee debt repayment tracked in
		// offset_applied_usd and never erases refund clawback liability.
		var historyErr error
		lockedPriorComms, historyErr = referralRefundHistoryTx(model.AdtyLockForUpdate(tx), siteID, invite.InviterId, inviteeID)
		if historyErr != nil {
			return historyErr
		}
		legacy := lockedPriorComms[:0]
		for _, commission := range lockedPriorComms {
			if commission.SourceType != fundedSiteInviteSource {
				legacy = append(legacy, commission)
			} else if batch.byTrade == nil {
				return errReferralRefundNeedsReview
			}
		}
		lockedPriorComms = legacy
		remainingCap = referralRefundCap(lockedPriorComms, siteID)
		if !remainingCap.IsPositive() {
			return nil
		}
	} else if !rate.IsPositive() {
		return nil
	}
	batchHash := adtyHourlyInt64BatchHash(batch.ids)
	if len(batchHash) > 16 {
		batchHash = batchHash[:16]
	}
	tradeNo := adtySiteInviteConsumeTradeNo(hourSlot, siteID, inviteeID, batchHash)
	var existingCount int64
	if err := tx.Model(&model.ReferralCommission{}).
		Where("program_kind = ? AND source_trade_no = ?", model.ReferralProgramSiteInvite, tradeNo).
		Count(&existingCount).Error; err != nil {
		return err
	}
	batch.tradeNo = tradeNo
	if existingCount > 0 {
		batch.existing = true
		return nil
	}
	// Pre-lock site wallets (earnings -> margin) AFTER ReferralCommission(id ASC)
	// and BEFORE AdtyCommissionOffset so canonical Lock Order #3 holds.
	if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
		return err
	}
	if isNegative {
		prior, err := getAdtyCommissionOffsetTotalNegativeTx(tx, model.AdtyCommissionOffsetScopeSiteInvite, fmt.Sprintf("sinv:%d:%d:%d", siteID, invite.InviterId, inviteeID))
		if err != nil {
			return err
		}
		remainingCap = remainingCap.Sub(prior)
		if batch.byTrade == nil {
			if !remainingCap.IsPositive() {
				return nil
			}
			rate, err = unlinkedReferralRefundRate(lockedPriorComms, decimal.Zero, batch.ids)
			if err != nil {
				return err
			}
		}
	}
	// GAP-P1-10: Cumulative-base exact rounding (scale=8) within the same
	// (site, hour_slot, inviter, invitee, rate) group so split batches match
	// a single combined batch with zero rounding drift.
	var rawComm decimal.Decimal
	var refundTargets map[int64]decimal.Decimal
	if batch.byTrade != nil {
		rawComm, refundTargets, err = batch.reversePostedCommissionsWithTargetsTx(tx, lockedPriorComms, remainingCap)
		if err != nil {
			return err
		}
	} else {
		var priorRows []decimal.Decimal
		if err := tx.Model(&model.ReferralCommission{}).
			Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ? AND invitee_user_id = ? AND rate = ? AND hour_slot = ? AND (status NOT IN ? OR offset_applied_usd > 0)",
				model.ReferralProgramSiteInvite, siteID, invite.InviterId, inviteeID, rate, hourSlot,
				[]string{model.AdtySiteCommissionClawedBack, model.ReferralCommissionStatusVoid}).
			Pluck("base_amount", &priorRows).Error; err != nil {
			return err
		}
		priorBase := decimal.Zero
		for _, b := range priorRows {
			priorBase = priorBase.Add(b)
		}
		rawComm = batch.commission(priorBase, rate, 8)
	}
	if rawComm.IsNegative() {
		if !remainingCap.IsPositive() {
			rawComm = decimal.Zero
		} else if rawComm.Abs().GreaterThan(remainingCap) {
			rawComm = remainingCap.Neg().Round(8)
		}
		if rawComm.IsNegative() {
			if err := checkTeamRefundOriginsTx(tx, siteID, invite.InviterId, inviteeID, batch); err != nil {
				return err
			}
			remainingAbs, mc, clawErr := clawBackUnreleasedSiteInviteCommissionsTx(
				tx,
				site,
				lockedPriorComms,
				rawComm.Abs().Round(8),
				now,
				hourSlot+":"+batchHash,
				refundTargets,
			)
			if clawErr != nil {
				return clawErr
			}
			if mc {
				*marginChanged = true
			}
			if remainingAbs.IsPositive() {
				if _, _, offErr := applySiteInviteCrossBucketOffsetTx(
					tx,
					siteID,
					invite.InviterId,
					inviteeID,
					remainingAbs.Neg(),
				); offErr != nil {
					return offErr
				}
			}
		}
		return nil
	}
	effective := rawComm.Round(8)
	if !effective.IsPositive() && !batch.base.IsPositive() {
		return nil
	}
	// ModeF-R6-P0-01: Never prematurely consume cross-bucket PendingNegativeUSD before
	// wallet coverage and observation maturity. When observation_days == 0 and the site
	// covers the commission, markSiteCommissionCovered immediately invokes
	// releaseMaturedSiteInviteCoveredRowTx in the same transaction.
	observationDays := effectiveSiteInviteObservationDays(site.MarketingPolicy)
	status := model.AdtySiteCommissionPendingCoverage
	if effective.IsZero() {
		status = model.AdtySiteCommissionAvailable
	} else if affFound && !aff.SettlementEnabled {
		status = model.AdtySiteCommissionRiskHeld
	}
	raw := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId:             siteID,
		InviterId:          invite.InviterId,
		InviteeId:          inviteeID,
		TradeNo:            tradeNo,
		FaceUSD:            batch.base.Round(8),
		Rate:               rate,
		AmountUSD:          effective,
		Status:             status,
		PendingCoverageCap: site.MarketingPolicy.PendingCoverageCap,
		ObservationDays:    observationDays,
		CreatedAt:          now,
	})
	raw.HourSlot = hourSlot
	raw.RefundableCommissionUSD = &rawComm
	raw.SettlementBaseAmount = batch.base.Round(8)
	if err := tx.Create(&raw).Error; err != nil {
		return err
	}
	if effective.IsZero() {
		return nil
	}
	if status == model.AdtySiteCommissionPendingCoverage {
		mc, coverErr := coverAdtySiteInviteCommissionTx(tx, int64(raw.Id), time.Unix(now, 0), false)
		if mc {
			*marginChanged = true
		}
		if coverErr != nil {
			return coverErr
		}
	}
	*didSettle = true
	return nil
}

func compactSiteInviteHoldIdemBase(prefix, token string) string {
	base := prefix + ":" + token
	if len(base) <= 64 {
		return base
	}
	sum := sha256.Sum256([]byte(base))
	return prefix + ":" + hex.EncodeToString(sum[:])[:32]
}

// clawBackUnreleasedSiteInviteCommissionsTx claws back negative refund amounts against
// the pair's unreleased commissions (covered / pending_coverage / risk_held),
// targeting refunded original rows first and then falling back to newest-first (id DESC)
// order using rows already locked in id ASC order, releasing owner wallet holds
// immediately and returning any unabsorbed remainder for adty_commission_offsets.
func clawBackUnreleasedSiteInviteCommissionsTx(
	tx *gorm.DB,
	site *model.AdtySite,
	lockedPriorComms []model.ReferralCommission,
	targetAbs decimal.Decimal,
	now int64,
	idemToken string,
	preferredTargets ...map[int64]decimal.Decimal,
) (remainingAbs decimal.Decimal, marginChanged bool, err error) {
	remainingAbs = targetAbs.Round(8)
	if !remainingAbs.IsPositive() || len(lockedPriorComms) == 0 {
		return remainingAbs, false, nil
	}
	idemBase := compactSiteInviteHoldIdemBase("ref", idemToken)
	clawRow := func(idx int, limit decimal.Decimal) error {
		raw := &lockedPriorComms[idx]
		if !remainingAbs.IsPositive() || !limit.IsPositive() {
			return nil
		}
		if raw.Status != model.AdtySiteCommissionCovered &&
			raw.Status != model.AdtySiteCommissionPendingCoverage &&
			raw.Status != model.AdtySiteCommissionRiskHeld {
			return nil
		}
		inv := raw.ToAdtySiteInviteCommission()
		net := inv.AmountUSD.Sub(inv.ClawedUSD).Round(8)
		if !net.IsPositive() {
			return nil
		}
		capLimit := decimal.Min(remainingAbs, limit).Round(8)
		switch inv.Status {
		case model.AdtySiteCommissionCovered:
			totalHold := inv.EarningsHoldUSD.Add(inv.MarginHoldUSD).Round(8)
			freeHold := siteInviteCommissionFree(&inv).Round(8)
			maxTake := net
			if totalHold.IsPositive() && freeHold.LessThan(maxTake) {
				maxTake = freeHold
			}
			take := decimal.Min(capLimit, maxTake).Round(8)
			if !take.IsPositive() {
				return nil
			}
			beforeMarginHold := inv.MarginHoldUSD
			releaseHold := decimal.Min(take, freeHold).Round(8)
			if totalHold.IsPositive() && releaseHold.IsPositive() {
				if err := consumeSiteCommissionHoldTx(tx, &inv, releaseHold, true, idemBase); err != nil {
					return err
				}
				if inv.MarginHoldUSD.LessThan(beforeMarginHold) {
					marginChanged = true
				}
			}
			newClawed := inv.ClawedUSD.Add(take).Round(8)
			newCovered := inv.CoveredUSD.Sub(take).Round(8)
			if newCovered.IsNegative() {
				newCovered = decimal.Zero
			}
			updates := map[string]any{
				"clawed_usd":        newClawed,
				"covered_usd":       newCovered,
				"earnings_hold_usd": inv.EarningsHoldUSD,
				"margin_hold_usd":   inv.MarginHoldUSD,
			}
			if !inv.AmountUSD.Sub(newClawed).IsPositive() {
				updates["status"] = model.AdtySiteCommissionClawedBack
				raw.Status = model.AdtySiteCommissionClawedBack
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", inv.Id).Updates(updates).Error; err != nil {
				return err
			}
			raw.ClawedUSD = newClawed
			raw.CoveredUSD = newCovered
			raw.EarningsHoldUSD = inv.EarningsHoldUSD
			raw.MarginHoldUSD = inv.MarginHoldUSD
			remainingAbs = remainingAbs.Sub(take).Round(8)

		case model.AdtySiteCommissionPendingCoverage:
			take := decimal.Min(capLimit, net).Round(8)
			if !take.IsPositive() {
				return nil
			}
			newClawed := inv.ClawedUSD.Add(take).Round(8)
			newTarget := inv.AmountUSD.Sub(newClawed).Add(inv.RecoveredUSD).Round(8)
			if newTarget.IsNegative() {
				newTarget = decimal.Zero
			}
			newCovered := inv.CoveredUSD.Round(8)
			if newCovered.GreaterThan(newTarget) {
				excess := newCovered.Sub(newTarget).Round(8)
				freeHold := siteInviteCommissionFree(&inv).Round(8)
				releaseHold := decimal.Min(excess, freeHold).Round(8)
				beforeMarginHold := inv.MarginHoldUSD
				if releaseHold.IsPositive() {
					if err := consumeSiteCommissionHoldTx(tx, &inv, releaseHold, true, idemBase); err != nil {
						return err
					}
					if inv.MarginHoldUSD.LessThan(beforeMarginHold) {
						marginChanged = true
					}
				}
				newCovered = newTarget
			}
			inv.ClawedUSD = newClawed
			inv.CoveredUSD = newCovered
			updates := map[string]any{
				"clawed_usd":        newClawed,
				"covered_usd":       newCovered,
				"earnings_hold_usd": inv.EarningsHoldUSD,
				"margin_hold_usd":   inv.MarginHoldUSD,
			}
			if !inv.AmountUSD.Sub(newClawed).IsPositive() {
				updates["status"] = model.AdtySiteCommissionClawedBack
				raw.Status = model.AdtySiteCommissionClawedBack
				if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", inv.Id).Updates(updates).Error; err != nil {
					return err
				}
				if err := resolveClosedSiteCommissionShortfallAnomalyTx(tx, inv.SiteId, inv.Id, 0, "Commission net amount zeroed by refund"); err != nil {
					return err
				}
			} else {
				if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", inv.Id).Updates(updates).Error; err != nil {
					return err
				}
				if newTarget.IsPositive() && !newCovered.LessThan(newTarget) {
					days := inv.ObservationDays
					if days < 0 && site != nil {
						days = effectiveSiteInviteObservationDays(site.MarketingPolicy)
					}
					mc, coverErr := markSiteCommissionCovered(tx, &inv, time.Unix(now, 0), days)
					if mc {
						marginChanged = true
					}
					if coverErr != nil {
						return coverErr
					}
					raw.Status = inv.Status
					if site != nil && site.Status == model.AdtySiteStatusClosed {
						if err := resolveClosedSiteCommissionShortfallAnomalyTx(tx, inv.SiteId, inv.Id, 0, "Commission covered after refund adjustment"); err != nil {
							return err
						}
					}
				}
			}
			raw.ClawedUSD = newClawed
			raw.CoveredUSD = newCovered
			raw.EarningsHoldUSD = inv.EarningsHoldUSD
			raw.MarginHoldUSD = inv.MarginHoldUSD
			remainingAbs = remainingAbs.Sub(take).Round(8)

		case model.AdtySiteCommissionRiskHeld:
			take := decimal.Min(capLimit, net).Round(8)
			if !take.IsPositive() {
				return nil
			}
			releaseHold := decimal.Min(take, siteInviteCommissionFree(&inv))
			if releaseHold.IsPositive() {
				beforeMargin := inv.MarginHoldUSD
				if err := preLockAdtySiteWalletsTx(tx, inv.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
					return err
				}
				if err := consumeSiteCommissionHoldTx(tx, &inv, releaseHold, true, idemBase); err != nil {
					return err
				}
				marginChanged = marginChanged || inv.MarginHoldUSD.LessThan(beforeMargin)
			}
			newClawed := inv.ClawedUSD.Add(take).Round(8)
			newCovered := decimal.Max(decimal.Zero, inv.CoveredUSD.Sub(releaseHold))
			updates := map[string]any{
				"clawed_usd":        newClawed,
				"covered_usd":       newCovered,
				"earnings_hold_usd": inv.EarningsHoldUSD,
				"margin_hold_usd":   inv.MarginHoldUSD,
			}
			if !inv.AmountUSD.Sub(newClawed).IsPositive() {
				updates["status"] = model.AdtySiteCommissionClawedBack
				raw.Status = model.AdtySiteCommissionClawedBack
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", inv.Id).Updates(updates).Error; err != nil {
				return err
			}
			raw.ClawedUSD = newClawed
			raw.CoveredUSD = newCovered
			raw.EarningsHoldUSD = inv.EarningsHoldUSD
			raw.MarginHoldUSD = inv.MarginHoldUSD
			remainingAbs = remainingAbs.Sub(take).Round(8)
		}
		return nil
	}
	if len(preferredTargets) > 0 && len(preferredTargets[0]) > 0 {
		preferred := preferredTargets[0]
		for i := range lockedPriorComms {
			if !remainingAbs.IsPositive() {
				break
			}
			want := preferred[int64(lockedPriorComms[i].Id)]
			if !want.IsPositive() {
				continue
			}
			if err := clawRow(i, want); err != nil {
				return decimal.Zero, marginChanged, err
			}
		}
	}
	for i := len(lockedPriorComms) - 1; i >= 0 && remainingAbs.IsPositive(); i-- {
		if err := clawRow(i, remainingAbs); err != nil {
			return decimal.Zero, marginChanged, err
		}
	}
	return remainingAbs, marginChanged, nil
}

func lockSiteReferralAffiliateForRiskCheckTx(tx *gorm.DB, siteID, userID int) (model.AdtySiteReferralAffiliate, bool, bool, error) {
	if tx == nil || siteID <= 0 || userID <= 0 {
		return model.AdtySiteReferralAffiliate{}, false, false, nil
	}
	hasAffTable, err := model.AdtyTableExists(tx, &model.ReferralAffiliate{})
	if err != nil {
		return model.AdtySiteReferralAffiliate{}, false, false, err
	}
	if !hasAffTable {
		return model.AdtySiteReferralAffiliate{}, false, false, nil
	}
	var raw model.ReferralAffiliate
	res := model.AdtyLockForUpdate(tx).Where("site_id = ? AND user_id = ?", siteID, userID).Limit(1).Find(&raw)
	if res.Error != nil {
		return model.AdtySiteReferralAffiliate{}, false, true, res.Error
	}
	if res.RowsAffected == 0 {
		return model.AdtySiteReferralAffiliate{}, false, true, nil
	}
	return raw.ToAdtySiteReferralAffiliate(), true, true, nil
}

// isSiteInviteCoveredCommissionSystemRiskTx reports whether a covered site_invite
// commission carries a system-level binding risk_flag rather than an owner-toggled
// affiliate disabled/settlement_enabled state. Owner-side voiding of covered rows
// must NEVER unlock via aff.Status == disabled or !aff.SettlementEnabled.
func isSiteInviteCoveredCommissionSystemRiskTx(
	tx *gorm.DB,
	siteID int,
	row *model.AdtySiteInviteCommission,
	hasAffTable bool,
) (bool, error) {
	if row != nil && row.InviteeId > 0 {
		hasBindTable, err := model.AdtyTableExists(tx, &model.ReferralBinding{})
		if err != nil {
			return false, err
		}
		if hasBindTable {
			var binding model.ReferralBinding
			res := tx.Select("risk_flag").
				Where("site_id = ? AND inviter_user_id = ? AND invitee_user_id = ?", siteID, row.InviterId, row.InviteeId).
				Limit(1).Find(&binding)
			if res.Error != nil {
				return false, res.Error
			}
			if res.RowsAffected > 0 && strings.TrimSpace(binding.RiskFlag) != "" {
				return true, nil
			}
		}
	}
	// Only minimal unit-test schemas that omit referral_affiliates entirely and
	// construct un-timed covered rows (observation_days=0, available_at=0) fall
	// back here; production PostgreSQL always has referral_affiliates.
	if !hasAffTable && row != nil && row.ObservationDays <= 0 && row.AvailableAt <= 0 {
		return true, nil
	}
	return false, nil
}

func applySiteInviteCrossBucketOffsetFlexibleTx(tx *gorm.DB, siteID, inviterID, inviteeID int, rawDelta decimal.Decimal) (effective, offsetApplied decimal.Decimal, err error) {
	if inviteeID > 0 {
		return applySiteInviteCrossBucketOffsetTx(tx, siteID, inviterID, inviteeID, rawDelta)
	}
	return applyCrossBucketPrefixOffsetTx(
		tx,
		model.AdtyCommissionOffsetScopeSiteInvite,
		fmt.Sprintf("sinv:%d:%d:0", siteID, inviterID),
		fmt.Sprintf("sinv:%d:%d:%%", siteID, inviterID),
		rawDelta,
	)
}

// releaseMaturedSiteInviteCoveredRowTx promotes one matured covered site_invite row
// to available after first netting any outstanding sinv:<site>:<inviter>:% negative
// offsets (releasing the offset portion of owner wallet holds back immediately).
// Caller MUST already hold locks in canonical order:
// AdtySite -> ReferralAffiliate -> ReferralCommission(id ASC) [-> AdtySiteWallet(earnings->margin)].
func releaseMaturedSiteInviteCoveredRowTx(
	tx *gorm.DB,
	siteID int,
	raw *model.ReferralCommission,
	nowUnix int64,
	idemTag string,
) (finalStatus string, offsetApplied decimal.Decimal, marginChanged bool, err error) {
	cutoff := adtySettlementHourStart(time.Unix(nowUnix, 0), model.AdtyBusinessLocation(tx)).Unix()
	pending, err := referralInviteeHasUnsettledRefundTx(tx, raw.SiteId, raw.InviteeUserId, cutoff)
	if err != nil {
		return "", decimal.Zero, false, err
	}
	if pending {
		return raw.Status, decimal.Zero, false, nil
	}
	if err := checkReferralCommissionFundWriteTx(tx, raw); err != nil {
		return "", decimal.Zero, false, err
	}
	inv := raw.ToAdtySiteInviteCommission()
	finalStatus = model.AdtySiteCommissionAvailable
	net := inv.AmountUSD.Sub(inv.ClawedUSD).Round(8)
	if !net.IsPositive() {
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", inv.Id).Update("status", model.AdtySiteCommissionClawedBack).Error; err != nil {
			return "", decimal.Zero, false, err
		}
		return model.AdtySiteCommissionClawedBack, decimal.Zero, false, nil
	}
	hasOffsetTable, tblErr := model.AdtyTableExists(tx, &model.AdtyCommissionOffset{})
	if tblErr != nil {
		return "", decimal.Zero, false, tblErr
	}
	if hasOffsetTable && siteID > 0 && inv.InviterId > 0 {
		totalHold := inv.EarningsHoldUSD.Add(inv.MarginHoldUSD).Round(8)
		freeHold := siteInviteCommissionFree(&inv).Round(8)
		offsetCap := net
		if totalHold.IsPositive() && freeHold.LessThan(offsetCap) {
			offsetCap = freeHold
		}
		if offsetCap.IsPositive() {
			var eff decimal.Decimal
			eff, offsetApplied, err = applySiteInviteCrossBucketOffsetFlexibleTx(tx, siteID, inv.InviterId, inv.InviteeId, offsetCap)
			if err != nil {
				return "", decimal.Zero, false, err
			}
			if offsetApplied.IsPositive() {
				beforeMarginHold := inv.MarginHoldUSD
				releaseHold := decimal.Min(offsetApplied, freeHold).Round(8)
				if totalHold.IsPositive() && releaseHold.IsPositive() {
					idemBase := compactSiteInviteHoldIdemBase("rel", fmt.Sprintf("%s:%d:%s", idemTag, inv.Id, inv.ClawedUSD.StringFixed(4)))
					if err := consumeSiteCommissionHoldTx(tx, &inv, releaseHold, true, idemBase); err != nil {
						return "", decimal.Zero, false, err
					}
					if inv.MarginHoldUSD.LessThan(beforeMarginHold) {
						marginChanged = true
					}
				}
				newClawed := inv.ClawedUSD.Add(offsetApplied).Round(8)
				newCovered := inv.CoveredUSD.Sub(offsetApplied).Round(8)
				if newCovered.IsNegative() {
					newCovered = decimal.Zero
				}
				if !eff.IsPositive() || !inv.AmountUSD.Sub(newClawed).IsPositive() {
					finalStatus = model.AdtySiteCommissionClawedBack
				}
				updates := map[string]any{
					"status":             finalStatus,
					"clawed_usd":         newClawed,
					"offset_applied_usd": raw.OffsetAppliedUSD.Add(offsetApplied).Round(8),
					"covered_usd":        newCovered,
					"earnings_hold_usd":  inv.EarningsHoldUSD,
					"margin_hold_usd":    inv.MarginHoldUSD,
				}
				if finalStatus == model.AdtySiteCommissionAvailable && inv.AvailableAt <= 0 {
					updates["available_at"] = nowUnix
				}
				if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", inv.Id).Updates(updates).Error; err != nil {
					return "", decimal.Zero, marginChanged, err
				}
				return finalStatus, offsetApplied, marginChanged, nil
			}
		}
	}
	updates := map[string]any{
		"status": finalStatus,
	}
	if inv.AvailableAt <= 0 {
		updates["available_at"] = nowUnix
	}
	if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", inv.Id).Updates(updates).Error; err != nil {
		return "", decimal.Zero, false, err
	}
	return finalStatus, decimal.Zero, false, nil
}

// ReleaseSiteInviteRiskHeldCommission transitions one risk-held subsite invite commission
// to pending_coverage while preserving its original observation_days and target maturity,
// immediately attempts wallet coverage, or releases an already-matured covered row.
func ReleaseSiteInviteRiskHeldCommission(siteID, ownerID int, commissionID int64, reason, ip, ua string) error {
	if siteID <= 0 || ownerID <= 0 || commissionID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	marginChanged := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		marginChanged = false
		// Canonical lock order: AdtySite -> ReferralAffiliate -> ReferralCommission -> AdtySiteWallet -> AdtyCommissionOffset.
		site, err := verifyOwnerSiteActiveOrClosingTx(tx, siteID, ownerID)
		if err != nil {
			return err
		}
		var peek struct {
			AffiliateUserId int
		}
		if err := tx.Model(&model.ReferralCommission{}).
			Select("affiliate_user_id").
			Where("id = ? AND program_kind = ? AND site_id = ?", commissionID, model.ReferralProgramSiteInvite, site.Id).
			First(&peek).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Commission record not found")
			}
			return err
		}
		aff, affFound, hasAffTable, err := lockSiteReferralAffiliateForRiskCheckTx(tx, site.Id, peek.AffiliateUserId)
		if err != nil {
			return err
		}
		var rawRow model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND program_kind = ? AND site_id = ?", commissionID, model.ReferralProgramSiteInvite, site.Id).First(&rawRow).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Commission record not found")
			}
			return err
		}
		if rawRow.AffiliateUserId != peek.AffiliateUserId {
			return common.NewMessage("Commission state changed concurrently, please retry")
		}
		row := rawRow.ToAdtySiteInviteCommission()
		if row.Status != model.AdtySiteCommissionRiskHeld && row.Status != model.AdtySiteCommissionCovered {
			return common.NewMessage("Only risk-held or covered commissions can be released")
		}
		if err := checkReferralCommissionFundWriteTx(tx, &rawRow); err != nil {
			return err
		}
		now := time.Now()
		nowUnix := now.Unix()
		if row.Status == model.AdtySiteCommissionCovered {
			releaseThrough := nowUnix
			if row.ObservationDays > 0 || row.CoveredAt > 0 && row.AvailableAt > row.CoveredAt {
				releaseThrough, err = referralReleaseCutoffTx(tx, site.Id, row.InviteeId, now)
				if err != nil {
					return err
				}
			}
			if row.AvailableAt > releaseThrough {
				return common.NewMessage("Commissions in freeze period cannot be released early")
			}
			if row.AvailableAt <= 0 {
				riskEligible, riskErr := isSiteInviteCoveredCommissionSystemRiskTx(tx, site.Id, &row, hasAffTable)
				if riskErr != nil {
					return riskErr
				}
				if !riskEligible && !(affFound && !aff.SettlementEnabled) {
					return common.NewMessage("Only risk-held or matured covered commissions can be released")
				}
			}
			hasOffsetTable, tblErr := model.AdtyTableExists(tx, &model.AdtyCommissionOffset{})
			if tblErr != nil {
				return tblErr
			}
			if hasOffsetTable {
				if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
					return err
				}
			}
			finalStatus, offsetApplied, mc, relErr := releaseMaturedSiteInviteCoveredRowTx(
				tx, site.Id, &rawRow, nowUnix, fmt.Sprintf("owner-rel-%d", nowUnix),
			)
			if relErr != nil {
				return relErr
			}
			if mc {
				marginChanged = true
			}
			return recordSiteReferralAuditTx(
				tx, site.Id, "commission_risk_release", row.InviterId, ownerID, reason, ip, ua,
				map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionCovered, "amount_usd": row.AmountUSD.String()},
				map[string]any{"commission_id": row.Id, "status": finalStatus, "amount_usd": row.AmountUSD.String(), "offset_applied": offsetApplied.String()},
			)
		}
		// Pre-lock site wallets (earnings -> margin) BEFORE AdtyCommissionOffset to match canonical Lock Order #3/#8.
		if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
			return err
		}
		rowNet := row.AmountUSD.Sub(row.ClawedUSD).Round(8)
		if !rowNet.IsPositive() {
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
				"status":     model.AdtySiteCommissionClawedBack,
				"clawed_usd": row.AmountUSD,
			}).Error; err != nil {
				return err
			}
			return recordSiteReferralAuditTx(
				tx, site.Id, "commission_risk_release", row.InviterId, ownerID, reason, ip, ua,
				map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionRiskHeld, "amount_usd": row.AmountUSD.String()},
				map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionClawedBack, "effective_usd": "0", "offset_applied": "0"},
			)
		}
		// P2-04 / ModeF-R6-P0-01: Preserve the row's original observation_days and never
		// prematurely burn PendingNegativeUSD before coverage & maturity.
		updates := map[string]any{
			"status": model.AdtySiteCommissionPendingCoverage,
		}
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(updates).Error; err != nil {
			return err
		}
		if mc, err := coverAdtySiteInviteCommissionTx(tx, row.Id, now, true); err != nil {
			return err
		} else if mc {
			marginChanged = true
		}
		var afterRaw model.ReferralCommission
		if err := tx.First(&afterRaw, row.Id).Error; err != nil {
			return err
		}
		after := afterRaw.ToAdtySiteInviteCommission()
		releaseThrough := nowUnix
		if after.ObservationDays > 0 || (after.CoveredAt > 0 && after.AvailableAt > after.CoveredAt) {
			var cutErr error
			releaseThrough, cutErr = referralReleaseCutoffTx(tx, site.Id, after.InviteeId, now)
			if cutErr != nil {
				return cutErr
			}
		}
		if after.Status == model.AdtySiteCommissionCovered && after.AvailableAt <= releaseThrough {
			finalStatus, _, mc, relErr := releaseMaturedSiteInviteCoveredRowTx(
				tx, site.Id, &afterRaw, nowUnix, fmt.Sprintf("owner-rel-%d", nowUnix),
			)
			if relErr != nil {
				return relErr
			}
			if mc {
				marginChanged = true
			}
			after.Status = finalStatus
			if err := tx.First(&afterRaw, row.Id).Error; err != nil {
				return err
			}
		}
		offsetApplied := afterRaw.OffsetAppliedUSD.Sub(rawRow.OffsetAppliedUSD).Round(8)
		if offsetApplied.IsNegative() {
			offsetApplied = decimal.Zero
		}
		effective := rowNet.Sub(offsetApplied).Round(8)
		if effective.IsNegative() {
			effective = decimal.Zero
		}
		return recordSiteReferralAuditTx(
			tx, site.Id, "commission_risk_release", row.InviterId, ownerID, reason, ip, ua,
			map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionRiskHeld, "amount_usd": row.AmountUSD.String()},
			map[string]any{"commission_id": row.Id, "status": after.Status, "amount_usd": effective.String(), "offset_applied": offsetApplied.String()},
		)
	})
	if err != nil {
		return err
	}
	if marginChanged {
		refreshAdtySiteAutoTierAfterMarginChange(siteID, "site invite risk release offset")
	}
	return nil
}

// VoidSiteInviteRiskHeldCommission permanently voids one risk-held subsite invite commission,
// or a covered commission whose binding carries a system-level risk_flag.
// Owner-toggled affiliate disable/freeze_settlement flags NEVER permit voiding normal covered rows.
func VoidSiteInviteRiskHeldCommission(siteID, ownerID int, commissionID int64, reason, ip, ua string) error {
	if siteID <= 0 || ownerID <= 0 || commissionID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	marginChanged := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		marginChanged = false
		// Canonical lock order: AdtySite -> ReferralAffiliate -> ReferralCommission -> AdtySiteWallet.
		site, err := verifyOwnerSiteActiveOrClosingTx(tx, siteID, ownerID)
		if err != nil {
			return err
		}
		var peek struct {
			AffiliateUserId int
		}
		if err := tx.Model(&model.ReferralCommission{}).
			Select("affiliate_user_id").
			Where("id = ? AND program_kind = ? AND site_id = ?", commissionID, model.ReferralProgramSiteInvite, site.Id).
			First(&peek).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Commission record not found")
			}
			return err
		}
		_, _, hasAffTable, err := lockSiteReferralAffiliateForRiskCheckTx(tx, site.Id, peek.AffiliateUserId)
		if err != nil {
			return err
		}
		var rawRow model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND program_kind = ? AND site_id = ?", commissionID, model.ReferralProgramSiteInvite, site.Id).First(&rawRow).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Commission record not found")
			}
			return err
		}
		if rawRow.AffiliateUserId != peek.AffiliateUserId {
			return common.NewMessage("Commission state changed concurrently, please retry")
		}
		row := rawRow.ToAdtySiteInviteCommission()
		if row.Status != model.AdtySiteCommissionRiskHeld && row.Status != model.AdtySiteCommissionCovered {
			return common.NewMessage("Only risk-held or covered commissions can be voided")
		}
		beforeStatus := row.Status
		if row.Status == model.AdtySiteCommissionCovered {
			riskEligible, riskErr := isSiteInviteCoveredCommissionSystemRiskTx(tx, site.Id, &row, hasAffTable)
			if riskErr != nil {
				return riskErr
			}
			if !riskEligible {
				return common.NewMessage("Normal commissions in freeze period cannot be voided by site owner")
			}
		}
		if err := checkReferralCommissionFundWriteTx(tx, &rawRow); err != nil {
			return err
		}
		restoredOffset := decimal.Zero
		if row.Status == model.AdtySiteCommissionCovered || row.EarningsHoldUSD.Add(row.MarginHoldUSD).IsPositive() {
			if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
				return err
			}
			beforeMarginHold := row.MarginHoldUSD
			holdTotal := row.EarningsHoldUSD.Add(row.MarginHoldUSD).Round(8)
			if holdTotal.IsPositive() {
				if err := consumeSiteCommissionHoldTx(tx, &row, holdTotal, true, fmt.Sprintf("owner-risk-void:%d", row.Id)); err != nil {
					return err
				}
				if row.MarginHoldUSD.LessThan(beforeMarginHold) {
					marginChanged = true
				}
			}
			if rawRow.OffsetAppliedUSD.IsPositive() {
				if err := restoreSiteInvitePendingNegativeTx(tx, site.Id, row.InviterId, rawRow.OffsetAppliedUSD); err != nil {
					return err
				}
				restoredOffset = rawRow.OffsetAppliedUSD.Round(8)
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
				"status":             model.AdtySiteCommissionClawedBack,
				"clawed_usd":         row.AmountUSD,
				"offset_applied_usd": decimal.Zero,
				"covered_usd":        decimal.Zero,
				"earnings_hold_usd":  decimal.Zero,
				"margin_hold_usd":    decimal.Zero,
			}).Error; err != nil {
				return err
			}
		} else {
			if rawRow.OffsetAppliedUSD.IsPositive() {
				if err := restoreSiteInvitePendingNegativeTx(tx, site.Id, row.InviterId, rawRow.OffsetAppliedUSD); err != nil {
					return err
				}
				restoredOffset = rawRow.OffsetAppliedUSD.Round(8)
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
				"status":             model.AdtySiteCommissionClawedBack,
				"clawed_usd":         row.AmountUSD,
				"offset_applied_usd": decimal.Zero,
			}).Error; err != nil {
				return err
			}
		}
		newlyVoided := decimal.Max(decimal.Zero, row.AmountUSD.Sub(row.ClawedUSD)).Round(8)
		nextRefundable := decimal.Zero
		if rawRow.RefundableCommissionUSD != nil {
			nextRefundable = decimal.Max(decimal.Zero, rawRow.RefundableCommissionUSD.Sub(newlyVoided).Sub(restoredOffset)).Round(8)
		}
		if err := tx.Model(&rawRow).Update("refundable_commission_usd", nextRefundable).Error; err != nil {
			return err
		}
		return recordSiteReferralAuditTx(
			tx, site.Id, "commission_risk_void", row.InviterId, ownerID, reason, ip, ua,
			map[string]any{"commission_id": row.Id, "status": beforeStatus, "amount_usd": row.AmountUSD.String()},
			map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionClawedBack, "clawed_usd": row.AmountUSD.String()},
		)
	})
	if err != nil {
		return err
	}
	if marginChanged {
		refreshAdtySiteAutoTierAfterMarginChange(siteID, "site invite risk void")
	}
	return nil
}

// ReleaseClosedSiteInviteCommissionForActor allows platform admins to release a
// risk_held commission or retry full-unoccupied-margin coverage for a pending_coverage
// commission on an already-closed subsite so archived margin refund and deletion never deadlock (R7-P1-02).
func ReleaseClosedSiteInviteCommissionForActor(commissionID int64, adminID, actorRole int, denyAdminTarget bool, reason, ip, ua string) error {
	if commissionID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var peek model.ReferralCommission
		if err := tx.Select("id", "site_id", "affiliate_user_id", "program_kind").
			Where("id = ? AND program_kind = ?", commissionID, model.ReferralProgramSiteInvite).
			First(&peek).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Commission record not found")
			}
			return err
		}
		// Canonical lock order: AdtySite -> User -> ReferralCommission -> AdtySiteWallet(earnings->margin) -> AdtyCommissionOffset.
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).First(&site, peek.SiteId).Error; err != nil {
			return err
		}
		if site.Status != model.AdtySiteStatusClosed {
			return common.NewMessage("Only closed site invite commissions can be managed by platform admins")
		}
		if err := CheckReferralAdminTargetUserTx(tx, peek.AffiliateUserId, adminID, actorRole, denyAdminTarget); err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) || actorRole != common.RoleRootUser || denyAdminTarget {
				return err
			}
		}
		var rawRow model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND program_kind = ? AND site_id = ?", commissionID, model.ReferralProgramSiteInvite, site.Id).First(&rawRow).Error; err != nil {
			return err
		}
		row := rawRow.ToAdtySiteInviteCommission()
		if row.Status != model.AdtySiteCommissionRiskHeld && row.Status != model.AdtySiteCommissionPendingCoverage && row.Status != model.AdtySiteCommissionCovered {
			return common.NewMessage("Only risk-held, pending-coverage, or covered commissions can be released")
		}
		if err := checkReferralCommissionFundWriteTx(tx, &rawRow); err != nil {
			return err
		}
		if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
			return err
		}
		beforeStatus := row.Status
		rowNet := row.AmountUSD.Sub(row.ClawedUSD).Round(8)
		if rowNet.IsNegative() {
			rowNet = decimal.Zero
		}
		if row.Status == model.AdtySiteCommissionRiskHeld {
			if !rowNet.IsPositive() {
				if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
					"status":           model.AdtySiteCommissionClawedBack,
					"clawed_usd":       row.AmountUSD,
					"observation_days": int64(0),
				}).Error; err != nil {
					return err
				}
				if err := resolveClosedSiteCommissionShortfallAnomalyTx(tx, site.Id, row.Id, adminID, reason); err != nil {
					return err
				}
				var auditErr error
				auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, adminID, site.Id, "site_invite_commission", strconv.FormatInt(row.Id, 10),
					"adty.site_invite_commission.closed_release", strings.TrimSpace(reason), "", ip,
					map[string]any{"commission_id": row.Id, "status": beforeStatus, "amount_usd": row.AmountUSD.String()},
					map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionClawedBack, "effective_usd": "0", "offset_applied": "0"},
					model.AuditResultSuccess)
				if auditErr != nil {
					return auditErr
				}
				if err := recordSiteReferralAuditTx(tx, site.Id, "commission_closed_release", row.InviterId, adminID, reason, ip, ua,
					map[string]any{"commission_id": row.Id, "status": beforeStatus},
					map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionClawedBack, "offset_applied": "0"}); err != nil {
					return err
				}
				return recordReferralAuditTx(tx, "site_invite_commission_release", row.InviterId, 0, adminID, reason, ip, ua,
					map[string]any{"commission_id": row.Id, "site_id": site.Id, "status": beforeStatus},
					map[string]any{"commission_id": row.Id, "site_id": site.Id, "status": model.AdtySiteCommissionClawedBack})
			}
			updates := map[string]any{
				"status": model.AdtySiteCommissionPendingCoverage,
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(updates).Error; err != nil {
				return err
			}
		}
		now := time.Now()
		nowUnix := now.Unix()
		if row.Status != model.AdtySiteCommissionCovered {
			if _, err := coverAdtySiteInviteCommissionTx(tx, row.Id, now, true); err != nil {
				return err
			}
		}
		var afterRaw model.ReferralCommission
		if err := tx.First(&afterRaw, row.Id).Error; err != nil {
			return err
		}
		after := afterRaw.ToAdtySiteInviteCommission()
		if after.Status == model.AdtySiteCommissionCovered {
			releaseThrough := nowUnix
			if after.ObservationDays > 0 || (after.CoveredAt > 0 && after.AvailableAt > after.CoveredAt) {
				var cutErr error
				releaseThrough, cutErr = referralReleaseCutoffTx(tx, site.Id, after.InviteeId, now)
				if cutErr != nil {
					return cutErr
				}
			}
			canRelease := (after.AvailableAt > 0 && after.AvailableAt <= releaseThrough) || (after.AvailableAt <= 0 && after.ObservationDays == 0)
			if canRelease {
				finalStatus, _, _, relErr := releaseMaturedSiteInviteCoveredRowTx(
					tx, site.Id, &afterRaw, nowUnix, fmt.Sprintf("closed-rel-%d", nowUnix),
				)
				if relErr != nil {
					return relErr
				}
				after.Status = finalStatus
				if err := tx.First(&afterRaw, row.Id).Error; err != nil {
					return err
				}
				after = afterRaw.ToAdtySiteInviteCommission()
			}
		}
		offsetApplied := afterRaw.OffsetAppliedUSD.Sub(rawRow.OffsetAppliedUSD).Round(8)
		if offsetApplied.IsNegative() {
			offsetApplied = decimal.Zero
		}
		effective := rowNet.Sub(offsetApplied).Round(8)
		if effective.IsNegative() {
			effective = decimal.Zero
		}
		if after.Status == model.AdtySiteCommissionAvailable || after.Status == model.AdtySiteCommissionClawedBack {
			if err := resolveClosedSiteCommissionShortfallAnomalyTx(tx, site.Id, row.Id, adminID, reason); err != nil {
				return err
			}
		}
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, adminID, site.Id, "site_invite_commission", strconv.FormatInt(row.Id, 10),
			"adty.site_invite_commission.closed_release", strings.TrimSpace(reason), "", ip,
			map[string]any{"commission_id": row.Id, "status": beforeStatus, "amount_usd": row.AmountUSD.String()},
			map[string]any{"commission_id": row.Id, "status": after.Status, "covered_usd": after.CoveredUSD.String(), "effective_usd": effective.String(), "offset_applied": offsetApplied.String()},
			model.AuditResultSuccess)
		if auditErr != nil {
			return auditErr
		}
		if err := recordSiteReferralAuditTx(tx, site.Id, "commission_closed_release", row.InviterId, adminID, reason, ip, ua,
			map[string]any{"commission_id": row.Id, "status": beforeStatus, "amount_usd": row.AmountUSD.String()},
			map[string]any{"commission_id": row.Id, "status": after.Status, "covered_usd": after.CoveredUSD.String(), "offset_applied": offsetApplied.String()}); err != nil {
			return err
		}
		return recordReferralAuditTx(tx, "site_invite_commission_release", row.InviterId, 0, adminID, reason, ip, ua,
			map[string]any{"commission_id": row.Id, "site_id": site.Id, "status": beforeStatus},
			map[string]any{"commission_id": row.Id, "site_id": site.Id, "status": after.Status, "covered_usd": after.CoveredUSD.String()})
	})
	if err != nil {
		return err
	}
	if auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
		if auditEvent.SiteId != nil && *auditEvent.SiteId > 0 {
			if netErr := settleClosedSitesPendingInviteOffsets(*auditEvent.SiteId, fmt.Sprintf("rel-%d-%d", commissionID, time.Now().UnixNano())); netErr != nil {
				common.SysError(common.LogText("closed site release invite offset net failed site=%d comm=%d: %s", *auditEvent.SiteId, commissionID, netErr.Error()))
			}
		}
	}
	return nil
}

// VoidClosedSiteInviteCommissionForActor voids a risk_held commission or writes off
// the unrecoverable uncovered shortfall of a pending_coverage commission on a closed
// subsite (promoting any already-covered portion to available), breaking post-close deadlocks (R7-P1-02).
func VoidClosedSiteInviteCommissionForActor(commissionID int64, adminID, actorRole int, denyAdminTarget bool, reason, ip, ua string) error {
	if commissionID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var peek model.ReferralCommission
		if err := tx.Select("id", "site_id", "affiliate_user_id", "program_kind").
			Where("id = ? AND program_kind = ?", commissionID, model.ReferralProgramSiteInvite).
			First(&peek).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Commission record not found")
			}
			return err
		}
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).First(&site, peek.SiteId).Error; err != nil {
			return err
		}
		if site.Status != model.AdtySiteStatusClosed {
			return common.NewMessage("Only closed site invite commissions can be managed by platform admins")
		}
		if err := CheckReferralAdminTargetUserTx(tx, peek.AffiliateUserId, adminID, actorRole, denyAdminTarget); err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) || actorRole != common.RoleRootUser || denyAdminTarget {
				return err
			}
		}
		var rawRow model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND program_kind = ? AND site_id = ?", commissionID, model.ReferralProgramSiteInvite, site.Id).First(&rawRow).Error; err != nil {
			return err
		}
		row := rawRow.ToAdtySiteInviteCommission()
		if row.Status != model.AdtySiteCommissionRiskHeld && row.Status != model.AdtySiteCommissionPendingCoverage && row.Status != model.AdtySiteCommissionCovered {
			return common.NewMessage("Only risk-held, pending-coverage, or covered commissions can be voided")
		}
		if err := checkReferralCommissionFundWriteTx(tx, &rawRow); err != nil {
			return err
		}
		beforeStatus := row.Status
		now := time.Now()
		finalStatus := model.AdtySiteCommissionClawedBack
		newClawed := row.AmountUSD
		restoredOffset := decimal.Zero
		if row.Status == model.AdtySiteCommissionRiskHeld && !row.EarningsHoldUSD.Add(row.MarginHoldUSD).IsPositive() {
			if rawRow.OffsetAppliedUSD.IsPositive() {
				if err := restoreSiteInvitePendingNegativeTx(tx, site.Id, row.InviterId, rawRow.OffsetAppliedUSD); err != nil {
					return err
				}
				restoredOffset = rawRow.OffsetAppliedUSD.Round(8)
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
				"status":             finalStatus,
				"clawed_usd":         newClawed,
				"offset_applied_usd": decimal.Zero,
			}).Error; err != nil {
				return err
			}
		} else if row.Status == model.AdtySiteCommissionCovered || row.Status == model.AdtySiteCommissionRiskHeld {
			// R9-P1-06: Closed-site covered commissions (e.g. affiliate settlement_enabled=false)
			// must be voidable by platform admins, releasing any held owner wallet funds back
			// so margin refunds and archived owner deletion are never permanently deadlocked.
			if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
				return err
			}
			holdTotal := row.EarningsHoldUSD.Add(row.MarginHoldUSD).Round(8)
			if holdTotal.IsPositive() {
				if err := consumeSiteCommissionHoldTx(tx, &row, holdTotal, true, fmt.Sprintf("closed-void:%d", row.Id)); err != nil {
					return err
				}
			}
			if rawRow.OffsetAppliedUSD.IsPositive() {
				if err := restoreSiteInvitePendingNegativeTx(tx, site.Id, row.InviterId, rawRow.OffsetAppliedUSD); err != nil {
					return err
				}
				restoredOffset = rawRow.OffsetAppliedUSD.Round(8)
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
				"status":             finalStatus,
				"clawed_usd":         newClawed,
				"offset_applied_usd": decimal.Zero,
				"covered_usd":        decimal.Zero,
				"earnings_hold_usd":  decimal.Zero,
				"margin_hold_usd":    decimal.Zero,
			}).Error; err != nil {
				return err
			}
			row.CoveredUSD = decimal.Zero
		} else {
			target := siteCommissionNetTargetUSD(&row)
			uncovered := target.Sub(row.CoveredUSD)
			if uncovered.IsNegative() {
				uncovered = decimal.Zero
			}
			newClawed = row.ClawedUSD.Add(uncovered).Round(8)
			if row.CoveredUSD.IsPositive() {
				finalStatus = model.AdtySiteCommissionCovered
				if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
					"status":       finalStatus,
					"clawed_usd":   newClawed,
					"covered_at":   now.Unix(),
					"available_at": now.Unix() + row.ObservationDays*86400,
				}).Error; err != nil {
					return err
				}
				var coveredRaw model.ReferralCommission
				if err := tx.First(&coveredRaw, row.Id).Error; err != nil {
					return err
				}
				if coveredRaw.AvailableAt <= now.Unix() {
					if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
						return err
					}
					var relErr error
					finalStatus, _, _, relErr = releaseMaturedSiteInviteCoveredRowTx(tx, site.Id, &coveredRaw, now.Unix(), fmt.Sprintf("closed-void-%d", now.Unix()))
					if relErr != nil {
						return relErr
					}
				}
			} else {
				if rawRow.OffsetAppliedUSD.IsPositive() {
					if err := restoreSiteInvitePendingNegativeTx(tx, site.Id, row.InviterId, rawRow.OffsetAppliedUSD); err != nil {
						return err
					}
					restoredOffset = rawRow.OffsetAppliedUSD.Round(8)
				}
				if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
					"status":             finalStatus,
					"clawed_usd":         newClawed,
					"offset_applied_usd": decimal.Zero,
				}).Error; err != nil {
					return err
				}
			}
		}
		// Reduce refundable allowance by both the newly voided hold and any unwound
		// debt offset restored to pending_negative_usd, while preserving genuine
		// prior cross-row clawback responsibility borne on behalf of a paid row.
		newlyVoided := decimal.Max(decimal.Zero, newClawed.Sub(row.ClawedUSD)).Round(8)
		remaining := row.AmountUSD.Sub(newClawed)
		if rawRow.RefundableCommissionUSD != nil {
			remaining = rawRow.RefundableCommissionUSD.Sub(newlyVoided).Sub(restoredOffset)
		}
		if err := tx.Model(&rawRow).Update("refundable_commission_usd", decimal.Max(decimal.Zero, remaining).Round(8)).Error; err != nil {
			return err
		}
		if err := resolveClosedSiteCommissionShortfallAnomalyTx(tx, site.Id, row.Id, adminID, reason); err != nil {
			return err
		}
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, adminID, site.Id, "site_invite_commission", strconv.FormatInt(row.Id, 10),
			"adty.site_invite_commission.closed_void", strings.TrimSpace(reason), "", ip,
			map[string]any{"commission_id": row.Id, "status": beforeStatus, "amount_usd": row.AmountUSD.String(), "covered_usd": row.CoveredUSD.String()},
			map[string]any{"commission_id": row.Id, "status": finalStatus, "clawed_usd": newClawed.String(), "covered_usd": row.CoveredUSD.String()},
			model.AuditResultSuccess)
		if auditErr != nil {
			return auditErr
		}
		if err := recordSiteReferralAuditTx(tx, site.Id, "commission_closed_void", row.InviterId, adminID, reason, ip, ua,
			map[string]any{"commission_id": row.Id, "status": beforeStatus, "amount_usd": row.AmountUSD.String()},
			map[string]any{"commission_id": row.Id, "status": finalStatus, "clawed_usd": newClawed.String()}); err != nil {
			return err
		}
		return recordReferralAuditTx(tx, "site_invite_commission_void", row.InviterId, 0, adminID, reason, ip, ua,
			map[string]any{"commission_id": row.Id, "site_id": site.Id, "status": beforeStatus},
			map[string]any{"commission_id": row.Id, "site_id": site.Id, "status": finalStatus, "clawed_usd": newClawed.String()})
	})
	if err != nil {
		return err
	}
	if auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
		if auditEvent.SiteId != nil && *auditEvent.SiteId > 0 {
			if netErr := settleClosedSitesPendingInviteOffsets(*auditEvent.SiteId, fmt.Sprintf("rel-%d-%d", commissionID, time.Now().UnixNano())); netErr != nil {
				common.SysError(common.LogText("closed site release invite offset net failed site=%d comm=%d: %s", *auditEvent.SiteId, commissionID, netErr.Error()))
			}
		}
	}
	return nil
}

// resolveClosedSiteCommissionShortfallAnomalyTx closes any open
// closed_site_commission_shortfall disposition once the underlying closed-site
// invite commission reaches a terminal or available state (R5-C1-01). Active
// reviewing investigations are never auto-resolved.
func resolveClosedSiteCommissionShortfallAnomalyTx(tx *gorm.DB, siteID int, commissionID int64, adminID int, reason string) error {
	if tx == nil || siteID <= 0 || commissionID <= 0 {
		return nil
	}
	hasAnom, err := model.AdtyTableExists(tx, &model.AdtyAnomalyDisposition{})
	if err != nil || !hasAnom {
		return err
	}
	ref := fmt.Sprintf("site:%d:comm:%d", siteID, commissionID)
	note := strings.TrimSpace(reason)
	if note == "" {
		note = "Closed-site invite commission resolved by admin"
	}
	note = truncateText(note, 255)
	return tx.Model(&model.AdtyAnomalyDisposition{}).
		Where("kind = ? AND ref = ? AND status = ?", "closed_site_commission_shortfall", ref, "open").
		Updates(map[string]any{
			"status":      "resolved",
			"operator_id": adminID,
			"note":        note,
		}).Error
}

// ReleaseAdtySiteInviteCommissions marks matured covered rows available after observation,
// first netting any outstanding sinv:<site>:<inviter>:% negative offsets and releasing
// the offset portion of owner wallet holds back immediately.
// Affiliates with settlement frozen on their site are skipped until restored.
// It does not credit personal quota or a second commission account.
func ReleaseAdtySiteInviteCommissions(now time.Time) error {
	return releaseAdtySiteInviteCommissionsForSite(now, 0)
}

func releaseAdtySiteInviteCommissionsForSite(now time.Time, onlySiteID int) error {
	if model.DB == nil {
		return nil
	}
	if hasCommTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{}); err != nil || !hasCommTable {
		return err
	}
	nowUnix := now.Unix()
	hasAffiliateTable, err := model.AdtyTableExists(model.DB, &model.ReferralAffiliate{})
	if err != nil {
		return err
	}
	type dueSiteInviterPair struct {
		SiteId          int
		AffiliateUserId int
	}
	query := model.DB.Model(&model.ReferralCommission{}).
		Select("DISTINCT site_id, affiliate_user_id").
		Where("program_kind = ? AND status = ? AND available_at > 0 AND available_at <= ?", model.ReferralProgramSiteInvite, model.AdtySiteCommissionCovered, nowUnix)
	if onlySiteID > 0 {
		query = query.Where("site_id = ?", onlySiteID)
	}
	if hasAffiliateTable {
		query = query.Where(
			"NOT EXISTS (SELECT 1 FROM referral_affiliates a WHERE a.site_id = referral_commissions.site_id AND a.user_id = referral_commissions.affiliate_user_id AND a.settlement_enabled = ?)",
			false,
		)
	}
	var pairs []dueSiteInviterPair
	if err := query.Order("site_id ASC, affiliate_user_id ASC").Scan(&pairs).Error; err != nil {
		return err
	}
	if len(pairs) == 0 {
		return nil
	}
	hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
	if err != nil {
		return err
	}
	hasWalletTable, err := model.AdtyTableExists(model.DB, &model.AdtySiteWallet{})
	if err != nil {
		return err
	}
	hasOffsetTable, err := model.AdtyTableExists(model.DB, &model.AdtyCommissionOffset{})
	if err != nil {
		return err
	}
	hasEventTable, err := model.AdtyTableExists(model.DB, &model.AdtyOperatingPrincipalEvent{})
	if err != nil {
		return err
	}
	var firstErr error
	idemTag := strconv.FormatInt(nowUnix, 10)
	for _, pair := range pairs {
		siteID := pair.SiteId
		inviterID := pair.AffiliateUserId
		marginChanged := false
		txErr := model.DB.Transaction(func(tx *gorm.DB) error {
			marginChanged = false
			// Canonical lock order: AdtySite -> ReferralAffiliate -> ReferralCommission(id ASC)
			// -> AdtySiteWallet(earnings -> margin) -> AdtyCommissionOffset.
			if hasSiteTable && siteID > 0 {
				var site model.AdtySite
				if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteID).Limit(1).Find(&site).Error; err != nil {
					return err
				}
			}
			if hasAffiliateTable && siteID > 0 && inviterID > 0 {
				aff, affFound, _, affErr := lockSiteReferralAffiliateForRiskCheckTx(tx, siteID, inviterID)
				if affErr != nil {
					return affErr
				}
				if affFound && !aff.SettlementEnabled {
					return nil
				}
			}
			dueQuery := model.AdtyLockForUpdate(tx).
				Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ? AND status = ? AND available_at > 0 AND available_at <= ?",
					model.ReferralProgramSiteInvite, siteID, inviterID, model.AdtySiteCommissionCovered, nowUnix)
			if hasEventTable {
				// A disputed refund holds back only the commissions of its own invitee.
				dueQuery = dueQuery.Where(referralUnsettledRefundExclusion("referral_commissions"), model.AdtyPrincipalEventTypeConsume, "refund", false, nowUnix)
			}
			var dueRows []model.ReferralCommission
			if err := dueQuery.Order("id ASC").Find(&dueRows).Error; err != nil {
				return err
			}
			if len(dueRows) == 0 {
				return nil
			}
			if hasOffsetTable && hasWalletTable && siteID > 0 {
				if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
					return err
				}
			}
			for i := range dueRows {
				_, _, mc, relErr := releaseMaturedSiteInviteCoveredRowTx(tx, siteID, &dueRows[i], nowUnix, idemTag)
				if relErr != nil {
					if errors.Is(relErr, model.ErrAdtyFundWriteRestricted) {
						continue
					}
					return relErr
				}
				if mc {
					marginChanged = true
				}
			}
			return nil
		})
		if txErr != nil {
			common.SysError(common.LogText("release site invite commissions site=%d inviter=%d: %s", siteID, inviterID, txErr.Error()))
			firstErr = mergeHourlySettleErr(firstErr, txErr)
			continue
		}
		if marginChanged && siteID > 0 {
			refreshAdtySiteAutoTierAfterMarginChange(siteID, "site invite release offset")
		}
	}
	return firstErr
}

// adtySiteInviteConsumeTradeNo builds a unique, deterministic trade_no for
// hourly/close-flush subsite invite commissions that stays <= 64 characters
// even for large siteID/inviteeID values and close-flush slots.
func adtySiteInviteConsumeTradeNo(hourSlot string, siteID, inviteeID int, batchHash string) string {
	slot := strings.TrimSpace(hourSlot)
	// Strip redundant siteID from legacy "close-<siteID>-<ts>" format if ever passed.
	dupPrefix := fmt.Sprintf("close-%d-", siteID)
	if strings.HasPrefix(slot, dupPrefix) {
		slot = "close-" + strings.TrimPrefix(slot, dupPrefix)
	}
	if len(batchHash) > 16 {
		batchHash = batchHash[:16]
	}
	candidate := fmt.Sprintf("sconsume:%s:s%d:u%d:%s", slot, siteID, inviteeID, batchHash)
	if len(candidate) <= 64 {
		return candidate
	}
	// Try compacting close- prefix and hash length before falling back to a fixed digest.
	compactSlot := strings.Replace(slot, "close-", "cl-", 1)
	if len(batchHash) > 12 {
		candidate = fmt.Sprintf("sconsume:%s:s%d:u%d:%s", compactSlot, siteID, inviteeID, batchHash[:12])
		if len(candidate) <= 64 {
			return candidate
		}
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|s%d|u%d|%s", slot, siteID, inviteeID, batchHash)))
	return fmt.Sprintf("sconsume:h:%s", hex.EncodeToString(sum[:])[:40])
}
