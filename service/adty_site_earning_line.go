package service

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type AdtyOwnerEarningLineFilter struct {
	Search string
	Group  string
}

type AdtyOwnerEarningLinePage struct {
	Items  []model.AdtySiteEarningLine
	Total  int64
	Groups []string
}

func ListAdtyFinancialOwnerEarningLines(siteID, ownerID, offset, limit int, filters ...AdtyOwnerEarningLineFilter) (*AdtyOwnerEarningLinePage, error) {
	if siteID <= 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	filter := AdtyOwnerEarningLineFilter{}
	if len(filters) > 0 {
		filter = filters[0]
	}
	page := &AdtyOwnerEarningLinePage{Items: []model.AdtySiteEarningLine{}, Groups: []string{}}
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		base := func() *gorm.DB {
			return tx.Model(&model.AdtySiteEarningDaily{}).Where("kind = ?", model.AdtySiteEarningKindLine).
				Scopes(model.AdtyFinancialOwnerScope(siteID, ownerID))
		}
		if err := base().Select("DISTINCT line_meta ->> 'group' AS group_name").
			Where("COALESCE(line_meta ->> 'group', '') <> ''").Order("group_name").Scan(&page.Groups).Error; err != nil {
			return err
		}
		query := base()
		if filter.Group != "" {
			query = query.Where("line_meta ->> 'group' = ?", filter.Group)
		}
		if search := strings.ToLower(strings.TrimSpace(filter.Search)); search != "" {
			pattern := "%" + strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(search) + "%"
			users := tx.Unscoped().Model(&model.User{}).Select("id").Where("LOWER(username) LIKE ? ESCAPE '\\'", pattern)
			query = query.Where("(LOWER(COALESCE(line_meta ->> 'model_name', '')) LIKE ? ESCAPE '\\' OR LOWER(COALESCE(line_meta ->> 'request_id', '')) LIKE ? ESCAPE '\\' OR CAST(user_id AS TEXT) LIKE ? ESCAPE '\\' OR user_id IN (?))", pattern, pattern, pattern, users)
		}
		if err := query.Count(&page.Total).Error; err != nil {
			return err
		}
		var dailies []model.AdtySiteEarningDaily
		if err := query.Order("id DESC").Offset(offset).Limit(limit).Find(&dailies).Error; err != nil {
			return err
		}
		for _, daily := range dailies {
			page.Items = append(page.Items, daily.ToAdtySiteEarningLine())
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return page, err
}

func recordDurableAdtySiteEarningLineTx(tx *gorm.DB, event *model.AdtySiteEarningEvent, revenue, platform, earning decimal.Decimal) error {
	if event.Quota == 0 || model.AdtyEarningIsSkipped(event.ReviewStatus) || event.ReviewStatus == model.AdtyEarningNeedsReview {
		return nil
	}
	var ops []model.BillingOperation
	if err := tx.Where("operation_key = ? AND site_id = ? AND user_id = ?", event.OperationKey, event.SiteId, event.UserId).Limit(1).Find(&ops).Error; err != nil {
		return err
	}
	if len(ops) == 0 {
		return nil
	} // Historical events may predate the immutable request metadata.
	op := &ops[0]
	var modelName, group string
	snap := op.RequestPriceSnapshot()
	if snap == nil && op.EarningRootKey != "" && op.EarningRootKey != op.OperationKey {
		var roots []model.BillingOperation
		if err := tx.Where("operation_key = ? AND site_id = ? AND user_id = ?", op.EarningRootKey, event.SiteId, event.UserId).Limit(1).Find(&roots).Error; err != nil {
			return err
		}
		if len(roots) == 1 {
			snap = roots[0].RequestPriceSnapshot()
		}
	}
	if snap != nil {
		modelName, group = snap.ModelName, snap.BillingGroup
	}
	if snap == nil && modelName == "" && op.BillingContext != "" {
		var bc model.TaskBillingContext
		if err := common.UnmarshalJsonStr(op.BillingContext, &bc); err != nil {
			return err
		}
		modelName = bc.OriginModelName
		if bc.PriceSnapshot != nil {
			if modelName == "" {
				modelName = bc.PriceSnapshot.ModelName
			}
			group = bc.PriceSnapshot.BillingGroup
		}
	}
	if snap == nil && op.ReferenceId > 0 && (op.Kind == "task" || op.Kind == "request") && (modelName == "" || group == "") {
		var tasks []model.Task
		if err := tx.Where("id = ? AND user_id = ?", op.ReferenceId, event.UserId).Limit(1).Find(&tasks).Error; err != nil {
			return err
		}
		if len(tasks) == 1 {
			if modelName == "" {
				modelName = tasks[0].Properties.OriginModelName
			}
			if group == "" {
				group = tasks[0].Group
			}
		}
	}
	if modelName == "" && (op.Kind == "mj_charge" || op.Kind == "mj_refund") {
		modelName = "midjourney"
	}
	if strings.TrimSpace(modelName) == "" {
		return nil
	}
	requestID := strings.TrimPrefix(event.OperationKey, "request:")
	if len(requestID) > 64 {
		sum := sha256.Sum256([]byte(event.OperationKey))
		requestID = fmt.Sprintf("op:%x", sum[:24])
	}
	// Idempotency guard: never insert a duplicate line for the same projected operation.
	if requestID != "" {
		var existing model.AdtySiteEarningDaily
		res := tx.Where("site_id = ? AND site_owner_user_id = ? AND user_id = ? AND day = ? AND kind = ?",
			event.SiteId, event.SiteOwnerUserId, event.UserId, requestID, model.AdtySiteEarningKindLine).Limit(1).Find(&existing)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			return nil
		}
	}
	lineDay := requestID
	if lineDay == "" {
		lineDay = "line:" + common.GetUUID()
	}
	meta := model.AdtySiteEarningLineMeta{
		ModelName:  strings.TrimSpace(modelName),
		Group:      group,
		RequestId:  requestID,
		Markup:     decimal.NewFromFloat(event.Markup),
		CostFactor: decimal.NewFromFloat(event.CostFactor),
	}
	// The caller holds this event's row lock and commits Projected atomically.
	return tx.Create(&model.AdtySiteEarningDaily{
		SiteId:          event.SiteId,
		SiteOwnerUserId: event.SiteOwnerUserId,
		UserId:          event.UserId,
		Day:             lineDay,
		Kind:            model.AdtySiteEarningKindLine,
		Quota:           event.AccountedQuota(),
		Revenue:         revenue,
		Platform:        platform,
		Earning:         earning,
		Status:          model.AdtySiteEarningKindLine,
		LineMeta:        model.AdtyJSONObject[model.AdtySiteEarningLineMeta]{Data: &meta},
		CreatedAt:       event.CreatedAt,
		UpdatedAt:       event.CreatedAt,
	}).Error
}

