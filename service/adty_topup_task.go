package service

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type adtyMaintenanceHook struct {
	name  string
	fn    func(now int64)
	ctxFn func(ctx context.Context, now int64)
}

var (
	adtyMaintenanceMu    sync.RWMutex
	adtyMaintenanceHooks []adtyMaintenanceHook
	adtyMaintenanceOnce  sync.Once
)

// AdtyExpiredHook 在过期任务把订单改成 expired 之后调用（P5 按通道计连续未付）。
func AdtyExpiredHook(expired []model.ExpiredAdtyTopUp) {
	tradeNos := make([]string, 0, len(expired))
	for _, item := range expired {
		if item.Provider == model.PaymentProviderAdtyEpay {
			tradeNos = append(tradeNos, item.TradeNo)
		}
	}
	countAdtyEpayUnpaid(tradeNos)
}

// RegisterAdtyMaintenanceHook 登记每轮维护都要跑的钩子（P5 的补查、连续未付、探活）。
func RegisterAdtyMaintenanceHook(name string, fn func(now int64)) {
	adtyMaintenanceMu.Lock()
	defer adtyMaintenanceMu.Unlock()
	for i, hook := range adtyMaintenanceHooks {
		if hook.name == name {
			adtyMaintenanceHooks[i].fn = fn
			adtyMaintenanceHooks[i].ctxFn = nil
			return
		}
	}
	adtyMaintenanceHooks = append(adtyMaintenanceHooks, adtyMaintenanceHook{name: name, fn: fn})
}

// RegisterAdtyMaintenanceHookContext registers a context-aware maintenance hook
// so shutdown cancellation propagates into remote HTTP queries and probes.
func RegisterAdtyMaintenanceHookContext(name string, fn func(ctx context.Context, now int64)) {
	adtyMaintenanceMu.Lock()
	defer adtyMaintenanceMu.Unlock()
	for i, hook := range adtyMaintenanceHooks {
		if hook.name == name {
			adtyMaintenanceHooks[i].fn = nil
			adtyMaintenanceHooks[i].ctxFn = fn
			return
		}
	}
	adtyMaintenanceHooks = append(adtyMaintenanceHooks, adtyMaintenanceHook{name: name, ctxFn: fn})
}

// RunAdtyTopUpMaintenanceOnce 跑一轮：先跑补查与恢复钩子确认远端支付状态，再对确认未付且过缓冲期的 pending 订单执行过期释放（ISS-R1-0010）。
func RunAdtyTopUpMaintenanceOnce(now int64) {
	RunAdtyTopUpMaintenanceOnceWithContext(adtyBackgroundContext(), now)
}

