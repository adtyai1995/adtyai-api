package service

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func normalizeAdtyEarningDay(day string) string {
	day = strings.TrimSpace(day)
	if base, _, ok := strings.Cut(day, "+"); ok {
		return strings.TrimSpace(base)
	}
	return day
}

func adtyEarningEventKind(event model.AdtySiteEarningEvent) (string, bool) {
	if event.ReviewStatus == model.AdtyEarningNeedsReview {
		return "", false
	}
	kind := model.AdtySiteEarningUsage
	if event.Quota < 0 {
		kind = model.AdtySiteEarningRefund
	}
	if model.AdtyEarningIsSkipped(event.ReviewStatus) {
		kind = model.AdtySiteEarningSkipped
	}
	return kind, true
}

func detectEarningSupplyMismatches(db *gorm.DB, siteID int) ([]adtyFundAnomalyItem, error) {
	var items []adtyFundAnomalyItem
	seen := map[string]struct{}{}

	var dailies []model.AdtySiteEarningDaily
	if err := db.Where("site_id = ? AND kind IN ?", siteID,
		[]string{model.AdtySiteEarningUsage, model.AdtySiteEarningRefund, model.AdtySiteEarningSkipped}).
		Find(&dailies).Error; err != nil {
		return nil, err
	}
	type eventSum struct {
		UserId                            int
		BaseDay                           string
		Kind                              string
		Quota                             int64
		ProjectedCount                    int
		OfficialPlatform, OfficialEarning decimal.Decimal
	}
	sumsByKind := map[string]eventSum{}
	eventDays := map[string]bool{}
	kindOrder := make([]string, 0)
	// S04-P1-06: Scan projected earning events in bounded batches with batched
	// IN preloading of billing_operations to prevent full-table OOM and N+1 SQL.
	const batchSize = 500
	lastOpKey := ""
	for {
		var events []model.AdtySiteEarningEvent
		if err := db.Where("site_id = ? AND projected = ? AND operation_key > ?", siteID, true, lastOpKey).
			Order("operation_key ASC").
			Limit(batchSize).
			Find(&events).Error; err != nil {
			return nil, err
		}
		if len(events) == 0 {
			break
		}
		lastOpKey = events[len(events)-1].OperationKey
		opsByKey, err := adtyBatchLoadBillingOpsTx(db, events)
		if err != nil {
			return nil, err
		}
		for i := range events {
			event := events[i]
			k := decimal.NewFromFloat(event.Markup)
			if event.Quota == 0 || !k.IsPositive() {
				continue
			}
			kind, ok := adtyEarningEventKind(event)
			if !ok {
				continue
			}
			baseDay := normalizeAdtyEarningDay(event.Day)
			if baseDay == "" {
				continue
			}
			_, officialPlatform, officialEarning := OfficialAdtySupplySplit(event.AccountedQuota(), k)
			if op, found := opsByKey[event.OperationKey]; found && op.UserId == event.UserId && op.SiteId == event.SiteId {
				if snapshot := op.RequestPriceSnapshot(); snapshot != nil {
					group, gOK := model.ParseSnapshotDecimal(snapshot.GroupRatio)
					cost, cOK := model.ParseSnapshotDecimal(snapshot.SiteCostFactor)
					billed, bOK := snapshot.BilledGroupRatioDecimal()
					if !gOK || !cOK || !bOK || !group.IsPositive() || !cost.IsPositive() || !billed.IsPositive() {
						return nil, model.ErrBillingOperationConflict
					}
					revenue := decimal.NewFromInt(event.AccountedQuota()).Div(common.QuotaPerUnitDecimal()).Round(8)
					officialPlatform = decimal.NewFromInt(event.AccountedQuota()).Mul(group).Mul(cost).DivRound(billed.Mul(common.QuotaPerUnitDecimal()), 8)
					officialEarning = revenue.Sub(officialPlatform)
				}
			}
			kindKey := strconv.Itoa(event.UserId) + "|" + baseDay + "|" + kind
			row, exists := sumsByKind[kindKey]
			if !exists {
				row = eventSum{UserId: event.UserId, BaseDay: baseDay, Kind: kind}
				kindOrder = append(kindOrder, kindKey)
			}
			row.Quota += event.AccountedQuota()
			if event.Projected {
				row.ProjectedCount++
			}
			row.OfficialPlatform = row.OfficialPlatform.Add(officialPlatform)
			row.OfficialEarning = row.OfficialEarning.Add(officialEarning)
			sumsByKind[kindKey] = row
			eventDays[strconv.Itoa(event.UserId)+"|"+baseDay] = true
		}
		if len(events) < batchSize {
			break
		}
	}

	type dailyAggregate struct {
		UserId    int
		BaseDay   string
		Kind      string
		Quota     int64
		Revenue   decimal.Decimal
		Platform  decimal.Decimal
		Earning   decimal.Decimal
		HasOpSlot bool
		RawDays   []string
	}
	dailyGroups := map[string]*dailyAggregate{}
	dailyKeys := make([]string, 0, len(dailies))
	for _, daily := range dailies {
		if daily.Kind != model.AdtySiteEarningSkipped && daily.Quota == 0 && daily.Platform.IsZero() && daily.Earning.IsZero() {
			continue
		}
		baseDay := normalizeAdtyEarningDay(daily.Day)
		if baseDay == "" {
			continue
		}
		key := strconv.Itoa(daily.UserId) + "|" + baseDay + "|" + daily.Kind
		grp, exists := dailyGroups[key]
		if !exists {
			grp = &dailyAggregate{
				UserId:  daily.UserId,
				BaseDay: baseDay,
				Kind:    daily.Kind,
			}
			dailyGroups[key] = grp
			dailyKeys = append(dailyKeys, key)
		}
		grp.Quota += daily.Quota
		grp.Revenue = grp.Revenue.Add(daily.Revenue)
		grp.Platform = grp.Platform.Add(daily.Platform)
		grp.Earning = grp.Earning.Add(daily.Earning)
		if strings.Contains(strings.TrimSpace(daily.Day), "+op") {
			grp.HasOpSlot = true
		}
		grp.RawDays = append(grp.RawDays, daily.Day)
	}

	matchedKindKeys := map[string]bool{}
	perUnit := common.QuotaPerUnitDecimal()

	for _, key := range dailyKeys {
		grp := dailyGroups[key]
		dayKey := strconv.Itoa(grp.UserId) + "|" + grp.BaseDay
		sum, ok := sumsByKind[key]
		if ok {
			matchedKindKeys[key] = true
		}
		if !ok {
			expectedRev := decimal.NewFromInt(grp.Quota).Div(perUnit).Round(8)
			expectedEarn := grp.Revenue.Sub(grp.Platform)
			if !eventDays[dayKey] && !grp.HasOpSlot && grp.Revenue.Equal(expectedRev) && grp.Earning.Equal(expectedEarn) {
				continue
			}
			ref := "earning-daily:" + grp.BaseDay + ":" + grp.Kind + ":" + strconv.Itoa(grp.UserId)
			if _, exists := seen[ref]; exists {
				continue
			}
			seen[ref] = struct{}{}
			items = append(items, adtyFundAnomalyItem{
				Kind:       AdtyAnomalyEarningSupplyMismatch,
				Ref:        ref,
				OrderRef:   ref,
				SiteID:     siteID,
				AccountID:  grp.UserId,
				Difference: grp.Earning.Abs().String(),
				Evidence: mustAnomalyEvidence(map[string]any{
					"day":               grp.BaseDay,
					"raw_days":          grp.RawDays,
					"kind":              grp.Kind,
					"quota":             grp.Quota,
					"booked_platform":   grp.Platform.String(),
					"booked_earning":    grp.Earning.String(),
					"official_platform": "0",
					"official_earning":  "0",
					"reason":            "daily earning/supply totals have no matching settled earning events",
				}),
			})
			continue
		}

		if grp.Quota == sum.Quota && grp.Platform.Equal(sum.OfficialPlatform) && grp.Earning.Equal(sum.OfficialEarning) {
			continue
		}
		ref := "earning-daily:" + grp.BaseDay + ":" + grp.Kind + ":" + strconv.Itoa(grp.UserId)
		if _, exists := seen[ref]; exists {
			continue
		}
		seen[ref] = struct{}{}
		diff := grp.Earning.Sub(sum.OfficialEarning).Abs()
		if diff.IsZero() && !grp.Platform.Equal(sum.OfficialPlatform) {
			diff = grp.Platform.Sub(sum.OfficialPlatform).Abs()
		}
		if diff.IsZero() && grp.Quota != sum.Quota {
			diff = decimal.NewFromInt(grp.Quota - sum.Quota).Abs().Div(perUnit).Round(8)
		}
		items = append(items, adtyFundAnomalyItem{
			Kind:       AdtyAnomalyEarningSupplyMismatch,
			Ref:        ref,
			OrderRef:   ref,
			SiteID:     siteID,
			AccountID:  grp.UserId,
			Difference: diff.String(),
			Evidence: mustAnomalyEvidence(map[string]any{
				"day":               grp.BaseDay,
				"raw_days":          grp.RawDays,
				"kind":              grp.Kind,
				"quota":             grp.Quota,
				"event_quota":       sum.Quota,
				"booked_platform":   grp.Platform.String(),
				"booked_earning":    grp.Earning.String(),
				"official_platform": sum.OfficialPlatform.String(),
				"official_earning":  sum.OfficialEarning.String(),
				"reason":            "daily earning/supply totals do not match official A.10 books",
			}),
		})
	}

	// Projected settled events that have no corresponding daily summary row are
	// also reconciled and flagged as earning/supply mismatches (ISS-R1-0077).
	for _, kindKey := range kindOrder {
		sum := sumsByKind[kindKey]
		if matchedKindKeys[kindKey] || sum.ProjectedCount == 0 {
			continue
		}
		ref := "earning-daily:" + sum.BaseDay + ":" + sum.Kind + ":" + strconv.Itoa(sum.UserId)
		if _, exists := seen[ref]; exists {
			continue
		}
		seen[ref] = struct{}{}
		diff := sum.OfficialEarning.Abs()
		if diff.IsZero() {
			diff = sum.OfficialPlatform.Abs()
		}
		items = append(items, adtyFundAnomalyItem{
			Kind:       AdtyAnomalyEarningSupplyMismatch,
			Ref:        ref,
			OrderRef:   ref,
			SiteID:     siteID,
			AccountID:  sum.UserId,
			Difference: diff.String(),
			Evidence: mustAnomalyEvidence(map[string]any{
				"day":               sum.BaseDay,
				"kind":              sum.Kind,
				"quota":             0,
				"event_quota":       sum.Quota,
				"booked_platform":   "0",
				"booked_earning":    "0",
				"official_platform": sum.OfficialPlatform.String(),
				"official_earning":  sum.OfficialEarning.String(),
				"reason":            "projected earning events are missing from daily earning/supply summary",
			}),
		})
	}
	return items, nil
}

