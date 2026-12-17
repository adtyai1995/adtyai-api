package service

import (
	"fmt"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func adtyReduceOperatingPrincipalTx(tx *gorm.DB, siteID, userID int, quota int64, refType, refID, idemKey string) error {
	if tx == nil || siteID <= 0 || quota <= 0 {
		return nil
	}
	hasEventTable, err := model.AdtyTableExists(tx, &model.AdtyOperatingPrincipalEvent{})
	if err != nil {
		return err
	}
	if !hasEventTable {
		return adtyMoveOperatingPrincipalTx(tx, siteID, -quota, "principal_adjust_debit", refType, refID, idemKey, false)
	}
	debitUSD := decimal.NewFromInt(quota).Div(common.QuotaPerUnitDecimal()).Round(8)
	if !debitUSD.IsPositive() {
		return nil
	}
	// R10-P2-04: Validate operating.available + unsettled operating events under the
	// operating wallet lock (canonical order: User -> AdtySiteWallet(operating) -> AdtyOperatingPrincipalEvent)
	// and enqueue a negative operating event so same-hour async refunds reconcile cleanly.
	hasWalletTable, err := model.AdtyTableExists(tx, &model.AdtySiteWallet{})
	if err != nil {
		return err
	}
	if hasWalletTable {
		var opWallet model.AdtySiteWallet
		res := model.AdtyLockForUpdate(tx).
			Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletOperating).
			Limit(1).Find(&opWallet)
		if res.Error != nil {
			return res.Error
		}
		avail := decimal.Zero
		if res.RowsAffected > 0 {
			avail = opWallet.Balance.Sub(opWallet.FrozenUSD).Sub(opWallet.ExcessFrozenUSD).Round(8)
		}
		var unsettledQuota int64
		if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).
			Where("event_type = ? AND site_id = ? AND settled = ?", model.AdtyPrincipalEventTypeOperating, siteID, false).
			Select("COALESCE(SUM(quota), 0)").
			Scan(&unsettledQuota).Error; err != nil {
			return err
		}
		effectiveAvail := avail.Add(decimal.NewFromInt(unsettledQuota).Div(common.QuotaPerUnitDecimal())).Round(8)
		if effectiveAvail.LessThan(debitUSD) {
			return ErrAdtySiteWalletInsufficient
		}
	}
	return adtyRecordOperatingPrincipalEventTx(tx, idemKey, "adjust", siteID, userID, -quota)
}

func adtyCreditOperatingPrincipalTx(tx *gorm.DB, ext *model.PaymentOrder) error {
	if tx == nil || ext == nil || ext.SiteId <= 0 || ext.TeamId > 0 {
		return nil
	}
	// R10-020: Never re-credit a closed subsite's drained operating wallet on late settlement.
	hasSiteTable, err := model.AdtyTableExists(tx, &model.AdtySite{})
	if err != nil {
		return err
	}
	if hasSiteTable {
		var status string
		if err := tx.Model(&model.AdtySite{}).Select("status").Where("id = ?", ext.SiteId).Limit(1).Scan(&status).Error; err != nil {
			return err
		}
		if status == model.AdtySiteStatusClosed {
			return nil
		}
	}
	return adtyMoveOperatingPrincipalTx(tx, ext.SiteId, ext.FaceQuota(), "principal_credit", "topup", ext.TradeNo, "operating:topup:"+ext.TradeNo, false)
}

