package model

import (
	"errors"
	"maps"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// CreateAdtyTopUp 在一个事务里创建单表支付订单记录。
func CreateAdtyTopUp(order *PaymentOrder) error {
	return CreateAdtyTopUpWithPolicy(order, nil, nil)
}

// Prepare runs before channel locks; validate runs after the existing referral
// identity locks. Callers must preserve configuration -> channel -> user order.
func CreateAdtyTopUpWithPolicy(order *PaymentOrder, prepare, validate func(*gorm.DB) error) error {
	if order == nil || order.TradeNo == "" {
		return errors.New("invalid adty topup order")
	}
	if !IsAdtyPaymentProvider(order.Provider) {
		return ErrPaymentMethodMismatch
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if prepare != nil {
			if err := prepare(tx); err != nil {
				return err
			}
		}
		now := time.Now().Unix()
		if order.Provider == PaymentProviderAdtyEpay && order.ChannelId > 0 {
			if err := lockAdtyEpayDailyRoom(tx, order.ChannelId, order.Method, order.PayAmount, now); err != nil {
				return err
			}
		}
		if AdtyBeforeTopUpCreateTx != nil {
			if err := AdtyBeforeTopUpCreateTx(tx, order); err != nil {
				return err
			}
		}
		// R10-05: Freeze the current site financial owner before validate(tx)
		// (which may call ReserveAdtySiteGiftTx) so transferred sites never
		// attribute a new order's gift reserve to the legacy pre-handover owner.
		owner, err := CurrentAdtySiteFinancialOwnerTx(tx, order.SiteId)
		if err != nil {
			return err
		}
		order.SiteOwnerUserId = owner
		if validate != nil {
			if err := validate(tx); err != nil {
				return err
			}
		}
		if order.MaxActivePending > 0 && order.Status == common.TopUpStatusPending {
			var pendingCount int64
			if order.TeamId > 0 {
				pendingCount, err = CountTeamActivePendingAdtyTopUpsTx(tx, order.TeamId, now)
			} else {
				ownerSiteID, scopeBusiness := 0, ""
				if order.IsOwnerBusiness() {
					ownerSiteID, scopeBusiness = order.SiteId, order.Business
				}
				pendingCount, err = CountUserActivePendingAdtyTopUpsForBusinessTx(tx, order.UserId, scopeBusiness, ownerSiteID, now)
			}
			if err != nil {
				return err
			}
			if pendingCount >= int64(order.MaxActivePending) {
				return ErrAdtyTooManyPendingOrders
			}
		}
		if order.MaxActiveBonusPending > 0 && order.Status == common.TopUpStatusPending && order.BonusUSD.IsPositive() {
			ownerSiteID, scopeBusiness := 0, ""
			if order.IsOwnerBusiness() {
				ownerSiteID, scopeBusiness = order.SiteId, order.Business
			}
			bonusPendingCount, err := CountUserActiveBonusPendingAdtyTopUpsTx(tx, order.UserId, scopeBusiness, ownerSiteID, now)
			if err != nil {
				return err
			}
			if bonusPendingCount >= int64(order.MaxActiveBonusPending) {
				return ErrAdtyTooManyBonusPendingOrders
			}
		}
		return tx.Create(order).Error
	})
}

// UpdateAdtyTopupOrderFields 改支付订单的几个字段（下单后写回网关信息等）。
// 仅更新 last_query_at 时走无锁单调条件更新；修改 pay_url/expire_at 等结算字段时在事务内
// 锁定 payment_orders，拒绝覆盖已取消/已支付/已过期订单。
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
			return TouchPaymentOrderLastQueryAt(tradeNo, ts)
		}
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		order, err := lockPaymentOrderTx(tx, tradeNo)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if order.Status != common.TopUpStatusPending || (order.ExpireAt > 0 && now >= order.ExpireAt) {
			return ErrTopUpStatusInvalid
		}
		updates := make(map[string]any, len(fields))
		maps.Copy(updates, fields)
		if rawTS, ok := updates["last_query_at"]; ok {
			ts, valid := parseInt64(rawTS)
			if !valid {
				return common.NewMessage("Invalid parameters")
			}
			if ts <= order.LastQueryAt {
				delete(updates, "last_query_at")
			} else {
				updates["last_query_at"] = ts
			}
		}
		if len(updates) == 0 {
			return nil
		}
		return tx.Model(&PaymentOrder{}).Where("id = ?", order.Id).Updates(updates).Error
	})
}

func ListUserPendingAdtyTradeNosForBusiness(userId, ownerSiteID int, business string) ([]string, error) {
	var tradeNos []string
	query := DB.Model(&PaymentOrder{}).
		Where("user_id = ? AND status = ?", userId, common.TopUpStatusPending)
	query = adtyPendingBusinessScope(query, ownerSiteID, business)
	err := query.Order("id ASC").Pluck("trade_no", &tradeNos).Error
	return tradeNos, err
}