func detectRefundAmountMismatches(db *gorm.DB, siteID int) ([]adtyFundAnomalyItem, error) {
	const batchSize = 1000
	var items []adtyFundAnomalyItem
	processedTrades := map[string]struct{}{}

	// Pass 1: Keyset-paginated scan of manual refunds; for each newly encountered
	// trade_no batch, load all refund rows and the payment order together so
	// multi-part refunds on one order are always evaluated completely.
	var lastRefundID int64
	for {
		var page []struct {
			Id      int64
			TradeNo string
		}
		if err := db.Model(&model.AdtyManualRefund{}).
			Select("id", "trade_no").
			Where("site_id = ? AND id > ?", siteID, lastRefundID).
			Order("id ASC").
			Limit(batchSize).
			Scan(&page).Error; err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		lastRefundID = page[len(page)-1].Id
		batchTrades := make([]string, 0, len(page))
		for _, row := range page {
			if row.TradeNo == "" {
				continue
			}
			if _, done := processedTrades[row.TradeNo]; done {
				continue
			}
			processedTrades[row.TradeNo] = struct{}{}
			batchTrades = append(batchTrades, row.TradeNo)
		}
		if len(batchTrades) > 0 {
			refundsByTrade := make(map[string][]model.AdtyManualRefund, len(batchTrades))
			ordersByTrade := make(map[string]model.PaymentOrder, len(batchTrades))
			for start := 0; start < len(batchTrades); start += batchSize {
				end := min(start+batchSize, len(batchTrades))
				chunk := batchTrades[start:end]
				var fullRefunds []model.AdtyManualRefund
				if err := db.Where("site_id = ? AND trade_no IN ?", siteID, chunk).
					Order("id ASC").
					Find(&fullRefunds).Error; err != nil {
					return nil, err
				}
				for _, r := range fullRefunds {
					refundsByTrade[r.TradeNo] = append(refundsByTrade[r.TradeNo], r)
				}
				var matchedOrders []model.PaymentOrder
				if err := db.Omit("payment_events").
					Where("site_id = ? AND trade_no IN ?", siteID, chunk).
					Find(&matchedOrders).Error; err != nil {
					return nil, err
				}
				for _, ext := range matchedOrders {
					ordersByTrade[ext.TradeNo] = ext
				}
			}
			for _, trade := range batchTrades {
				ext, ok := ordersByTrade[trade]
				if !ok {
					continue
				}
				rows := refundsByTrade[trade]
				item, mismatch, err := refundOccupancyMismatch(db, siteID, &ext, rows)
				if err != nil {
					return nil, err
				}
				if mismatch {
					items = append(items, item)
					continue
				}
				if item, ok := refundRowAmountMismatch(siteID, &ext, rows); ok {
					items = append(items, item)
				}
			}
		}
		if len(page) < batchSize {
			break
		}
	}

	// Pass 2: Keyset-paginated scan of refunded payment orders without manual refund rows.
	var lastOrderID int64
	for {
		var orders []model.PaymentOrder
		if err := db.Omit("payment_events").
			Where("site_id = ? AND refund_quota > 0 AND id > ?", siteID, lastOrderID).
			Order("id ASC").
			Limit(batchSize).
			Find(&orders).Error; err != nil {
			return nil, err
		}
		if len(orders) == 0 {
			break
		}
		lastOrderID = orders[len(orders)-1].Id
		for i := range orders {
			ext := &orders[i]
			if _, done := processedTrades[ext.TradeNo]; done {
				continue
			}
			processedTrades[ext.TradeNo] = struct{}{}
			item, mismatch, err := refundOccupancyMismatch(db, siteID, ext, nil)
			if err != nil {
				return nil, err
			}
			if mismatch {
				items = append(items, item)
			}
		}
		if len(orders) < batchSize {
			break
		}
	}
	return items, nil
}

