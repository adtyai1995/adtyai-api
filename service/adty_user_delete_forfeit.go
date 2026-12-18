package service

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// adtyBonusOriginSiteIDTx resolves the originating subsite ID for a bonus fund
// batch. Migrated customers from closed subsites have adty_fund_batches.site_id=0
// while the subsite's gift_reserve remains held under payment_orders.site_id.
func adtyBonusOriginSiteIDTx(tx *gorm.DB, batch *model.AdtyFundBatch) (int, error) {
	if tx == nil || batch == nil {
		return 0, nil
	}
	if batch.Kind == model.AdtyFundBatchKindBonus && batch.Source != "" {
		if hasOrders, err := model.AdtyTableExists(tx, &model.PaymentOrder{}); err != nil {
			return 0, err
		} else if hasOrders {
			var orderSiteID int
			res := tx.Model(&model.PaymentOrder{}).
				Where("trade_no = ? AND site_id > 0", batch.Source).
				Select("site_id").Limit(1).Find(&orderSiteID)
			if res.Error != nil {
				return 0, res.Error
			}
			if res.RowsAffected > 0 && orderSiteID > 0 {
				return orderSiteID, nil
			}
		}
	}
	return adtyBatchSiteIDTx(tx, batch)
}

// preLockAdtyUserDeleteHook locks involved AdtySite rows (id ASC) BEFORE
// AdtyTeam / AdtyTeamMember / User rows to satisfy canonical lock order
// AdtySite -> AdtyTeam -> User -> ReferralAffiliate -> ReferralCommission -> AdtyFundBatch -> AdtySiteWallet/AdtyAccount.
func preLockAdtyUserDeleteHook(tx *gorm.DB, userId int) error {
	if tx == nil || userId <= 0 {
		return nil
	}
	siteSet := map[int]struct{}{}
	if extraVal, ok := tx.Statement.Settings.Load(model.AdtyUserDeleteExtraSitesKey); ok {
		if extraMap, ok := extraVal.(map[int]struct{}); ok {
			for sid := range extraMap {
				if sid > 0 {
					siteSet[sid] = struct{}{}
				}
			}
		}
	}
	// Always include the user's current site_id (if > 0) so concurrently created
	// batches or site-invite commissions on the user's home site are already covered.
	var userSite struct {
		SiteId int
	}
	if err := tx.Unscoped().Model(&model.User{}).Select("site_id").Where("id = ?", userId).Limit(1).Scan(&userSite).Error; err != nil {
		return err
	}
	if userSite.SiteId > 0 {
		siteSet[userSite.SiteId] = struct{}{}
	}
	if hasBatch, err := model.AdtyTableExists(tx, &model.AdtyFundBatch{}); err != nil {
		return err
	} else if hasBatch {
		var batchSites []int
		if err := tx.Model(&model.AdtyFundBatch{}).
			Where("user_id = ? AND remaining > 0 AND site_id IS NOT NULL AND site_id > 0", userId).
			Distinct("site_id").Pluck("site_id", &batchSites).Error; err != nil {
			return err
		}
		for _, sid := range batchSites {
			if sid > 0 {
				siteSet[sid] = struct{}{}
			}
		}
		// R3-P1-04: Also pre-lock originating subsites for migrated bonus lots (site_id = 0)
		// and legacy NULL site_id lots via payment_orders.site_id so lock order never inverts.
		var sources []string
		if err := tx.Model(&model.AdtyFundBatch{}).
			Where("user_id = ? AND remaining > 0 AND source <> '' AND (kind = ? OR site_id IS NULL)", userId, model.AdtyFundBatchKindBonus).
			Distinct("source").Pluck("source", &sources).Error; err != nil {
			return err
		}
		if len(sources) > 0 {
			if hasOrders, oErr := model.AdtyTableExists(tx, &model.PaymentOrder{}); oErr != nil {
				return oErr
			} else if hasOrders {
				var orderSites []int
				if err := tx.Model(&model.PaymentOrder{}).
					Where("trade_no IN ? AND site_id > 0", sources).
					Distinct("site_id").Pluck("site_id", &orderSites).Error; err != nil {
					return err
				}
				for _, sid := range orderSites {
					if sid > 0 {
						siteSet[sid] = struct{}{}
					}
				}
			}
		}
	}
	if hasComm, err := model.AdtyTableExists(tx, &model.ReferralCommission{}); err != nil {
		return err
	} else if hasComm {
		var commSites []int
		if err := tx.Model(&model.ReferralCommission{}).
			Where("affiliate_user_id = ? AND program_kind = ? AND site_id > 0 AND (status IN ? OR (status IN ? AND (earnings_hold_usd > 0 OR margin_hold_usd > 0)))",
				userId, model.ReferralProgramSiteInvite,
				[]string{model.AdtySiteCommissionPendingCoverage, model.AdtySiteCommissionRiskHeld},
				[]string{model.AdtySiteCommissionCovered, model.AdtySiteCommissionAvailable}).
			Distinct("site_id").Pluck("site_id", &commSites).Error; err != nil {
			return err
		}
		for _, sid := range commSites {
			if sid > 0 {
				siteSet[sid] = struct{}{}
			}
		}
	}
	fundedInviteSites, err := model.PendingSiteInviteFundingSitesTx(tx, userId)
	if err != nil {
		return err
	}
	for _, siteID := range fundedInviteSites {
		if siteID > 0 {
			siteSet[siteID] = struct{}{}
		}
	}
	if len(siteSet) > 0 {
		if hasSite, err := model.AdtyTableExists(tx, &model.AdtySite{}); err != nil {
			return err
		} else if hasSite {
			siteIDs := make([]int, 0, len(siteSet))
			for sid := range siteSet {
				siteIDs = append(siteIDs, sid)
			}
			sort.Ints(siteIDs)
			var lockedSites []model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Where("id IN ?", siteIDs).Order("id ASC").Find(&lockedSites).Error; err != nil {
				return err
			}
		}
	}
	tx.Statement.Settings.Store(model.AdtyUserDeletePreLockedSitesKey, siteSet)
	return preLockAdtyTeamForUserDelete(tx, userId)
}