func adtyBatchSiteIDTx(tx *gorm.DB, batch *model.AdtyFundBatch) (int, error) {
	if batch == nil {
		return 0, nil
	}
	// Explicit site_id (including 0 for main-site batches) is authoritative.
	if batch.SiteId != nil {
		if *batch.SiteId > 0 {
			return *batch.SiteId, nil
		}
		return 0, nil
	}
	if batch.Source == "" {
		return 0, nil
	}
	var orders []model.PaymentOrder
	if err := tx.Select("site_id").Where("trade_no = ? AND site_id > 0", batch.Source).Limit(1).Find(&orders).Error; err != nil {
		return 0, err
	}
	if len(orders) > 0 && orders[0].SiteId > 0 {
		hasSiteTable, siteTblErr := model.AdtyTableExists(tx, &model.AdtySite{})
		if siteTblErr != nil {
			return 0, siteTblErr
		}
		if hasSiteTable {
			var status string
			if err := tx.Model(&model.AdtySite{}).Select("status").Where("id = ?", orders[0].SiteId).Limit(1).Scan(&status).Error; err != nil {
				return 0, err
			}
			if status == model.AdtySiteStatusClosed {
				return 0, nil
			}
		}
		return orders[0].SiteId, nil
	}
	return 0, nil
}

// adtyOperatingPrincipalAllocBySiteTx attributes principal consumption for
// operationKey across actual consumed AdtyFundBatch rows (keyed by operation_id,
// never source — R1-009). Returns found=true whenever allocation rows exist
// (even if all principal belonged to main-site site_id=0 batches, so callers
// never erroneously fall back to InheritedFromSiteId).
func adtyOperatingPrincipalAllocBySiteTx(tx *gorm.DB, userID int, operationKey string, limitQuota int64) (bySite map[int]int64, found bool, err error) {
	if tx == nil || userID <= 0 || operationKey == "" {
		return nil, false, nil
	}
	hasAllocTable, err := model.AdtyTableExists(tx, &model.AdtyFundAllocation{})
	if err != nil {
		return nil, false, err
	}
	if !hasAllocTable {
		return nil, false, nil
	}
	// R3-005: Always attribute strictly by this operation's own allocation rows.
	// Every debit operation (including task:<id>:adjust:* and direct:*) writes its
	// own AdtyFundAllocation rows under operation_key; never inherit EarningRootKey.
	var allocs []model.AdtyFundAllocation
	if err := tx.Select("batch_id", "kind", "source", "held", "settled").
		Where("user_id = ? AND operation_id = ? AND kind = ? AND source <> ?", userID, operationKey, "principal", "legacy").
		Order("id ASC").Find(&allocs).Error; err != nil {
		return nil, false, err
	}
	if len(allocs) == 0 {
		return nil, false, nil
	}
	bySite = map[int]int64{}
	remaining := limitQuota
	for _, alloc := range allocs {
		if alloc.BatchId <= 0 {
			continue
		}
		share := alloc.Settled
		if share <= 0 {
			share = alloc.Held
		}
		if share <= 0 {
			continue
		}
		var batches []model.AdtyFundBatch
		if err := tx.Select("id", "site_id", "source").Where("id = ?", alloc.BatchId).Limit(1).Find(&batches).Error; err != nil {
			return nil, false, err
		}
		if len(batches) == 0 {
			continue
		}
		found = true
		siteID, err := adtyBatchSiteIDTx(tx, &batches[0])
		if err != nil {
			return nil, false, err
		}
		take := share
		if limitQuota > 0 {
			if remaining <= 0 {
				break
			}
			if take > remaining {
				take = remaining
			}
			remaining -= take
		}
		if siteID > 0 && take > 0 {
			bySite[siteID] += take
		}
	}
	return bySite, found, nil
}

