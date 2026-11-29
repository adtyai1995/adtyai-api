package service

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

type adtySuccessOrderRow struct {
	Id                    int
	TradeNo               string
	UserId                int
	SiteId                int
	Status                string
	Business              string
	TeamId                int64
	GiftFulfillmentStatus string
	BonusUSD              decimal.Decimal
	CreditQuota           int64
	FaceUSD               decimal.Decimal
	PaymentProvider       string
	PaymentMethod         string
	HasExt                bool
}

func detectUnbookedSuccessfulOrders(siteID int) ([]adtyFundAnomalyItem, error) {
	const batchSize = 500
	hasGiftTable, err := model.AdtyTableExists(model.DB, &model.AdtyGiftFulfillment{})
	if err != nil {
		return nil, err
	}
	var items []adtyFundAnomalyItem
	lastID := 0
	for {
		var rows []adtySuccessOrderRow
		err := model.DB.Table("payment_orders AS a").
			Select(`a.id AS id, a.trade_no AS trade_no, a.user_id AS user_id, a.status AS status,
				a.site_id AS site_id,
				COALESCE(a.business, '') AS business,
				COALESCE(a.team_id, 0) AS team_id,
				COALESCE(a.gift_fulfillment_status, '') AS gift_fulfillment_status,
				COALESCE(a.bonus_usd, 0) AS bonus_usd,
				COALESCE(a.credit_quota, 0) AS credit_quota,
				COALESCE(a.face_usd, 0) AS face_usd,
				COALESCE(a.provider, '') AS payment_provider,
				COALESCE(a.method, '') AS payment_method,
				(a.id IS NOT NULL) AS has_ext`).
			Where("a.id > ? AND a.status IN ? AND a.site_id = ?",
				lastID, []string{common.TopUpStatusSuccess, model.TopUpStatusRefunded}, siteID).
			Order("a.id ASC").
			Limit(batchSize).
			Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			break
		}
		lastID = rows[len(rows)-1].Id

		// S04-P1-06: Batch preload margin/team/gift/balance ledgers for this page to eliminate N+1 queries.
		marginRefs := make([]string, 0)
		teamRefs := make([]string, 0)
		giftRefs := make([]string, 0)
		balanceRefs := make([]string, 0)
		for _, row := range rows {
			isMarginVoucher := row.PaymentProvider == model.AdtyVoucherProvider && row.PaymentMethod == model.AdtyVoucherPurposeSiteMargin
			if row.Business == model.AdtyBusinessOwnerMarginTopup || isMarginVoucher {
				if row.FaceUSD.IsPositive() {
					marginRefs = append(marginRefs, row.TradeNo)
				}
				continue
			}
			if row.Business == model.AdtyBusinessTeamTopup || row.TeamId > 0 {
				teamRefs = append(teamRefs, row.TradeNo)
				continue
			}
			if hasGiftTable && row.GiftFulfillmentStatus == model.AdtyGiftFulfillmentFulfilled {
				giftRefs = append(giftRefs, row.TradeNo)
			}
			balanceRefs = append(balanceRefs, row.TradeNo)
		}

		marginBookedByKey := make(map[string]decimal.Decimal, len(marginRefs))
		if len(marginRefs) > 0 {
			var marginSums []struct {
				RefType string
				RefId   string
				Total   decimal.Decimal
			}
			if err := model.DB.Model(&model.AdtySiteWalletLedger{}).
				Select("ref_type, ref_id, COALESCE(SUM(delta), 0) AS total").
				Where("site_id = ? AND wallet_kind = ? AND ref_type IN ? AND ref_id IN ? AND delta > 0",
					siteID, model.AdtySiteWalletMargin, []string{"topup", "voucher"}, marginRefs).
				Group("ref_type, ref_id").
				Scan(&marginSums).Error; err != nil {
				return nil, err
			}
			for _, s := range marginSums {
				marginBookedByKey[s.RefType+"|"+s.RefId] = s.Total
			}
		}

		teamBookedByKey := make(map[string]int64, len(teamRefs))
		if len(teamRefs) > 0 {
			var teamSums []struct {
				TeamId int64
				RefId  string
				Total  int64
			}
			if err := model.DB.Model(&model.AdtyBalanceLedger{}).
				Select("owner_id AS team_id, ref_id, COALESCE(SUM(delta_quota), 0) AS total").
				Where("owner_type = ? AND ref_id IN ? AND delta_quota > 0", model.AdtyBalanceOwnerTeam, teamRefs).
				Group("owner_id, ref_id").
				Scan(&teamSums).Error; err != nil {
				return nil, err
			}
			for _, s := range teamSums {
				teamBookedByKey[strconv.FormatInt(s.TeamId, 10)+"|"+s.RefId] = s.Total
			}
		}

		giftBonusByTrade := make(map[string]int64, len(giftRefs))
		if len(giftRefs) > 0 {
			var fulfills []model.AdtyGiftFulfillment
			if err := model.DB.Select("trade_no, bonus_quota").Where("trade_no IN ?", giftRefs).Find(&fulfills).Error; err != nil {
				return nil, err
			}
			for _, f := range fulfills {
				if _, exists := giftBonusByTrade[f.TradeNo]; !exists {
					giftBonusByTrade[f.TradeNo] = f.BonusQuota
				}
			}
		}

		balanceBookedByKey := make(map[string]int64, len(balanceRefs))
		if len(balanceRefs) > 0 {
			var balanceSums []struct {
				UserId int
				RefId  string
				Total  int64
			}
			if err := model.DB.Model(&model.AdtyBalanceLedger{}).
				Select("user_id, ref_id, COALESCE(SUM(delta_quota), 0) AS total").
				Where("ref_id IN ? AND delta_quota > 0 AND ((type = ? AND ref_type = ?) OR (type = ? AND ref_type = ?) OR (type = ? AND ref_type = ?))",
					balanceRefs,
					model.AdtyLedgerTypeTopUp, "topup",
					model.AdtyLedgerTypeVoucher, "voucher",
					model.AdtyLedgerTypeGiftFulfillment, "topup").
				Group("user_id, ref_id").
				Scan(&balanceSums).Error; err != nil {
				return nil, err
			}
			for _, s := range balanceSums {
				balanceBookedByKey[strconv.Itoa(s.UserId)+"|"+s.RefId] = s.Total
			}
		}

		for _, row := range rows {
			// 1) Owner margin top-ups & site_margin vouchers credit the site's margin wallet, not AdtyBalanceLedger.
			isMarginVoucher := row.PaymentProvider == model.AdtyVoucherProvider && row.PaymentMethod == model.AdtyVoucherPurposeSiteMargin
			if row.Business == model.AdtyBusinessOwnerMarginTopup || isMarginVoucher {
				if !row.FaceUSD.IsPositive() {
					continue
				}
				refType := "topup"
				reason := "successful owner margin top-up was not booked to margin wallet"
				if isMarginVoucher {
					refType = "voucher"
					reason = "redeemed site_margin voucher was not booked to margin wallet"
				}
				marginBooked := marginBookedByKey[refType+"|"+row.TradeNo]
				if !marginBooked.LessThan(row.FaceUSD) {
					continue
				}
				gapUSD := row.FaceUSD.Sub(marginBooked)
				items = append(items, adtyFundAnomalyItem{
					Kind:       AdtyAnomalyOrderSuccessUnbooked,
					Ref:        row.TradeNo,
					OrderRef:   row.TradeNo,
					SiteID:     siteID,
					AccountID:  row.UserId,
					Difference: gapUSD.String(),
					Evidence: mustAnomalyEvidence(map[string]any{
						"status": row.Status, "business": row.Business, "payment_method": row.PaymentMethod,
						"expected_margin_usd": row.FaceUSD.String(), "booked_margin_usd": marginBooked.String(),
						"reason": reason,
					}),
				})
				continue
			}

			expected := row.CreditQuota
			if expected <= 0 && row.FaceUSD.IsPositive() {
				expected = row.FaceUSD.Mul(common.QuotaPerUnitDecimal()).IntPart()
			}
			if expected <= 0 {
				continue
			}

			// 2) Team top-ups credit AdtyTeamLedger, not personal AdtyBalanceLedger.
			if row.Business == model.AdtyBusinessTeamTopup || row.TeamId > 0 {
				teamBooked := teamBookedByKey[strconv.FormatInt(row.TeamId, 10)+"|"+row.TradeNo]
				if teamBooked >= expected {
					continue
				}
				gap := expected - teamBooked
				items = append(items, adtyFundAnomalyItem{
					Kind:       AdtyAnomalyOrderSuccessUnbooked,
					Ref:        row.TradeNo,
					OrderRef:   row.TradeNo,
					SiteID:     siteID,
					AccountID:  row.UserId,
					Difference: decimal.NewFromInt(gap).Div(common.QuotaPerUnitDecimal()).String(),
					Evidence: mustAnomalyEvidence(map[string]any{
						"status": row.Status, "business": row.Business, "team_id": row.TeamId,
						"expected_credit_quota": expected, "booked_quota": teamBooked,
						"reason": "successful team top-up was not booked to team ledger",
					}),
				})
				continue
			}

			// 3) Pending / under-review / canceled / shrunk-then-fulfilled gift fulfillment:
			// adjust expected booked quota to principal + actually fulfilled bonus (R5-002).
			if row.GiftFulfillmentStatus == model.AdtyGiftFulfillmentPending ||
				row.GiftFulfillmentStatus == model.AdtyGiftFulfillmentPendingReview ||
				row.GiftFulfillmentStatus == model.AdtyGiftFulfillmentCanceled {
				faceQuota := row.FaceUSD.Mul(common.QuotaPerUnitDecimal()).Floor().IntPart()
				if faceQuota > 0 && faceQuota < expected {
					expected = faceQuota
				}
			} else if row.GiftFulfillmentStatus == model.AdtyGiftFulfillmentFulfilled && hasGiftTable {
				if bonusQuota := giftBonusByTrade[row.TradeNo]; bonusQuota > 0 {
					faceQuota := row.FaceUSD.Mul(common.QuotaPerUnitDecimal()).Floor().IntPart()
					fulfilledExpected := faceQuota + bonusQuota
					if fulfilledExpected > 0 && fulfilledExpected < expected {
						expected = fulfilledExpected
					}
				}
			}

			// 4) Personal wallet top-ups & voucher redemptions (include voucher and gift_fulfillment ledger types).
			booked := balanceBookedByKey[strconv.Itoa(row.UserId)+"|"+row.TradeNo]
			if booked >= expected {
				continue
			}
			gap := expected - booked
			items = append(items, adtyFundAnomalyItem{
				Kind:       AdtyAnomalyOrderSuccessUnbooked,
				Ref:        row.TradeNo,
				OrderRef:   row.TradeNo,
				SiteID:     siteID,
				AccountID:  row.UserId,
				Difference: decimal.NewFromInt(gap).Div(common.QuotaPerUnitDecimal()).String(),
				Evidence: mustAnomalyEvidence(map[string]any{
					"status": row.Status, "has_ext": row.HasExt, "business": row.Business,
					"expected_credit_quota": expected, "booked_quota": booked,
					"face_usd": row.FaceUSD.String(),
					"reason":   "successful top-up principal or official credit was not booked",
				}),
			})
		}
		if len(rows) < batchSize {
			break
		}
	}
	return items, nil
}

