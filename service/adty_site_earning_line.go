package service

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func ListAdtyFinancialOwnerEarningLines(siteID, ownerID, offset, limit int) ([]model.AdtySiteEarningLine, error) {
	if siteID <= 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	var dailies []model.AdtySiteEarningDaily
	if err := model.DB.Where("kind = ?", model.AdtySiteEarningKindLine).
		Scopes(model.AdtyFinancialOwnerScope(siteID, ownerID)).
		Order("id DESC").Offset(offset).Limit(limit).Find(&dailies).Error; err != nil {
		return nil, err
	}
	rows := make([]model.AdtySiteEarningLine, 0, len(dailies))
	for _, d := range dailies {
		rows = append(rows, d.ToAdtySiteEarningLine())
	}
	return rows, nil
}

func recordDurableAdtySiteEarningLineTx(tx *gorm.DB, event *model.AdtySiteEarningEvent, revenue, platform, earning decimal.Decimal) error {
	if event.Quota == 0 || event.ReviewStatus == model.AdtyEarningOriginalSkipped || event.ReviewStatus == model.AdtyEarningNeedsReview {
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
		Quota:           int64(event.Quota),
		Revenue:         revenue,
		Platform:        platform,
		Earning:         earning,
		Status:          model.AdtySiteEarningKindLine,
		LineMeta:        model.AdtyJSONObject[model.AdtySiteEarningLineMeta]{Data: &meta},
		CreatedAt:       event.CreatedAt,
		UpdatedAt:       event.CreatedAt,
	}).Error
}
