package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var errGiftGuaranteeShort = errors.New("site gift guarantee is not covered")

// adtyNotifyGiftFulfillmentPending notifies the site owner and Root that a
// verified payment left a site-funded gift in 待履约.
func adtyNotifyGiftFulfillmentPending(ext *model.PaymentOrder) {
	if ext == nil {
		return
	}
	tradeNo := ext.TradeNo
	adtyNotifyRootAdmins(func(lang string) (string, string) {
		if stringsHasZH(lang) {
			return "赠金待履约", "订单 " + tradeNo + " 本金已入账，站长赠金尚未取得足额保障，已记为待履约，暂不可消费。"
		}
		return "Gift pending fulfillment", "Order " + tradeNo + " credited the principal, but the site gift is not yet fully guaranteed and cannot be spent."
	})
	site, err := GetAdtySite(ext.SiteId)
	if err != nil || site == nil || site.OwnerUserId <= 0 {
		return
	}
	var owner model.User
	if err := model.DB.Select("id", "email", "setting", "status").First(&owner, site.OwnerUserId).Error; err != nil {
		common.SysLog(common.LogText("gift fulfillment: load owner %d: %s", site.OwnerUserId, err.Error()))
		return
	}
	setting := owner.GetSetting()
	subject, content := "Gift pending fulfillment", "Order "+tradeNo+" credited the principal, but the site gift is not yet fully guaranteed and cannot be spent."
	if stringsHasZH(notifyDeliveryLanguage(setting)) {
		subject, content = "赠金待履约", "订单 "+tradeNo+" 本金已入账，站长赠金尚未取得足额保障，已记为待履约，暂不可消费。"
	}
	if err := NotifyUser(owner.Id, owner.Email, setting, dto.NewNotify(dto.NotifyTypeChannelUpdate, subject, content, nil)); err != nil {
		common.SysLog(common.LogText("gift fulfillment: notify owner %d: %s", owner.Id, err.Error()))
	}
}

// adtyNotifyGiftFulfillmentFulfilled tells the customer that a 待履约 gift was
// finally paid out after the site topped up its guarantee.
func adtyNotifyGiftFulfillmentFulfilled(row *model.AdtyGiftFulfillment, quota int64) {
	if row == nil || quota <= 0 {
		return
	}
	usd := decimal.NewFromInt(quota).Div(common.QuotaPerUnitDecimal()).Round(2).StringFixed(2)
	var customer model.User
	if err := model.DB.Select("id", "email", "setting", "status").First(&customer, row.UserId).Error; err != nil {
		common.SysLog(common.LogText("gift fulfillment: load customer %d: %s", row.UserId, err.Error()))
		return
	}
	setting := customer.GetSetting()
	subject := "Gift fulfilled"
	content := "The recharge bonus for order " + row.TradeNo + " has been credited: +" + usd + " USD (" + strconv.FormatInt(quota, 10) + " quota)."
	if stringsHasZH(notifyDeliveryLanguage(setting)) {
		subject = "赠金已履约"
		content = "订单 " + row.TradeNo + " 的充值赠金已到账：+" + usd + " USD（" + strconv.FormatInt(quota, 10) + " 额度）。"
	}
	if err := NotifyUser(customer.Id, customer.Email, setting, dto.NewNotify(dto.NotifyTypeChannelUpdate, subject, content, nil)); err != nil {
		common.SysLog(common.LogText("gift fulfillment: notify customer %d: %s", customer.Id, err.Error()))
	}
}

func stringsHasZH(lang string) bool {
	return len(lang) >= 2 && (lang == "zh-CN" || lang == "zh" || lang == "zhCN" || (len(lang) >= 2 && (lang[0] == 'z' || lang[0] == 'Z') && (lang[1] == 'h' || lang[1] == 'H')))
}

func isAdtySiteClosedTx(tx *gorm.DB, siteID int) (bool, error) {
	if tx == nil || siteID <= 0 {
		return false, nil
	}
	hasSiteTable, err := model.AdtyTableExists(tx, &model.AdtySite{})
	if err != nil || !hasSiteTable {
		return false, err
	}
	var siteStatus string
	if err := tx.Model(&model.AdtySite{}).Select("status").Where("id = ?", siteID).Limit(1).Scan(&siteStatus).Error; err != nil {
		return false, err
	}
	return siteStatus == model.AdtySiteStatusClosed, nil
}

