package service

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 站长收益记账（任务 11.5）。
// ISS-R1-0009 之后实扣额度 q = P × d × k（供货价 × (1+加价比例)）。
// A.10：客户付的钱 = q ÷ QuotaPerUnit；平台供货成本 = P × d = q ÷ k；
// 站长收益（价差）= 客户付 − 供货成本 = P × d × (k − 1)。
// 三项都用 decimal 算；站长收益用「客户付 − 平台收」得出，两项相加正好等于客户付的钱。
// 记账只累加当天仍待结算的槽位，钩子失败只记日志，不影响请求。

func adtySiteEarningDayTx(tx *gorm.DB) string {
	return time.Now().In(model.AdtyBusinessLocation(tx)).Format("2006-01-02")
}

// adtySiteEarningDayFn 是记账用的日期（优先按平台业务时区）。
func adtySiteEarningDayFn() string {
	return adtySiteEarningDayTx(model.DB)
}

var adtyImmediateEarningSeq atomic.Uint64

// adtyEarningFactorsUsable reports whether a stored k/d snapshot can be used
// to book A.10 books. Markup k may be below 1 and the cost factor d may be
// above 1; only non-positive or non-finite values are rejected.
func adtyEarningFactorsUsable(k, d float64) bool {
	return model.BillingEarningFactorsUsable(k, d)
}

// AdtySiteEarningSplit 按 A.10 拆一笔已扣费额度（美元，8 位小数）。
// 实扣 q = P×d×k，供货成本 = q/k，站长收益 = q − q/k。供货倍率 d 已含在 q 里，不再参与拆分。
// k 须为正；k<1 时收益可为负（售价低于供货成本）。
func AdtySiteEarningSplit(quota int64, k, d decimal.Decimal) (revenue, platform, earning decimal.Decimal) {
	return OfficialAdtySupplySplit(quota, k)
}

// OfficialAdtySupplySplit is the A.10 settlement: charged q = P×d×k, supply
// cost = P×d = q/k, site earning = P×d×(k-1) = q − q/k. The live hook uses
// the same formula via AdtySiteEarningSplit.
func OfficialAdtySupplySplit(quota int64, k decimal.Decimal) (revenue, platform, earning decimal.Decimal) {
	perUnit := common.QuotaPerUnitDecimal()
	revenue = decimal.NewFromInt(quota).Div(perUnit).Round(8)
	if !k.IsPositive() {
		return revenue, decimal.Zero, revenue
	}
	platform = decimal.NewFromInt(quota).Div(k).Div(perUnit).Round(8)
	earning = revenue.Sub(platform)
	return revenue, platform, earning
}

// adtySiteEarningEntry 是一笔要累加的收益。
type adtySiteEarningEntry struct {
	SiteId, UserId  int
	SiteOwnerUserId int
	OperationKey    string
	Kind, Reason    string
	Quota           int64
	Revenue         decimal.Decimal
	Platform        decimal.Decimal
	Earning         decimal.Decimal
	OccurredAt      int64
	ImmediateCredit bool
	MarkAvailable   bool
	SettledAt       int64
}

func adtyImmediateEarningIdemKey(siteID, ownerID int, eventOpKey string) string {
	eventOpKey = strings.TrimSpace(eventOpKey)
	if eventOpKey != "" {
		sum := sha256.Sum256([]byte(eventOpKey))
		return fmt.Sprintf("site-earning-op:%d:%x", siteID, sum[:16])
	}
	return fmt.Sprintf("site-earning-imm:%d:%d:%s", siteID, ownerID, common.NewRequestId())
}