// RunAdtyTopUpMaintenanceOnceWithContext executes one top-up maintenance sweep
// while honoring shutdown cancellation across hooks, remote pre-expire queries,
// and expiration loops.
func RunAdtyTopUpMaintenanceOnceWithContext(ctx context.Context, now int64) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}
	adtyMaintenanceMu.RLock()
	hooks := append([]adtyMaintenanceHook(nil), adtyMaintenanceHooks...)
	adtyMaintenanceMu.RUnlock()
	for _, hook := range hooks {
		if ctx.Err() != nil {
			return
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					common.SysError(common.LogText("adty maintenance hook %s panic: %v", hook.name, r))
				}
			}()
			if hook.ctxFn != nil {
				hook.ctxFn(ctx, now)
			} else if hook.fn != nil {
				hook.fn(now)
			}
		}()
	}
	if ctx.Err() != nil {
		return
	}
	if _, err := RunReferralSettlementOnce(now, 200); err != nil {
		common.SysError(common.LogText("referral settlement: %s", err.Error()))
	}
	if ctx.Err() != nil {
		return
	}
	if err := ReleaseAdtySiteInviteCommissions(time.Unix(now, 0)); err != nil {
		common.SysError(common.LogText("release site invite commissions: %s", err.Error()))
	}
	if ctx.Err() != nil {
		return
	}
	if _, err := ResumePendingAdtyGiftFulfillments(0); err != nil {
		common.SysError(common.LogText("resume main-site pending gift fulfillments: %s", err.Error()))
	}
	if ctx.Err() != nil {
		return
	}
	if model.DB != nil {
		hasGiftTable, tblErr := model.AdtyTableExists(model.DB, &model.AdtyGiftFulfillment{})
		if tblErr != nil {
			common.SysError(common.LogText("check pending subsite gift fulfillments table: %s", tblErr.Error()))
		} else if hasGiftTable {
			var pendingGiftSites []int
			if err := model.DB.WithContext(ctx).Model(&model.AdtyGiftFulfillment{}).Distinct("site_id").
				Where("site_id > 0 AND status = ?", model.AdtyGiftFulfillmentPending).
				Pluck("site_id", &pendingGiftSites).Error; err != nil {
				if ctx.Err() == nil {
					common.SysError(common.LogText("query pending subsite gift fulfillments: %s", err.Error()))
				}
			} else {
				for _, siteID := range pendingGiftSites {
					if ctx.Err() != nil {
						return
					}
					if _, err := ResumePendingAdtyGiftFulfillments(siteID); err != nil {
						common.SysError(common.LogText("resume subsite pending gift fulfillments site=%d: %s", siteID, err.Error()))
					}
				}
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	backfillLegacyAdtyTopupExpireAt(ctx, now)
	if ctx.Err() != nil {
		return
	}
	verifyExpiredOrdersUnpaidBeforeExpire(ctx, now)
	var cursorExpireAt, cursorID int64
	for range 50 {
		if ctx.Err() != nil {
			return
		}
		expired, scanned, nextExpireAt, nextID, err := model.ExpireAdtyTopUpsAfter(now, cursorExpireAt, cursorID, 200)
		if len(expired) > 0 {
			AdtyExpiredHook(expired)
		}
		if err != nil {
			common.SysError(common.LogText("expire adty topups: %s", err.Error()))
			if scanned == 0 {
				break
			}
		}
		if scanned < 200 || (nextExpireAt == cursorExpireAt && nextID == cursorID) {
			break
		}
		cursorExpireAt, cursorID = nextExpireAt, nextID
	}
}

const (
	adtyPreExpireVerifyWindowSeconds     int64 = 24 * 60 * 60
	adtyPreExpireVerifyMaxQueriesPerTick       = 20
	adtyPreExpireVerifyMaxTickDuration         = 30 * time.Second
)

// verifyExpiredOrdersUnpaidBeforeExpire confirms via remote query outside row
// locks that expired gateway-backed orders have not paid before ExpireAdtyTopUps
// releases their gift guarantee reserves (ISS-R1-0010).
// Bounded to orders expired within the last 24h and capped per tick so a dead
// gateway cannot permanently starve the maintenance loop.
func verifyExpiredOrdersUnpaidBeforeExpire(parentCtx context.Context, now int64) {
	if model.DB == nil {
		return
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if parentCtx.Err() != nil {
		return
	}
	cutoff := now - adtyExpireReleaseBufferSeconds
	windowStart := now - adtyPreExpireVerifyWindowSeconds
	var orders []model.PaymentOrder
	err := model.DB.WithContext(parentCtx).Table("payment_orders AS a").Select("a.*").
		Where("a.status = ? AND a.expire_at > 0 AND a.expire_at <= ? AND a.expire_at >= ? AND (a.last_query_at < a.expire_at OR a.last_query_at <= ?)",
			common.TopUpStatusPending, cutoff, windowStart, now-60).
		Order("a.last_query_at asc, a.expire_at asc, a.id asc").Limit(200).Scan(&orders).Error
	if err != nil {
		if parentCtx.Err() == nil {
			common.SysError(common.LogText("list adty pre-expire query orders: %s", err.Error()))
		}
		return
	}
	started := time.Now()
	queried := 0
	for i := range orders {
		if parentCtx.Err() != nil {
			break
		}
		if queried >= adtyPreExpireVerifyMaxQueriesPerTick || time.Since(started) >= adtyPreExpireVerifyMaxTickDuration {
			break
		}
		ext := &orders[i]
		requiresRemote, checkErr := adtyOrderRequiresRemoteUnpaidConfirmAt(model.DB, ext, now)
		if checkErr != nil || !requiresRemote {
			continue
		}
		hasOrphanTable, tblErr := model.AdtyTableExists(model.DB, &model.PaymentOrphanEvent{})
		if tblErr != nil {
			common.SysError(common.LogText("check orphan table before pre-expire query: %s", tblErr.Error()))
			continue
		}
		if hasOrphanTable {
			var orphanCount int64
			if cErr := model.DB.WithContext(parentCtx).Model(&model.PaymentOrphanEvent{}).
				Where("reference_id = ? AND provider = ? AND ((event_type IN ? AND event_id NOT LIKE ? AND status <> ?) OR (event_type = ? AND status NOT IN ?))",
					ext.TradeNo, ext.Provider,
					[]string{"payment_callback", "payment_query"}, "reversal:%", model.PaymentOrphanStatusDismissed,
					"channel_deleted_unknown", []string{model.PaymentOrphanStatusDismissed, model.PaymentOrphanStatusNeverCredited}).
				Count(&orphanCount).Error; cErr != nil || orphanCount > 0 {
				continue
			}
		}
		latest := model.LatestAdtyOrderPaymentEvent(ext, model.AdtyPaymentSourceQuery)
		if latest != nil && latest.Id > 0 && latest.Outcome == "unpaid" && latest.CreatedAt >= ext.ExpireAt {
			latestCallback := model.LatestAdtyOrderPaymentOutcomeEvent(ext, model.AdtyPaymentSourceCallback)
			if latestCallback == nil || (latestCallback.Outcome != "confirming" && latestCallback.Outcome != "paid") || latestCallback.CreatedAt < latest.CreatedAt {
				continue
			}
		}
		_ = model.UpdateAdtyTopupOrderFields(ext.TradeNo, map[string]any{"last_query_at": now})
		ctx, cancel := context.WithTimeout(parentCtx, 8*time.Second)
		_ = RecoverAdtyHostedPayment(ctx, ext)
		cancel()
		queried++
	}
}

// StartAdtyTopUpMaintenance 只在主节点启动；间隔默认 60 秒（ADTY_TOPUP_MAINTENANCE_INTERVAL_SECONDS）。
func StartAdtyTopUpMaintenance() {
	if !common.IsMasterNode {
		return
	}
	adtyMaintenanceOnce.Do(func() {
		interval := common.GetEnvOrDefault("ADTY_TOPUP_MAINTENANCE_INTERVAL_SECONDS", 60)
		if interval < 5 {
			interval = 5
		}
		runAdtyTickerTaskWithOptions("topup_maintenance", 0, time.Duration(interval)*time.Second, true, func(ctx context.Context) {
			if ctx.Err() != nil {
				return
			}
			RunAdtyTopUpMaintenanceOnceWithContext(ctx, time.Now().Unix())
		})
	})
}

func backfillLegacyAdtyTopupExpireAt(ctx context.Context, now int64) {
	if model.DB == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}
	var legacy []struct {
		Id        int64
		Provider  string
		CreatedAt int64
	}
	if err := model.DB.WithContext(ctx).Table("payment_orders AS a").
		Select("a.id, a.provider, a.created_at").
		Where("a.status = ? AND a.expire_at = 0", common.TopUpStatusPending).
		Order("a.id ASC").Limit(200).Scan(&legacy).Error; err != nil {
		if ctx.Err() == nil {
			common.SysError(common.LogText("list legacy expire_at=0 adty topups: %s", err.Error()))
		}
		return
	}
	for _, row := range legacy {
		if ctx.Err() != nil {
			return
		}
		baseTime := row.CreatedAt
		if baseTime <= 0 {
			baseTime = now
		}
		var deadline int64
		switch row.Provider {
		case model.PaymentProviderAdtyEpay:
			deadline = AdtyEpayExpiry(baseTime)
		case model.PaymentProviderAdtyBEpusdt:
			deadline = baseTime + AdtyUSDTOrderTimeoutSeconds()
		default:
			deadline = baseTime + AdtyUSDTOrderTimeoutSeconds()
		}
		if deadline > 0 {
			_ = model.DB.WithContext(ctx).Model(&model.PaymentOrder{}).Where("id = ? AND expire_at = 0", row.Id).Update("expire_at", deadline).Error
		}
	}
}