func prepareTopUpGiftOnCreditTx(tx *gorm.DB, ext *model.PaymentOrder, priorStatus string, facts model.AdtyPaymentFacts) (int64, error) {
	totalBonus := topUpBonusQuota(ext)
	if tx == nil || ext == nil || totalBonus <= 0 {
		return totalBonus, nil
	}
	nonPending := priorStatus == common.TopUpStatusExpired || priorStatus == model.TopUpStatusCanceled || priorStatus == common.TopUpStatusFailed || priorStatus == model.TopUpStatusReplaced
	nowUnix := time.Now().Unix()
	// R3-013: Apply A.8 late-payment timing rules both after cancel/expiry and during the
	// pending expiry buffer (ExpireAt already elapsed or verified payment timestamp >= ExpireAt),
	// covering both subsite orders (SiteId > 0) and main-site bonus orders (SiteId == 0).
	latePending := priorStatus == common.TopUpStatusPending && ext.ExpireAt > 0 &&
		(nowUnix >= ext.ExpireAt || (facts.PaidTimeVerified && facts.PaidAt >= ext.ExpireAt))
	if !nonPending && !latePending {
		return totalBonus, nil
	}
	var giftQuota int64
	bonus := decimal.Zero
	if ext.SiteId > 0 {
		bonus = adtyBonusUSDForSite(ext)
		if !bonus.IsPositive() {
			return totalBonus, nil
		}
		var err error
		giftQuota, err = siteGiftBonusQuota(ext)
		if err != nil {
			return 0, err
		}
	} else {
		if !ext.BonusUSD.IsPositive() {
			return totalBonus, nil
		}
		giftQuota = totalBonus
	}
	if giftQuota <= 0 {
		return totalBonus, nil
	}
	grantedWithoutWithheld := totalBonus - giftQuota
	if grantedWithoutWithheld < 0 {
		grantedWithoutWithheld = 0
	}
	if ext.ExpireAt > 0 && facts.PaidTimeVerified && facts.PaidAt >= ext.ExpireAt {
		if priorStatus == common.TopUpStatusPending && ext.SiteId > 0 {
			if err := ReleaseAdtySiteGiftTx(tx, ext); err != nil {
				return 0, err
			}
		}
		if err := tx.Model(&model.PaymentOrder{}).Where("id = ?", ext.Id).Update("gift_fulfillment_status", model.AdtyGiftFulfillmentCanceled).Error; err != nil {
			return 0, err
		}
		ext.GiftFulfillmentStatus = model.AdtyGiftFulfillmentCanceled
		return grantedWithoutWithheld, nil
	}
	// DEC-NEW-01 (Option A): When a subsite is already formally closed and the order no longer
	// holds an active full gift reserve, credit 100% of the paid principal to the main site and
	// directly cancel the gift with an explicit closed-site audit record instead of debiting the
	// closed subsite or creating a deadlocked pending / pending_review row.
	if ext.SiteId > 0 {
		siteClosed, err := isAdtySiteClosedTx(tx, ext.SiteId)
		if err != nil {
			return 0, err
		}
		if siteClosed {
			if priorStatus == common.TopUpStatusPending && ext.ExpireAt > 0 && (!facts.PaidTimeVerified || facts.PaidAt <= 0) {
				if err := ReleaseAdtySiteGiftTx(tx, ext); err != nil {
					return 0, err
				}
			}
			held, err := netGiftHoldTx(tx, ext.SiteId, ext.TradeNo)
			if err != nil {
				return 0, err
			}
			if held.LessThan(bonus) {
				if held.IsPositive() {
					if err := ReleaseAdtySiteGiftTx(tx, ext); err != nil {
						return 0, err
					}
				}
				const cancelReason = "canceled: subsite already closed without active gift reserve"
				if err := upsertGiftFulfillmentTx(tx, ext, giftQuota, model.AdtyGiftFulfillmentCanceled, "canceled_site_closed", cancelReason); err != nil {
					return 0, err
				}
				if err := tx.Model(&model.PaymentOrder{}).Where("id = ?", ext.Id).Update("gift_fulfillment_status", model.AdtyGiftFulfillmentCanceled).Error; err != nil {
					return 0, err
				}
				ext.GiftFulfillmentStatus = model.AdtyGiftFulfillmentCanceled
				opParams := map[string]any{"trade_no": ext.TradeNo}
				if ext.UserId > 0 {
					opParams["customer_id"] = ext.UserId
				}
				if _, err := appendAdtyGiftOfficialAuditWithParamsTx(tx, max(facts.OperatorId, 0), ext.SiteId, ext.TradeNo,
					"adty.gift.fulfillment.cancel", cancelReason, opParams,
					map[string]any{"site_id": ext.SiteId, "site_status": model.AdtySiteStatusClosed},
					map[string]any{
						"trade_no":  ext.TradeNo,
						"site_id":   ext.SiteId,
						"status":    model.AdtyGiftFulfillmentCanceled,
						"bonus_usd": ext.BonusUSD.String(),
						"quota":     0,
						"reason":    cancelReason,
					}); err != nil {
					return 0, err
				}
				return grantedWithoutWithheld, nil
			}
		}
	}
	// ISS-R1-0009 / R3-013: Payments completed after cancel/expiry (or after ExpireAt while pending)
	// require verified payment effective-time evidence inside the order window before auto-granting gifts.
	if ext.ExpireAt > 0 {
		if !facts.PaidTimeVerified || facts.PaidAt <= 0 {
			if priorStatus == common.TopUpStatusPending && ext.SiteId > 0 {
				if err := ReleaseAdtySiteGiftTx(tx, ext); err != nil {
					return 0, err
				}
			}
			reason := "payment completed after cancel or expiry without verified payment timestamp; pending manual review"
			if err := upsertGiftFulfillmentTx(tx, ext, giftQuota, model.AdtyGiftFulfillmentPendingReview, "pending_review", reason); err != nil {
				return 0, err
			}
			if err := tx.Model(&model.PaymentOrder{}).Where("id = ?", ext.Id).Update("gift_fulfillment_status", model.AdtyGiftFulfillmentPendingReview).Error; err != nil {
				return 0, err
			}
			ext.GiftFulfillmentStatus = model.AdtyGiftFulfillmentPendingReview
			return grantedWithoutWithheld, nil
		}
	}
	// Main-site bonus (SiteId == 0) has verified on-time payment evidence and needs no site guarantee.
	if ext.SiteId <= 0 {
		return totalBonus, nil
	}
	held, err := netGiftHoldTx(tx, ext.SiteId, ext.TradeNo)
	if err != nil {
		return 0, err
	}
	if !held.LessThan(bonus) {
		return totalBonus, nil
	}
	if err := reacquireAdtySiteGiftTx(tx, ext); err != nil {
		if !errors.Is(err, errGiftGuaranteeShort) && !errors.Is(err, ErrAdtySiteWalletInsufficient) {
			return 0, err
		}
		if err := upsertGiftFulfillmentTx(tx, ext, giftQuota, model.AdtyGiftFulfillmentPending, "pending", err.Error()); err != nil {
			return 0, err
		}
		if err := tx.Model(&model.PaymentOrder{}).Where("id = ?", ext.Id).Update("gift_fulfillment_status", model.AdtyGiftFulfillmentPending).Error; err != nil {
			return 0, err
		}
		ext.GiftFulfillmentStatus = model.AdtyGiftFulfillmentPending
		return grantedWithoutWithheld, nil
	}
	if err := tx.Model(&model.PaymentOrder{}).Where("id = ?", ext.Id).Updates(map[string]any{
		"gift_reserve_source":     ext.GiftReserveSource,
		"gift_reserve_earning":    ext.GiftReserveEarning,
		"gift_reserve_margin":     ext.GiftReserveMargin,
		"gift_fulfillment_status": "",
	}).Error; err != nil {
		return 0, err
	}
	return totalBonus, nil
}