// upsertAdtySiteEarningTx records site earnings in AdtySiteEarningDaily.
// Immediate earnings-wallet crediting happens ONLY when entry.ImmediateCredit is explicitly true
// (never during per-request live API usage/refund; hourly settlement aggregates wallet ledgers).
func upsertAdtySiteEarningTx(tx *gorm.DB, day string, entry adtySiteEarningEntry) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		ownerID, err := model.ResolveAdtySiteFinancialOwnerTx(tx, entry.SiteId, entry.SiteOwnerUserId)
		if err != nil {
			return err
		}
		entry.SiteOwnerUserId = ownerID
		now := time.Now().Unix()
		isSpreadKind := entry.Kind == model.AdtySiteEarningUsage || entry.Kind == model.AdtySiteEarningRefund
		immediateCredit := entry.ImmediateCredit && isSpreadKind
		markAvailable := immediateCredit || (entry.MarkAvailable && isSpreadKind)
		rowStatus := model.AdtySiteEarningPending
		settledAt := int64(0)
		if markAvailable {
			rowStatus = model.AdtySiteEarningAvailable
			settledAt = entry.SettledAt
			if settledAt <= 0 {
				settledAt = now
			}
		}
		var immediateSite model.AdtySite
		if immediateCredit {
			// R7-004: Pre-lock earnings wallet BEFORE AdtySiteEarningDaily so every
			// writer obeys canonical AdtySiteWallet(earnings) -> AdtySiteEarningDaily order.
			if !entry.Earning.IsZero() {
				if entry.SiteId > 0 {
					if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
						SiteID:    entry.SiteId,
						AccountID: ownerID,
					}); err != nil {
						return err
					}
					if hasSiteTbl, tblErr := model.AdtyTableExists(tx, &model.AdtySite{}); tblErr != nil {
						return tblErr
					} else if hasSiteTbl {
						if err := tx.Select("id", "owner_user_id", "status").First(&immediateSite, entry.SiteId).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
							return err
						}
					}
				}
				if immediateSite.Status == model.AdtySiteStatusClosed {
					if err := preLockAdtySiteWalletsTx(tx, entry.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
						return err
					}
				} else if err := preLockAdtySiteWalletsTx(tx, entry.SiteId, model.AdtySiteWalletEarnings); err != nil {
					return err
				}
			}
		}
		targetSlot := ""
		for attempt := range 8 {
			slot := day
			if attempt > 0 {
				slot = fmt.Sprintf("%s+%d", day, attempt)
			}
			row := model.AdtySiteEarningDaily{
				SiteId: entry.SiteId, SiteOwnerUserId: ownerID, UserId: entry.UserId, Day: slot, Kind: entry.Kind, Reason: entry.Reason,
				Revenue: decimal.Zero, Platform: decimal.Zero, Earning: decimal.Zero,
				Status: rowStatus, SettledAt: settledAt, UpdatedAt: now,
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
			var before []model.AdtySiteEarningDaily
			if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND site_owner_user_id = ? AND user_id = ? AND day = ? AND kind = ? AND status = ?",
				entry.SiteId, ownerID, entry.UserId, slot, entry.Kind, rowStatus).Limit(1).Find(&before).Error; err != nil {
				return err
			}
			if len(before) == 0 {
				continue
			}
			updates := map[string]any{
				"quota":      gorm.Expr("quota + ?", entry.Quota),
				"revenue":    gorm.Expr("revenue + ?", entry.Revenue),
				"platform":   gorm.Expr("platform + ?", entry.Platform),
				"earning":    gorm.Expr("earning + ?", entry.Earning),
				"updated_at": now,
			}
			if markAvailable && !strings.Contains(day, "+op") {
				facts := append([]model.AdtySiteEarningFact(nil), before[0].Facts...)
				if len(facts) == 0 && (!before[0].Revenue.IsZero() || !before[0].Platform.IsZero() || !before[0].Earning.IsZero()) {
					facts = append(facts, model.AdtySiteEarningFact{
						Id: before[0].Id*1000 + 1, SiteId: entry.SiteId, DailyId: before[0].Id, OccurredAt: before[0].UpdatedAt,
						Revenue: before[0].Revenue, Platform: before[0].Platform, Earning: before[0].Earning,
					})
				}
				occurredAt := entry.OccurredAt
				if occurredAt == 0 {
					occurredAt = now
				}
				facts = append(facts, model.AdtySiteEarningFact{
					Id: before[0].Id*1000 + int64(len(facts)+1), SiteId: entry.SiteId, DailyId: before[0].Id, OccurredAt: occurredAt,
					Revenue: entry.Revenue, Platform: entry.Platform, Earning: entry.Earning,
				})
				updates["facts"] = model.AdtyJSONSlice[model.AdtySiteEarningFact](facts)
				earliest := before[0].EarliestFactAt
				for _, f := range facts {
					if f.OccurredAt > 0 && (earliest == 0 || f.OccurredAt < earliest) {
						earliest = f.OccurredAt
					}
				}
				if earliest > 0 && earliest != before[0].EarliestFactAt {
					updates["earliest_fact_at"] = earliest
				}
			}
			if settledAt > 0 {
				updates["settled_at"] = settledAt
			}
			if entry.Reason != "" {
				updates["reason"] = entry.Reason
			}
			result := tx.Model(&model.AdtySiteEarningDaily{}).
				Where("site_id = ? AND site_owner_user_id = ? AND user_id = ? AND day = ? AND kind = ? AND status = ?",
					entry.SiteId, ownerID, entry.UserId, slot, entry.Kind, rowStatus).
				Updates(updates)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected > 0 {
				targetSlot = slot
				break
			}
			var matched int64
			if err := tx.Model(&model.AdtySiteEarningDaily{}).
				Where("site_id = ? AND site_owner_user_id = ? AND user_id = ? AND day = ? AND kind = ? AND status = ?",
					entry.SiteId, ownerID, entry.UserId, slot, entry.Kind, rowStatus).
				Count(&matched).Error; err != nil {
				return err
			}
			if matched > 0 {
				targetSlot = slot
				break
			}
		}
		if targetSlot == "" {
			return errors.New("no open earning slot for today")
		}
		if immediateCredit {
			if !entry.Earning.IsZero() {
				idemKey := adtyImmediateEarningIdemKey(entry.SiteId, ownerID, entry.OperationKey)
				ownerKey := fmt.Sprintf("site:%d", entry.SiteId)
				deltaUSD := entry.Earning.Round(8)
				if deltaUSD.IsPositive() {
					effective, _, offErr := applySiteOwnerCrossBucketOffsetTx(tx, entry.SiteId, model.AdtyCommissionOffsetScopeSiteEarning, ownerKey, deltaUSD)
					if offErr != nil {
						return offErr
					}
					if effective.IsPositive() {
						if _, err := applyAdtySiteWalletChangeTx(tx, entry.SiteId, model.AdtySiteWalletEarnings, effective, AdtySiteWalletChange{
							Type: "site_earning_settlement", RefType: "site_earning", RefID: adtyEarningDayOf(day),
							Reason: fmt.Sprintf("site earnings up to %s", adtyEarningDayOf(day)), IdempotencyKey: idemKey, AllowOverdraft: true,
						}); err != nil {
							return err
						}
					}
					if immediateSite.Status == model.AdtySiteStatusClosed {
						if err := reconcileClosedSiteNegativeAnomalyTx(tx, &immediateSite, "customer-risk-review"); err != nil {
							return err
						}
					}
				} else if deltaUSD.IsNegative() {
					deficit := deltaUSD.Neg().Round(8)
					var earnWallet model.AdtySiteWallet
					if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", entry.SiteId, model.AdtySiteWalletEarnings).First(&earnWallet).Error; err != nil {
						return err
					}
					avail := earnWallet.Balance.Sub(earnWallet.FrozenUSD).Sub(earnWallet.ExcessFrozenUSD).Round(8)
					if avail.IsNegative() {
						avail = decimal.Zero
					}
					deduct := decimal.Min(avail, deficit).Round(8)
					if deduct.IsPositive() {
						if _, err := applyAdtySiteWalletChangeTx(tx, entry.SiteId, model.AdtySiteWalletEarnings, deduct.Neg(), AdtySiteWalletChange{
							Type: "site_earning_settlement", RefType: "site_earning", RefID: adtyEarningDayOf(day),
							Reason: fmt.Sprintf("site earnings up to %s", adtyEarningDayOf(day)), IdempotencyKey: idemKey, AllowOverdraft: false,
						}); err != nil {
							return err
						}
					}
					carry := deficit.Sub(deduct).Round(8)
					if carry.IsPositive() {
						if err := addSiteOwnerNegativeCarryTx(tx, model.AdtyCommissionOffsetScopeSiteEarning, ownerKey, carry); err != nil {
							return err
						}
						if immediateSite.Status == model.AdtySiteStatusClosed {
							if err := settleAdtySiteCloseResidualNegativeTx(tx, &immediateSite, fmt.Sprintf("risk-review:%s", entry.OperationKey)); err != nil {
								return err
							}
						}
					}
				}
			}
		}
		return nil
	})
}