// forfeitUserAssetsServiceTx executes full ledger-conserving forfeiture when a user
// is deleted (self-delete with explicit waiver or admin delete):
//  1. Releases site_invite commission holds (earnings/margin frozen_usd) across all
//     non-terminal statuses (pending_coverage, risk_held, covered, available) before voiding;
//  2. Deducts ALL remaining main_referral adty_accounts balance/pending (including admin_adjust)
//     with an audit ledger, while preserving paid portions of partially-withdrawn commissions;
//  3. Depletes remaining AdtyFundBatch rows, releases subsite bonus gift_reserve holds
//     (including migrated batches whose site_id=0 via payment_orders.site_id),
//     and debits active subsite operating wallets for forfeited non-legacy principal lots.
func forfeitUserAssetsServiceTx(tx *gorm.DB, userId int) error {
	if tx == nil || userId <= 0 {
		return nil
	}
	perUnit := common.QuotaPerUnitDecimal()

	// 1. Collect all sites touched by unpaid site_invite commissions or remaining batches
	// in canonical lock order: ReferralCommission (id ASC) -> AdtyFundBatch (id ASC) ->
	// AdtySiteWallet (site_id ASC, earnings -> margin -> operating).
	// AdtySite rows must already be locked by preLockAdtyUserDeleteHook; if a concurrent tx
	// created a new site-scoped row after pre-lock, abort & retry with the missing site pre-locked.
	siteSet := map[int]struct{}{}
	var comms []model.ReferralCommission
	hasComm, err := model.AdtyTableExists(tx, &model.ReferralCommission{})
	if err != nil {
		return err
	}
	if hasComm {
		if err := model.AdtyLockForUpdate(tx).
			Where("affiliate_user_id = ? AND ((program_kind = ? AND (status IN ? OR (status IN ? AND (earnings_hold_usd > 0 OR margin_hold_usd > 0)))) OR ((program_kind = '' OR program_kind = ?) AND status IN ?))",
				userId,
				model.ReferralProgramSiteInvite,
				[]string{model.AdtySiteCommissionPendingCoverage, model.AdtySiteCommissionRiskHeld},
				[]string{model.AdtySiteCommissionCovered, model.AdtySiteCommissionAvailable},
				model.ReferralProgramMain,
				[]string{model.ReferralCommissionStatusPending, model.ReferralCommissionStatusRiskHeld, model.ReferralCommissionStatusAvailable},
			).
			Order("id ASC").Find(&comms).Error; err != nil {
			return err
		}
		for i := range comms {
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
				SiteID:    comms[i].SiteId,
				AccountID: userId,
				OrderRef:  comms[i].SourceTradeNo,
			}); err != nil {
				return err
			}
			if comms[i].ProgramKind == model.ReferralProgramSiteInvite && comms[i].SiteId > 0 {
				siteSet[comms[i].SiteId] = struct{}{}
			}
		}
	}
	if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{AccountID: userId}); err != nil {
		return err
	}

	var batches []model.AdtyFundBatch
	hasBatch, err := model.AdtyTableExists(tx, &model.AdtyFundBatch{})
	if err != nil {
		return err
	}
	if hasBatch {
		if err := model.AdtyLockForUpdate(tx).
			Where("user_id = ? AND remaining > 0", userId).
			Order("id ASC").Find(&batches).Error; err != nil {
			return err
		}
		for i := range batches {
			sid, sErr := adtyBonusOriginSiteIDTx(tx, &batches[i])
			if sErr != nil {
				return sErr
			}
			if sid > 0 {
				siteSet[sid] = struct{}{}
			}
			// R17-01: Enforce order-scoped and originating-site reviewing anomaly restrictions
			// on every locked fund batch before forfeiting batches or mutating subsite wallets.
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
				SiteID:    sid,
				AccountID: userId,
				OrderRef:  strings.TrimSpace(batches[i].Source),
			}); err != nil {
				return err
			}
		}
	}
	if hasAnom, aErr := model.AdtyTableExists(tx, &model.AdtyAnomalyDisposition{}); aErr != nil {
		return aErr
	} else if hasAnom {
		var accountOrderBlocked int64
		if err := tx.Model(&model.AdtyAnomalyDisposition{}).
			Where("status = ? AND account_id = ?", "reviewing", userId).
			Limit(1).Count(&accountOrderBlocked).Error; err != nil {
			return err
		}
		if accountOrderBlocked > 0 {
			return model.ErrAdtyFundWriteRestricted
		}
		if hasOrders, oErr := model.AdtyTableExists(tx, &model.PaymentOrder{}); oErr != nil {
			return oErr
		} else if hasOrders {
			var orderBlocked int64
			if err := tx.Model(&model.AdtyAnomalyDisposition{}).
				Joins("JOIN payment_orders ON payment_orders.trade_no = adty_anomaly_dispositions.order_ref").
				Where("adty_anomaly_dispositions.status = ? AND adty_anomaly_dispositions.order_ref <> '' AND payment_orders.user_id = ?", "reviewing", userId).
				Limit(1).Count(&orderBlocked).Error; err != nil {
				return err
			}
			if orderBlocked > 0 {
				return model.ErrAdtyFundWriteRestricted
			}
		}
	}

	siteStatus := map[int]string{}
	if len(siteSet) > 0 {
		siteIDs := make([]int, 0, len(siteSet))
		for sid := range siteSet {
			siteIDs = append(siteIDs, sid)
		}
		sort.Ints(siteIDs)
		prelockedVal, hasPreLock := tx.Statement.Settings.Load(model.AdtyUserDeletePreLockedSitesKey)
		if hasPreLock {
			prelocked, _ := prelockedVal.(map[int]struct{})
			var missing []int
			for _, sid := range siteIDs {
				if _, ok := prelocked[sid]; !ok {
					missing = append(missing, sid)
				}
			}
			if len(missing) > 0 {
				return &model.AdtyUserDeleteRetrySiteError{SiteIDs: missing}
			}
		}
		if hasSite, sErr := model.AdtyTableExists(tx, &model.AdtySite{}); sErr != nil {
			return sErr
		} else if hasSite {
			var sites []model.AdtySite
			// When preLockAdtyUserDeleteHook ran, these AdtySite rows are already FOR UPDATE locked
			// at transaction start, so reading status without re-locking avoids any lock inversion.
			q := tx.Select("id", "status")
			if !hasPreLock {
				q = model.AdtyLockForUpdate(tx).Select("id", "status")
			}
			if err := q.Where("id IN ?", siteIDs).Order("id ASC").Find(&sites).Error; err != nil {
				return err
			}
			for _, s := range sites {
				siteStatus[s.Id] = s.Status
			}
		}
		if hasWallet, wErr := model.AdtyTableExists(tx, &model.AdtyAccount{}); wErr != nil {
			return wErr
		} else if hasWallet {
			for _, sid := range siteIDs {
				if err := preLockAdtySiteWalletsTx(tx, sid, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin, model.AdtySiteWalletOperating); err != nil {
					return err
				}
			}
		}
	}

	// 2. Forfeit fund batches: zero remaining + mark depleted, then release bonus holds
	// and debit active subsite operating wallets for non-legacy principal lots.
	principalBySite := map[int]int64{}
	var bonusReleases []model.AdtyBonusSpend
	for i := range batches {
		b := &batches[i]
		rem := b.Remaining
		if rem <= 0 {
			continue
		}
		if err := tx.Model(&model.AdtyFundBatch{}).Where("id = ?", b.Id).
			Updates(map[string]any{"remaining": 0, "status": model.AdtyFundBatchStatusExhausted}).Error; err != nil {
			return err
		}
		switch b.Kind {
		case model.AdtyFundBatchKindPrincipal:
			sid, sErr := adtyBatchSiteIDTx(tx, b)
			if sErr != nil {
				return sErr
			}
			if sid > 0 && b.Source != "legacy" && siteStatus[sid] != model.AdtySiteStatusClosed {
				principalBySite[sid] += rem
			}
		case model.AdtyFundBatchKindBonus:
			sid, sErr := adtyBonusOriginSiteIDTx(tx, b)
			if sErr != nil {
				return sErr
			}
			if sid > 0 && b.Source != "" {
				bonusReleases = append(bonusReleases, model.AdtyBonusSpend{Source: b.Source, Quota: rem})
			}
		}
	}
	if len(bonusReleases) > 0 {
		if err := releaseSiteGiftGuaranteeOnBonusReductionTx(tx, userId, bonusReleases); err != nil {
			return err
		}
	}
	if len(principalBySite) > 0 && perUnit.IsPositive() {
		pSites := make([]int, 0, len(principalBySite))
		for sid := range principalBySite {
			pSites = append(pSites, sid)
		}
		sort.Ints(pSites)
		now := time.Now().Unix()
		for _, sid := range pSites {
			q := principalBySite[sid]
			if q <= 0 {
				continue
			}
			requestedUSD := decimal.NewFromInt(q).Div(perUnit).Round(8)
			if !requestedUSD.IsPositive() {
				continue
			}
			// Flush unsettled operating principal events (consumes/refunds) for this site
			// BEFORE debiting forfeited customer principal so pending refunds do not cause
			// false operating_shortfall holds or leave ghost operating balance.
			preflushShortfall, flushErr := flushPendingOperatingPrincipalEventsTx(
				tx, sid, 0, now,
				"account_delete_forfeit", fmt.Sprintf("user:%d", userId),
				fmt.Sprintf("operating:del-forfeit-preflush:%d:s%d", userId, sid),
				fmt.Sprintf("site:%d:del-forfeit-preflush:%d", sid, userId),
				"Account delete forfeit in-flight operating principal flush",
				"account delete forfeit in-flight operating debit exceeded operating wallet balance",
			)
			if flushErr != nil {
				return flushErr
			}
			var opWallet model.AdtySiteWallet
			res := model.AdtyLockForUpdate(tx).
				Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, sid, model.AdtySiteWalletOperating).
				Limit(1).Find(&opWallet)
			if res.Error != nil {
				return res.Error
			}
			avail := decimal.Zero
			if res.RowsAffected > 0 {
				avail = decimal.Max(decimal.Zero, opWallet.Balance.Sub(opWallet.FrozenUSD).Sub(opWallet.ExcessFrozenUSD)).Round(8)
			}
			debitUSD := requestedUSD
			if debitUSD.GreaterThan(avail) {
				debitUSD = avail
			}
			if debitUSD.IsPositive() {
				if _, err := applyAdtySiteWalletChangeTx(tx, sid, model.AdtySiteWalletOperating, debitUSD.Neg(), AdtySiteWalletChange{
					Type:           "principal_account_delete_forfeit",
					RefType:        "account_delete_forfeit",
					RefID:          fmt.Sprintf("user:%d", userId),
					IdempotencyKey: fmt.Sprintf("operating:del-forfeit:%d:s%d", userId, sid),
				}); err != nil {
					return err
				}
			}
			// R9-P1-07: Never silently drop an operating principal deficit during account
			// deletion forfeiture; surface any uncovered gap as an operating_shortfall anomaly.
			shortfall := requestedUSD.Sub(debitUSD).Round(8)
			if shortfall.IsPositive() {
				if hasAnom, anomErr := model.AdtyTableExists(tx, &model.AdtyAnomalyDisposition{}); anomErr != nil {
					return anomErr
				} else if hasAnom {
					if err := upsertOpenAdtyAnomalyDispositionTx(tx, adtyFundAnomalyItem{
						Kind:       AdtyAnomalyOperatingShortfall,
						Ref:        fmt.Sprintf("site:%d:del-forfeit:%d", sid, userId),
						SiteID:     sid,
						AccountID:  userId,
						Difference: shortfall.String(),
						Evidence: mustAnomalyEvidence(map[string]any{
							"site_id":       sid,
							"user_id":       userId,
							"requested_usd": requestedUSD.String(),
							"debited_usd":   debitUSD.String(),
							"shortfall_usd": shortfall.String(),
						}),
					}); err != nil {
						return err
					}
				}
			}
			if shortfall.IsPositive() || preflushShortfall {
				// Engage the operating_shortfall circuit breaker on the locked AdtySite row
				// so positive earnings, 5% partner profits, withdrawals, and margin transfers
				// cannot bypass the deficit until resolved.
				if hasSiteTbl, sErr := model.AdtyTableExists(tx, &model.AdtySite{}); sErr != nil {
					return sErr
				} else if hasSiteTbl {
					var heldSite model.AdtySite
					if err := tx.First(&heldSite, sid).Error; err != nil {
						return err
					}
					// The delete entrypoint already prelocked every affected site.
					if err := model.SetAdtySettlementHoldTx(tx, &heldSite, model.AdtyHoldOperatingShortfall, AdtyAnomalyOperatingShortfall); err != nil {
						return err
					}
				}
			}
		}
	}

	// 3. Collect all main_referral affiliate IDs for this user and any already-withdrawn
	// amounts on main commissions so partial payouts stay reconciled and refund-clawbackable.
	affSet := map[int]struct{}{}
	if hasAff, aErr := model.AdtyTableExists(tx, &model.ReferralAffiliate{}); aErr != nil {
		return aErr
	} else if hasAff {
		var userAffIDs []int
		if err := tx.Model(&model.ReferralAffiliate{}).Where("user_id = ?", userId).Pluck("id", &userAffIDs).Error; err != nil {
			return err
		}
		for _, aid := range userAffIDs {
			if aid > 0 {
				affSet[aid] = struct{}{}
			}
		}
	}
	hasMainComm := false
	for i := range comms {
		if comms[i].ProgramKind != model.ReferralProgramSiteInvite {
			hasMainComm = true
			if comms[i].AffiliateId > 0 {
				affSet[comms[i].AffiliateId] = struct{}{}
			}
		}
	}
	affIDs := make([]int, 0, len(affSet))
	for aid := range affSet {
		affIDs = append(affIDs, aid)
	}
	sort.Ints(affIDs)

	withdrawnByCommID := map[int]decimal.Decimal{}
	if hasMainComm {
		if hasWd, wErr := model.AdtyTableExists(tx, &model.AdtyWithdrawal{}); wErr != nil {
			return wErr
		} else if hasWd {
			for _, aid := range affIDs {
				wds, wErr := listMainReferralWithdrawalsForAffiliateTx(tx, aid, userId)
				if wErr != nil {
					return wErr
				}
				for _, w := range wds {
					for _, item := range w.Items {
						if item.Status == model.ReferralWithdrawalItemStatusWithdrawn {
							cid := int(item.CommissionId)
							withdrawnByCommID[cid] = withdrawnByCommID[cid].Add(normalizeReferralMoney(item.AmountUSD))
						}
					}
				}
			}
		}
	}

	// 4. Forfeit unpaid referral commissions & release subsite holds.
	for i := range comms {
		c := &comms[i]
		if c.ProgramKind == model.ReferralProgramSiteInvite {
			inv := c.ToAdtySiteInviteCommission()
			remHold := inv.EarningsHoldUSD.Add(inv.MarginHoldUSD).Round(8)
			if (c.Status == model.AdtySiteCommissionCovered || c.Status == model.AdtySiteCommissionAvailable) && !remHold.IsPositive() {
				// Already paid out or converted; preserve historical status.
				continue
			}
			// Release ANY active hold (including partially covered pending_coverage / risk_held / covered / available).
			if remHold.IsPositive() {
				if err := consumeSiteCommissionHoldTx(tx, &inv, remHold, true, fmt.Sprintf("del-forfeit:%d", userId)); err != nil {
					return err
				}
			}
			settledAmt := inv.WithdrawnUSD.Add(inv.ConvertedUSD).Round(8)
			if settledAmt.IsPositive() {
				// R10-P1-02 / ModeF-R5-P1-02: Preserve partially-settled site_invite commissions in terminal
				// zero-hold state with covered_usd aligned to settledAmt and clawed_usd aligned strictly to
				// the clawed portion of settledAmt (never leaving stale clawed_usd > commission_amount).
				withdrawnLive, err := model.SiteInviteCommissionWithdrawnLive(tx, inv.Id, inv.WithdrawnUSD)
				if err != nil {
					return err
				}
				withdrawnClawed := inv.WithdrawnUSD.Sub(withdrawnLive).Round(8)
				if withdrawnClawed.IsNegative() {
					withdrawnClawed = decimal.Zero
				}
				settledClawed := inv.ConvertedClawedUSD.Add(withdrawnClawed).Round(8)
				if settledClawed.IsNegative() {
					settledClawed = decimal.Zero
				}
				if settledClawed.GreaterThan(settledAmt) {
					settledClawed = settledAmt
				}
				finalStatus := model.AdtySiteCommissionAvailable
				if !settledAmt.Sub(settledClawed).IsPositive() {
					finalStatus = model.AdtySiteCommissionClawedBack
				}
				unpaidClawed := decimal.Max(decimal.Zero, inv.ClawedUSD.Sub(settledClawed))
				forfeited := decimal.Max(decimal.Zero, inv.AmountUSD.Sub(settledAmt).Sub(unpaidClawed)).Round(8)
				updates := map[string]any{
					"status":            finalStatus,
					"commission_amount": settledAmt,
					"covered_usd":       settledAmt,
					"clawed_usd":        settledClawed,
					"earnings_hold_usd": decimal.Zero,
					"margin_hold_usd":   decimal.Zero,
				}
				if c.RefundableCommissionUSD != nil {
					updates["refundable_commission_usd"] = decimal.Max(decimal.Zero, c.RefundableCommissionUSD.Sub(forfeited)).Round(8)
				}
				if c.AvailableAt <= 0 {
					updates["available_at"] = time.Now().Unix()
				}
				if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", c.Id).
					Updates(updates).Error; err != nil {
					return err
				}
				if err := resolveClosedSiteCommissionShortfallAnomalyTx(tx, c.SiteId, int64(c.Id), 0, "Affiliate deleted; partially-settled commission finalized"); err != nil {
					return err
				}
				continue
			}
			forfeited := decimal.Max(decimal.Zero, inv.AmountUSD.Sub(inv.ClawedUSD)).Round(8)
			voidUpdates := map[string]any{
				"status":            model.ReferralCommissionStatusVoid,
				"covered_usd":       decimal.Zero,
				"earnings_hold_usd": decimal.Zero,
				"margin_hold_usd":   decimal.Zero,
			}
			if c.RefundableCommissionUSD != nil {
				voidUpdates["refundable_commission_usd"] = decimal.Max(decimal.Zero, c.RefundableCommissionUSD.Sub(forfeited)).Round(8)
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", c.Id).
				Updates(voidUpdates).Error; err != nil {
				return err
			}
			if err := resolveClosedSiteCommissionShortfallAnomalyTx(tx, c.SiteId, int64(c.Id), 0, "Affiliate deleted; unpaid commission voided"); err != nil {
				return err
			}
			continue
		}
		// Main referral commission (pending / risk_held / available).
		if withdrawn := normalizeReferralMoney(withdrawnByCommID[c.Id]); withdrawn.IsPositive() {
			// Partially withdrawn: preserve paid portion for payout reconciliation & future refund clawbacks.
			forfeited := decimal.Max(decimal.Zero, normalizeReferralMoney(c.CommissionAmount).Sub(withdrawn)).Round(8)
			paidUpdates := map[string]any{
				"status":            model.ReferralCommissionStatusPaid,
				"commission_amount": withdrawn,
			}
			if c.RefundableCommissionUSD != nil {
				paidUpdates["refundable_commission_usd"] = decimal.Max(decimal.Zero, c.RefundableCommissionUSD.Sub(forfeited)).Round(8)
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", c.Id).
				Updates(paidUpdates).Error; err != nil {
				return err
			}
			continue
		}
		forfeited := decimal.Max(decimal.Zero, normalizeReferralMoney(c.CommissionAmount)).Round(8)
		voidUpdates := map[string]any{"status": model.ReferralCommissionStatusVoid}
		if c.RefundableCommissionUSD != nil {
			voidUpdates["refundable_commission_usd"] = decimal.Max(decimal.Zero, c.RefundableCommissionUSD.Sub(forfeited)).Round(8)
		}
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", c.Id).
			Updates(voidUpdates).Error; err != nil {
			return err
		}
	}

	// 5. Zero out ALL remaining main_referral adty_accounts balance/pending (including
	// admin_adjust balances that have no ReferralCommission rows) with an audit ledger.
	if len(affIDs) > 0 {
		if hasAcc, aErr := model.AdtyTableExists(tx, &model.AdtyAccount{}); aErr != nil {
			return aErr
		} else if hasAcc {
			for _, aid := range affIDs {
				var accRow model.AdtyAccount
				res := model.AdtyLockForUpdate(tx).
					Where("domain = ? AND owner_id = ? AND kind = ?", model.AdtyAccountDomainMainReferral, aid, model.AdtyAccountKindCommission).
					Limit(1).Find(&accRow)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					continue
				}
				acc := accRow.ToReferralCommissionAccount()
				pDed := normalizeReferralMoney(acc.PendingAmount)
				if !pDed.IsPositive() {
					pDed = decimal.Zero
				}
				aDed := normalizeReferralMoney(acc.AvailableAmount)
				if !aDed.IsPositive() {
					aDed = decimal.Zero
				}
				if !pDed.IsPositive() && !aDed.IsPositive() {
					continue
				}
				if err := AdjustAccountTx(tx, &acc, pDed.Neg(), aDed.Neg(), decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
					Type:          "commission_forfeit",
					RefType:       "account_delete_forfeit",
					RefId:         fmt.Sprint(userId),
					ExternalRefId: fmt.Sprintf("ref-del-forfeit:%d:%d", userId, aid),
					Remark:        "Forfeited on account deletion",
				}); err != nil {
					return err
				}
			}
		}
	}

	return nil
}