func topUpBonusQuota(ext *model.PaymentOrder) int64 {
	if ext == nil {
		return 0
	}
	bonus := ext.CreditQuota - ext.FaceQuota()
	if bonus < 0 {
		return 0
	}
	return bonus
}

func siteGiftBonusQuota(ext *model.PaymentOrder) (int64, error) {
	if ext == nil {
		return 0, nil
	}
	bonus := adtyBonusUSDForSite(ext)
	if !bonus.IsPositive() {
		return 0, nil
	}
	quota, err := common.WalletQuotaFromDecimalStrict(bonus.Mul(common.QuotaPerUnitDecimal()).Floor())
	if err != nil {
		return 0, err
	}
	return int64(quota), nil
}

// adtyGiftNetHoldTypes is the typelist for remaining site-gift guarantee hold.
// gift_spend and gift_release both carry a negative HoldDelta.
func adtyGiftNetHoldTypes() []string {
	return []string{"gift_reserve", "gift_release", "gift_spend"}
}

func netGiftHoldTx(tx *gorm.DB, siteID int, tradeNo string) (decimal.Decimal, error) {
	var rows []model.AdtySiteWalletLedger
	if err := tx.Where("site_id = ? AND ref_type = ? AND ref_id = ? AND type IN ?",
		siteID, "topup", tradeNo, adtyGiftNetHoldTypes()).
		Find(&rows).Error; err != nil {
		return decimal.Zero, err
	}
	held := decimal.Zero
	for _, row := range rows {
		held = held.Add(row.HoldDelta)
	}
	return held, nil
}

func adtyProportionalGiftUSD(siteBonus decimal.Decimal, reclaimed, totalBonusQuota int64) decimal.Decimal {
	if reclaimed <= 0 || !siteBonus.IsPositive() {
		return decimal.Zero
	}
	if totalBonusQuota <= 0 || reclaimed >= totalBonusQuota {
		return siteBonus
	}
	return siteBonus.Mul(decimal.NewFromInt(reclaimed)).Div(decimal.NewFromInt(totalBonusQuota)).RoundFloor(8)
}

func adtyCompletedManualRefundBonusStatsTx(tx *gorm.DB, ext *model.PaymentOrder) (hasRows bool, prevReclaimed, cumReclaimed int64, err error) {
	if tx == nil || ext == nil || ext.TradeNo == "" {
		return false, 0, 0, nil
	}
	hasRefundTable, err := model.AdtyTableExists(tx, &model.AdtyManualRefund{})
	if err != nil {
		return false, 0, 0, err
	}
	if !hasRefundTable {
		return false, 0, 0, nil
	}
	var rows []model.AdtyManualRefund
	if err := tx.Where("trade_no = ? AND status = ?", ext.TradeNo, model.AdtyManualRefundStatusCompleted).Find(&rows).Error; err != nil {
		return false, 0, 0, err
	}
	if len(rows) == 0 {
		return false, 0, 0, nil
	}
	for _, r := range rows {
		cumReclaimed += max(r.BonusDeductedQuota, 0)
	}
	step := min(cumReclaimed, max(ext.RefundBonusQuota, 0))
	prevReclaimed = cumReclaimed - step
	return true, prevReclaimed, cumReclaimed, nil
}

