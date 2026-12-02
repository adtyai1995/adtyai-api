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
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		// R1-045 global lock order: User -> ReferralCommission (id ASC) -> AdtySiteWallet -> AdtyCommissionOffset.
		var inviter model.User
		if err := model.AdtyLockForUpdate(tx).Select("id", "site_id", "staff_site_id", "role", "status").First(&inviter, inviterID).Error; err != nil {
			return err
		}
		if inviter.Role >= common.RoleAdminUser || inviter.StaffSiteId > 0 {
			return common.NewMessage("This feature is only available to regular customer accounts")
		}
		if isEmp, empErr := adtyIsIndependentTeamEmployeeTx(tx, inviterID); empErr != nil {
			return empErr
		} else if isEmp {
			return common.NewMessage("This feature is only available to regular customer accounts")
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
		if !SiteInviteCommissionWithdrawable(&row, now) {
			return common.NewMessage("No permission to perform this action")
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: row.SiteId, AccountID: inviterID}); err != nil {
			return err
		}
		if blocked, blockErr := isSiteReferralAffiliateWithdrawalBlockedTx(tx, row.SiteId, inviterID); blockErr != nil {
			return blockErr
		} else if blocked {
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
		if err := consumeSiteCommissionHoldTx(tx, &row, amount, false, "cvt:"+key); err != nil {
			return err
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
// based on real paid personal principal consumption (0 observation days, Option A live rate, risk_held on frozen settlement).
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
		didSettle := false
		txErr := model.DB.Transaction(func(tx *gorm.DB) error {
			// R2-P1-01: Pre-lock AdtySite -> AdtySiteWallet(earnings, margin) BEFORE
			// events / AdtyCommissionOffset so canonical Lock Order #3 holds and no
			// AB-BA 40P01 deadlock can occur with ConvertAdtySiteInviteCommission or
			// allocateSiteInviteWithdrawalTx.
			var site model.AdtySite
			siteExists := true
			if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteID).First(&site).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					siteExists = false
				} else {
					return err
				}
			}
			if siteExists {
				if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
					return err
				}
			}
			var events []model.AdtyOperatingPrincipalEvent
			if err := model.AdtyLockForUpdate(tx).
				Where("event_type = ? AND site_id = ? AND user_id = ? AND settled = ? AND created_at < ?", model.AdtyPrincipalEventTypeConsume, siteID, inviteeID, false, windowEnd).
				Order("id ASC").
				Find(&events).Error; err != nil {
				return err
			}
			if len(events) == 0 {
				return nil
			}
			eventIDs := make([]int64, 0, len(events))
			netUSD := decimal.Zero
			var maxEventCreatedAt int64
			for _, evt := range events {
				eventIDs = append(eventIDs, evt.Id)
				netUSD = netUSD.Add(evt.AmountUSD)
				if evt.CreatedAt > maxEventCreatedAt {
					maxEventCreatedAt = evt.CreatedAt
				}
			}
			markSettled := func() error {
				const updateChunk = 1000
				for start := 0; start < len(eventIDs); start += updateChunk {
					end := min(start+updateChunk, len(eventIDs))
					if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).
						Where("id IN ?", eventIDs[start:end]).
						Updates(map[string]any{"settled": true, "hour_slot": hourSlot}).Error; err != nil {
						return err
					}
				}
				return nil
			}
			if !siteExists {
				return markSettled()
			}
			isNegative := netUSD.IsNegative()
			siteRate, rateFound, rateErr := model.GetAdtySiteReferralRate(tx, siteID)
			if rateErr != nil {
				return rateErr
			}
			if !isNegative && (!rateFound || !siteRate.Enabled) {
				return markSettled()
			}
			var inviteRaw model.ReferralBinding
			invLookup := tx.Where("site_id = ? AND invitee_user_id = ?", siteID, inviteeID).Limit(1).Find(&inviteRaw)
			if invLookup.Error != nil {
				return invLookup.Error
			}
			invite := inviteRaw.ToAdtySiteInvite()
			if invLookup.RowsAffected == 0 || invite.InviterId <= 0 || invite.InviterId == inviteeID || invite.RiskFlag == model.ReferralRiskSelfInvite {
				return markSettled()
			}
			activeReferrer, err := isActiveSiteReferrerUserTx(tx, siteID, invite.InviterId)
			if err != nil {
				return err
			}
			if !activeReferrer && site.Status == model.AdtySiteStatusClosed && (site.ClosedAt == 0 || maxEventCreatedAt <= site.ClosedAt) {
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
			usedHistoricalRate := false
			priorSettledCap := decimal.Zero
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
			}
			if !rate.IsPositive() {
				if !isNegative {
					return markSettled()
				}
				// Negative consumption refunds arriving after subsite referral disablement,
				// promoter suspension, zero-rate change, or site closure must still record
				// clawback into adty_commission_offsets using the last settled rate for this pair.
				// Exclude voided, clawed-back, risk-held, and uncovered rows and subtract prior clawed_usd.
				var priorComms []model.ReferralCommission
				if err := tx.Select("id", "rate", "commission_amount", "clawed_usd").
					Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ? AND invitee_user_id = ? AND status NOT IN ?",
						model.ReferralProgramSiteInvite, siteID, invite.InviterId, inviteeID,
						[]string{model.AdtySiteCommissionClawedBack, model.ReferralCommissionStatusVoid, model.AdtySiteCommissionRiskHeld, model.AdtySiteCommissionPendingCoverage}).
					Order("id DESC").
					Find(&priorComms).Error; err != nil {
					return err
				}
				if len(priorComms) == 0 || !priorComms[0].Rate.IsPositive() {
					return markSettled()
				}
				rate = priorComms[0].Rate
				for _, pc := range priorComms {
					net := pc.CommissionAmount.Sub(pc.ClawedUSD)
					if net.IsPositive() {
						priorSettledCap = priorSettledCap.Add(net)
					}
				}
				if !priorSettledCap.IsPositive() {
					return markSettled()
				}
				usedHistoricalRate = true
			}
			batchHash := adtyHourlyInt64BatchHash(eventIDs)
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
			if existingCount > 0 {
				return markSettled()
			}
			// GAP-P1-10: Cumulative-base exact rounding (scale=8) within the same
			// (site, hour_slot, inviter, invitee, rate) group so split batches match
			// a single combined batch with zero rounding drift.
			var priorRows []decimal.Decimal
			if err := tx.Model(&model.ReferralCommission{}).
				Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ? AND invitee_user_id = ? AND rate = ? AND hour_slot = ? AND status NOT IN ?",
					model.ReferralProgramSiteInvite, siteID, invite.InviterId, inviteeID, rate, hourSlot,
					[]string{model.AdtySiteCommissionClawedBack, model.ReferralCommissionStatusVoid}).
				Pluck("base_amount", &priorRows).Error; err != nil {
				return err
			}
			priorBase := decimal.Zero
			for _, b := range priorRows {
				priorBase = priorBase.Add(b)
			}
			priorGross := priorBase.Mul(rate).Round(8)
			cumGross := priorBase.Add(netUSD).Mul(rate).Round(8)
			rawComm := cumGross.Sub(priorGross)
			if usedHistoricalRate && rawComm.IsNegative() {
				existingNeg, negErr := getAdtyCommissionOffsetPendingNegativeTx(
					tx,
					model.AdtyCommissionOffsetScopeSiteInvite,
					fmt.Sprintf("sinv:%d:%d:%d", siteID, invite.InviterId, inviteeID),
				)
				if negErr != nil {
					return negErr
				}
				remainingCap := priorSettledCap.Sub(existingNeg)
				if !remainingCap.IsPositive() {
					rawComm = decimal.Zero
				} else if rawComm.Abs().GreaterThan(remainingCap) {
					rawComm = remainingCap.Neg().Round(8)
				}
			}
			var effective decimal.Decimal
			if rawComm.IsZero() {
				effective = decimal.Zero
			} else if rawComm.IsPositive() && affFound && !aff.SettlementEnabled {
				// Risk-frozen promoters must NOT consume cross-bucket PendingNegativeUSD before
				// owner review; otherwise voiding a fraudulent commission permanently erases debt.
				effective = rawComm.Round(8)
			} else {
				var offErr error
				effective, _, offErr = applySiteInviteCrossBucketOffsetTx(
					tx,
					siteID,
					invite.InviterId,
					inviteeID,
					rawComm,
				)
				if offErr != nil {
					return offErr
				}
			}
			if !effective.IsPositive() {
				return markSettled()
			}
			if affFound && !aff.SettlementEnabled {
				raw := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
					SiteId:             siteID,
					InviterId:          invite.InviterId,
					InviteeId:          inviteeID,
					TradeNo:            tradeNo,
					FaceUSD:            netUSD.Round(8),
					Rate:               rate,
					AmountUSD:          effective,
					Status:             model.AdtySiteCommissionRiskHeld,
					PendingCoverageCap: site.MarketingPolicy.PendingCoverageCap,
					ObservationDays:    0,
					CreatedAt:          now,
				})
				raw.HourSlot = hourSlot
				raw.SettlementBaseAmount = netUSD.Round(8)
				if err := tx.Create(&raw).Error; err != nil {
					return err
				}
			} else {
				raw := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
					SiteId:             siteID,
					InviterId:          invite.InviterId,
					InviteeId:          inviteeID,
					TradeNo:            tradeNo,
					FaceUSD:            netUSD.Round(8),
					Rate:               rate,
					AmountUSD:          effective,
					Status:             model.AdtySiteCommissionPendingCoverage,
					PendingCoverageCap: site.MarketingPolicy.PendingCoverageCap,
					ObservationDays:    0,
					CreatedAt:          now,
				})
				raw.HourSlot = hourSlot
				raw.SettlementBaseAmount = netUSD.Round(8)
				if err := tx.Create(&raw).Error; err != nil {
					return err
				}
				if err := coverAdtySiteInviteCommissionTx(tx, int64(raw.Id), time.Unix(now, 0), false); err != nil {
					return err
				}
			}
			if err := markSettled(); err != nil {
				return err
			}
			didSettle = true
			return nil
		})
		if txErr != nil {
			common.SysError(common.LogText("site invite hourly settle site=%d user=%d slot=%s: %s", siteID, inviteeID, hourSlot, txErr.Error()))
			if firstErr == nil {
				firstErr = txErr
			}
			continue
		}
		if didSettle {
			settledCount++
		}
	}
	return settledCount, firstErr
}

