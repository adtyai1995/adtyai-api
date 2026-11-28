package model

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"maps"
	"time"
)

// CreateAdtyTopUp 在一个事务里插 top_ups 和扩展行。
func CreateAdtyTopUp(topUp *TopUp, ext *AdtyTopupOrder) error {
	return CreateAdtyTopUpWithPolicy(topUp, ext, nil, nil)
}

// Prepare runs before channel locks; validate runs after the existing referral
// identity locks. Callers must preserve configuration → channel → user order.
func CreateAdtyTopUpWithPolicy(topUp *TopUp, ext *AdtyTopupOrder, prepare, validate func(*gorm.DB) error) error {
	if topUp == nil || ext == nil || topUp.TradeNo == "" || topUp.TradeNo != ext.TradeNo {
		return errors.New("invalid adty topup order")
	}
	if !IsAdtyPaymentProvider(topUp.PaymentProvider) || topUp.PaymentProvider != ext.Provider {
		return ErrPaymentMethodMismatch
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if prepare != nil {
			if err := prepare(tx); err != nil {
				return err
			}
		}
		now := time.Now().Unix()
		if ext.Provider == PaymentProviderAdtyEpay && ext.ChannelId > 0 {
			if err := lockAdtyEpayDailyRoom(tx, ext.ChannelId, ext.Method, ext.PayAmount, now); err != nil {
				return err
			}
		}
		if AdtyBeforeTopUpCreateTx != nil {
			if err := AdtyBeforeTopUpCreateTx(tx, topUp, ext); err != nil {
				return err
			}
		}
		// R10-05: Freeze the current site financial owner before validate(tx)
		// (which may call ReserveAdtySiteGiftTx) so transferred sites never
		// attribute a new order's gift reserve to the legacy pre-handover owner.
		owner, err := CurrentAdtySiteFinancialOwnerTx(tx, ext.SiteId)
		if err != nil {
			return err
		}
		ext.SiteOwnerUserId = owner
		if validate != nil {
			if err := validate(tx); err != nil {
				return err
			}
		}
		if ext.MaxActivePending > 0 && topUp.Status == common.TopUpStatusPending {
			var pendingCount int64
			if ext.TeamId > 0 {
				pendingCount, err = CountTeamActivePendingAdtyTopUpsTx(tx, ext.TeamId, now)
			} else {
				ownerSiteID, scopeBusiness := 0, ""
				if ext.IsOwnerBusiness() {
					ownerSiteID, scopeBusiness = ext.SiteId, ext.Business
				}
				pendingCount, err = CountUserActivePendingAdtyTopUpsForBusinessTx(tx, topUp.UserId, scopeBusiness, ownerSiteID, now)
			}
			if err != nil {
				return err
			}
			if pendingCount >= int64(ext.MaxActivePending) {
				return ErrAdtyTooManyPendingOrders
			}
		}
		if err := tx.Create(topUp).Error; err != nil {
			return err
		}
		return tx.Create(ext).Error
	})
}

// UpdateAdtyTopupOrderFields 改扩展行的几个字段（下单后写回网关信息等）。
// 仅更新 last_query_at 时走无锁单调条件更新；修改 pay_url/expire_at 等结算字段时在事务内
// 锁定 top_ups 与 adty_topup_orders，拒绝覆盖已取消/已支付/已过期订单。
func UpdateAdtyTopupOrderFields(tradeNo string, fields map[string]any) error {
	if len(fields) == 0 {
		return nil
	}
	parseInt64 := func(raw any) (int64, bool) {
		switch v := raw.(type) {
		case int64:
			return v, true
		case int:
			return int64(v), true
		case int32:
			return int64(v), true
		case uint:
			return int64(v), true
		case uint32:
			return int64(v), true
		case uint64:
			return int64(v), true
		default:
			return 0, false
		}
	}
	if len(fields) == 1 {
		if rawTS, ok := fields["last_query_at"]; ok {
			ts, valid := parseInt64(rawTS)
			if !valid {
				return common.NewMessage("Invalid parameters")
			}
			return TouchAdtyTopupOrderLastQueryAt(tradeNo, ts)
		}
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		topUp, ext, err := lockAdtyTopUpTx(tx, tradeNo)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if topUp.Status != common.TopUpStatusPending || (ext.ExpireAt > 0 && now >= ext.ExpireAt) {
			return ErrTopUpStatusInvalid
		}
		updates := make(map[string]any, len(fields))
		maps.Copy(updates, fields)
		if rawTS, ok := updates["last_query_at"]; ok {
			ts, valid := parseInt64(rawTS)
			if !valid {
				return common.NewMessage("Invalid parameters")
			}
			if ts <= ext.LastQueryAt {
				delete(updates, "last_query_at")
			} else {
				updates["last_query_at"] = ts
			}
		}
		if len(updates) == 0 {
			return nil
		}
		return tx.Model(&AdtyTopupOrder{}).Where("id = ?", ext.Id).Updates(updates).Error
	})
}