func reacquireAdtySiteGiftTx(tx *gorm.DB, ext *model.PaymentOrder) error {
	return reacquireAdtySiteGiftAmountTx(tx, ext, adtyBonusUSDForSite(ext))
}

func reacquireAdtySiteGiftAmountTx(tx *gorm.DB, ext *model.PaymentOrder, bonus decimal.Decimal) error {
	if tx == nil || ext == nil || ext.SiteId <= 0 {
		return errGiftGuaranteeShort
	}
	maxBonus := adtyBonusUSDForSite(ext)
	if !bonus.IsPositive() || bonus.GreaterThan(maxBonus) {
		bonus = maxBonus
	}
	if !bonus.IsPositive() {
		return errGiftGuaranteeShort
	}
	if err := ensureAdtySiteWalletsTx(tx, ext.SiteId); err != nil {
		return err
	}
	// Pre-lock earnings -> margin BEFORE ownerEarningsWalletTx locks AdtyCommissionOffset (Lock Order #3/#8).
	if err := preLockAdtySiteWalletsTx(tx, ext.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
		return err
	}
	var earning model.AdtySiteWallet
	if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", ext.SiteId, model.AdtySiteWalletEarnings).First(&earning).Error; err != nil {
		return err
	}
	held, err := netGiftHoldTx(tx, ext.SiteId, ext.TradeNo)
	if err != nil {
		return err
	}
	if held.IsNegative() {
		held = decimal.Zero
	}
	needed := bonus.Sub(held)
	if !needed.IsPositive() {
		return nil
	}
	if siteClosed, err := isAdtySiteClosedTx(tx, ext.SiteId); err != nil {
		return err
	} else if siteClosed {
		return errGiftGuaranteeShort
	}
	if held, err := adtySiteNewFundingHeldTx(tx, ext.SiteId); err != nil {
		return err
	} else if held {
		// Preserve the verified principal payment and leave the unfunded gift
		// pending; a hold must not turn this into a failed payment callback.
		return errGiftGuaranteeShort
	}
	owner, ownerErr := model.ResolveAdtySiteFinancialOwnerTx(tx, ext.SiteId, ext.SiteOwnerUserId)
	if ownerErr != nil {
		return ownerErr
	}
	fromEarning, _, availErr := ownerEarningsWalletTx(tx, ext.SiteId, owner, &earning)
	if availErr != nil {
		return availErr
	}
	if fromEarning.GreaterThan(needed) {
		fromEarning = needed
	}
	if fromEarning.IsNegative() {
		fromEarning = decimal.Zero
	}
	rest := needed.Sub(fromEarning)
	fromMargin := decimal.Zero
	if rest.IsPositive() {
		marginAllowed, authErr := adty_setting.SiteBonusMarginFillAllowedStrictTx(tx, ext.SiteId)
		if authErr != nil {
			return authErr
		}
		if !marginAllowed {
			return errGiftGuaranteeShort
		}
		var margin model.AdtySiteWallet
		if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", ext.SiteId, model.AdtySiteWalletMargin).First(&margin).Error; err != nil {
			return err
		}
		uncoveredNeg, negErr := adtyMarginUncoveredNegativeTx(tx, ext.SiteId, true)
		if negErr != nil {
			return negErr
		}
		allowed := AdtyMarginNewDraw(AdtyMarginDrawInput{TierUSD: margin.CycleTierUSD, Balance: margin.Balance, Used: margin.CycleUsedUSD, Frozen: margin.FrozenUSD, ExcessFrozen: margin.ExcessFrozenUSD, UncoveredNegative: uncoveredNeg})
		if rest.GreaterThan(allowed) {
			return errGiftGuaranteeShort
		}
		fromMargin = rest
	}
	// Official snapshot used later by ReleaseAdtySiteGiftTx. Capture the
	// pre-increment base now so a shortfall top-up can add this reservation
	// onto the original official total instead of replacing it.
	addToExisting := held.IsPositive()
	origEarning, origMargin := ext.GiftReserveEarning, ext.GiftReserveMargin
	if addToExisting && !origEarning.IsPositive() && !origMargin.IsPositive() {
		heldEarning, heldMargin, err := netGiftHoldByKindTx(tx, ext.SiteId, ext.TradeNo)
		if err != nil {
			return err
		}
		origEarning, origMargin = heldEarning, heldMargin
	}
	key := "gift:" + ext.TradeNo
	already, err := adtyWalletIdempotencyExists(tx, key+":earn:reacquire", key+":margin:reacquire")
	if err != nil {
		return err
	}
	if fromEarning.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, ext.SiteId, model.AdtySiteWalletEarnings, decimal.Zero, AdtySiteWalletChange{
			Type: "gift_reserve", RefType: "topup", RefID: ext.TradeNo, IdempotencyKey: key + ":earn:reacquire",
			HoldDelta: fromEarning,
		}); err != nil {
			return err
		}
	}
	if fromMargin.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, ext.SiteId, model.AdtySiteWalletMargin, decimal.Zero, AdtySiteWalletChange{
			Type: "gift_reserve", RefType: "topup", RefID: ext.TradeNo, IdempotencyKey: key + ":margin:reacquire",
			HoldDelta: fromMargin,
		}); err != nil {
			return err
		}
	}
	if addToExisting {
		ext.GiftReserveEarning = origEarning.Add(fromEarning)
		ext.GiftReserveMargin = origMargin.Add(fromMargin)
	} else {
		// Full reacquire after cancel/expire: net hold is 0 because Release
		// already wrote gift_release. Set the snapshot to this reservation
		// only; do not add it onto a stale pre-release snapshot.
		ext.GiftReserveEarning = fromEarning
		ext.GiftReserveMargin = fromMargin
	}
	switch {
	case ext.GiftReserveEarning.IsPositive() && ext.GiftReserveMargin.IsPositive():
		ext.GiftReserveSource = "earning+margin"
	case ext.GiftReserveMargin.IsPositive():
		ext.GiftReserveSource = "margin"
	default:
		ext.GiftReserveSource = "earning"
	}
	if !already && (fromEarning.IsPositive() || fromMargin.IsPositive()) {
		if _, err := appendAdtyGiftOfficialAuditTx(tx, ext.UserId, ext.SiteId, ext.TradeNo, "adty.gift.reserve", "reacquire",
			map[string]any{"earning": "0", "margin": "0"},
			map[string]any{
				"trade_no": ext.TradeNo, "site_id": ext.SiteId, "bonus_usd": ext.BonusUSD.String(),
				"source":  ext.GiftReserveSource,
				"earning": fromEarning.String(), "margin": fromMargin.String(),
				"phase": "reacquire",
			}); err != nil {
			return err
		}
	}
	return nil
}