// ReleaseSiteInviteRiskHeldCommission transitions one risk-held subsite invite commission to pending_coverage
// (with 0 observation days) and immediately attempts wallet coverage.
func ReleaseSiteInviteRiskHeldCommission(siteID, ownerID int, commissionID int64, reason, ip, ua string) error {
	if siteID <= 0 || ownerID <= 0 || commissionID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	return model.DB.Transaction(func(tx *gorm.DB) error {
		site, err := verifyOwnerSiteActiveOrClosingTx(tx, siteID, ownerID)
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
		row := rawRow.ToAdtySiteInviteCommission()
		if row.Status != model.AdtySiteCommissionRiskHeld && row.Status != model.AdtySiteCommissionCovered {
			return common.NewMessage("Only risk-held or covered commissions can be released")
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: site.Id, AccountID: row.InviterId}); err != nil {
			return err
		}
		if row.Status == model.AdtySiteCommissionCovered {
			nowUnix := time.Now().Unix()
			updates := map[string]any{
				"status":           model.AdtySiteCommissionAvailable,
				"observation_days": int64(0),
			}
			if row.AvailableAt <= 0 {
				updates["available_at"] = nowUnix
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(updates).Error; err != nil {
				return err
			}
			return recordSiteReferralAuditTx(
				tx, site.Id, "commission_risk_release", row.InviterId, ownerID, reason, ip, ua,
				map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionCovered, "amount_usd": row.AmountUSD.String()},
				map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionAvailable, "amount_usd": row.AmountUSD.String()},
			)
		}
		// Pre-lock site wallets (earnings -> margin) BEFORE AdtyCommissionOffset to match canonical Lock Order #3/#8.
		if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
			return err
		}
		effective, offsetApplied, offErr := applySiteInviteCrossBucketOffsetTx(tx, site.Id, row.InviterId, row.InviteeId, row.AmountUSD)
		if offErr != nil {
			return offErr
		}
		if !effective.IsPositive() {
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
				"status":           model.AdtySiteCommissionClawedBack,
				"clawed_usd":       row.AmountUSD,
				"observation_days": int64(0),
			}).Error; err != nil {
				return err
			}
			return recordSiteReferralAuditTx(
				tx, site.Id, "commission_risk_release", row.InviterId, ownerID, reason, ip, ua,
				map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionRiskHeld, "amount_usd": row.AmountUSD.String()},
				map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionClawedBack, "effective_usd": "0", "offset_applied": offsetApplied.String()},
			)
		}
		updates := map[string]any{
			"status":           model.AdtySiteCommissionPendingCoverage,
			"observation_days": int64(0),
		}
		if offsetApplied.IsPositive() {
			updates["clawed_usd"] = row.ClawedUSD.Add(offsetApplied).Round(8)
		}
		if row.PendingCoverageCap == nil && site.MarketingPolicy.PendingCoverageCap != nil {
			updates["pending_coverage_cap"] = site.MarketingPolicy.PendingCoverageCap
		}
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(updates).Error; err != nil {
			return err
		}
		if err := coverAdtySiteInviteCommissionTx(tx, row.Id, time.Now(), true); err != nil {
			return err
		}
		var afterRaw model.ReferralCommission
		if err := tx.First(&afterRaw, row.Id).Error; err != nil {
			return err
		}
		after := afterRaw.ToAdtySiteInviteCommission()
		if after.Status == model.AdtySiteCommissionCovered {
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", after.Id).Update("status", model.AdtySiteCommissionAvailable).Error; err != nil {
				return err
			}
			after.Status = model.AdtySiteCommissionAvailable
		}
		return recordSiteReferralAuditTx(
			tx, site.Id, "commission_risk_release", row.InviterId, ownerID, reason, ip, ua,
			map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionRiskHeld, "amount_usd": row.AmountUSD.String()},
			map[string]any{"commission_id": row.Id, "status": after.Status, "amount_usd": effective.String(), "offset_applied": offsetApplied.String()},
		)
	})
}