// projectAdtySiteEarningDailyAndLineTx projects one durable earning event into AdtySiteEarningDaily
// (status=available, settled_at=settledAt for non-skipped kinds) and AdtySiteEarningLine, and stamps
// projected=true, hour_slot, and settled_at on the event WITHOUT posting any per-event wallet ledger.
func projectAdtySiteEarningDailyAndLineTx(tx *gorm.DB, event *model.AdtySiteEarningEvent, hourSlot string, settledAt int64) (revenue, platform, earning decimal.Decimal, kind string, err error) {
	if event == nil || event.Projected || event.ReviewStatus == model.AdtyEarningNeedsReview {
		return decimal.Zero, decimal.Zero, decimal.Zero, "", nil
	}
	revenue, platform, earning, err = adtyDurableEarningSplitTx(tx, event)
	if err != nil {
		return decimal.Zero, decimal.Zero, decimal.Zero, "", err
	}
	kind = model.AdtySiteEarningUsage
	if event.Quota < 0 {
		kind = model.AdtySiteEarningRefund
	}
	if model.AdtyEarningIsSkipped(event.ReviewStatus) {
		kind = model.AdtySiteEarningSkipped
	}
	if settledAt <= 0 {
		settledAt = time.Now().Unix()
	}
	if err = upsertAdtySiteEarningTx(tx, event.Day+"+op", adtySiteEarningEntry{
		SiteId:          event.SiteId,
		SiteOwnerUserId: event.SiteOwnerUserId,
		UserId:          event.UserId,
		OperationKey:    event.OperationKey,
		Kind:            kind,
		Reason:          event.RiskFlag,
		Quota:           int64(event.Quota),
		Revenue:         revenue,
		Platform:        platform,
		Earning:         earning,
		MarkAvailable:   kind != model.AdtySiteEarningSkipped,
		ImmediateCredit: false,
		SettledAt:       settledAt,
	}); err != nil {
		return decimal.Zero, decimal.Zero, decimal.Zero, "", err
	}
	if err = recordDurableAdtySiteEarningLineTx(tx, event, revenue, platform, earning); err != nil {
		return decimal.Zero, decimal.Zero, decimal.Zero, "", err
	}
	updates := map[string]any{
		"projected":  true,
		"settled_at": settledAt,
	}
	if strings.TrimSpace(hourSlot) != "" {
		updates["hour_slot"] = strings.TrimSpace(hourSlot)
	}
	if err = tx.Model(&model.AdtySiteEarningEvent{}).
		Where("operation_key = ?", event.OperationKey).
		Updates(updates).Error; err != nil {
		return decimal.Zero, decimal.Zero, decimal.Zero, "", err
	}
	event.Projected = true
	event.SettledAt = settledAt
	if strings.TrimSpace(hourSlot) != "" {
		event.HourSlot = strings.TrimSpace(hourSlot)
	}
	return revenue, platform, earning, kind, nil
}