func upsertGiftFulfillmentTx(tx *gorm.DB, ext *model.PaymentOrder, bonusQuota int64, status, action, reason string) error {
	event, _ := common.Marshal(map[string]any{
		"at":      time.Now().Unix(),
		"action":  action,
		"reason":  reason,
		"source":  ext.GiftReserveSource,
		"earning": ext.GiftReserveEarning.String(),
		"margin":  ext.GiftReserveMargin.String(),
	})
	var existing model.AdtyGiftFulfillment
	lookup := tx.Where("trade_no = ?", ext.TradeNo).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return lookup.Error
	}
	if lookup.RowsAffected > 0 {
		if existing.Status == model.AdtyGiftFulfillmentPending || existing.Status == model.AdtyGiftFulfillmentPendingReview {
			if status == model.AdtyGiftFulfillmentCanceled {
				history := adtyGiftFulfillmentHistory(existing.History, map[string]any{
					"at":      time.Now().Unix(),
					"action":  action,
					"status":  status,
					"reason":  reason,
					"source":  ext.GiftReserveSource,
					"earning": ext.GiftReserveEarning.String(),
					"margin":  ext.GiftReserveMargin.String(),
				})
				return tx.Model(&existing).Updates(map[string]any{
					"status":  status,
					"reason":  reason,
					"history": history,
				}).Error
			}
			return nil
		}
		// A later official fulfillment or cancel is not overwritten here.
		return nil
	}
	row := &model.AdtyGiftFulfillment{
		TradeNo:         ext.TradeNo,
		UserId:          ext.UserId,
		SiteId:          ext.SiteId,
		BonusUSD:        ext.BonusUSD,
		BonusQuota:      bonusQuota,
		OriginalSource:  ext.GiftReserveSource,
		OriginalEarning: ext.GiftReserveEarning,
		OriginalMargin:  ext.GiftReserveMargin,
		Status:          status,
		Reason:          reason,
		History:         "[" + string(event) + "]",
	}
	return tx.Create(row).Error
}

// adtyGiftFulfillmentResumeLimit caps one resume sweep. Pending rows are rare
// (one per order paid after cancel/expiry while the guarantee was short), so one
// bounded batch is enough per top-up; the next top-up picks up whatever is left.
const adtyGiftFulfillmentResumeLimit = 100

// ResumePendingAdtyGiftFulfillments 兑现该站点所有「待履约」赠金。
//
// 待履约（pending）是「客户已实付、站长承诺、但保障不足被扣下」的那部分赠金
// （ISS-R4-0076）。它此前没有出口：只有全额退款会把它转成 canceled，导致客户
// 付了钱、平台记着欠、却永远不会到账。站长补足保证金后保障就有了，这里按
// trade_no 重跑 reacquireAdtySiteGiftTx 取回保障，再把当时扣下的额度补进客户
// 的余额与批次，状态转 fulfilled。
//
// 保障仍然不足时整笔跳过：不写额度、不改状态、不写批次，留待下次补足。
// 每笔各起一个事务，一笔失败不影响同一站点的其它笔，也不会重复发放
// ResumePendingAdtyGiftFulfillments retries pending gift fulfillments for a site
// (including siteID == 0 for main-site bonus orders after refund/transient pauses).
// （pending → fulfilled 的迁移在行锁内只发生一次）。
func ResumePendingAdtyGiftFulfillments(siteID int) (int, error) {
	if siteID < 0 || model.DB == nil {
		return 0, nil
	}
	count, _, err := retryGiftPage(context.Background(), siteID, 0, 0)
	return count, err
}