// VoidSiteInviteRiskHeldCommission permanently voids one risk-held subsite invite commission.
func VoidSiteInviteRiskHeldCommission(siteID, ownerID int, commissionID int64, reason, ip, ua string) error {
	if siteID <= 0 || ownerID <= 0 || commissionID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	return model.DB.Transaction(func(tx *gorm.DB) error {
		site, err := verifyOwnerSiteActiveOrClosingTx(tx, siteID, ownerID)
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
		row := rawRow.ToAdtySiteInviteCommission()
		if row.Status != model.AdtySiteCommissionRiskHeld && row.Status != model.AdtySiteCommissionCovered {
			return common.NewMessage("Only risk-held or covered commissions can be voided")
		}
		beforeStatus := row.Status
		if row.Status == model.AdtySiteCommissionCovered {
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: site.Id, AccountID: row.InviterId}); err != nil {
				return err
			}
			if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
				return err
			}
			holdTotal := row.EarningsHoldUSD.Add(row.MarginHoldUSD).Round(8)
			if holdTotal.IsPositive() {
				if err := consumeSiteCommissionHoldTx(tx, &row, holdTotal, true, fmt.Sprintf("owner-risk-void:%d", row.Id)); err != nil {
					return err
				}
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
				"status":            model.AdtySiteCommissionClawedBack,
				"clawed_usd":        row.AmountUSD,
				"covered_usd":       decimal.Zero,
				"earnings_hold_usd": decimal.Zero,
				"margin_hold_usd":   decimal.Zero,
			}).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
				"status":     model.AdtySiteCommissionClawedBack,
				"clawed_usd": row.AmountUSD,
			}).Error; err != nil {
				return err
			}
		}
		return recordSiteReferralAuditTx(
			tx, site.Id, "commission_risk_void", row.InviterId, ownerID, reason, ip, ua,
			map[string]any{"commission_id": row.Id, "status": beforeStatus, "amount_usd": row.AmountUSD.String()},
			map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionClawedBack, "clawed_usd": row.AmountUSD.String()},
		)
	})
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
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: site.Id, AccountID: row.InviterId}); err != nil {
			return err
		}
		if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
			return err
		}
		beforeStatus := row.Status
		effective := row.AmountUSD
		offsetApplied := decimal.Zero
		if row.Status == model.AdtySiteCommissionRiskHeld {
			var offErr error
			effective, offsetApplied, offErr = applySiteInviteCrossBucketOffsetTx(tx, site.Id, row.InviterId, row.InviteeId, row.AmountUSD)
			if offErr != nil {
				return offErr
			}
			if !effective.IsPositive() {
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
					map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionClawedBack, "effective_usd": "0", "offset_applied": offsetApplied.String()},
					model.AuditResultSuccess)
				if auditErr != nil {
					return auditErr
				}
				if err := recordSiteReferralAuditTx(tx, site.Id, "commission_closed_release", row.InviterId, adminID, reason, ip, ua,
					map[string]any{"commission_id": row.Id, "status": beforeStatus},
					map[string]any{"commission_id": row.Id, "status": model.AdtySiteCommissionClawedBack, "offset_applied": offsetApplied.String()}); err != nil {
					return err
				}
				return recordReferralAuditTx(tx, "site_invite_commission_release", row.InviterId, 0, adminID, reason, ip, ua,
					map[string]any{"commission_id": row.Id, "site_id": site.Id, "status": beforeStatus},
					map[string]any{"commission_id": row.Id, "site_id": site.Id, "status": model.AdtySiteCommissionClawedBack})
			}
			updates := map[string]any{
				"status":           model.AdtySiteCommissionPendingCoverage,
				"observation_days": int64(0),
			}
			if offsetApplied.IsPositive() {
				updates["clawed_usd"] = row.ClawedUSD.Add(offsetApplied).Round(8)
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(updates).Error; err != nil {
				return err
			}
		}
		if row.Status != model.AdtySiteCommissionCovered {
			if err := coverAdtySiteInviteCommissionTx(tx, row.Id, time.Now(), true); err != nil {
				return err
			}
		}
		var afterRaw model.ReferralCommission
		if err := tx.First(&afterRaw, row.Id).Error; err != nil {
			return err
		}
		after := afterRaw.ToAdtySiteInviteCommission()
		if after.Status == model.AdtySiteCommissionCovered {
			nowUnix := time.Now().Unix()
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", after.Id).Updates(map[string]any{
				"status":           model.AdtySiteCommissionAvailable,
				"observation_days": int64(0),
				"available_at":     nowUnix,
			}).Error; err != nil {
				return err
			}
			after.Status = model.AdtySiteCommissionAvailable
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
		beforeStatus := row.Status
		now := time.Now()
		finalStatus := model.AdtySiteCommissionClawedBack
		newClawed := row.AmountUSD
		if row.Status == model.AdtySiteCommissionRiskHeld {
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
				"status":     finalStatus,
				"clawed_usd": newClawed,
			}).Error; err != nil {
				return err
			}
		} else if row.Status == model.AdtySiteCommissionCovered {
			// R9-P1-06: Closed-site covered commissions (e.g. affiliate settlement_enabled=false)
			// must be voidable by platform admins, releasing any held owner wallet funds back
			// so margin refunds and archived owner deletion are never permanently deadlocked.
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: site.Id, AccountID: row.InviterId}); err != nil {
				return err
			}
			if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
				return err
			}
			holdTotal := row.EarningsHoldUSD.Add(row.MarginHoldUSD).Round(8)
			if holdTotal.IsPositive() {
				if err := consumeSiteCommissionHoldTx(tx, &row, holdTotal, true, fmt.Sprintf("closed-void:%d", row.Id)); err != nil {
					return err
				}
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
				"status":            finalStatus,
				"clawed_usd":        newClawed,
				"covered_usd":       decimal.Zero,
				"earnings_hold_usd": decimal.Zero,
				"margin_hold_usd":   decimal.Zero,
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
				finalStatus = model.AdtySiteCommissionAvailable
				if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
					"status":           finalStatus,
					"clawed_usd":       newClawed,
					"observation_days": int64(0),
					"covered_at":       now.Unix(),
					"available_at":     now.Unix(),
				}).Error; err != nil {
					return err
				}
			} else {
				if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
					"status":     finalStatus,
					"clawed_usd": newClawed,
				}).Error; err != nil {
					return err
				}
			}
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