func upsertAdtySiteEarningLineTx(tx *gorm.DB, siteID, ownerID, userID int, modelName, group, requestID string, quota int64, k, d float64) error {
	if tx == nil || siteID <= 0 || userID <= 0 || quota == 0 || !adtyEarningFactorsUsable(k, d) {
		return nil
	}
	hasDailyTable, err := model.AdtyTableExists(tx, &model.AdtySiteEarningDaily{})
	if err != nil {
		return err
	}
	if !hasDailyTable {
		return nil
	}
	modelName = strings.TrimSpace(modelName)
	group = strings.TrimSpace(group)
	requestID = strings.TrimSpace(requestID)
	if len(requestID) > 64 {
		sum := sha256.Sum256([]byte(requestID))
		requestID = fmt.Sprintf("op:%x", sum[:24])
	}
	if requestID != "" {
		var existing model.AdtySiteEarningDaily
		res := tx.Where("site_id = ? AND site_owner_user_id = ? AND user_id = ? AND day = ? AND kind = ?",
			siteID, ownerID, userID, requestID, model.AdtySiteEarningKindLine).Limit(1).Find(&existing)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			meta := model.AdtySiteEarningLineMeta{RequestId: requestID}
			if existing.LineMeta.Data != nil {
				meta = *existing.LineMeta.Data
			}
			changed := false
			if modelName != "" && (meta.ModelName == "" || meta.ModelName == "unknown") {
				meta.ModelName = modelName
				changed = true
			}
			if group != "" && (meta.Group == "" || meta.Group == "default") {
				meta.Group = group
				changed = true
			}
			if changed {
				return tx.Model(&existing).Update("line_meta", model.AdtyJSONObject[model.AdtySiteEarningLineMeta]{Data: &meta}).Error
			}
			return nil
		}
	}
	if modelName == "" {
		modelName = "unknown"
	}
	if group == "" {
		group = "default"
	}
	decK := decimal.NewFromFloat(k).Round(6)
	decD := decimal.NewFromFloat(d).Round(6)
	revenue, platform, earning := AdtySiteEarningSplit(quota, decK, decD)
	lineDay := requestID
	if lineDay == "" {
		lineDay = "line:" + common.GetUUID()
	}
	meta := model.AdtySiteEarningLineMeta{
		ModelName:  modelName,
		Group:      group,
		RequestId:  requestID,
		Markup:     decK,
		CostFactor: decD,
	}
	now := time.Now().Unix()
	row := model.AdtySiteEarningDaily{
		SiteId:          siteID,
		SiteOwnerUserId: ownerID,
		UserId:          userID,
		Day:             lineDay,
		Kind:            model.AdtySiteEarningKindLine,
		Quota:           quota,
		Revenue:         revenue,
		Platform:        platform,
		Earning:         earning,
		Status:          model.AdtySiteEarningKindLine,
		LineMeta:        model.AdtyJSONObject[model.AdtySiteEarningLineMeta]{Data: &meta},
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	return tx.Create(&row).Error
}

// adtySiteCustomerRisk 取客户的风控状态（仅作审计与管理侧标记，不再自动取消站长消费价差）。
func adtySiteCustomerRisk(userId int) (flag string) {
	var rows []model.AdtySiteCustomer
	if err := model.AdtyLiveSiteCustomer(model.DB).Select("user_id", "risk_flag", "reviewed").Where("user_id = ?", userId).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return ""
	}
	if rows[0].Reviewed {
		return ""
	}
	return rows[0].RiskFlag
}

// AdtySiteEarningHook 给一笔消费或退款记站长收益：quota 是客户的扣费额度（退款传正数，kind 用 refund），
// k、d 是扣费当时的快照。客户不是分站客户或没有 k 时直接返回。
func AdtySiteEarningHook(siteId, userId int, quota int64, k, d float64, kind string, frozenOwnerIDs ...int) {
	if siteId <= 0 || userId <= 0 || quota == 0 || !adtyEarningFactorsUsable(k, d) {
		return
	}
	revenue, platform, earning := AdtySiteEarningSplit(quota, decimal.NewFromFloat(k), decimal.NewFromFloat(d))
	entry := adtySiteEarningEntry{SiteId: siteId, UserId: userId, Kind: kind, Quota: quota, Revenue: revenue, Platform: platform, Earning: earning}
	if kind == model.AdtySiteEarningRefund {
		entry.Quota, entry.Revenue, entry.Platform, entry.Earning = -quota, revenue.Neg(), platform.Neg(), earning.Neg()
	}
	if flag := adtySiteCustomerRisk(userId); flag != "" {
		entry.Reason = flag
	}
	var err error
	if len(frozenOwnerIDs) > 0 {
		entry.SiteOwnerUserId = frozenOwnerIDs[0]
		if entry.SiteOwnerUserId <= 0 {
			err = errors.New("site financial owner snapshot unavailable")
		}
	} else if kind == model.AdtySiteEarningUsage {
		entry.SiteOwnerUserId, err = model.CurrentAdtySiteFinancialOwnerTx(model.DB, siteId)
	}
	if err == nil {
		err = upsertAdtySiteEarningTx(model.DB, adtySiteEarningDayFn(), entry)
	}
	if err != nil {
		common.SysError(common.LogText("record site earning failed site=%d user=%d: %s", siteId, userId, err.Error()))
		if incErr := model.DB.Model(&model.AdtySite{}).Where("id = ?", siteId).
			UpdateColumn("earning_hook_failures", gorm.Expr("earning_hook_failures + 1")).Error; incErr != nil {
			common.SysError(common.LogText("count site earning failure site=%d: %s", siteId, incErr.Error()))
		}
	}
}