// Background maintenance scans the queue present at startup. Synchronous wallet
// operations still retry just one page to bound the latency of a top-up.
func retryScheduledGiftFulfillments(ctx context.Context, siteID int) error {
	if model.DB == nil {
		return nil
	}
	var lastID int64
	if err := model.DB.WithContext(ctx).Model(&model.AdtyGiftFulfillment{}).
		Where("site_id = ? AND status = ?", siteID, model.AdtyGiftFulfillmentPending).
		Select("COALESCE(MAX(id), 0)").Scan(&lastID).Error; err != nil {
		return err
	}
	for after := int64(0); after < lastID; {
		_, next, err := retryGiftPage(ctx, siteID, after, lastID)
		if err != nil || next == 0 {
			return err
		}
		after = next
	}
	return nil
}

func retryGiftPage(ctx context.Context, siteID int, after, lastID int64) (int, int64, error) {
	var rows []model.AdtyGiftFulfillment
	q := model.DB.WithContext(ctx).Select("id", "trade_no").
		Where("site_id = ? AND status = ? AND id > ?", siteID, model.AdtyGiftFulfillmentPending, after)
	if lastID > 0 {
		q = q.Where("id <= ?", lastID)
	}
	if err := q.Order("id").Limit(adtyGiftFulfillmentResumeLimit).Find(&rows).Error; err != nil || len(rows) == 0 {
		return 0, 0, err
	}
	fulfilled := 0
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return fulfilled, 0, err
		}
		done, err := fulfillPendingAdtyGiftFulfillment(rows[i].TradeNo)
		if err != nil {
			if !errors.Is(err, errGiftGuaranteeShort) && !errors.Is(err, ErrAdtySiteWalletInsufficient) {
				common.SysLog(common.LogText("gift fulfillment: resume %s: %s", rows[i].TradeNo, err.Error()))
			}
			continue
		}
		if done {
			fulfilled++
		}
	}
	return fulfilled, rows[len(rows)-1].Id, nil
}