func detectInsufficientGiftGuarantees(siteID int) ([]adtyFundAnomalyItem, error) {
	const batchSize = 1000
	var items []adtyFundAnomalyItem
	var lastID int64
	for {
		var orders []model.PaymentOrder
		if err := model.DB.Omit("payment_events").
			Where("site_id = ? AND bonus_usd > 0 AND id > ?", siteID, lastID).
			Order("id ASC").
			Limit(batchSize).
			Find(&orders).Error; err != nil {
			return nil, err
		}
		if len(orders) == 0 {
			break
		}
		lastID = orders[len(orders)-1].Id
		tradeNos := make([]string, 0, len(orders))
		for _, ext := range orders {
			tradeNos = append(tradeNos, ext.TradeNo)
		}
		holdByTrade, ledgerCountByTrade, err := loadGiftHoldByTrade(siteID, tradeNos)
		if err != nil {
			return nil, err
		}
		bonusBatchByTrade, err := loadGiftBatchRemainingByTrade(siteID, tradeNos)
		if err != nil {
			return nil, err
		}
		for _, ext := range orders {
			status := strings.TrimSpace(ext.Status)
			if !giftGuaranteeShouldBeHeld(status) {
				// Failed / expired / canceled / replaced orders must not retain any frozen site gift guarantee (R1-003).
				if ledgerCountByTrade[ext.TradeNo] > 0 && holdByTrade[ext.TradeNo].IsPositive() {
					held := holdByTrade[ext.TradeNo]
					items = append(items, adtyFundAnomalyItem{
						Kind:       AdtyAnomalyGiftGuaranteeShort,
						Ref:        ext.TradeNo,
						OrderRef:   ext.TradeNo,
						SiteID:     siteID,
						AccountID:  ext.UserId,
						Difference: held.String(),
						Evidence: mustAnomalyEvidence(map[string]any{
							"status":           status,
							"required_usd":     "0",
							"reserved_earning": ext.GiftReserveEarning.String(),
							"reserved_margin":  ext.GiftReserveMargin.String(),
							"held_usd":         held.String(),
							"bonus_usd":        ext.BonusUSD.String(),
							"reason":           "non-active order still holds unreleased site gift guarantee",
						}),
					})
				}
				continue
			}
			batchInfo, hasBatch := bonusBatchByTrade[ext.TradeNo]
			required, err := currentRequiredGiftGuaranteeUSD(&ext, status, batchInfo, hasBatch)
			if err != nil {
				return nil, err
			}
			if !required.IsPositive() {
				continue
			}
			snapshot := ext.GiftReserveEarning.Add(ext.GiftReserveMargin)
			held := snapshot
			if ledgerCountByTrade[ext.TradeNo] > 0 {
				held = holdByTrade[ext.TradeNo]
			}
			if !held.LessThan(required) {
				continue
			}
			items = append(items, adtyFundAnomalyItem{
				Kind:       AdtyAnomalyGiftGuaranteeShort,
				Ref:        ext.TradeNo,
				OrderRef:   ext.TradeNo,
				SiteID:     siteID,
				AccountID:  ext.UserId,
				Difference: required.Sub(held).String(),
				Evidence: mustAnomalyEvidence(map[string]any{
					"status":           status,
					"required_usd":     required.String(),
					"reserved_earning": ext.GiftReserveEarning.String(),
					"reserved_margin":  ext.GiftReserveMargin.String(),
					"held_usd":         held.String(),
					"bonus_usd":        ext.BonusUSD.String(),
					"reason":           "site-funded gift guarantee is less than the official reserve",
				}),
			})
		}
		if len(orders) < batchSize {
			break
		}
	}
	return items, nil
}

