package service

import (
	"fmt"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// preLockAdtyUserDeleteHook locks involved AdtySite rows (id ASC) BEFORE
// AdtyTeam / AdtyTeamMember / User rows to satisfy canonical lock order
// AdtySite -> AdtyTeam -> User -> ReferralAffiliate -> ReferralCommission -> AdtyFundBatch -> AdtySiteWallet/AdtyAccount.
func preLockAdtyUserDeleteHook(tx *gorm.DB, userId int) error {
	if tx == nil || userId <= 0 {
		return nil
	}
	siteSet := map[int]struct{}{}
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
	}
	if hasComm, err := model.AdtyTableExists(tx, &model.ReferralCommission{}); err != nil {
		return err
	} else if hasComm {
		var commSites []int
		if err := tx.Model(&model.ReferralCommission{}).
			Where("affiliate_user_id = ? AND program_kind = ? AND site_id > 0 AND (status IN ? OR (status = ? AND (earnings_hold_usd > 0 OR margin_hold_usd > 0)))",
				userId, model.ReferralProgramSiteInvite,
				[]string{model.AdtySiteCommissionPendingCoverage, model.AdtySiteCommissionRiskHeld},
				model.AdtySiteCommissionCovered).
			Distinct("site_id").Pluck("site_id", &commSites).Error; err != nil {
			return err
		}
		for _, sid := range commSites {
			if sid > 0 {
				siteSet[sid] = struct{}{}
			}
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
	return preLockAdtyTeamForUserDelete(tx, userId)
}

// forfeitUserAssetsServiceTx executes full ledger-conserving forfeiture when a user
// is deleted (self-delete with explicit waiver or admin delete):
//  1. Releases site_invite commission holds (earnings/margin frozen_usd) before voiding;
//  2. Deducts forfeited main_referral commissions from adty_accounts with an audit ledger;
//  3. Depletes remaining AdtyFundBatch rows, releases subsite bonus gift_reserve holds,
//     and debits active subsite operating wallets for forfeited non-legacy principal lots.
func forfeitUserAssetsServiceTx(tx *gorm.DB, userId int) error {
	if tx == nil || userId <= 0 {
		return nil
	}
	perUnit := common.QuotaPerUnitDecimal()

	// 1. Collect all sites touched by remaining batches or unpaid site_invite commissions
	// and pre-lock their wallets in canonical order (site_id ASC, earnings -> margin -> operating).
	siteSet := map[int]struct{}{}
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
			sid, sErr := adtyBatchSiteIDTx(tx, &batches[i])
			if sErr != nil {
				return sErr
			}
			if sid > 0 {
				siteSet[sid] = struct{}{}
			}
		}
	}

	var comms []model.ReferralCommission
	hasComm, err := model.AdtyTableExists(tx, &model.ReferralCommission{})
	if err != nil {
		return err
	}
	if hasComm {
		if err := model.AdtyLockForUpdate(tx).
			Where("affiliate_user_id = ? AND ((program_kind = ? AND (status IN ? OR (status = ? AND (earnings_hold_usd > 0 OR margin_hold_usd > 0)))) OR ((program_kind = '' OR program_kind = ?) AND status IN ?))",
				userId,
				model.ReferralProgramSiteInvite,
				[]string{model.AdtySiteCommissionPendingCoverage, model.AdtySiteCommissionRiskHeld},
				model.AdtySiteCommissionCovered,
				model.ReferralProgramMain,
				[]string{model.ReferralCommissionStatusPending, model.ReferralCommissionStatusRiskHeld, model.ReferralCommissionStatusAvailable},
			).
			Order("id ASC").Find(&comms).Error; err != nil {
			return err
		}
		for i := range comms {
			if comms[i].ProgramKind == model.ReferralProgramSiteInvite && comms[i].SiteId > 0 {
				siteSet[comms[i].SiteId] = struct{}{}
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
		if hasSite, sErr := model.AdtyTableExists(tx, &model.AdtySite{}); sErr != nil {
			return sErr
		} else if hasSite {
			var sites []model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Where("id IN ?", siteIDs).Order("id ASC").Find(&sites).Error; err != nil {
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
		sid, sErr := adtyBatchSiteIDTx(tx, b)
		if sErr != nil {
			return sErr
		}
		if sid <= 0 {
			continue
		}
		switch b.Kind {
		case model.AdtyFundBatchKindPrincipal:
			if b.Source != "legacy" && siteStatus[sid] != model.AdtySiteStatusClosed {
				principalBySite[sid] += rem
			}
		case model.AdtyFundBatchKindBonus:
			if b.Source != "" {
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
		for _, sid := range pSites {
			q := principalBySite[sid]
			if q <= 0 {
				continue
			}
			requestedUSD := decimal.NewFromInt(q).Div(perUnit).Round(8)
			if !requestedUSD.IsPositive() {
				continue
			}
			var opWallet model.AdtySiteWallet
			res := model.AdtyLockForUpdate(tx).
				Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, sid, model.AdtySiteWalletOperating).
				Limit(1).Find(&opWallet)
			if res.Error != nil {
				return res.Error
			}
			avail := decimal.Zero
			if res.RowsAffected > 0 && opWallet.Balance.IsPositive() {
				avail = opWallet.Balance.Round(8)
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
		}
	}

	// 3. Forfeit unpaid referral commissions & release subsite holds / deduct main referral accounts.
	mainPendingDeduct := map[int]decimal.Decimal{}
	mainAvailDeduct := map[int]decimal.Decimal{}
	for i := range comms {
		c := &comms[i]
		if c.ProgramKind == model.ReferralProgramSiteInvite {
			inv := c.ToAdtySiteInviteCommission()
			remHold := inv.EarningsHoldUSD.Add(inv.MarginHoldUSD).Round(8)
			if c.Status == model.AdtySiteCommissionCovered {
				if !remHold.IsPositive() {
					// Already paid out or converted; preserve historical status.
					continue
				}
				if err := consumeSiteCommissionHoldTx(tx, &inv, remHold, true, fmt.Sprintf("del-forfeit:%d", userId)); err != nil {
					return err
				}
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", c.Id).
				Updates(map[string]any{
					"status":            model.ReferralCommissionStatusVoid,
					"earnings_hold_usd": decimal.Zero,
					"margin_hold_usd":   decimal.Zero,
				}).Error; err != nil {
				return err
			}
			continue
		}
		// Main referral commission (pending / risk_held / available).
		amt := normalizeReferralMoney(c.CommissionAmount)
		if c.AffiliateId > 0 && amt.IsPositive() {
			switch c.Status {
			case model.ReferralCommissionStatusPending, model.ReferralCommissionStatusRiskHeld:
				mainPendingDeduct[c.AffiliateId] = mainPendingDeduct[c.AffiliateId].Add(amt)
			case model.ReferralCommissionStatusAvailable:
				mainAvailDeduct[c.AffiliateId] = mainAvailDeduct[c.AffiliateId].Add(amt)
			}
		}
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", c.Id).
			Update("status", model.ReferralCommissionStatusVoid).Error; err != nil {
			return err
		}
	}

	if len(mainPendingDeduct) > 0 || len(mainAvailDeduct) > 0 {
		affSet := map[int]struct{}{}
		for aid := range mainPendingDeduct {
			affSet[aid] = struct{}{}
		}
		for aid := range mainAvailDeduct {
			affSet[aid] = struct{}{}
		}
		affIDs := make([]int, 0, len(affSet))
		for aid := range affSet {
			affIDs = append(affIDs, aid)
		}
		sort.Ints(affIDs)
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
				pDed := normalizeReferralMoney(mainPendingDeduct[aid])
				if pDed.GreaterThan(acc.PendingAmount) {
					pDed = acc.PendingAmount
				}
				aDed := normalizeReferralMoney(mainAvailDeduct[aid])
				if aDed.GreaterThan(acc.AvailableAmount) {
					aDed = acc.AvailableAmount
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