// adtyResolveOperatingPrincipalSiteIDTx resolves a single fallback site ID when
// no AdtyFundAllocation rows exist for the operation. It never attributes a
// main-site batch to InheritedFromSiteId.
func adtyResolveOperatingPrincipalSiteIDTx(tx *gorm.DB, userID int, operationKey string) (int, error) {
	var rootKey string
	if operationKey != "" {
		var ops []model.BillingOperation
		if err := tx.Select("operation_key", "site_id", "earning_root_key").Where("operation_key = ?", operationKey).Limit(1).Find(&ops).Error; err != nil {
			return 0, err
		}
		if len(ops) > 0 {
			if ops[0].SiteId > 0 {
				return ops[0].SiteId, nil
			}
			rootKey = ops[0].EarningRootKey
		}
		if rootKey != "" && rootKey != operationKey {
			var rootOps []model.BillingOperation
			if err := tx.Select("operation_key", "site_id").Where("operation_key = ?", rootKey).Limit(1).Find(&rootOps).Error; err != nil {
				return 0, err
			}
			if len(rootOps) > 0 && rootOps[0].SiteId > 0 {
				return rootOps[0].SiteId, nil
			}
		}
		lookupKeys := []string{"operating:consume:" + operationKey}
		if rootKey != "" && rootKey != operationKey {
			lookupKeys = append(lookupKeys, "operating:consume:"+rootKey)
		}
		var ledgers []model.AdtySiteWalletLedger
		if err := tx.Select("site_id").Where("idempotency_key IN ? AND site_id > 0", lookupKeys).Order("id DESC").Limit(1).Find(&ledgers).Error; err != nil {
			return 0, err
		}
		if len(ledgers) > 0 && ledgers[0].SiteId > 0 {
			return ledgers[0].SiteId, nil
		}
		hasOpEventTable, err := model.AdtyTableExists(tx, &model.AdtyOperatingPrincipalEvent{})
		if err != nil {
			return 0, err
		}
		if hasOpEventTable {
			opKeys := []string{operationKey}
			if rootKey != "" && rootKey != operationKey {
				opKeys = append(opKeys, rootKey)
			}
			var opEvents []model.AdtyOperatingPrincipalEvent
			if err := tx.Select("site_id").Where("event_type = ? AND operation_key IN ? AND site_id > 0", model.AdtyPrincipalEventTypeOperating, opKeys).Order("id DESC").Limit(1).Find(&opEvents).Error; err != nil {
				return 0, err
			}
			if len(opEvents) > 0 && opEvents[0].SiteId > 0 {
				return opEvents[0].SiteId, nil
			}
		}
	}
	var user model.User
	if err := tx.Select("id", "site_id").First(&user, userID).Error; err != nil {
		return 0, err
	}
	if user.SiteId > 0 {
		return user.SiteId, nil
	}
	return 0, nil
}

func adtyRecordOperatingPrincipalEventTx(tx *gorm.DB, operationKey, direction string, siteID, userID int, quota int64) error {
	if tx == nil || siteID <= 0 || quota == 0 {
		return nil
	}
	opKey := strings.TrimSpace(operationKey)
	if opKey == "" {
		opKey = fmt.Sprintf("direct:%s:%s", direction, common.GetUUID())
	}
	event := model.AdtyOperatingPrincipalEvent{
		EventType:    model.AdtyPrincipalEventTypeOperating,
		OperationKey: opKey,
		Direction:    direction,
		SiteId:       siteID,
		UserId:       userID,
		Quota:        quota,
		Settled:      false,
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "event_type"}, {Name: "operation_key"}, {Name: "direction"}, {Name: "site_id"}},
		DoNothing: true,
	}).Create(&event).Error
}