type giftBatchRemainingInfo struct {
	Remaining int64
	Original  int64
}

func loadGiftBatchRemainingByTrade(siteID int, tradeNos []string) (map[string]giftBatchRemainingInfo, error) {
	out := map[string]giftBatchRemainingInfo{}
	if len(tradeNos) == 0 {
		return out, nil
	}
	hasFundBatchTable, err := model.AdtyTableExists(model.DB, &model.AdtyFundBatch{})
	if err != nil {
		return nil, err
	}
	if !hasFundBatchTable {
		return out, nil
	}
	const chunkSize = 1000
	kinds := []string{
		model.AdtyFundBatchKindBonus,
		model.AdtyFundBatchKindExpiringBonus,
	}
	for start := 0; start < len(tradeNos); start += chunkSize {
		end := min(start+chunkSize, len(tradeNos))
		var batches []model.AdtyFundBatch
		if err := model.DB.Where("source IN ? AND (site_id = ? OR site_id = 0 OR site_id IS NULL) AND kind IN ?", tradeNos[start:end], siteID, kinds).
			Find(&batches).Error; err != nil {
			return nil, err
		}
		for _, b := range batches {
			info := out[b.Source]
			info.Remaining += b.Remaining
			info.Original += b.Original
			out[b.Source] = info
		}
	}
	return out, nil
}