// CountUserActivePendingAdtyTopUpsForBusinessTx counts unexpired pending orders
// for a user within the business scope using the caller's transaction.
func CountUserActivePendingAdtyTopUpsForBusinessTx(tx *gorm.DB, userID int, business string, siteID int, now int64) (int64, error) {
	if tx == nil {
		tx = DB
	}
	var count int64
	query := tx.Model(&PaymentOrder{}).
		Where("user_id = ? AND status = ? AND expire_at > ?", userID, common.TopUpStatusPending, now)
	query = adtyPendingBusinessScope(query, siteID, business)
	err := query.Count(&count).Error
	return count, err
}

// CountUserActiveBonusPendingAdtyTopUpsTx counts unexpired pending orders with
// positive bonus_usd for a user within the business scope (GAP-P1-19 #2).
func CountUserActiveBonusPendingAdtyTopUpsTx(tx *gorm.DB, userID int, business string, siteID int, now int64) (int64, error) {
	if tx == nil {
		tx = DB
	}
	var count int64
	query := tx.Model(&PaymentOrder{}).
		Where("user_id = ? AND status = ? AND expire_at > ? AND bonus_usd > 0", userID, common.TopUpStatusPending, now)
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
	if err := tx.Model(&PaymentOrder{}).
		Where("team_id = ? AND status = ? AND expire_at > ?", teamID, common.TopUpStatusPending, now).
		Count(&count).Error; err != nil {
		return 0, err
	}
	var legacy []PaymentOrder
	if err := tx.Model(&PaymentOrder{}).Select("provider, created_at, expire_at").
		Where("team_id = ? AND status = ? AND expire_at = 0", teamID, common.TopUpStatusPending).
		Find(&legacy).Error; err != nil {
		return 0, err
	}
	for i := range legacy {
		if !PaymentOrderIsExpired(&legacy[i], now) {
			count++
		}
	}
	return count, nil
}

// ListTeamActivePendingAdtyTopUps returns unexpired pending orders for a team, newest first.
func ListTeamActivePendingAdtyTopUps(teamID int64, now int64) ([]PaymentOrder, error) {
	var orders []PaymentOrder
	err := DB.Model(&PaymentOrder{}).
		Where("team_id = ? AND status = ? AND (expire_at = 0 OR expire_at > ?)", teamID, common.TopUpStatusPending, now).
		Order("id DESC").Find(&orders).Error
	if err != nil {
		return nil, err
	}
	active := orders[:0]
	for i := range orders {
		if !PaymentOrderIsExpired(&orders[i], now) {
			active = append(active, orders[i])
		}
	}
	return active, nil
}

// ListUserActivePendingAdtyTopUpsForBusiness returns unexpired pending orders (newest first)
// for a user within the business scope so checkout can reuse matching orders without replacing others.
func ListUserActivePendingAdtyTopUpsForBusiness(userId int, now int64, ownerSiteID int, business string) ([]PaymentOrder, error) {
	var orders []PaymentOrder
	query := DB.Model(&PaymentOrder{}).
		Where("user_id = ? AND status = ? AND expire_at > ?", userId, common.TopUpStatusPending, now)
	query = adtyPendingBusinessScope(query, ownerSiteID, business)
	err := query.Order("id DESC").Find(&orders).Error
	return orders, err
}

// ListUserActivePendingPaymentOrderViewsForBusiness returns up to MaxActivePendingAdtyTopUps
// unexpired pending order views (newest first) for a user within the business scope.
func ListUserActivePendingPaymentOrderViewsForBusiness(userId int, now int64, ownerSiteID int, business string) ([]PaymentOrderView, error) {
	var orders []PaymentOrder
	query := DB.Model(&PaymentOrder{}).
		Where("user_id = ? AND status = ? AND expire_at > ?", userId, common.TopUpStatusPending, now)
	query = adtyPendingBusinessScope(query, ownerSiteID, business)
	if err := query.Order("id DESC").Limit(MaxActivePendingAdtyTopUps).Find(&orders).Error; err != nil {
		return nil, err
	}
	views := make([]PaymentOrderView, 0, len(orders))
	for i := range orders {
		views = append(views, orders[i].View())
	}
	return views, nil
}

func adtyPendingBusinessScope(query *gorm.DB, ownerSiteID int, business string) *gorm.DB {
	if ownerSiteID > 0 {
		if business == "" {
			business = AdtyBusinessOwnerMarginTopup
		}
		return query.Where("business = ? AND site_id = ?", business, ownerSiteID)
	}
	return query.Where("COALESCE(team_id, 0) = 0 AND COALESCE(business, '') <> ?", AdtyBusinessOwnerMarginTopup)
}

// UpdatePendingAdtyTopupOrderCheckout atomically persists gateway checkout fields
// only while the payment order is still pending. Returns updated=false if the order
// was concurrently canceled, replaced, failed, or paid before checkout writeback.
func UpdatePendingAdtyTopupOrderCheckout(tradeNo string, fields map[string]any) (bool, error) {
	updated := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		locked, err := lockPaymentOrderTx(tx, tradeNo)
		if err != nil {
			return err
		}
		if locked.Status != common.TopUpStatusPending {
			return nil
		}
		if len(fields) > 0 {
			if err := tx.Model(&PaymentOrder{}).Where("id = ?", locked.Id).Updates(fields).Error; err != nil {
				return err
			}
		}
		updated = true
		return nil
	})
	return updated, err
}