// adtyRecordConsumeEarning 是 RecordConsumeLog 的钩子：从 gin 上下文取 11.4 写进去的 k、d。
// 渠道测试（controller/channel-test.go）不经过 HandleGroupRatio 的乘 k，上下文里没有 k，所以不记。
func adtyRecordConsumeEarning(c *gin.Context, userId int, params *model.RecordConsumeLogParams) {
	k, d, ok := AdtySiteMarkupFromContext(c)
	if !ok {
		return
	}
	// 余额下限：收益按实扣记，日志额度减去平台承担的差额。
	charged := int64(params.Quota) - adtyLoggedShortfall(params.Other)
	if charged <= 0 {
		return
	}
	siteID := c.GetInt(AdtySiteIdContextKey)
	reqID := strings.TrimSpace(c.GetString(common.RequestIdKey))
	if reqID == "" {
		reqID = strings.TrimPrefix(strings.TrimSpace(c.GetString(adtyBillingOperationContextKey)), "request:")
	}
	if c.GetBool(adtyDurableBillingContextKey) {
		// Durable billing writes earning lines solely in recordDurableAdtySiteEarningLineTx
		// after review/skip gating and projected commit, preventing duplicate or unreviewed rows.
		return
	}
	AdtySiteEarningHook(siteID, userId, charged, k, d, model.AdtySiteEarningUsage, c.GetInt(AdtySiteOwnerContextKey))
	if lineErr := upsertAdtySiteEarningLineTx(model.DB, siteID, c.GetInt(AdtySiteOwnerContextKey), userId, params.ModelName, params.Group, reqID, charged, k, d); lineErr != nil {
		common.SysError(common.LogText("record site earning line failed site=%d user=%d: %s", siteID, userId, lineErr.Error()))
	}
}

// adtyAppendTaskSiteAdminInfo 把任务快照里的 k、d、站点写进日志的 admin_info（taskBillingOther 调用），
// RecordTaskBillingLog 的钩子从那里读。普通用户的日志投影看不到 admin_info。
func adtyAppendTaskSiteAdminInfo(bc *model.TaskBillingContext, other *model.LogOther) {
	if bc == nil || other == nil || !adtyEarningFactorsUsable(bc.SiteMarkup, bc.SiteCostFactor) {
		return
	}
	other.SetAdmin("site_markup", bc.SiteMarkup)
	other.SetAdmin("site_cost_factor", bc.SiteCostFactor)
	other.SetAdmin("site_id", bc.SiteId)
	other.SetAdmin("site_owner_user_id", bc.SiteOwnerUserId)
}

// adtyRecordTaskBillingEarning 是 RecordTaskBillingLog 的钩子：任务差额结算（consume）记 usage，
// 退款和差额为负（refund）按快照的 k、d 记负收益。
// MJ 退款把提交时写入任务的 k、d 放进 admin_info。没有这份快照的旧任务才回退到当前倍率。
func adtyRecordTaskBillingEarning(params *model.RecordTaskBillingLogParams) {
	if params == nil || params.Quota <= 0 {
		return
	}
	kind := model.AdtySiteEarningUsage
	switch params.LogType {
	case model.LogTypeConsume:
	case model.LogTypeRefund:
		kind = model.AdtySiteEarningRefund
	default:
		return
	}
	snapshot := params.Other.Snapshot()
	adminInfo, _ := snapshot["admin_info"].(map[string]any)
	if key, ok := adminInfo["billing_operation_key"].(string); ok && key != "" {
		op, err := model.GetBillingOperation(key)
		if err != nil {
			common.SysError(common.LogText("task earning payer snapshot failed: %s", err.Error()))
			return
		}
		if op.UserId == params.UserId && op.TokenId == params.TokenId {
			stampRequestUsageOwner(params.Other, op)
		}
		if op.PayerKind == model.BillingPayerOwner {
			return
		}
		adminInfo["site_owner_user_id"] = op.SiteOwnerUserId
	}
	k, _ := adminInfo["site_markup"].(float64)
	d, _ := adminInfo["site_cost_factor"].(float64)
	siteId, _ := adminInfo["site_id"].(int)
	if !adtyEarningFactorsUsable(k, d) {
		if _, isTask := snapshot["is_task"]; isTask {
			return // 主站客户的任务
		}
		site := AdtyBillingSiteForUser(params.UserId)
		if site == nil {
			return
		}
		cost, ok := AdtySiteCostFactor(site)
		if !ok {
			return
		}
		siteId, d = site.Id, cost.InexactFloat64()
		k = adtyMarkupFloat(AdtySiteMarkup(params.UserId, params.Group, params.ModelName), params.UserId, params.Group)
	}
	// 余额下限：差额结算的收益按实扣记（只有补扣会有差额，退款日志里没有这个键）。
	quota := int64(params.Quota) - adtyLoggedShortfall(params.Other)
	if quota <= 0 {
		return
	}
	lineQuota := quota
	if kind == model.AdtySiteEarningRefund {
		lineQuota = -quota
	}
	if adminInfo["billing_operation_key"] != nil {
		// Durable task billing operations project earning lines atomically via
		// recordDurableAdtySiteEarningLineTx, honoring NeedsReview and OriginalSkipped.
		return
	}
	ownerID, err := model.ResolveAdtySiteFinancialOwnerTx(model.DB, siteId, adtyAnyInt(adminInfo["site_owner_user_id"]))
	if err != nil {
		// 与下面 AdtySiteEarningHook 里同一失败语义对齐：日志要能定位到站和人，
		// 计数要让这个站进对账（adty_site_settlement_task 会捞 earning_hook_failures > 0 的站）。
		common.SysError(common.LogText("task earning owner snapshot failed site=%d user=%d kind=%s: %s",
			siteId, params.UserId, kind, err.Error()))
		if incErr := model.DB.Model(&model.AdtySite{}).Where("id = ?", siteId).
			UpdateColumn("earning_hook_failures", gorm.Expr("earning_hook_failures + 1")).Error; incErr != nil {
			common.SysError(common.LogText("count site earning failure site=%d: %s", siteId, incErr.Error()))
		}
		return
	}
	AdtySiteEarningHook(siteId, params.UserId, quota, k, d, kind, ownerID)
	if lineErr := upsertAdtySiteEarningLineTx(model.DB, siteId, ownerID, params.UserId, params.ModelName, params.Group, "", lineQuota, k, d); lineErr != nil {
		common.SysError(common.LogText("record site earning line failed site=%d user=%d: %s", siteId, params.UserId, lineErr.Error()))
	}
}