// currentRequiredGiftGuaranteeUSD computes the current remaining site-funded
// gift guarantee liability for ext (ISS-R1-0076 / G.9.4 / A.8 / A.12).
// Already consumed or legitimately reclaimed gift quota no longer requires a
// frozen guarantee; a fully refunded order with zero remaining gift requires 0.
func currentRequiredGiftGuaranteeUSD(ext *model.PaymentOrder, status string, batchInfo giftBatchRemainingInfo, hasBatch bool) (decimal.Decimal, error) {
	if ext == nil {
		return decimal.Zero, nil
	}
	siteBonus := adtyBonusUSDForSite(ext)
	if !siteBonus.IsPositive() {
		return decimal.Zero, nil
	}
	if status == common.TopUpStatusPending || status == "" {
		return siteBonus, nil
	}
	switch ext.GiftFulfillmentStatus {
	case model.AdtyGiftFulfillmentPending, model.AdtyGiftFulfillmentPendingReview, model.AdtyGiftFulfillmentCanceled:
		return decimal.Zero, nil
	}
	totalBonusQuota, err := siteGiftBonusQuota(ext)
	if err != nil {
		return decimal.Zero, err
	}
	if totalBonusQuota <= 0 {
		return decimal.Zero, nil
	}
	faceQuota := ext.FaceQuota()
	if status == model.TopUpStatusRefunded && (ext.RefundQuota == 0 || (faceQuota > 0 && ext.RefundQuota >= faceQuota)) {
		if !hasBatch || batchInfo.Remaining <= 0 {
			return decimal.Zero, nil
		}
	}
	if hasBatch {
		rem := min(batchInfo.Remaining, totalBonusQuota)
		if rem <= 0 {
			return decimal.Zero, nil
		}
		return adtyProportionalGiftUSD(siteBonus, rem, totalBonusQuota), nil
	}
	reclaimedQuota := ext.RefundBonusQuota
	hasRefundTable, err := model.AdtyTableExists(model.DB, &model.AdtyManualRefund{})
	if err != nil {
		return decimal.Zero, err
	}
	if hasRefundTable {
		hasRows, _, cumReclaimed, err := adtyCompletedManualRefundBonusStatsTx(model.DB, ext)
		if err != nil {
			return decimal.Zero, err
		}
		if hasRows && cumReclaimed > reclaimedQuota {
			reclaimedQuota = cumReclaimed
		}
	}
	if reclaimedQuota <= 0 && ext.RefundQuota > 0 && faceQuota > 0 {
		whole, _ := decimal.NewFromInt(totalBonusQuota).Mul(decimal.NewFromInt(min(ext.RefundQuota, faceQuota))).QuoRem(decimal.NewFromInt(faceQuota), 0)
		reclaimedQuota = whole.IntPart()
	}
	remainingBonusQuota := totalBonusQuota - reclaimedQuota
	if remainingBonusQuota <= 0 {
		return decimal.Zero, nil
	}
	required := adtyProportionalGiftUSD(siteBonus, remainingBonusQuota, totalBonusQuota)
	var spent decimal.Decimal
	if err := model.DB.Model(&model.AdtySiteWalletLedger{}).
		Where("site_id = ? AND ref_type = ? AND ref_id = ? AND type = ?", ext.SiteId, "topup", ext.TradeNo, "gift_spend").
		Select("COALESCE(SUM(-delta), 0)").Scan(&spent).Error; err != nil {
		return decimal.Zero, err
	}
	var adjustReleased decimal.Decimal
	if err := model.DB.Model(&model.AdtySiteWalletLedger{}).
		Where("site_id = ? AND ref_type = ? AND ref_id = ? AND type = ? AND idempotency_key LIKE ?", ext.SiteId, "topup", ext.TradeNo, "gift_release", "%:adjust-release:%").
		Select("COALESCE(SUM(-hold_delta), 0)").Scan(&adjustReleased).Error; err != nil {
		return decimal.Zero, err
	}
	return decimal.Max(decimal.Zero, required.Sub(spent).Sub(adjustReleased)), nil
}

