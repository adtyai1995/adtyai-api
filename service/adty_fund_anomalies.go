package service

import (
	"database/sql"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	AdtyAnomalyBalanceLedgerGap      = "balance_ledger_gap"
	AdtyAnomalyOpenShortfallHold     = "open_shortfall_hold"
	AdtyAnomalyMargin                = "margin_anomaly"
	AdtyAnomalyDuplicateCredit       = "duplicate_credit"
	AdtyAnomalyDuplicateRefund       = "duplicate_refund"
	AdtyAnomalyOrderSuccessUnbooked  = "order_success_unbooked"
	AdtyAnomalyGiftGuaranteeShort    = "gift_guarantee_short"
	AdtyAnomalyEarningSupplyMismatch = "earning_supply_mismatch"
	AdtyAnomalyRefundAmountMismatch  = "refund_amount_mismatch"
	AdtyAnomalyOperatingShortfall    = "operating_shortfall"
)

type adtyFundAnomalyItem struct {
	Kind, Ref, OrderRef, Difference, Evidence string
	SiteID, AccountID                         int
}

func detectAdtyFundAnomalies(siteID int) ([]adtyFundAnomalyItem, error) {
	if siteID < 0 {
		return nil, ErrAdtySiteWalletInvalidOperation
	}
	var items []adtyFundAnomalyItem
	var opts *sql.TxOptions
	if model.DB.Dialector.Name() == "postgres" {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	// Every comparison must observe the same committed state. In particular,
	// a wallet credit cannot land between its balance and ledger-sum reads.
	err := model.DB.Transaction(func(db *gorm.DB) error {
		var err error
		items, err = detectAdtyFundAnomaliesTx(db, siteID)
		return err
	}, opts)
	return items, err
}

func detectAdtyFundAnomaliesTx(db *gorm.DB, siteID int) ([]adtyFundAnomalyItem, error) {
	if siteID < 0 {
		return nil, ErrAdtySiteWalletInvalidOperation
	}
	if siteID == 0 {
		return detectMainSiteFundAnomalies(db)
	}
	items, err := detectExistingAdtyFundAnomalies(db, siteID)
	if err != nil {
		return nil, err
	}
	unbooked, err := detectUnbookedSuccessfulOrders(db, siteID)
	if err != nil {
		return nil, err
	}
	items = append(items, unbooked...)
	gifts, err := detectInsufficientGiftGuarantees(db, siteID)
	if err != nil {
		return nil, err
	}
	items = append(items, gifts...)
	earnings, err := detectEarningSupplyMismatches(db, siteID)
	if err != nil {
		return nil, err
	}
	items = append(items, earnings...)
	refunds, err := detectRefundAmountMismatches(db, siteID)
	if err != nil {
		return nil, err
	}
	items = append(items, refunds...)
	return items, nil
}

func detectMainSiteFundAnomalies(db *gorm.DB) ([]adtyFundAnomalyItem, error) {
	var items []adtyFundAnomalyItem
	principalQuota, giftQuota, lotGap, err := adtySiteCustomerPrincipalAndGiftQuota(db, 0)
	if err != nil {
		return nil, err
	}
	if lotGap != 0 {
		items = append(items, adtyFundAnomalyItem{
			Kind:       AdtyAnomalyBalanceLedgerGap,
			Ref:        "main:balance_ledger_gap",
			SiteID:     0,
			Difference: decimal.NewFromInt(lotGap).Div(common.QuotaPerUnitDecimal()).String(),
			Evidence: mustAnomalyEvidence(map[string]any{
				"customer_principal":   decimal.NewFromInt(principalQuota).Div(common.QuotaPerUnitDecimal()).String(),
				"customer_gift":        decimal.NewFromInt(giftQuota).Div(common.QuotaPerUnitDecimal()).String(),
				"fund_batch_gap_quota": lotGap,
			}),
		})
	}
	var holds int64
	if err := db.Table("billing_operations AS h").
		Joins("JOIN users u ON u.id = h.user_id").
		Where("u.site_id = 0 AND u.deleted_at IS NULL AND h.hold_status = ?", model.AdtyBillingHoldOpen).
		Count(&holds).Error; err != nil {
		return nil, err
	}
	if holds > 0 {
		items = append(items, adtyFundAnomalyItem{
			Kind:       AdtyAnomalyOpenShortfallHold,
			Ref:        "main:open_shortfall_hold",
			SiteID:     0,
			Difference: strconv.FormatInt(holds, 10),
			Evidence:   mustAnomalyEvidence(map[string]any{"open_holds": holds}),
		})
	}
	dupCredit, err := adtyDuplicateEventTradeNos(db, 0, "credited", "")
	if err != nil {
		return nil, err
	}
	if len(dupCredit) > 0 {
		items = append(items, adtyFundAnomalyItem{
			Kind:       AdtyAnomalyDuplicateCredit,
			Ref:        "main:duplicate_credit",
			SiteID:     0,
			Difference: strconv.Itoa(len(dupCredit)),
			Evidence:   mustAnomalyEvidence(map[string]any{"trade_nos": dupCredit, "reason": "repeated credited payment events"}),
		})
	}
	dupRefund, err := adtyDuplicateEventTradeNos(db, 0, "", "refund.succeeded")
	if err != nil {
		return nil, err
	}
	if len(dupRefund) > 0 {
		items = append(items, adtyFundAnomalyItem{
			Kind:       AdtyAnomalyDuplicateRefund,
			Ref:        "main:duplicate_refund",
			SiteID:     0,
			Difference: strconv.Itoa(len(dupRefund)),
			Evidence:   mustAnomalyEvidence(map[string]any{"trade_nos": dupRefund, "reason": "repeated refund.succeeded payment events"}),
		})
	}
	unbooked, err := detectUnbookedSuccessfulOrders(db, 0)
	if err != nil {
		return nil, err
	}
	items = append(items, unbooked...)
	refunds, err := detectRefundAmountMismatches(db, 0)
	if err != nil {
		return nil, err
	}
	items = append(items, refunds...)
	return items, nil
}

func detectExistingAdtyFundAnomalies(db *gorm.DB, siteID int) ([]adtyFundAnomalyItem, error) {
	var wallets []model.AdtySiteWallet
	if err := db.Where("site_id = ?", siteID).Find(&wallets).Error; err != nil {
		return nil, err
	}
	balanceGap := int64(0)
	marginGap := decimal.Zero
	var operating decimal.Decimal
	var walletMismatches []map[string]any
	for _, wallet := range wallets {
		var sumRow struct {
			Total decimal.Decimal `gorm:"column:total"`
		}
		if err := db.Model(&model.AdtySiteWalletLedger{}).
			Select("COALESCE(SUM(delta), 0) AS total").
			Where("wallet_id = ?", wallet.Id).
			Scan(&sumRow).Error; err != nil {
			return nil, err
		}
		sum := sumRow.Total.Round(8)
		if !sum.Equal(wallet.Balance) {
			balanceGap = 1
			walletMismatches = append(walletMismatches, map[string]any{
				"wallet_id": wallet.Id, "kind": wallet.Kind,
				"balance": wallet.Balance.String(), "ledger_sum": sum.String(),
				"difference": wallet.Balance.Sub(sum).String(),
			})
		}
		if wallet.Kind == model.AdtySiteWalletOperating {
			operating = wallet.Balance
		}
		if wallet.Kind == model.AdtySiteWalletMargin {
			siteClosed := false
			if hasSite, sErr := model.AdtyTableExists(db, &model.AdtySite{}); sErr == nil && hasSite {
				var st model.AdtySite
				if qErr := db.Select("status").Where("id = ?", siteID).Limit(1).Find(&st).Error; qErr != nil {
					return nil, qErr
				}
				siteClosed = st.Status == model.AdtySiteStatusClosed
			}
			if siteClosed {
				// Closed sites are exempt from the active-site 0.9T cycle cap (both full
				// margin refunds and closed-site invite commission coverage use unoccupied
				// margin); only negative balance or frozen > balance is a real margin anomaly.
				totalFrozen := wallet.FrozenUSD.Add(wallet.ExcessFrozenUSD)
				if wallet.Balance.IsNegative() {
					marginGap = wallet.Balance.Abs()
				} else if totalFrozen.GreaterThan(wallet.Balance) {
					marginGap = totalFrozen.Sub(wallet.Balance)
				}
			} else {
				// R3-P1-08: Archived full-margin refunds legitimately freeze 100% of margin balance
				// (explicitly bypassing 0.9T cycle limits); exclude active margin_refund holds
				// from cycle-cap anomaly detection so full refunds never trigger false margin_anomaly.
				effectiveFrozen := wallet.FrozenUSD
				if hasWd, wErr := model.AdtyTableExists(db, &model.AdtyWithdrawal{}); wErr == nil && hasWd {
					var refundHeld struct {
						Total decimal.Decimal
					}
					if qErr := db.Model(&model.AdtyWithdrawal{}).
						Select("COALESCE(SUM(amount_usd), 0) AS total").
						Where("site_id = ? AND domain = ? AND status IN ?",
							siteID,
							model.AdtyWithdrawalDomainSiteOwnerMarginRefund,
							[]string{model.AdtyWithdrawalStatusPending, model.AdtyWithdrawalStatusPaying}).
						Scan(&refundHeld).Error; qErr != nil {
						return nil, qErr
					}
					if refundHeld.Total.IsPositive() {
						effectiveFrozen = effectiveFrozen.Sub(refundHeld.Total)
						if effectiveFrozen.IsNegative() {
							effectiveFrozen = decimal.Zero
						}
					}
				}
				ceiling := decimal.Max(AdtyMarginCycleLimit(wallet.CycleTierUSD), wallet.CycleCarryFrozenUSD)
				over := wallet.CycleUsedUSD.Add(effectiveFrozen).Sub(ceiling)
				if over.IsPositive() {
					marginGap = over
				}
				// R9-P2-02: Also flag negative margin balance or total holds exceeding
				// balance on active/closing sites (not only closed sites).
				totalFrozen := wallet.FrozenUSD.Add(wallet.ExcessFrozenUSD)
				if wallet.Balance.IsNegative() {
					marginGap = decimal.Max(marginGap, wallet.Balance.Abs())
				}
				if totalFrozen.GreaterThan(wallet.Balance) {
					marginGap = decimal.Max(marginGap, totalFrozen.Sub(wallet.Balance))
				}
			}
		}
	}
	// Stored principal lots remain operating liabilities until settlement. Gifts
	// keep their original backing and are reconciled separately (ISS-R1-0075).
	principalQuota, giftQuota, lotGap, err := adtySiteCustomerPrincipalAndGiftQuota(db, siteID)
	if err != nil {
		return nil, err
	}
	principal := decimal.NewFromInt(principalQuota).Div(common.QuotaPerUnitDecimal())
	giftUSD := decimal.NewFromInt(giftQuota).Div(common.QuotaPerUnitDecimal())
	// Both API and approved refund reservations remain a liability until
	// settlement/reclaim reduces the original batch and operating balance.
	var ownerQuota int64
	if err := db.Table("adty_fund_batches b").
		Joins("JOIN adty_sites s ON s.id = b.site_id AND s.owner_user_id = b.user_id").
		Joins("JOIN users u ON u.id = b.user_id").
		Where("b.site_id = ? AND b.kind = ? AND u.site_id <> ?", siteID, model.AdtyFundBatchKindPrincipal, siteID).
		Select("COALESCE(SUM(b.remaining),0)").Scan(&ownerQuota).Error; err != nil {
		return nil, err
	}
	ownerPrincipal := decimal.NewFromInt(ownerQuota).Div(common.QuotaPerUnitDecimal())
	var unsettledOpQuota int64
	hasOpEventTable, err := model.AdtyTableExists(db, &model.AdtyOperatingPrincipalEvent{})
	if err != nil {
		return nil, err
	}
	if hasOpEventTable {
		if err := db.Model(&model.AdtyOperatingPrincipalEvent{}).
			Where("event_type = ? AND site_id = ? AND settled = ?", model.AdtyPrincipalEventTypeOperating, siteID, false).
			Select("COALESCE(SUM(quota),0)").
			Scan(&unsettledOpQuota).Error; err != nil {
			return nil, err
		}
	}
	unsettledOpUSD := decimal.NewFromInt(unsettledOpQuota).Div(common.QuotaPerUnitDecimal()).Round(8)
	operatingGap := ReconcileOperatingWallet(principal.Add(ownerPrincipal), operating.Add(unsettledOpUSD))
	if !operatingGap.IsZero() || lotGap != 0 {
		balanceGap = 1
	}
	var holds int64
	if err := db.Table("billing_operations AS h").
		Joins("JOIN users u ON u.id = h.user_id").
		Where("u.site_id = ? AND u.deleted_at IS NULL AND h.hold_status = ?", siteID, model.AdtyBillingHoldOpen).
		Count(&holds).Error; err != nil {
		return nil, err
	}
	kinds := AdtyFundAnomalies(balanceGap, int(holds), marginGap)
	dupCredit, err := adtyDuplicateEventTradeNos(db, siteID, "credited", "")
	if err != nil {
		return nil, err
	}
	dupRefund, err := adtyDuplicateEventTradeNos(db, siteID, "", "refund.succeeded")
	if err != nil {
		return nil, err
	}
	if len(dupCredit) > 0 {
		kinds = append(kinds, AdtyAnomalyDuplicateCredit)
	}
	if len(dupRefund) > 0 {
		kinds = append(kinds, AdtyAnomalyDuplicateRefund)
	}

	ref := strconv.Itoa(siteID)
	var items []adtyFundAnomalyItem
	for _, kind := range kinds {
		item := adtyFundAnomalyItem{Kind: kind, Ref: ref, SiteID: siteID}
		switch kind {
		case AdtyAnomalyBalanceLedgerGap:
			item.Difference = operatingGap.String()
			if operatingGap.IsZero() && lotGap != 0 {
				item.Difference = decimal.NewFromInt(lotGap).Div(common.QuotaPerUnitDecimal()).String()
			}
			item.Evidence = mustAnomalyEvidence(map[string]any{
				"operating_wallet":           operating.String(),
				"unsettled_operating_events": unsettledOpUSD.String(),
				"customer_principal":         principal.String(),
				"owner_principal":            ownerPrincipal.String(),
				"customer_gift":              giftUSD.String(),
				"fund_batch_gap_quota":       lotGap,
				"operating_gap":              operatingGap.String(),
				"wallet_mismatches":          walletMismatches,
			})
		case AdtyAnomalyOpenShortfallHold:
			item.Difference = strconv.FormatInt(holds, 10)
			item.Evidence = mustAnomalyEvidence(map[string]any{"open_holds": holds})
		case AdtyAnomalyMargin:
			item.Difference = marginGap.String()
			item.Evidence = mustAnomalyEvidence(map[string]any{"cycle_overage_usd": marginGap.String()})
		case AdtyAnomalyDuplicateCredit:
			item.Difference = strconv.Itoa(len(dupCredit))
			item.Evidence = mustAnomalyEvidence(map[string]any{"trade_nos": dupCredit, "reason": "repeated credited payment events"})
		case AdtyAnomalyDuplicateRefund:
			item.Difference = strconv.Itoa(len(dupRefund))
			item.Evidence = mustAnomalyEvidence(map[string]any{"trade_nos": dupRefund, "reason": "repeated refund.succeeded payment events"})
		}
		items = append(items, item)
	}
	return items, nil
}

// adtySiteCustomerPrincipalAndGiftQuota separates unconsumed customer principal
// liability from unconsumed gift/bonus quota for siteID (G.3 / A.11 / A.12).
// Lot remaining includes reservations until settlement. Compare it separately
// with the logical wallet plus outstanding shares so a gap cannot become principal.
func adtySiteCustomerPrincipalAndGiftQuota(db *gorm.DB, siteID int) (principalQuota int64, giftQuota int64, lotGap int64, err error) {
	type userQuotaRow struct {
		Id           int `gorm:"column:id"`
		Quota        int `gorm:"column:quota"`
		QuotaPending int `gorm:"column:quota_pending"`
	}
	type batchSplit struct {
		sitePrincipal int64
		siteGift      int64
		allPrincipal  int64
		allGift       int64
		hasAnyLots    bool
	}
	type activeBatchRow struct {
		UserId    int    `gorm:"column:user_id"`
		SiteId    *int   `gorm:"column:site_id"`
		Kind      string `gorm:"column:kind"`
		Remaining int64  `gorm:"column:remaining"`
	}

	hasFundBatchTable, err := model.AdtyTableExists(db, &model.AdtyFundBatch{})
	if err != nil {
		return 0, 0, 0, err
	}
	hasAllocTable, err := model.AdtyTableExists(db, &model.AdtyFundAllocation{})
	if err != nil {
		return 0, 0, 0, err
	}

	const userBatchSize = 2000
	lastUserID := 0
	for {
		var users []userQuotaRow
		if err := db.Model(&model.User{}).
			Select("id, quota, quota_pending").
			Where("site_id = ? AND id > ?", siteID, lastUserID).
			Order("id ASC").
			Limit(userBatchSize).
			Find(&users).Error; err != nil {
			return 0, 0, 0, err
		}
		if len(users) == 0 {
			break
		}
		lastUserID = users[len(users)-1].Id
		userIDs := make([]int, 0, len(users))
		for _, u := range users {
			userIDs = append(userIDs, u.Id)
		}

		byUser := make(map[int]batchSplit, len(users))
		if hasFundBatchTable {
			var batches []activeBatchRow
			if err := db.Model(&model.AdtyFundBatch{}).
				Select("user_id, site_id, kind, remaining").
				Where("user_id IN ? AND remaining > 0", userIDs).
				Find(&batches).Error; err != nil {
				return 0, 0, 0, err
			}
			for _, b := range batches {
				split := byUser[b.UserId]
				split.hasAnyLots = true
				inTargetSite := b.SiteId == nil || *b.SiteId == siteID
				switch b.Kind {
				case model.AdtyFundBatchKindPrincipal:
					split.allPrincipal += b.Remaining
					if inTargetSite {
						split.sitePrincipal += b.Remaining
					}
				case model.AdtyFundBatchKindBonus, model.AdtyFundBatchKindExpiringBonus:
					split.allGift += b.Remaining
					if inTargetSite {
						split.siteGift += b.Remaining
					}
				}
				byUser[b.UserId] = split
			}
		}

		heldByUser := map[int]int64{}
		if hasAllocTable && hasFundBatchTable {
			var held []struct {
				UserId int
				Quota  int64
			}
			if err := db.Table("adty_fund_allocations AS a").
				Joins("JOIN adty_fund_batches b ON b.id = a.batch_id").
				Select("a.user_id, COALESCE(SUM(a.held - a.settled), 0) AS quota").
				Where("a.user_id IN ? AND a.held > a.settled AND a.operation_id NOT LIKE ?", userIDs, "owner-refund:%").
				Group("a.user_id").Scan(&held).Error; err != nil {
				return 0, 0, 0, err
			}
			for _, row := range held {
				heldByUser[row.UserId] = row.Quota
			}
		}

		// Users with non-zero balance/holds but zero remaining > 0 batches may have
		// depleted historical lots (real gap) vs truly legacy accounts (no lots ever).
		if hasFundBatchTable {
			var checkDepletedIDs []int
			for _, u := range users {
				if byUser[u.Id].hasAnyLots {
					continue
				}
				if int64(u.Quota)+int64(u.QuotaPending) != 0 || heldByUser[u.Id] != 0 {
					checkDepletedIDs = append(checkDepletedIDs, u.Id)
				}
			}
			if len(checkDepletedIDs) > 0 {
				var depletedLotUsers []int
				if err := db.Model(&model.AdtyFundBatch{}).
					Distinct("user_id").
					Where("user_id IN ?", checkDepletedIDs).
					Pluck("user_id", &depletedLotUsers).Error; err != nil {
					return 0, 0, 0, err
				}
				for _, uid := range depletedLotUsers {
					split := byUser[uid]
					split.hasAnyLots = true
					byUser[uid] = split
				}
			}
		}

		for _, u := range users {
			logical := int64(u.Quota) + int64(u.QuotaPending)
			split := byUser[u.Id]
			if !split.hasAnyLots {
				// Historical accounts without any lots retain the logical-balance fallback.
				principalQuota += logical
				continue
			}
			// Return only target-site lots for this site's operating balance, while
			// reconciling the user's global wallet against all of their lots so valid
			// cross-site lots (e.g. legacy owner self-use lots) never trigger false gaps.
			principalQuota += split.sitePrincipal
			giftQuota += split.siteGift
			gap := logical + heldByUser[u.Id] - split.allPrincipal - split.allGift
			if gap < 0 {
				gap = -gap
			}
			lotGap += gap
		}

		if len(users) < userBatchSize {
			break
		}
	}
	return principalQuota, giftQuota, lotGap, nil
}

func adtyDuplicateEventTradeNos(db *gorm.DB, siteID int, outcome, eventType string) ([]string, error) {
	if db.Dialector != nil && db.Dialector.Name() == "postgres" {
		sqlParts := []string{
			`SELECT o.trade_no
			 FROM payment_orders o
			 CROSS JOIN LATERAL jsonb_array_elements(
			   CASE WHEN jsonb_typeof(o.payment_events) = 'array' THEN o.payment_events ELSE '[]'::jsonb END
			 ) AS ev
			 WHERE o.site_id = ?
			   AND o.payment_events IS NOT NULL
			   AND jsonb_typeof(o.payment_events) = 'array'
			   AND jsonb_array_length(
			     CASE WHEN jsonb_typeof(o.payment_events) = 'array' THEN o.payment_events ELSE '[]'::jsonb END
			   ) > 1`,
		}
		args := []any{siteID}
		if outcome != "" {
			sqlParts = append(sqlParts, "AND ev->>'outcome' = ?")
			args = append(args, outcome)
		}
		if eventType != "" {
			sqlParts = append(sqlParts, "AND ev->>'event_type' = ?")
			args = append(args, eventType)
		}
		sqlParts = append(sqlParts, "GROUP BY o.trade_no HAVING COUNT(*) > 1 ORDER BY o.trade_no ASC")
		var trades []string
		if err := db.Raw(strings.Join(sqlParts, " "), args...).Scan(&trades).Error; err != nil {
			return nil, err
		}
		return trades, nil
	}
	const batchSize = 1000
	var trades []string
	var lastID int64
	for {
		var orders []model.PaymentOrder
		if err := db.Select("id", "trade_no", "payment_events").
			Where("site_id = ? AND id > ?", siteID, lastID).
			Order("id ASC").
			Limit(batchSize).
			Find(&orders).Error; err != nil {
			return nil, err
		}
		if len(orders) == 0 {
			break
		}
		lastID = orders[len(orders)-1].Id
		for _, order := range orders {
			if len(order.PaymentEvents) <= 1 {
				continue
			}
			count := 0
			for _, ev := range order.PaymentEvents {
				if outcome != "" && ev.Outcome != outcome {
					continue
				}
				if eventType != "" && ev.EventType != eventType {
					continue
				}
				count++
			}
			if count > 1 {
				trades = append(trades, order.TradeNo)
			}
		}
		if len(orders) < batchSize {
			break
		}
	}
	return trades, nil
}

// upsertOpenAdtyAnomalyDisposition 记录一次检出，并保证同一异常只有一条 open 处置行。
//
// 查和写放在同一事务里，并按异常身份串行：手动刷新和定时扫描（或两个节点）同时
// 发现同一条异常时，两边都会读到「没有 open 行」再各插一条。这一点没法交给唯一
// 约束兜底——(kind, ref) 在本表里本来就可以重复（`batch_register` 按 note 区分
// 发起人，同一条异常也会被重新检出），唯一索引会把它们一起挡住。
func upsertOpenAdtyAnomalyDisposition(item adtyFundAnomalyItem) error {
	return model.DB.Transaction(func(tx *gorm.DB) error {
		return upsertOpenAdtyAnomalyDispositionTx(tx, item)
	})
}

func upsertOpenAdtyAnomalyDispositionTx(tx *gorm.DB, item adtyFundAnomalyItem) error {
	kind, ref := strings.TrimSpace(item.Kind), strings.TrimSpace(item.Ref)
	if tx == nil || kind == "" || ref == "" || item.SiteID < 0 {
		return common.NewMessage("Invalid parameters")
	}
	updates := map[string]any{
		"site_id": item.SiteID, "account_id": item.AccountID,
		"order_ref":  strings.TrimSpace(item.OrderRef),
		"difference": item.Difference, "evidence": item.Evidence,
	}
	if err := lockAdtyOpenAnomalyDisposition(tx, kind, ref); err != nil {
		return err
	}
	var existing []model.AdtyAnomalyDisposition
	lookup := model.AdtyLockForUpdate(tx).
		Where("kind = ? AND ref = ? AND status IN ?", kind, ref, []string{adtyAnomalyDispositionOpen, "reviewing"}).
		Limit(1).Find(&existing)
	if lookup.Error != nil {
		return lookup.Error
	}
	if lookup.RowsAffected == 0 {
		return tx.Create(&model.AdtyAnomalyDisposition{
			Kind: kind, Ref: ref, Status: adtyAnomalyDispositionOpen, Note: "detected",
			SiteId: item.SiteID, AccountId: item.AccountID, OrderRef: strings.TrimSpace(item.OrderRef),
			Difference: item.Difference, Evidence: item.Evidence,
		}).Error
	}
	return tx.Model(&existing[0]).Updates(updates).Error
}

// lockAdtyOpenAnomalyDisposition 让同一条异常的「查-插」互斥。生产库只有
// PostgreSQL（CheckAdtyPostgreSQL），advisory lock 随事务结束释放，跨节点同样
// 生效；SQLite 没有这把锁，但它单写，第二个写者会被挡住而不是提交出重复行。
func lockAdtyOpenAnomalyDisposition(tx *gorm.DB, kind, ref string) error {
	if !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return nil
	}
	key := "adty-anomaly-disposition\x1f" + kind + "\x1f" + ref
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", key).Error
}

func mustAnomalyEvidence(fields map[string]any) string {
	raw, err := common.Marshal(fields)
	if err != nil {
		return ""
	}
	return string(raw)
}