// adtyBonusUSDForSite 是一笔订单要由站长出的加赠（美元），也就是分站订单的支付方式加赠；不是分站订单返回 0。
func adtyBonusUSDForSite(ext *model.PaymentOrder) decimal.Decimal {
	if ext == nil || ext.SiteId <= 0 {
		return decimal.Zero
	}
	return decimal.Max(ext.BonusUSD, decimal.Zero)
}

// adtySiteBonusAfterCreditTx 在入账事务里记下站长出资的加赠（负数日汇总），供报表使用。
// 分站赠金保障在下单时已冻结，付款后转为保障冻结，实际支出仍为 0；不得在这里再扣钱包。
// 只用 OnConflict DoUpdate 写，不做可能失败的查询（审阅重点 10）。
func adtySiteBonusAfterCreditTx(tx *gorm.DB, ext *model.PaymentOrder) error {
	bonus := adtyBonusUSDForSite(ext)
	if !bonus.IsPositive() || !bonus.Mul(common.QuotaPerUnitDecimal()).Floor().IsPositive() {
		return nil
	}
	// R5-053: Only book site bonus expense when the gift is actually credited now.
	// Deferred gifts (pending/pending_review) book when fulfilled; canceled gifts never book.
	switch ext.GiftFulfillmentStatus {
	case model.AdtyGiftFulfillmentPending, model.AdtyGiftFulfillmentPendingReview, model.AdtyGiftFulfillmentCanceled:
		return nil
	}
	return upsertAdtySiteEarningTx(tx, adtySiteEarningDayTx(tx), adtySiteEarningEntry{
		SiteId: ext.SiteId, SiteOwnerUserId: ext.SiteOwnerUserId, UserId: ext.UserId, Kind: model.AdtySiteEarningBonus, Earning: bonus.Neg(),
	})
}

// adtySiteBonusAfterRefundTx：这笔充值退款时赠金不退给客户（只退没花掉的本金）。按「先花本金」，收回的赠金是
// min(G, R)，客户已经花掉的赠金收不回来，所以站长出的加赠只按收回的比例还给站长：
// 站长出资的加赠 × min(G, R) ÷ G，记一笔 bonus_reversal（正数）。平台优惠码出的赠金收回了不还给任何人
// （adtyBonusUSDForSite 只算站长出的部分）。站长的消费分成不扣：充值本身不产生站长收益，收益来自消费，
// 客户已经花掉的额度是真实消费。
func adtySiteBonusAfterRefundTx(tx *gorm.DB, ext *model.PaymentOrder) error {
	bonus, totalBonusQuota, err := effectiveSiteGiftBasisTx(tx, ext)
	if err != nil {
		return err
	}
	if bonus.IsZero() {
		// R4-015: Pass full order bonus quota as denominator so main-site (SiteId==0)
		// partial refunds shrink pending_review gifts proportionally instead of canceling 100%.
		return cancelPendingGiftFulfillmentOnFullRefundTx(tx, ext, ext.RefundBonusQuota, topUpBonusQuota(ext))
	}
	hasRows, prevReclaimed, cumReclaimed, err := adtyCompletedManualRefundBonusStatsTx(tx, ext)
	if err != nil {
		return err
	}
	var returned decimal.Decimal
	if hasRows {
		if cumReclaimed <= 0 && ext.RefundBonusQuota <= 0 {
			return cancelPendingGiftFulfillmentOnFullRefundTx(tx, ext, 0, totalBonusQuota)
		}
		denom := totalBonusQuota
		if denom <= 0 {
			denom = cumReclaimed
		}
		var cumUSD decimal.Decimal
		if denom > 0 && cumReclaimed >= denom {
			cumUSD = bonus
		} else {
			cumUSD = adtyProportionalGiftUSD(bonus, cumReclaimed, denom)
		}
		prevUSD := adtyProportionalGiftUSD(bonus, prevReclaimed, denom)
		returned = cumUSD.Sub(prevUSD)
	} else {
		if ext.RefundBonusQuota <= 0 {
			return cancelPendingGiftFulfillmentOnFullRefundTx(tx, ext, 0, totalBonusQuota)
		}
		denom := totalBonusQuota
		if denom <= 0 {
			denom = ext.RefundBonusQuota
		}
		reclaimed := min(denom, min(ext.RefundBonusQuota, max(ext.RefundDeductedQuota, 0)))
		if denom > 0 && reclaimed >= denom {
			returned = bonus
		} else {
			returned = adtyProportionalGiftUSD(bonus, reclaimed, denom)
		}
	}
	if returned.IsPositive() {
		if err := upsertAdtySiteEarningTx(tx, adtySiteEarningDayTx(tx), adtySiteEarningEntry{
			SiteId: ext.SiteId, SiteOwnerUserId: ext.SiteOwnerUserId, UserId: ext.UserId, Kind: model.AdtySiteEarningBonusReversal, Earning: returned,
		}); err != nil {
			return err
		}
	}
	return releaseUnusedSiteGiftGuaranteeTx(tx, ext)
}