// ListUserPendingAdtyTradeNos returns the user's still-payable order numbers.
func ListUserPendingAdtyTradeNos(userId int, ownerSiteID ...int) ([]string, error) {
	siteID := 0
	business := ""
	if len(ownerSiteID) > 0 && ownerSiteID[0] > 0 {
		siteID = ownerSiteID[0]
		business = AdtyBusinessOwnerSelfUseTopup
	}
	return ListUserPendingAdtyTradeNosForBusiness(userId, siteID, business)
}

func ListUserPendingAdtyTradeNosForBusiness(userId, ownerSiteID int, business string) ([]string, error) {
	var tradeNos []string
	query := DB.Table("adty_topup_orders AS a").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.user_id = ? AND t.status = ?", userId, common.TopUpStatusPending)
	query = adtyPendingBusinessScope(query, ownerSiteID, business)
	err := query.Order("a.id ASC").Pluck("a.trade_no", &tradeNos).Error
	return tradeNos, err
}

// CountUserActivePendingAdtyTopUpsForBusinessTx counts unexpired pending orders
// for a user within the business scope using the caller's transaction.
func CountUserActivePendingAdtyTopUpsForBusinessTx(tx *gorm.DB, userID int, business string, siteID int, now int64) (int64, error) {
	if tx == nil {
		tx = DB
	}
	var count int64
	query := tx.Table("adty_topup_orders AS a").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.user_id = ? AND t.status = ? AND a.expire_at > ?", userID, common.TopUpStatusPending, now)
	query = adtyPendingBusinessScope(query, siteID, business)
	err := query.Count(&count).Error
	return count, err
}

// CountUserActivePendingAdtyTopUps counts unexpired pending orders for a user within the business scope.
func CountUserActivePendingAdtyTopUps(userId int, now int64, ownerSiteID int, business string) (int64, error) {
	return CountUserActivePendingAdtyTopUpsForBusinessTx(DB, userId, business, ownerSiteID, now)
}

// CountTeamActivePendingAdtyTopUpsTx counts unexpired pending orders for a team inside tx.
func CountTeamActivePendingAdtyTopUpsTx(tx *gorm.DB, teamID int64, now int64) (int64, error) {
	if tx == nil {
		tx = DB
	}
	var count int64
	if err := tx.Table("adty_topup_orders AS a").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.team_id = ? AND t.status = ? AND a.expire_at > ?", teamID, common.TopUpStatusPending, now).
		Count(&count).Error; err != nil {
		return 0, err
	}
	var legacy []AdtyTopupOrder
	if err := tx.Table("adty_topup_orders AS a").Select("a.provider, a.created_at, a.expire_at").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.team_id = ? AND t.status = ? AND a.expire_at = 0", teamID, common.TopUpStatusPending).
		Scan(&legacy).Error; err != nil {
		return 0, err
	}
	for i := range legacy {
		if !AdtyTopupOrderIsExpired(&legacy[i], now) {
			count++
		}
	}
	return count, nil
}

// ListTeamActivePendingAdtyTopUps returns unexpired pending orders for a team, newest first.
func ListTeamActivePendingAdtyTopUps(teamID int64, now int64) ([]AdtyTopupOrder, error) {
	var exts []AdtyTopupOrder
	err := DB.Table("adty_topup_orders AS a").Select("a.*").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.team_id = ? AND t.status = ? AND (a.expire_at = 0 OR a.expire_at > ?)", teamID, common.TopUpStatusPending, now).
		Order("a.id DESC").Scan(&exts).Error
	if err != nil {
		return nil, err
	}
	active := exts[:0]
	for i := range exts {
		if !AdtyTopupOrderIsExpired(&exts[i], now) {
			active = append(active, exts[i])
		}
	}
	return active, nil
}