func refundOccupancyMismatch(db *gorm.DB, siteID int, ext *model.PaymentOrder, rows []model.AdtyManualRefund) (adtyFundAnomalyItem, bool, error) {
	completed := ext.RefundQuota
	if completed < 0 {
		completed = 0
	}
	var held, unknown int64
	for _, row := range rows {
		switch row.Status {
		case model.AdtyManualRefundStatusCompleted, model.AdtyManualRefundStatusTerminated:
			continue
		default:
			if row.PayoutStatus == model.AdtyManualRefundPayoutUnknown {
				unknown += row.RequestQuota
			} else {
				held += row.RequestQuota
			}
		}
	}
	extOffset, err := model.AdtyExternalRefundOffsetForRowsTx(db, ext, rows)
	if err != nil {
		return adtyFundAnomalyItem{}, false, err
	}
	if extOffset < 0 {
		extOffset = 0
	}
	occupied := completed + held + unknown + extOffset
	face := ext.FaceQuota()
	if occupied <= face {
		return adtyFundAnomalyItem{}, false, nil
	}
	gap := occupied - face
	return adtyFundAnomalyItem{
		Kind:       AdtyAnomalyRefundAmountMismatch,
		Ref:        ext.TradeNo,
		OrderRef:   ext.TradeNo,
		SiteID:     siteID,
		AccountID:  ext.UserId,
		Difference: decimal.NewFromInt(gap).Div(common.QuotaPerUnitDecimal()).String(),
		Evidence: mustAnomalyEvidence(map[string]any{
			"face_quota": face, "completed_s": completed, "in_progress_h": held,
			"unknown_u": unknown, "external_offset_x": extOffset, "occupied": occupied,
			"reason": "refunded, occupied, unknown, or external offset amounts exceed the authorized remaining principal",
		}),
	}, true, nil
}