func adtyDebitOperatingPrincipalTx(tx *gorm.DB, userID int, operationKey string, principalQuota int64) error {
	if tx == nil || userID <= 0 || principalQuota <= 0 {
		return nil
	}
	hasEventTable, err := model.AdtyTableExists(tx, &model.AdtyOperatingPrincipalEvent{})
	if err != nil {
		return err
	}
	bySite, found, err := adtyOperatingPrincipalAllocBySiteTx(tx, userID, operationKey, principalQuota)
	if err != nil {
		return err
	}
	if found {
		if len(bySite) == 0 {
			// All consumed principal came from main-site (site_id=0) batches.
			return nil
		}
		siteIDs := make([]int, 0, len(bySite))
		for sid := range bySite {
			siteIDs = append(siteIDs, sid)
		}
		sort.Ints(siteIDs)
		if hasEventTable {
			for _, sid := range siteIDs {
				q := bySite[sid]
				if sid <= 0 || q <= 0 {
					continue
				}
				if err := adtyRecordOperatingPrincipalEventTx(tx, operationKey, "spend", sid, userID, -q); err != nil {
					return err
				}
			}
			return nil
		}
		refType, err := adtyOperatingRefType(tx, operationKey, "consume")
		if err != nil {
			return err
		}
		for _, sid := range siteIDs {
			q := bySite[sid]
			if q <= 0 {
				continue
			}
			key := "operating:consume:" + operationKey
			if len(siteIDs) > 1 {
				key = fmt.Sprintf("operating:consume:%s:s%d", operationKey, sid)
			}
			if err := adtyMoveOperatingPrincipalTx(tx, sid, -q, "principal_consume", refType, operationKey, key, false); err != nil {
				return err
			}
		}
		return nil
	}
	siteID, err := adtyResolveOperatingPrincipalSiteIDTx(tx, userID, operationKey)
	if err != nil {
		return err
	}
	if siteID <= 0 {
		return nil
	}
	if hasEventTable {
		return adtyRecordOperatingPrincipalEventTx(tx, operationKey, "spend", siteID, userID, -principalQuota)
	}
	refType, err := adtyOperatingRefType(tx, operationKey, "consume")
	if err != nil {
		return err
	}
	key := "operating:consume:" + common.GetUUID()
	refID := key
	if operationKey != "" {
		// 一条 operation 只结算一次，所以「一条消费流水」正好对上一个 operation key。
		key = "operating:consume:" + operationKey
		refID = operationKey
	}
	// Insufficient cover leaves settlement pending for an authorized adjustment.
	return adtyMoveOperatingPrincipalTx(tx, siteID, -principalQuota, "principal_consume", refType, refID, key, false)
}

func adtyRefundOperatingPrincipalTx(tx *gorm.DB, userID int, operationKey string, bySite map[int]int64) error {
	if tx == nil || userID <= 0 || len(bySite) == 0 {
		return nil
	}
	siteIDs := make([]int, 0, len(bySite))
	for sid, q := range bySite {
		if sid > 0 && q > 0 {
			siteIDs = append(siteIDs, sid)
		}
	}
	if len(siteIDs) == 0 {
		return nil
	}
	sort.Ints(siteIDs)
	hasEventTable, err := model.AdtyTableExists(tx, &model.AdtyOperatingPrincipalEvent{})
	if err != nil {
		return err
	}
	if hasEventTable {
		for _, sid := range siteIDs {
			q := bySite[sid]
			if err := adtyRecordOperatingPrincipalEventTx(tx, operationKey, "refund", sid, userID, q); err != nil {
				return err
			}
		}
		return nil
	}
	refType, err := adtyOperatingRefType(tx, operationKey, "refund")
	if err != nil {
		return err
	}
	for _, sid := range siteIDs {
		q := bySite[sid]
		key := "operating:refund:" + common.GetUUID()
		refID := key
		if operationKey != "" {
			key = "operating:refund:" + operationKey
			if len(siteIDs) > 1 {
				key = fmt.Sprintf("operating:refund:%s:s%d", operationKey, sid)
			}
			refID = operationKey
		}
		if err := adtyMoveOperatingPrincipalTx(tx, sid, q, "principal_refund", refType, refID, key, false); err != nil {
			return err
		}
	}
	return nil
}

func adtyPrincipalSourceExcludedFromCommission(source string) bool {
	src := strings.TrimSpace(source)
	if src == "" || src == "legacy" {
		return true
	}
	for _, prefix := range []string{"VCH", "adjust:", "site_adjust:", "site-comm-cvt:", "site-comm-wd:", "referral-withdrawal-"} {
		if strings.HasPrefix(src, prefix) {
			return true
		}
	}
	return false
}