// fulfillPendingAdtyGiftFulfillment 兑现一笔待履约赠金。返回 true 表示这一笔
// 本来 pending、这次兑现成功。保障不足时返回 errGiftGuaranteeShort，
// 调用方据此保持 pending。
func fulfillPendingAdtyGiftFulfillment(tradeNo string) (bool, error) {
	if tradeNo == "" || model.DB == nil {
		return false, nil
	}
	var notify model.AdtyGiftFulfillment
	var granted int64
	var auditEntry *model.AuditLog
	fulfilled := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// R3-003: Pre-read IDs unlocked, then acquire locks in canonical order:
		// AdtySite -> PaymentOrder -> User -> AdtyManualRefund -> AdtySiteWallet -> AdtyGiftFulfillment.
		var peek model.AdtyGiftFulfillment
		if err := tx.Select("id", "user_id", "site_id", "status").
			Where("trade_no = ? AND status = ?", tradeNo, model.AdtyGiftFulfillmentPending).
			Limit(1).Find(&peek).Error; err != nil {
			return err
		}
		if peek.Id == 0 {
			return nil
		}
		if peek.SiteId > 0 {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Where("id = ?", peek.SiteId).Limit(1).Find(&site).Error; err != nil {
				return err
			}
		}
		var ext model.PaymentOrder
		if err := model.AdtyLockForUpdate(tx).Where("trade_no = ? AND user_id = ?", tradeNo, peek.UserId).
			Limit(1).Find(&ext).Error; err != nil {
			return err
		}
		if ext.Id == 0 || ext.SiteId != peek.SiteId {
			return nil
		}
		// 本金已经全额退掉的单子不再补发：终结与部分退款按比例缩减由退款钩子
		// （cancelPendingGiftFulfillmentOnFullRefundTx）负责，这里对全额退款做兜底。
		if face := ext.FaceQuota(); face > 0 && ext.RefundQuota >= face {
			return nil
		}
		var user model.User
		if err := model.AdtyLockForUpdate(tx).Select("id", "site_id").Where("id = ?", peek.UserId).First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				var deletedUser model.User
				if uErr := tx.Unscoped().Select("id", "deleted_at").Where("id = ?", peek.UserId).Limit(1).Find(&deletedUser).Error; uErr == nil &&
					(deletedUser.Id == 0 || deletedUser.DeletedAt.Valid) {
					var locked model.AdtyGiftFulfillment
					if lErr := model.AdtyLockForUpdate(tx).
						Where("id = ? AND status = ?", peek.Id, model.AdtyGiftFulfillmentPending).
						First(&locked).Error; lErr != nil {
						if errors.Is(lErr, gorm.ErrRecordNotFound) {
							return nil
						}
						return lErr
					}
					cancelReason := "canceled: customer account deleted"
					nowUnix := time.Now().Unix()
					history := adtyGiftFulfillmentHistory(locked.History, map[string]any{
						"at":          nowUnix,
						"action":      "auto_cancel_deleted_user",
						"operator_id": 0,
						"status":      model.AdtyGiftFulfillmentCanceled,
						"reason":      cancelReason,
					})
					if cErr := tx.Model(&model.AdtyGiftFulfillment{}).
						Where("id = ? AND status = ?", locked.Id, model.AdtyGiftFulfillmentPending).
						Updates(map[string]any{
							"status":     model.AdtyGiftFulfillmentCanceled,
							"reason":     cancelReason,
							"history":    history,
							"updated_at": nowUnix,
						}).Error; cErr != nil {
						return cErr
					}
					if pErr := tx.Model(&model.PaymentOrder{}).
						Where("trade_no = ? AND gift_fulfillment_status IN ?", tradeNo, []string{model.AdtyGiftFulfillmentPending, model.AdtyGiftFulfillmentPendingReview}).
						Update("gift_fulfillment_status", model.AdtyGiftFulfillmentCanceled).Error; pErr != nil {
						return pErr
					}
					return nil
				}
			}
			return err
		}
		// Active H/U manual refunds hold the top-up under dispute, so pending
		// site gift fulfillment pauses until they settle or shrink (ISS-R1-0013).
		hasActiveRefund, err := model.HasActiveManualRefundOccupancyTx(tx, tradeNo)
		if err != nil {
			return err
		}
		if hasActiveRefund {
			return nil
		}
		externalOffset, err := model.AdtyExternalRefundOffsetForRowsTx(tx, &ext, nil)
		if err != nil {
			return err
		}
		if externalOffset > 0 {
			return nil
		}
		// NEW-P1-04 / Canonical Lock Order #6: pre-lock site wallets (earnings -> margin)
		// BEFORE locking adty_gift_fulfillments so concurrent gift/refund/settlement
		// transactions never invert site_wallets <-> gift_fulfillments.
		if ext.SiteId > 0 {
			if err := preLockAdtySiteWalletsTx(tx, ext.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
				return err
			}
		}
		var row model.AdtyGiftFulfillment
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND status = ?", peek.Id, model.AdtyGiftFulfillmentPending).
			Limit(1).Find(&row).Error; err != nil {
			return err
		}
		if row.Id == 0 {
			// 已兑现或已终结：重放的扫描不能再发一次。
			return nil
		}
		// 当时被扣下的正是「本单赠送额度 - 已发放额度」。pending 行记的 bonus
		// 额度是站长承诺额（可能已因部分退款缩小），本单赠送额度是实发上限，取小的那个才不会多发。
		owed := min(row.BonusQuota, topUpBonusQuota(&ext))
		if owed <= 0 {
			return nil
		}
		if ext.SiteId > 0 {
			targetBonusUSD := row.BonusUSD
			if !targetBonusUSD.IsPositive() {
				targetBonusUSD = adtyBonusUSDForSite(&ext)
			}
			if err := reacquireAdtySiteGiftAmountTx(tx, &ext, targetBonusUSD); err != nil {
				return err
			}
			// R5-053: Book site bonus expense in daily earnings upon actual deferred gift fulfillment.
			if targetBonusUSD.IsPositive() {
				if err := upsertAdtySiteEarningTx(tx, adtySiteEarningDayTx(tx), adtySiteEarningEntry{
					SiteId: ext.SiteId, SiteOwnerUserId: ext.SiteOwnerUserId, UserId: row.UserId, Kind: model.AdtySiteEarningBonus, Earning: targetBonusUSD.Neg(),
				}); err != nil {
					return err
				}
			}
		}
		before, err := model.AdtyCreditUserQuotaTx(tx, row.UserId, owed)
		if err != nil {
			return err
		}
		batchSiteID := row.SiteId
		if batchSiteID > 0 && user.SiteId == 0 {
			// R10-033: Customer migrated to main site after subsite close.
			batchSiteID = 0
		} else if batchSiteID > 0 {
			hasSiteTable, err := model.AdtyTableExists(tx, &model.AdtySite{})
			if err != nil {
				return err
			}
			if hasSiteTable {
				var siteStatus string
				if err := tx.Model(&model.AdtySite{}).Select("status").Where("id = ?", batchSiteID).Limit(1).Scan(&siteStatus).Error; err != nil {
					return err
				}
				if siteStatus == model.AdtySiteStatusClosed {
					batchSiteID = 0
				}
			}
		}
		if err := addAdtyGiftFulfilledBonusTx(tx, row.UserId, batchSiteID, tradeNo, owed); err != nil {
			return err
		}
		key := "gift-fulfill:" + common.Sha1([]byte(tradeNo))
		if err := model.InsertAdtyLedgerTx(tx, &model.AdtyBalanceLedger{
			UserId: row.UserId, DeltaQuota: owed, BalanceBefore: before, BalanceAfter: before + owed,
			Type: model.AdtyLedgerTypeGiftFulfillment, RefType: "topup", RefId: tradeNo,
			Reason: "site gift fulfilled after guarantee top-up", IdempotencyKey: &key,
		}); err != nil {
			return err
		}
		if err := tx.Model(&model.PaymentOrder{}).Where("id = ?", ext.Id).Updates(map[string]any{
			"gift_reserve_source":     ext.GiftReserveSource,
			"gift_reserve_earning":    ext.GiftReserveEarning,
			"gift_reserve_margin":     ext.GiftReserveMargin,
			"gift_fulfillment_status": model.AdtyGiftFulfillmentFulfilled,
		}).Error; err != nil {
			return err
		}
		history := adtyGiftFulfillmentHistory(row.History, map[string]any{
			"at": time.Now().Unix(), "action": "fulfilled", "quota": owed,
			"source": ext.GiftReserveSource, "earning": ext.GiftReserveEarning.String(), "margin": ext.GiftReserveMargin.String(),
		})
		if err := tx.Model(&model.AdtyGiftFulfillment{}).Where("id = ?", row.Id).Updates(map[string]any{
			"status": model.AdtyGiftFulfillmentFulfilled, "reason": "fulfilled after guarantee top-up", "history": history,
		}).Error; err != nil {
			return err
		}
		var auditErr error
		auditEntry, auditErr = appendAdtyGiftOfficialAuditTx(tx, row.UserId, row.SiteId, tradeNo, "adty.gift.fulfill",
			"guarantee top-up released the pending gift",
			map[string]any{"status": model.AdtyGiftFulfillmentPending, "quota": 0},
			map[string]any{
				"trade_no": tradeNo, "status": model.AdtyGiftFulfillmentFulfilled, "quota": owed,
				"source": ext.GiftReserveSource, "earning": ext.GiftReserveEarning.String(), "margin": ext.GiftReserveMargin.String(),
			})
		if auditErr != nil {
			return auditErr
		}
		fulfilled = true
		granted = owed
		notify = row
		return nil
	})
	if err != nil {
		return false, err
	}
	if auditEntry != nil {
		deliverAdtyCommittedAudit(*auditEntry)
	}
	if fulfilled {
		model.AdtySyncCreditUserQuotaCache(notify.UserId, granted, "gift fulfillment")
		adtyNotifyGiftFulfillmentFulfilled(&notify, granted)
	}
	return fulfilled, nil
}