func giftGuaranteeShouldBeHeld(status string) bool {
	switch status {
	case common.TopUpStatusPending, common.TopUpStatusSuccess, model.TopUpStatusRefunded, "":
		return true
	default:
		return false
	}
}

func loadGiftHoldByTrade(siteID int, tradeNos []string) (map[string]decimal.Decimal, map[string]int64, error) {
	holds := map[string]decimal.Decimal{}
	counts := map[string]int64{}
	if len(tradeNos) == 0 {
		return holds, counts, nil
	}
	type holdRow struct {
		RefId   string
		Held    decimal.Decimal
		Ledgers int64
	}
	const chunkSize = 1000
	netTypes := adtyGiftNetHoldTypes()
	for start := 0; start < len(tradeNos); start += chunkSize {
		end := min(start+chunkSize, len(tradeNos))
		var rows []holdRow
		err := model.DB.Model(&model.AdtySiteWalletLedger{}).
			Select("ref_id, COALESCE(SUM(hold_delta), 0) AS held, COUNT(*) AS ledgers").
			Where("site_id = ? AND ref_type = ? AND ref_id IN ? AND type IN ?", siteID, "topup", tradeNos[start:end], netTypes).
			Group("ref_id").Scan(&rows).Error
		if err != nil {
			return nil, nil, err
		}
		for _, row := range rows {
			holds[row.RefId] = holds[row.RefId].Add(row.Held)
			counts[row.RefId] += row.Ledgers
		}
	}
	return holds, counts, nil
}