// ErrAdtyAmountTierRetired is returned when a caller tries to save the retired amount-tier gift.
var ErrAdtyAmountTierRetired = common.NewMessage("Amount-tier bonuses are retired")

func adtyUniqueViolation(err error) bool {
	return model.IsAdtyUniqueViolation(err)
}

// ReviewAdtySiteCustomer 管理员复核风控客户（分站·审核）：认可后之后的消费正常计收益；
// convertSkipped 时把还没结算的 skipped 行改成 usage。
func ReviewAdtySiteCustomer(userId, adminId int, convertSkipped bool) error {
	_, err := ReviewAdtySiteCustomerWithAudit(userId, adminId, convertSkipped)
	return err
}

func ReviewAdtySiteCustomerWithAudit(userId, adminId int, convertSkipped bool) (string, error) {
	return ReviewAdtySiteCustomerWithAuditForActor(userId, adminId, 0, false, convertSkipped)
}

func ReviewAdtySiteCustomerWithAuditForActor(userId, adminId, actorRole int, denyAdminTarget, convertSkipped bool) (string, error) {
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var hint model.AdtySiteCustomer
		if err := tx.Select("user_id", "site_id").Where("user_id = ?", userId).First(&hint).Error; err != nil {
			return err
		}
		var site model.AdtySite
		holdPositive := false
		if hint.SiteId > 0 {
			if err := model.AdtyLockForUpdate(tx).Select("id", "owner_user_id", "status", "settle_hold_reason", "settle_holds").First(&site, hint.SiteId).Error; err != nil {
				return err
			}
			if (actorRole > 0 || denyAdminTarget) && site.OwnerUserId > 0 {
				var owner model.User
				if err := model.AdtyLockForUpdate(tx).Select("id", "role").First(&owner, site.OwnerUserId).Error; err != nil {
					return err
				}
				if adminId > 0 && adminId == owner.Id {
					return model.ErrUserQuotaPermission
				}
				if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= owner.Role {
					return model.ErrUserQuotaPermission
				}
				if denyAdminTarget && owner.Role >= common.RoleAdminUser {
					return model.ErrAdminTargetSessionRequired
				}
			}
			if convertSkipped {
				if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
					SiteID:    hint.SiteId,
					AccountID: site.OwnerUserId,
				}); err != nil {
					return err
				}
				if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
					SiteID:    hint.SiteId,
					AccountID: userId,
				}); err != nil {
					return err
				}
				var unresolvedReview int64
				if hasEarnEv, evErr := model.AdtyTableExists(tx, &model.AdtySiteEarningEvent{}); evErr != nil {
					return evErr
				} else if hasEarnEv {
					if err := tx.Model(&model.AdtySiteEarningEvent{}).
						Where("site_id = ? AND review_status = ?", hint.SiteId, model.AdtyEarningNeedsReview).
						Count(&unresolvedReview).Error; err != nil {
						return err
					}
				}
				holdPositive = site.Status == model.AdtySiteStatusPending || site.HasAdtySettlementHold() || unresolvedReview > 0
			}
		}
		// R7-004: Pre-lock site earnings wallet BEFORE AdtySiteCustomer when converting
		// skipped rows so lock order matches ApplyBillingSettlement
		// (AdtySite -> User -> AdtySiteWallet(earnings[, margin]) -> AdtySiteCustomer -> AdtySiteEarningDaily).
		if convertSkipped && hint.SiteId > 0 {
			if site.Status == model.AdtySiteStatusClosed {
				if err := preLockAdtySiteWalletsTx(tx, hint.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
					return err
				}
			} else if err := preLockAdtySiteWalletsTx(tx, hint.SiteId, model.AdtySiteWalletEarnings); err != nil {
				return err
			}
		}
		var customer model.AdtySiteCustomer
		if err := model.AdtyLockForUpdate(tx).Where("user_id = ?", userId).First(&customer).Error; err != nil {
			return err
		}
		if customer.SiteId != hint.SiteId {
			return model.ErrBillingOperationConflict
		}
		history := append(model.AdtyJSONSlice[model.AdtyCustomerRiskReview](nil), customer.RiskReviewHistory...)
		history = append(history, model.AdtyCustomerRiskReview{
			Seq:            int64(len(history) + 1),
			SiteId:         customer.SiteId,
			RiskFlag:       customer.RiskFlag,
			ConvertSkipped: convertSkipped,
			CreatedAt:      time.Now().Unix(),
		})
		custUpdates := map[string]any{
			"reviewed":            true,
			"risk_review_history": history,
		}
		if convertSkipped {
			custUpdates["earning_risk_released"] = true
		}
		if err := tx.Model(&model.AdtySiteCustomer{}).Where("user_id = ?", userId).Updates(custUpdates).Error; err != nil {
			return err
		}
		if convertSkipped {
			var events []model.AdtySiteEarningEvent
			if err := model.AdtyLockForUpdate(tx).Where("user_id = ? AND site_id = ? AND risk_flag <> ? AND (risk_released = ? OR risk_released IS NULL) AND (review_status = ? OR review_status IS NULL)",
				userId, customer.SiteId, "", false, "").Order("operation_key ASC").Find(&events).Error; err != nil {
				return err
			}
			for _, event := range events {
				if err := tx.Model(&event).Update("risk_released", true).Error; err != nil {
					return err
				}
			}
			var rows []model.AdtySiteEarningDaily
			if err := tx.Where("user_id = ? AND site_id = ? AND kind = ? AND status = ?", userId, customer.SiteId,
				model.AdtySiteEarningSkipped, model.AdtySiteEarningPending).Order("id ASC").Find(&rows).Error; err != nil {
				return err
			}
			for _, row := range rows {
				// Old operation aggregates can contain both heuristic flags and
				// explicit finance exclusions. Preserve the latter in this row.
				retained := adtySiteEarningEntry{}
				if strings.Contains(row.Day, "+op") {
					var aggregates int64
					if err := tx.Model(&model.AdtySiteEarningDaily{}).Where("site_id = ? AND user_id = ? AND site_owner_user_id = ? AND kind = ? AND status = ? AND (day = ? OR day LIKE ?)",
						row.SiteId, row.UserId, row.SiteOwnerUserId, model.AdtySiteEarningSkipped, model.AdtySiteEarningPending, adtyEarningDayOf(row.Day)+"+op", adtyEarningDayOf(row.Day)+"+op+%").Count(&aggregates).Error; err != nil {
						return err
					}
					if aggregates != 1 {
						return model.ErrBillingOperationConflict
					}
					var excluded []model.AdtySiteEarningEvent
					if err := tx.Where("site_id = ? AND user_id = ? AND site_owner_user_id IN ? AND day = ? AND projected = ? AND review_status IN ?",
						row.SiteId, row.UserId, []int{0, row.SiteOwnerUserId}, adtyEarningDayOf(row.Day), true, []string{model.AdtyEarningOriginalSkipped, model.AdtyEarningTaskUnearned}).Find(&excluded).Error; err != nil {
						return err
					}
					for _, event := range excluded {
						revenue, platform, earning, err := adtyDurableEarningSplitTx(tx, &event)
						if err != nil {
							return err
						}
						retained.Quota += int64(event.Quota)
						retained.Revenue = retained.Revenue.Add(revenue)
						retained.Platform = retained.Platform.Add(platform)
						retained.Earning = retained.Earning.Add(earning)
					}
				}
				quota, revenue, platform, earning := row.Quota-retained.Quota, row.Revenue.Sub(retained.Revenue), row.Platform.Sub(retained.Platform), row.Earning.Sub(retained.Earning)
				if quota == 0 && revenue.IsZero() && platform.IsZero() && earning.IsZero() {
					continue
				}
				kind := model.AdtySiteEarningUsage
				if quota < 0 || (quota == 0 && earning.IsNegative()) {
					kind = model.AdtySiteEarningRefund
				}
				if err := upsertAdtySiteEarningTx(tx, row.Day, adtySiteEarningEntry{
					SiteId: row.SiteId, SiteOwnerUserId: row.SiteOwnerUserId, UserId: row.UserId, Kind: kind,
					OperationKey: fmt.Sprintf("customer-risk-review:%d", row.Id),
					Reason:       row.Reason, Quota: quota, Revenue: revenue, Platform: platform, Earning: earning,
					ImmediateCredit: !(holdPositive && earning.IsPositive()),
				}); err != nil {
					return err
				}
				if retained.Quota != 0 || !retained.Revenue.IsZero() || !retained.Platform.IsZero() || !retained.Earning.IsZero() {
					if err := tx.Model(&model.AdtySiteEarningDaily{}).Where("id = ?", row.Id).Updates(map[string]any{
						"quota": retained.Quota, "revenue": retained.Revenue, "platform": retained.Platform, "earning": retained.Earning,
					}).Error; err != nil {
						return err
					}
					continue
				}
				if err := tx.Where("id = ?", row.Id).Delete(&model.AdtySiteEarningDaily{}).Error; err != nil {
					return err
				}
			}
		}
		var auditErr error
		auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, customer.SiteId, "customer_review", adminId, map[string]any{"user_id": userId, "risk_flag": customer.RiskFlag},
			map[string]any{"reviewed": true, "convert_skipped": convertSkipped}, "")
		return auditErr
	})
	if err != nil {
		return "", err
	}
	if auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
		return auditEvent.EventId, nil
	}
	return "", nil
}