type adtyDurableEarningLineInput struct {
	Event    *model.AdtySiteEarningEvent
	Revenue  decimal.Decimal
	Platform decimal.Decimal
	Earning  decimal.Decimal
}

// recordDurableAdtySiteEarningLinesBatchTx projects a batch of durable earning
// events into kind='line' rows using preloaded billing_operations, batched root
// operation/task lookups, batched deduplication, and CreateInBatches.
func recordDurableAdtySiteEarningLinesBatchTx(tx *gorm.DB, siteID int, items []adtyDurableEarningLineInput, opsByKey map[string]model.BillingOperation) error {
	if tx == nil || len(items) == 0 {
		return nil
	}
	type candidate struct {
		item      adtyDurableEarningLineInput
		op        *model.BillingOperation
		snap      *model.RequestPriceSnapshot
		modelName string
		group     string
	}
	cands := make([]candidate, 0, len(items))
	missingRootKeys := make([]string, 0)
	seenRootKey := make(map[string]struct{})
	for _, it := range items {
		ev := it.Event
		if ev == nil || ev.Quota == 0 || model.AdtyEarningIsSkipped(ev.ReviewStatus) || ev.ReviewStatus == model.AdtyEarningNeedsReview {
			continue
		}
		op, ok := opsByKey[ev.OperationKey]
		if !ok || op.SiteId != ev.SiteId || op.UserId != ev.UserId {
			continue
		}
		opCopy := op
		snap := opCopy.RequestPriceSnapshot()
		if snap == nil && opCopy.EarningRootKey != "" && opCopy.EarningRootKey != opCopy.OperationKey {
			if rootOp, exists := opsByKey[opCopy.EarningRootKey]; exists {
				if rootOp.SiteId == ev.SiteId && rootOp.UserId == ev.UserId {
					snap = rootOp.RequestPriceSnapshot()
				}
			} else if _, queued := seenRootKey[opCopy.EarningRootKey]; !queued {
				seenRootKey[opCopy.EarningRootKey] = struct{}{}
				missingRootKeys = append(missingRootKeys, opCopy.EarningRootKey)
			}
		}
		cands = append(cands, candidate{item: it, op: &opCopy, snap: snap})
	}
	if len(cands) == 0 {
		return nil
	}
	const chunkSize = 500
	rootOpsByKey := make(map[string]model.BillingOperation, len(missingRootKeys))
	for start := 0; start < len(missingRootKeys); start += chunkSize {
		end := min(start+chunkSize, len(missingRootKeys))
		var roots []model.BillingOperation
		if err := tx.Where("operation_key IN ? AND site_id = ?", missingRootKeys[start:end], siteID).Find(&roots).Error; err != nil {
			return err
		}
		for i := range roots {
			rootOpsByKey[roots[i].OperationKey] = roots[i]
		}
	}

	taskIDs := make([]int64, 0)
	seenTaskID := make(map[int64]struct{})
	for i := range cands {
		c := &cands[i]
		if c.snap == nil && c.op.EarningRootKey != "" && c.op.EarningRootKey != c.op.OperationKey {
			if rootOp, exists := rootOpsByKey[c.op.EarningRootKey]; exists && rootOp.SiteId == c.item.Event.SiteId && rootOp.UserId == c.item.Event.UserId {
				c.snap = rootOp.RequestPriceSnapshot()
			}
		}
		if c.snap != nil {
			c.modelName, c.group = c.snap.ModelName, c.snap.BillingGroup
		}
		if c.snap == nil && c.modelName == "" && c.op.BillingContext != "" {
			var bc model.TaskBillingContext
			if err := common.UnmarshalJsonStr(c.op.BillingContext, &bc); err != nil {
				return err
			}
			c.modelName = bc.OriginModelName
			if bc.PriceSnapshot != nil {
				if c.modelName == "" {
					c.modelName = bc.PriceSnapshot.ModelName
				}
				c.group = bc.PriceSnapshot.BillingGroup
			}
		}
		if c.snap == nil && c.op.ReferenceId > 0 && (c.op.Kind == "task" || c.op.Kind == "request") && (c.modelName == "" || c.group == "") {
			if _, queued := seenTaskID[c.op.ReferenceId]; !queued {
				seenTaskID[c.op.ReferenceId] = struct{}{}
				taskIDs = append(taskIDs, c.op.ReferenceId)
			}
		}
	}

	tasksByID := make(map[int64]model.Task, len(taskIDs))
	for start := 0; start < len(taskIDs); start += chunkSize {
		end := min(start+chunkSize, len(taskIDs))
		var tasks []model.Task
		if err := tx.Where("id IN ?", taskIDs[start:end]).Find(&tasks).Error; err != nil {
			return err
		}
		for i := range tasks {
			tasksByID[tasks[i].ID] = tasks[i]
		}
	}

	type lineCandidate struct {
		event     *model.AdtySiteEarningEvent
		revenue   decimal.Decimal
		platform  decimal.Decimal
		earning   decimal.Decimal
		modelName string
		group     string
		requestID string
		lineDay   string
	}
	ready := make([]lineCandidate, 0, len(cands))
	lookupDays := make([]string, 0, len(cands))
	seenLookupDay := make(map[string]struct{}, len(cands))
	for i := range cands {
		c := &cands[i]
		if c.snap == nil && c.op.ReferenceId > 0 && (c.op.Kind == "task" || c.op.Kind == "request") && (c.modelName == "" || c.group == "") {
			if task, ok := tasksByID[c.op.ReferenceId]; ok && task.UserId == c.item.Event.UserId {
				if c.modelName == "" {
					c.modelName = task.Properties.OriginModelName
				}
				if c.group == "" {
					c.group = task.Group
				}
			}
		}
		if c.modelName == "" && (c.op.Kind == "mj_charge" || c.op.Kind == "mj_refund") {
			c.modelName = "midjourney"
		}
		if strings.TrimSpace(c.modelName) == "" {
			continue
		}
		requestID := strings.TrimPrefix(c.item.Event.OperationKey, "request:")
		if len(requestID) > 64 {
			sum := sha256.Sum256([]byte(c.item.Event.OperationKey))
			requestID = fmt.Sprintf("op:%x", sum[:24])
		}
		lineDay := requestID
		if lineDay == "" {
			lineDay = "line:" + common.GetUUID()
		} else if _, dup := seenLookupDay[requestID]; !dup {
			seenLookupDay[requestID] = struct{}{}
			lookupDays = append(lookupDays, requestID)
		}
		ready = append(ready, lineCandidate{
			event:     c.item.Event,
			revenue:   c.item.Revenue,
			platform:  c.item.Platform,
			earning:   c.item.Earning,
			modelName: strings.TrimSpace(c.modelName),
			group:     c.group,
			requestID: requestID,
			lineDay:   lineDay,
		})
	}
	if len(ready) == 0 {
		return nil
	}

	type lineKey struct {
		ownerID int
		userID  int
		day     string
	}
	existing := make(map[lineKey]struct{}, len(lookupDays))
	for start := 0; start < len(lookupDays); start += chunkSize {
		end := min(start+chunkSize, len(lookupDays))
		var rows []struct {
			SiteOwnerUserId int
			UserId          int
			Day             string
		}
		if err := tx.Model(&model.AdtySiteEarningDaily{}).
			Select("site_owner_user_id", "user_id", "day").
			Where("site_id = ? AND kind = ? AND day IN ?", siteID, model.AdtySiteEarningKindLine, lookupDays[start:end]).
			Scan(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			existing[lineKey{ownerID: r.SiteOwnerUserId, userID: r.UserId, day: r.Day}] = struct{}{}
		}
	}

	toInsert := make([]model.AdtySiteEarningDaily, 0, len(ready))
	for _, rc := range ready {
		if rc.requestID != "" {
			k := lineKey{ownerID: rc.event.SiteOwnerUserId, userID: rc.event.UserId, day: rc.requestID}
			if _, exists := existing[k]; exists {
				continue
			}
			existing[k] = struct{}{}
		}
		meta := model.AdtySiteEarningLineMeta{
			ModelName:  rc.modelName,
			Group:      rc.group,
			RequestId:  rc.requestID,
			Markup:     decimal.NewFromFloat(rc.event.Markup),
			CostFactor: decimal.NewFromFloat(rc.event.CostFactor),
		}
		toInsert = append(toInsert, model.AdtySiteEarningDaily{
			SiteId:          rc.event.SiteId,
			SiteOwnerUserId: rc.event.SiteOwnerUserId,
			UserId:          rc.event.UserId,
			Day:             rc.lineDay,
			Kind:            model.AdtySiteEarningKindLine,
			Quota:           rc.event.AccountedQuota(),
			Revenue:         rc.revenue,
			Platform:        rc.platform,
			Earning:         rc.earning,
			Status:          model.AdtySiteEarningKindLine,
			LineMeta:        model.AdtyJSONObject[model.AdtySiteEarningLineMeta]{Data: &meta},
			CreatedAt:       rc.event.CreatedAt,
			UpdatedAt:       rc.event.CreatedAt,
		})
	}
	if len(toInsert) == 0 {
		return nil
	}
	return tx.CreateInBatches(toInsert, chunkSize).Error
}
