package service

import (
	"crypto/sha256"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"strings"
	"time"
)

func GetTaskBillingReview(target model.TaskBillingTarget) (*model.TaskBillingReview, error) {
	var view *model.TaskBillingReview
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		task, ops, err := model.LockTaskBillingReviewTx(tx, target)
		if err != nil {
			return err
		}
		view, err = model.TaskBillingReviewFor(task, ops, target)
		return err
	})
	return view, err
}

func ResolveTaskBillingReviewForActor(request model.TaskBillingResolutionRequest, actorID, actorRole int, accessToken bool, clientIP string) (*model.TaskBillingResolution, bool, error) {
	if actorID <= 0 || actorRole != common.RoleRootUser || accessToken {
		return nil, false, model.ErrUserQuotaPermission
	}
	request.Reason, request.Evidence, request.IdempotencyKey = strings.TrimSpace(request.Reason), strings.TrimSpace(request.Evidence), strings.TrimSpace(request.IdempotencyKey)
	if !validTaskBillingResolutionRequest(request) {
		return nil, false, common.NewMessage("Invalid parameters")
	}
	payload, err := common.Marshal(request)
	if err != nil {
		return nil, false, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	var resolution *model.TaskBillingResolution
	var settled *model.BillingOperation
	var auditEvent *model.AuditLog
	var collector *model.AdtyPostCommitTierRefreshCollector
	replayed := false
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		tx, collector = model.WithAdtyPostCommitTierRefresh(tx)
		var actor model.User
		if err := tx.Select("id", "role", "status").First(&actor, actorID).Error; err != nil {
			return err
		}
		if actor.Role != common.RoleRootUser || actor.Status != common.UserStatusEnabled {
			return model.ErrUserQuotaPermission
		}
		task, ops, err := model.LockTaskBillingReviewTx(tx, request.TaskBillingTarget)
		if err != nil {
			return err
		}
		if task != nil && task.BillingResolution.Data != nil {
			resolution = task.BillingResolution.Data
			if resolution.ActorID != actorID || resolution.RequestDigest != digest || resolution.IdempotencyKey != request.IdempotencyKey {
				return model.ErrBillingOperationConflict
			}
			replayed = true
			return nil
		}
		before, err := model.TaskBillingReviewFor(task, ops, request.TaskBillingTarget)
		if err != nil {
			return err
		}
		if before.Fingerprint != request.ExpectedFingerprint || !model.TaskBillingNeedsReview(task, ops) {
			return model.ErrBillingOperationConflict
		}
		task, settled, err = model.ApplyReviewedTaskBillingTx(tx, task, ops, request)
		if err != nil {
			return err
		}
		resolution = &model.TaskBillingResolution{RequestDigest: digest, IdempotencyKey: request.IdempotencyKey, Decision: request.Decision, FinalQuota: request.FinalQuota,
			Reason: request.Reason, Evidence: request.Evidence, ActorID: actorID, OperationKey: settled.OperationKey, ActualQuota: settled.ActualQuota, AppliedQuota: settled.AppliedQuota,
			TokenAppliedQuota: settled.TokenAppliedQuota, Shortfall: settled.Shortfall, FundBatchGap: settled.FundBatchGap, ResolvedAt: time.Now().Unix()}
		auditEvent, err = appendAdtyOfficialAuditWithIPTx(tx, actorID, settled.SiteId, "task_billing", fmt.Sprint(task.ID), "task_billing_resolve", request.Reason, request.Evidence, clientIP, before, resolution, model.AuditResultSuccess)
		if err != nil {
			return err
		}
		if auditEvent == nil {
			return fmt.Errorf("task billing audit intent is unavailable")
		}
		resolution.AuditEventID = auditEvent.EventId
		encoded, err := common.Marshal(resolution)
		if err != nil {
			return err
		}
		write := tx.Table("tasks").Where("id = ? AND billing_resolution IS NULL", task.ID).Update("billing_resolution", string(encoded))
		if write.Error != nil {
			return write.Error
		}
		if write.RowsAffected != 1 {
			return model.ErrBillingOperationConflict
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if !replayed {
		model.FlushAdtyPostCommitTierRefresh(collector)
		model.RefreshBillingSettlement(settled)
		if auditEvent != nil {
			deliverAdtyCommittedAudit(*auditEvent)
		}
	}
	return resolution, replayed, nil
}

func validTaskBillingResolutionRequest(request model.TaskBillingResolutionRequest) bool {
	return (request.TaskID > 0) != (request.OperationKey != "") && request.TaskID >= 0 && len(request.OperationKey) <= 191 &&
		(request.Decision == "settle" || request.Decision == "refund") && request.FinalQuota >= 0 && request.FinalQuota <= common.MaxQuota && (request.Decision != "refund" || request.FinalQuota == 0) &&
		request.Reason != "" && len(request.Reason) <= 1024 && request.Evidence != "" && len(request.Evidence) <= 1024 && len(request.ExpectedFingerprint) == 64 &&
		request.IdempotencyKey != "" && len(request.IdempotencyKey) <= 80 && !strings.ContainsAny(request.IdempotencyKey, " \t\r\n")
}

func ListTaskBillingReviews(limit, offset int) ([]*model.TaskBillingReview, error) {
	limit, offset = min(max(limit, 1), 100), max(offset, 0)
	var tasks []model.Task
	// A persistent financial hold is eligible independently of the poll schedule.
	query := model.TaskWithoutBillingResolution(model.DB.Model(&model.Task{})).
		Where("status = ? OR fail_reason LIKE ? OR TRIM(COALESCE(private_data::jsonb->>'billing_review_reason','')) <> '' OR COALESCE((private_data::jsonb->>'poll_failures')::int,0) >= 5 OR EXISTS (SELECT 1 FROM billing_operations bo WHERE bo.reference_id = tasks.id AND bo.state = ? AND bo.kind IN ?)",
			"AMBIGUOUS", "billing_conflict:%", model.BillingDead, []string{"request", "task", "mj_charge", "mj_refund"})
	if err := query.Order("id").Offset(offset).Limit(limit).Omit("data").Find(&tasks).Error; err != nil {
		return nil, err
	}
	views := make([]*model.TaskBillingReview, 0, len(tasks))
	for _, task := range tasks {
		view, err := GetTaskBillingReview(model.TaskBillingTarget{TaskID: task.ID})
		if err != nil {
			return nil, err
		}
		if view.Resolution == nil {
			views = append(views, view)
		}
	}
	var ops []model.BillingOperation
	if err := model.DB.Where("reference_id = 0 AND (state = ? OR task_delivery_required = ? AND updated_at < ? AND state NOT IN ?)", model.BillingDead, true, time.Now().Add(-2*time.Minute).Unix(), []string{model.BillingRefunded, model.BillingCanceled}).
		Where("kind IN ?", []string{"request", "mj_charge"}).Order("created_at, operation_key").Offset(offset).Limit(limit).Find(&ops).Error; err != nil {
		return nil, err
	}
	for _, op := range ops {
		view, err := GetTaskBillingReview(model.TaskBillingTarget{OperationKey: op.OperationKey})
		if err != nil {
			return nil, err
		}
		if view.Resolution == nil {
			views = append(views, view)
		}
	}
	return views, nil
}