// adtyRecordPrincipalConsumeEventsTx records immutable consumption/refund deltas strictly for
// real paid personal top-up principal batches (excluding vouchers, adjustments, commission
// transfers, team top-ups, and owner business orders) so hourly referral settlement can credit
// commissions based on actual principal consumption (R-49).
func adtyRecordPrincipalConsumeEventsTx(tx *gorm.DB, userID int, operationKey string, deltas []model.AdtyPrincipalBatchDelta) error {
	if tx == nil || userID <= 0 || len(deltas) == 0 {
		return nil
	}
	hasEventTable, err := model.AdtyTableExists(tx, &model.AdtyOperatingPrincipalEvent{})
	if err != nil || !hasEventTable {
		return err
	}
	hasOrderTable, err := model.AdtyTableExists(tx, &model.PaymentOrder{})
	if err != nil || !hasOrderTable {
		return err
	}
	candidateSet := make(map[string]struct{}, len(deltas))
	candidates := make([]string, 0, len(deltas))
	for _, d := range deltas {
		if d.Quota == 0 {
			continue
		}
		src := strings.TrimSpace(d.Source)
		if adtyPrincipalSourceExcludedFromCommission(src) {
			continue
		}
		if _, exists := candidateSet[src]; !exists {
			candidateSet[src] = struct{}{}
			candidates = append(candidates, src)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	var orders []model.PaymentOrder
	if err := tx.Select("trade_no", "site_id", "team_id", "provider", "business").
		Where("trade_no IN ?", candidates).
		Find(&orders).Error; err != nil {
		return err
	}
	qualifying := make(map[string]bool, len(orders))
	orderSite := make(map[string]int, len(orders))
	for i := range orders {
		ord := &orders[i]
		if ord.TeamId == 0 && ord.Business != model.AdtyBusinessTeamTopup &&
			ord.Provider != model.AdtyVoucherProvider && !ord.IsOwnerBusiness() {
			qualifying[ord.TradeNo] = true
			orderSite[ord.TradeNo] = ord.SiteId
		}
	}
	if len(qualifying) == 0 {
		return nil
	}
	opKey := strings.TrimSpace(operationKey)
	if strings.HasPrefix(opKey, "violation:") {
		// Violation/moderation fees never generate referral or site-invite commissions (NEW-P1-15 / A.7).
		return nil
	}
	// R5-P1-11: Preserve original subsite attribution for pre-close site tasks/refunds
	// whose batches were migrated to site_id=0 during site close, without touching the
	// closed site's operating wallet. Post-close main-site usage has BillingOperation.SiteId == 0
	// and remains attributed to main site (site_id=0).
	opSiteID := 0
	opSiteResolved := false
	resolveOpSiteID := func() (int, error) {
		if opSiteResolved {
			return opSiteID, nil
		}
		opSiteResolved = true
		if opKey == "" {
			return 0, nil
		}
		hasBO, boErr := model.AdtyTableExists(tx, &model.BillingOperation{})
		if boErr != nil || !hasBO {
			return 0, boErr
		}
		var bo struct {
			SiteId         int
			EarningRootKey string
		}
		res := tx.Model(&model.BillingOperation{}).
			Select("site_id", "earning_root_key").
			Where("operation_key = ?", opKey).
			Limit(1).
			Find(&bo)
		if res.Error != nil {
			return 0, res.Error
		}
		if res.RowsAffected > 0 {
			if bo.SiteId > 0 {
				opSiteID = bo.SiteId
				return opSiteID, nil
			}
			if rootKey := strings.TrimSpace(bo.EarningRootKey); rootKey != "" && rootKey != opKey {
				var rootBO struct {
					SiteId int
				}
				if rRes := tx.Model(&model.BillingOperation{}).
					Select("site_id").
					Where("operation_key = ?", rootKey).
					Limit(1).
					Find(&rootBO); rRes.Error != nil {
					return 0, rRes.Error
				} else if rRes.RowsAffected > 0 && rootBO.SiteId > 0 {
					opSiteID = rootBO.SiteId
				}
			}
		}
		return opSiteID, nil
	}
	type aggKey struct {
		siteID    int
		direction string
	}
	agg := make(map[aggKey]int64)
	refunds := make(map[aggKey]map[string]int64)
	for _, d := range deltas {
		quota := d.Quota
		if d.ExternalOverlapQuota != 0 {
			if quota >= 0 || d.ExternalOverlapQuota < 0 || d.ExternalOverlapQuota > -quota {
				return model.ErrBillingOperationConflict
			}
			quota += d.ExternalOverlapQuota
		}
		if quota == 0 {
			continue
		}
		src := strings.TrimSpace(d.Source)
		if !qualifying[src] {
			continue
		}
		siteID := d.SiteId
		if siteID < 0 {
			siteID = 0
		}
		if siteID == 0 && orderSite[src] > 0 {
			resolvedOpSite, err := resolveOpSiteID()
			if err != nil {
				return err
			}
			if resolvedOpSite > 0 && orderSite[src] == resolvedOpSite {
				siteID = resolvedOpSite
			}
		}
		dir := "spend"
		if quota < 0 {
			dir = "refund"
		}
		key := aggKey{siteID: siteID, direction: dir}
		agg[key] += quota
		if quota < 0 && d.OriginalOperation != "" {
			if refunds[key] == nil {
				refunds[key] = make(map[string]int64)
			}
			refunds[key][d.OriginalOperation] -= quota
		}
	}
	if len(agg) == 0 {
		return nil
	}
	keys := make([]aggKey, 0, len(agg))
	for k := range agg {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].siteID != keys[j].siteID {
			return keys[i].siteID < keys[j].siteID
		}
		return keys[i].direction < keys[j].direction
	})
	if opKey == "" {
		opKey = "direct:" + common.GetUUID()
	}
	perUnit := common.QuotaPerUnitDecimal()
	for _, k := range keys {
		q := agg[k]
		if q == 0 {
			continue
		}
		amountUSD := decimal.NewFromInt(q).Div(perUnit).Round(8)
		row := model.AdtyOperatingPrincipalEvent{
			EventType:    model.AdtyPrincipalEventTypeConsume,
			OperationKey: opKey,
			Direction:    k.direction,
			SiteId:       k.siteID,
			UserId:       userID,
			Quota:        q,
			AmountUSD:    amountUSD,
			Settled:      false,
		}
		if len(refunds[k]) > 0 {
			metadata, err := common.Marshal(referralRefundSources{Sources: refunds[k]})
			if err != nil {
				return err
			}
			row.Metadata = string(metadata)
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "event_type"}, {Name: "operation_key"}, {Name: "direction"}, {Name: "site_id"}},
			DoNothing: true,
		}).Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

func adtyOperatingRefType(tx *gorm.DB, key, fallback string) (string, error) {
	if key == "" {
		return fallback, nil
	}
	var op model.BillingOperation
	if err := tx.Select("payer_kind").Where("operation_key = ?", key).Limit(1).Find(&op).Error; err != nil {
		return "", err
	}
	if op.PayerKind == model.BillingPayerOwner {
		return model.BillingPayerOwner, nil
	}
	return fallback, nil
}

func adtyMoveOperatingPrincipalTx(tx *gorm.DB, siteID int, quota int64, changeType, refType, refID, key string, allowOverdraft bool) error {
	if siteID <= 0 || quota == 0 {
		return nil
	}
	usd := decimal.NewFromInt(quota).Div(common.QuotaPerUnitDecimal())
	if usd.IsZero() {
		return nil
	}
	_, err := applyAdtySiteWalletChangeTx(tx, siteID, model.AdtySiteWalletOperating, usd, AdtySiteWalletChange{
		Type: changeType, RefType: refType, RefID: refID, IdempotencyKey: key, AllowOverdraft: allowOverdraft,
	})
	return err
}