// ListUserActivePendingAdtyTopUpsForBusiness returns unexpired pending orders (newest first)
// for a user within the business scope so checkout can reuse matching orders without replacing others.
func ListUserActivePendingAdtyTopUpsForBusiness(userId int, now int64, ownerSiteID int, business string) ([]AdtyTopupOrder, error) {
	var exts []AdtyTopupOrder
	query := DB.Table("adty_topup_orders AS a").Select("a.*").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.user_id = ? AND t.status = ? AND a.expire_at > ?", userId, common.TopUpStatusPending, now)
	query = adtyPendingBusinessScope(query, ownerSiteID, business)
	err := query.Order("a.id DESC").Scan(&exts).Error
	return exts, err
}

// ListUserActivePendingAdtyTopUpViewsForBusiness returns up to MaxActivePendingAdtyTopUps
// unexpired pending order views (newest first) for a user within the business scope.
func ListUserActivePendingAdtyTopUpViewsForBusiness(userId int, now int64, ownerSiteID int, business string) ([]AdtyTopUpView, error) {
	var exts []AdtyTopupOrder
	query := DB.Table("adty_topup_orders AS a").Select("a.*").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.user_id = ? AND t.status = ? AND a.expire_at > ?", userId, common.TopUpStatusPending, now)
	query = adtyPendingBusinessScope(query, ownerSiteID, business)
	if err := query.Order("a.id DESC").Limit(MaxActivePendingAdtyTopUps).Scan(&exts).Error; err != nil {
		return nil, err
	}
	if len(exts) == 0 {
		return []AdtyTopUpView{}, nil
	}
	tradeNos := make([]string, 0, len(exts))
	for i := range exts {
		tradeNos = append(tradeNos, exts[i].TradeNo)
	}
	var topUps []TopUp
	if err := DB.Where("trade_no IN ? AND user_id = ?", tradeNos, userId).Find(&topUps).Error; err != nil {
		return nil, err
	}
	byTradeNo := make(map[string]TopUp, len(topUps))
	for _, topUp := range topUps {
		byTradeNo[topUp.TradeNo] = topUp
	}
	views := make([]AdtyTopUpView, 0, len(exts))
	for i := range exts {
		topUp, ok := byTradeNo[exts[i].TradeNo]
		if !ok {
			continue
		}
		extCopy := exts[i]
		views = append(views, AdtyTopUpView{TopUp: topUp, Ext: &extCopy})
	}
	return views, nil
}

func adtyPendingBusinessScope(query *gorm.DB, ownerSiteID int, business string) *gorm.DB {
	if ownerSiteID > 0 {
		if business == "" {
			business = AdtyBusinessOwnerSelfUseTopup
		}
		return query.Where("a.business = ? AND a.site_id = ?", business, ownerSiteID)
	}
	return query.Where("COALESCE(a.team_id, 0) = 0 AND COALESCE(a.business, '') NOT IN ?", []string{AdtyBusinessOwnerSelfUseTopup, AdtyBusinessOwnerMarginTopup})
}

// ReplaceAdtyTopUpAfterLock freezes a pending order the user is abandoning by
// starting another payment. A later success callback is reviewed instead of
// credited, unlike a user-canceled order that may still settle under PAY-06.
// External payment-provider confirmation runs outside the DB lock transaction,
// followed by a short CAS lock transaction to commit the terminal state.
func ReplaceAdtyTopUpAfterLock(tradeNo string, userId int, confirm func(*AdtyTopupOrder) error) (*AdtyTopupOrder, error) {
	return transitionPendingAdtyTopUpWithConfirm(tradeNo, userId, TopUpStatusReplaced, confirm)
}

// UpdatePendingAdtyTopupOrderCheckout atomically persists gateway checkout fields
// only while the top-up order is still pending. Returns updated=false if the order
// was concurrently canceled, replaced, failed, or paid before checkout writeback.
func UpdatePendingAdtyTopupOrderCheckout(tradeNo string, money *float64, fields map[string]any) (bool, error) {
	updated := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		lockedTop, lockedExt, err := lockAdtyTopUpTx(tx, tradeNo)
		if err != nil {
			return err
		}
		if lockedTop.Status != common.TopUpStatusPending {
			return nil
		}
		if money != nil {
			if err := tx.Model(&TopUp{}).Where("id = ?", lockedTop.Id).Update("money", *money).Error; err != nil {
				return err
			}
		}
		if len(fields) > 0 {
			if err := tx.Model(&AdtyTopupOrder{}).Where("id = ?", lockedExt.Id).Updates(fields).Error; err != nil {
				return err
			}
		}
		updated = true
		return nil
	})
	return updated, err
}