// addAdtyGiftFulfilledBonusTx 把补发的赠金加回本单的 bonus 批次。
//
// 不能直接用 CreateAdtyFundBatchesTx：同一 (user, source) 已有批次时它是空操作，
// 补发的额度会从「Σ批次 == 余额」里漏掉，后续 gift_spend 按比例释放保障也就错了。
// 所以先按 source 把 original/remaining 一起加上；本单从未落过 bonus 批次
// （赠金被整笔扣下）时才新建。
func addAdtyGiftFulfilledBonusTx(tx *gorm.DB, userID, siteID int, source string, quota int64) error {
	if tx == nil || userID <= 0 || source == "" || quota <= 0 {
		return nil
	}
	res := tx.Model(&model.AdtyFundBatch{}).
		Where("user_id = ? AND source = ? AND kind = ? AND status <> ?", userID, source, model.AdtyFundBatchKindBonus, model.AdtyFundBatchStatusExpired).
		Updates(map[string]any{
			"original":  gorm.Expr("original + ?", quota),
			"remaining": gorm.Expr("remaining + ?", quota),
			"status":    model.AdtyFundBatchStatusActive,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		return nil
	}
	// 没有 bonus 批次：本单收钱时赠金被整笔扣下，当时只落了本金批次。
	// CreateAdtyFundBatchesTx 在这里不能用——它按 (user, source) 判重，
	// 本金批次在就算「已存在」直接返回，补发的额度会静默丢掉。
	siteIDPtr := siteID
	return tx.Create(&model.AdtyFundBatch{
		UserId:       userID,
		SiteId:       &siteIDPtr,
		Kind:         model.AdtyFundBatchKindBonus,
		GiftCategory: model.AdtyGiftCategoryPermanent,
		Status:       model.AdtyFundBatchStatusActive,
		Source:       source,
		Original:     quota,
		Remaining:    quota,
		CreatedAt:    common.GetTimestamp(),
	}).Error
}

// adtyGiftFulfillmentHistory appends one event to the row's JSON history.
func adtyGiftFulfillmentHistory(raw string, event map[string]any) string {
	body, err := common.Marshal(event)
	if err != nil {
		return raw
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return "[" + string(body) + "]"
	}
	if strings.HasSuffix(raw, "]") {
		return raw[:len(raw)-1] + "," + string(body) + "]"
	}
	return "[" + string(body) + "]"
}

func notifyPendingGiftFulfillmentAfterCredit(ext *model.PaymentOrder, _ int) {
	if ext == nil {
		return
	}
	if ext.IsOwnerMargin() && ext.SiteId > 0 {
		if _, err := ResumePendingAdtyGiftFulfillments(ext.SiteId); err != nil {
			common.SysLog(common.LogText("resume pending gift fulfillments after owner margin top-up site=%d: %s", ext.SiteId, err.Error()))
		}
		return
	}
	if ext.GiftFulfillmentStatus != model.AdtyGiftFulfillmentPending && ext.GiftFulfillmentStatus != model.AdtyGiftFulfillmentPendingReview {
		return
	}
	adtyNotifyGiftFulfillmentPending(ext)
}