func refundRowAmountMismatch(siteID int, ext *model.PaymentOrder, rows []model.AdtyManualRefund) (adtyFundAnomalyItem, bool) {
	for _, row := range rows {
		if row.ReclaimedAt > 0 {
			sum := row.DeductedPrincipalQuota + row.ShortfallQuota
			if sum != row.RequestQuota {
				gap := row.RequestQuota - sum
				if gap < 0 {
					gap = -gap
				}
				return adtyFundAnomalyItem{
					Kind:       AdtyAnomalyRefundAmountMismatch,
					Ref:        ext.TradeNo,
					OrderRef:   ext.TradeNo,
					SiteID:     siteID,
					AccountID:  ext.UserId,
					Difference: decimal.NewFromInt(gap).Div(common.QuotaPerUnitDecimal()).String(),
					Evidence: mustAnomalyEvidence(map[string]any{
						"refund_id": row.RefundId, "request_quota": row.RequestQuota,
						"deducted_principal_quota": row.DeductedPrincipalQuota,
						"shortfall_quota":          row.ShortfallQuota,
						"reason":                   "deducted plus shortfall does not equal the authorized refund quota",
					}),
				}, true
			}
		}
		if row.PayoutStatus == model.AdtyManualRefundPayoutSuccess {
			payoutCur := strings.ToUpper(strings.TrimSpace(row.PayoutCurrency))
			orderCur := strings.ToUpper(strings.TrimSpace(ext.PaidCurrency))
			if orderCur == "" {
				orderCur = strings.ToUpper(strings.TrimSpace(ext.PayCurrency))
			}
			var expected decimal.Decimal
			sameCurrency := false
			switch {
			case row.ForeignReference.IsPositive() && (payoutCur == "" || orderCur == "" || payoutCur == orderCur):
				expected = row.ForeignReference
				sameCurrency = true
			case payoutCur == "" || payoutCur == "USD":
				expected = row.RequestUSD
				sameCurrency = true
			}
			if sameCurrency && expected.IsPositive() && !row.PayoutAmount.Equal(expected) {
				return adtyFundAnomalyItem{
					Kind:       AdtyAnomalyRefundAmountMismatch,
					Ref:        ext.TradeNo,
					OrderRef:   ext.TradeNo,
					SiteID:     siteID,
					AccountID:  ext.UserId,
					Difference: row.PayoutAmount.Sub(expected).Abs().String(),
					Evidence: mustAnomalyEvidence(map[string]any{
						"refund_id": row.RefundId, "payout_amount": row.PayoutAmount.String(),
						"payout_currency":   payoutCur,
						"order_currency":    orderCur,
						"foreign_reference": row.ForeignReference.String(),
						"request_usd":       row.RequestUSD.String(),
						"payout_status":     row.PayoutStatus,
						"reason":            "paid-out amount does not match the authorized refund",
					}),
				}, true
			}
			if !sameCurrency && (!row.PayoutAmount.IsPositive() || strings.TrimSpace(row.PayoutVoucher) == "") {
				return adtyFundAnomalyItem{
					Kind:       AdtyAnomalyRefundAmountMismatch,
					Ref:        ext.TradeNo,
					OrderRef:   ext.TradeNo,
					SiteID:     siteID,
					AccountID:  ext.UserId,
					Difference: row.RequestUSD.String(),
					Evidence: mustAnomalyEvidence(map[string]any{
						"refund_id": row.RefundId, "payout_amount": row.PayoutAmount.String(),
						"payout_currency": payoutCur, "order_currency": orderCur,
						"payout_voucher": row.PayoutVoucher, "payout_status": row.PayoutStatus,
						"reason": "cross-currency refund payout is missing a positive amount or voucher proof",
					}),
				}, true
			}
		}
	}
	return adtyFundAnomalyItem{}, false
}

// adtyAnomalyDispositionOpen 是仍在等待复核的处置行状态。
const adtyAnomalyDispositionOpen = "open"