// resolveClosedSiteCommissionShortfallAnomalyTx closes any open/reviewing
// closed_site_commission_shortfall disposition once the underlying closed-site
// invite commission reaches a terminal or available state (R5-C1-01).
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
	if len(note) > 255 {
		note = note[:255]
	}
	return tx.Model(&model.AdtyAnomalyDisposition{}).
		Where("kind = ? AND ref = ? AND status IN ?", "closed_site_commission_shortfall", ref, []string{"open", "reviewing"}).
		Updates(map[string]any{
			"status":      "resolved",
			"operator_id": adminID,
			"note":        note,
		}).Error
}

// ReleaseAdtySiteInviteCommissions marks covered rows available after observation.
// Affiliates with settlement frozen on their site are skipped until restored.
// It does not credit personal quota or a second commission account.
func ReleaseAdtySiteInviteCommissions(now time.Time) error {
	query := model.DB.Model(&model.ReferralCommission{}).
		Where("program_kind = ? AND status = ? AND available_at > 0 AND available_at <= ?", model.ReferralProgramSiteInvite, model.AdtySiteCommissionCovered, now.Unix())
	hasAffiliateTable, err := model.AdtyTableExists(model.DB, &model.ReferralAffiliate{})
	if err != nil {
		return err
	}
	if hasAffiliateTable {
		query = query.Where(
			"NOT EXISTS (SELECT 1 FROM referral_affiliates a WHERE a.site_id = referral_commissions.site_id AND a.user_id = referral_commissions.affiliate_user_id AND a.settlement_enabled = ?)",
			false,
		)
	}
	return query.Update("status", model.AdtySiteCommissionAvailable).Error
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
