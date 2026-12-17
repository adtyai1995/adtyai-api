package model

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

// TaskBillingTarget also identifies accepted operations whose task insert failed.
// Use either a task ID or the original operation key, never a provider ID.
type TaskBillingTarget struct {
	TaskID       int64  `json:"task_id"`
	OperationKey string `json:"operation_key"`
}

type TaskBillingResolutionRequest struct {
	TaskBillingTarget
	Decision            string `json:"decision"`
	FinalQuota          int    `json:"final_quota"`
	Reason              string `json:"reason"`
	Evidence            string `json:"evidence"`
	ExpectedFingerprint string `json:"expected_fingerprint"`
	IdempotencyKey      string `json:"idempotency_key"`
}

type TaskBillingResolution struct {
	RequestDigest     string `json:"request_digest"`
	IdempotencyKey    string `json:"idempotency_key"`
	Decision          string `json:"decision"`
	FinalQuota        int    `json:"final_quota"`
	Reason            string `json:"reason"`
	Evidence          string `json:"evidence"`
	ActorID           int    `json:"actor_id"`
	OperationKey      string `json:"operation_key"`
	ActualQuota       int    `json:"actual_quota"`
	AppliedQuota      int    `json:"applied_quota"`
	TokenAppliedQuota int    `json:"token_applied_quota"`
	Shortfall         int    `json:"shortfall"`
	FundBatchGap      int64  `json:"fund_batch_gap"`
	AuditEventID      string `json:"audit_event_id"`
	ResolvedAt        int64  `json:"resolved_at"`
}

type TaskBillingReview struct {
	TaskBillingTarget
	UserID       int                          `json:"user_id"`
	Platform     string                       `json:"platform"`
	Status       string                       `json:"status"`
	Quota        int                          `json:"quota"`
	ReviewReason string                       `json:"review_reason"`
	Fingerprint  string                       `json:"fingerprint"`
	Resolution   *TaskBillingResolution       `json:"resolution,omitempty"`
	Operations   []TaskBillingOperationReview `json:"operations,omitempty"`
}

type TaskBillingOperationReview struct {
	OperationKey       string `json:"operation_key"`
	Kind               string `json:"kind"`
	State              string `json:"state"`
	PayerKind          string `json:"payer_kind"`
	PayerTeamID        int64  `json:"payer_team_id"`
	ReservedQuota      int    `json:"reserved_quota"`
	ActualQuota        int    `json:"actual_quota"`
	AppliedQuota       int    `json:"applied_quota"`
	TokenReservedQuota int    `json:"token_reserved_quota"`
	TokenAppliedQuota  int    `json:"token_applied_quota"`
	Shortfall          int    `json:"shortfall"`
	Attempts           int    `json:"attempts"`
}

// Task billing and human decisions share the acceptance root, even before a
// failed task insert is repaired. Acquire this before any billing/task row lock.
func lockTaskBillingDecisionTx(tx *gorm.DB, rootKey string) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	digest := sha256.Sum256([]byte("adty-task-billing\x1f" + billingHoldRequestIDFromOperationKey(rootKey)))
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", int64(binary.BigEndian.Uint64(digest[:8]))).Error
}

func taskBillingRootKey(task *Task) string {
	if task.PrivateData.BillingOperationKey != "" {
		return task.PrivateData.BillingOperationKey
	}
	if mj := task.PrivateData.MidjourneyBilling; mj != nil && mj.BillingOperationKey != "" {
		return mj.BillingOperationKey
	}
	return fmt.Sprintf("task:%d", task.ID)
}

// LockTaskBillingReviewTx locks the operation family in key order, then the task.
// All callers must use the same prefix; the returned task may be nil for a
// task-delivery operation whose local task insert failed.
func LockTaskBillingReviewTx(tx *gorm.DB, target TaskBillingTarget) (*Task, []BillingOperation, error) {
	var task *Task
	var op BillingOperation
	rootKey := target.OperationKey
	if target.TaskID > 0 {
		task = &Task{}
		if err := tx.First(task, target.TaskID).Error; err != nil {
			return nil, nil, err
		}
		rootKey = taskBillingRootKey(task)
	} else {
		if err := tx.Where("operation_key = ?", rootKey).First(&op).Error; err != nil {
			return nil, nil, err
		}
		if op.ReferenceId > 0 && (op.Kind == "request" || op.Kind == "task" || op.Kind == "mj_charge" || op.Kind == "mj_refund") {
			task = &Task{}
			if err := tx.First(task, op.ReferenceId).Error; err != nil {
				return nil, nil, err
			}
			rootKey = taskBillingRootKey(task)
		} else if op.EarningRootKey != "" {
			rootKey = op.EarningRootKey
		}
	}
	// Delivery can span several independent billing families. Always acquire
	// the delivery lock first, in the same order as submission and polling.
	if task != nil {
		if task.Platform == constant.TaskPlatformMidjourney {
			if err := lockMidjourneyJobTx(tx, task.UserId, task.ChannelId, task.TaskID); err != nil {
				return nil, nil, err
			}
		} else if err := LockPluginDeliveryTx(tx, task); err != nil {
			return nil, nil, err
		}
	} else if strings.HasPrefix(op.OperationKey, "mj:") && op.BillingContext != "" {
		var saved midjourneyOrphan
		if err := common.UnmarshalJsonStr(op.BillingContext, &saved); err != nil {
			return nil, nil, err
		}
		if err := lockMidjourneyJobTx(tx, op.UserId, saved.ChannelID, saved.JobID); err != nil {
			return nil, nil, err
		}
	}
	if err := lockTaskBillingDecisionTx(tx, rootKey); err != nil {
		return nil, nil, err
	}
	rid := billingHoldRequestIDFromOperationKey(rootKey)
	keys := []string{rootKey, rid, "request:" + rid, "hold:" + rid}
	if target.OperationKey != "" {
		keys = append(keys, target.OperationKey)
	}
	query := tx.Where("operation_key IN ? OR earning_root_key IN ? OR operation_key LIKE ? OR operation_key LIKE ?", keys, keys, "direct:"+rid+":%", "violation:"+rid+":%")
	if task != nil {
		query = query.Or("reference_id = ? AND kind IN ?", task.ID, []string{"request", "task", "mj_charge", "mj_refund"})
	}
	var ops []BillingOperation
	if err := lockForUpdate(query).Order("operation_key ASC").Find(&ops).Error; err != nil {
		return nil, nil, err
	}
	// A task can have been attached while the advisory lock was pending.
	if task == nil {
		for _, row := range ops {
			if row.ReferenceId > 0 && (row.Kind == "request" || row.Kind == "task" || row.Kind == "mj_charge" || row.Kind == "mj_refund") {
				task = &Task{ID: row.ReferenceId}
				break
			}
		}
	}
	if task != nil {
		if err := lockForUpdate(tx).First(task, task.ID).Error; err != nil {
			return nil, nil, err
		}
		if billingHoldRequestIDFromOperationKey(taskBillingRootKey(task)) != rid {
			return nil, nil, ErrBillingOperationConflict
		}
	}
	return task, ops, nil
}

func TaskBillingReviewFor(task *Task, ops []BillingOperation, target TaskBillingTarget) (*TaskBillingReview, error) {
	view := &TaskBillingReview{TaskBillingTarget: target}
	for _, row := range ops {
		view.Operations = append(view.Operations, TaskBillingOperationReview{OperationKey: row.OperationKey, Kind: row.Kind, State: row.State, PayerKind: row.PayerKind, PayerTeamID: row.PayerTeamId, ReservedQuota: row.ReservedQuota, ActualQuota: row.ActualQuota, AppliedQuota: row.AppliedQuota, TokenReservedQuota: row.TokenReservedQuota, TokenAppliedQuota: row.TokenAppliedQuota, Shortfall: row.Shortfall, Attempts: row.Attempts})
	}
	if task != nil {
		view.TaskID, view.UserID, view.Platform, view.Status, view.Quota = task.ID, task.UserId, string(task.Platform), string(task.Status), task.Quota
		view.ReviewReason = task.PrivateData.BillingReviewReason
		if view.ReviewReason == "" {
			view.ReviewReason = task.PrivateData.PollReviewReason
		}
		view.Resolution = task.BillingResolution.Data
	} else {
		for _, row := range ops {
			if row.OperationKey == target.OperationKey {
				view.UserID, view.Quota, view.Status = row.UserId, row.AppliedQuota, row.State
				if strings.HasPrefix(row.OperationKey, "mj:") {
					view.Platform = string(constant.TaskPlatformMidjourney)
				}
			}
		}
	}
	// Hash financial facts only. Never return or audit private upstream credentials.
	payload := struct {
		TaskID           int64
		Status           string
		Quota            int
		Pending, Initial bool
		Ops              []BillingOperation
	}{TaskID: view.TaskID, Status: view.Status, Quota: view.Quota, Ops: ops}
	if task != nil {
		payload.Pending, payload.Initial = task.BillingPending, task.BillingInitialPending
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	view.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(encoded))
	return view, nil
}

func TaskBillingNeedsReview(task *Task, ops []BillingOperation) bool {
	if task != nil {
		if task.BillingResolution.Data != nil {
			return false
		}
		if strings.TrimSpace(task.PrivateData.BillingReviewReason) != "" || task.PrivateData.PollFailures >= 5 ||
			task.Status == "AMBIGUOUS" || strings.HasPrefix(task.FailReason, "billing_conflict:") {
			return true
		}
	}
	for _, row := range ops {
		if row.State == BillingDead || task == nil && row.TaskDeliveryRequired && row.ReferenceId == 0 && row.UpdatedAt < time.Now().Add(-2*time.Minute).Unix() && row.State != BillingRefunded && row.State != BillingCanceled {
			return true
		}
	}
	return false
}

func TaskWithoutBillingResolution(tx *gorm.DB) *gorm.DB {
	return tx.Where("billing_resolution IS NULL")
}

// A stale process must fail its whole financial transaction rather than
// overwrite a completed decision. Read-only generated clocks may still refresh.
func EnsureTaskBillingResolutionGuard(db *gorm.DB) error {
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`CREATE OR REPLACE FUNCTION adty_task_billing_resolution_guard() RETURNS trigger LANGUAGE plpgsql AS $fn$
		BEGIN
			IF OLD.billing_resolution IS NOT NULL AND (
				NEW.billing_resolution::jsonb IS DISTINCT FROM OLD.billing_resolution::jsonb OR
				NEW.quota IS DISTINCT FROM OLD.quota OR NEW.status IS DISTINCT FROM OLD.status OR
				NEW.private_data::jsonb IS DISTINCT FROM OLD.private_data::jsonb OR
				NEW.billing_pending IS DISTINCT FROM OLD.billing_pending OR NEW.billing_initial_pending IS DISTINCT FROM OLD.billing_initial_pending OR
				NEW.user_id IS DISTINCT FROM OLD.user_id OR NEW.platform IS DISTINCT FROM OLD.platform) THEN
				RAISE EXCEPTION 'task billing was manually resolved';
			END IF;
			RETURN NEW;
		END; $fn$`).Error; err != nil {
			return err
		}
		return tx.Exec(`CREATE OR REPLACE TRIGGER adty_task_billing_resolution_guard BEFORE UPDATE ON tasks
			FOR EACH ROW EXECUTE FUNCTION adty_task_billing_resolution_guard()`).Error
	})
}

// ApplyReviewedTaskBillingTx reuses the original payer and the existing ledger
// engine. The caller holds the family lock and appends the audit and resolution
// before committing. No provider calls or current-price lookups occur here.
func ApplyReviewedTaskBillingTx(tx *gorm.DB, task *Task, ops []BillingOperation, request TaskBillingResolutionRequest) (*Task, *BillingOperation, error) {
	var initial *BillingOperation
	for i := range ops {
		if ops[i].Kind == "request" || ops[i].Kind == "mj_charge" {
			if task == nil && ops[i].OperationKey != request.OperationKey {
				continue
			}
			if initial != nil {
				return nil, nil, ErrBillingOperationConflict
			}
			initial = &ops[i]
		}
	}
	if task == nil {
		// An unbound MJ reservation can inherit a verified sibling delivery.
		if initial == nil || !initial.TaskDeliveryRequired && initial.Kind != "mj_charge" {
			return nil, nil, ErrBillingOperationConflict
		}
		task = &Task{TaskID: GenerateTaskID(), UserId: initial.UserId, Status: "AMBIGUOUS", Quota: initial.AppliedQuota, Platform: constant.TaskPlatform("manual"), BillingInitialPending: initial.State != BillingSettled,
			PrivateData: TaskPrivateData{BillingOperationKey: initial.OperationKey, TokenId: initial.TokenId, BillingReviewReason: "task_insert_requires_review"}}
		if initial.State != BillingSettled && initial.State != BillingRefunded {
			task.Quota = initial.ReservedQuota
		}
		task.PrivateData.BillingContext = &TaskBillingContext{SiteId: initial.SiteId, SiteOwnerUserId: initial.SiteOwnerUserId, SiteMarkup: initial.SiteMarkup, SiteCostFactor: initial.SiteCostFactor}
		task.PrivateData.BillingContext.PriceSnapshot = DecodeRequestPriceSnapshot(initial.PriceSnapshot)
		tokenQuota := initial.TokenAppliedQuota
		if initial.State != BillingSettled && initial.State != BillingRefunded {
			tokenQuota = initial.TokenReservedQuota
		}
		task.PrivateData.TokenConsumedQuota = &tokenQuota
		isMJ := initial.Kind == "mj_charge" || strings.HasPrefix(initial.OperationKey, "mj:")
		if isMJ {
			var saved midjourneyOrphan
			if initial.BillingContext == "" {
				saved.TrafficExcluded = initial.Kind == "request"
			} else if err := common.UnmarshalJsonStr(initial.BillingContext, &saved); err != nil {
				return nil, nil, err
			}
			mj := saved.task(initial)
			mj.Status = "AMBIGUOUS"
			if saved.JobID == "" {
				mj.MjId = task.TaskID
			} else {
				rows, err := mj.deliveryRowsTx(tx)
				if err != nil {
					return nil, nil, err
				}
				if len(rows) > 0 {
					owner := rows[0]
					mj.TrafficExcluded, mj.DeliveryOwnerID = true, owner.deliveryOwner()
					mj.ChannelKey = owner.ChannelKey
					if owner.terminal() {
						mj.copyDelivery(owner)
					}
				}
			}
			if request.Decision != "refund" && (mj.Status != TaskStatusSuccess || !mj.HasDelivery()) {
				return nil, nil, ErrBillingOperationConflict
			}
			*task = midjourneyToTask(mj)
			task.CreatedAt = initial.CreatedAt
		} else if request.Decision != "refund" {
			return nil, nil, ErrBillingOperationConflict
		}
		if err := tx.Create(task).Error; err != nil {
			return nil, nil, err
		}
		initial.ReferenceId = task.ID
		fields := map[string]any{"reference_id": task.ID}
		if isMJ {
			initial.Kind = "mj_charge"
			fields["kind"] = initial.Kind
		}
		if err := tx.Model(initial).Updates(fields).Error; err != nil {
			return nil, nil, err
		}
	}
	refund := request.Decision == "refund"
	if refund && task.Status == TaskStatusSuccess || !refund && task.Status == TaskStatusFailure {
		return nil, nil, ErrBillingOperationConflict
	}
	if initial != nil && initial.UserId != task.UserId {
		return nil, nil, ErrBillingOperationConflict
	}
	isMJ := task.Platform == constant.TaskPlatformMidjourney
	// Expiry uses the same ledger path as a reviewed refund but has no
	// authority to revive or cancel a dead charge on the operator's behalf.
	if isMJ && initial != nil && initial.State == BillingDead && request.Evidence == "" {
		return nil, nil, ErrBillingOperationConflict
	}
	if isMJ && !refund {
		if !task.Midjourney().HasDelivery() {
			return nil, nil, ErrBillingOperationConflict
		}
		price := task.Quota
		if initial != nil && initial.ActualQuota > 0 {
			price = initial.ActualQuota
		}
		if request.FinalQuota != price {
			return nil, nil, ErrBillingOperationConflict
		}
	}
	selectedKey := ""
	if initial != nil && initial.State == BillingCanceled {
		return nil, nil, ErrBillingOperationConflict
	}
	if initial != nil && initial.State != BillingSettled && initial.State != BillingRefunded && initial.State != BillingCanceled {
		selectedKey = initial.OperationKey
	} else if !refund && initial != nil && initial.State == BillingSettled && initial.Shortfall > 0 && request.FinalQuota == initial.ActualQuota && task.Quota == initial.AppliedQuota {
		// Confirm the existing zero-floor result; later deposits do not authorize
		// collecting the same request's historic shortfall a second time.
		selectedKey = initial.OperationKey
	} else if initial != nil && initial.State == BillingRefunded {
		if !refund {
			return nil, nil, ErrBillingOperationConflict
		}
		selectedKey = initial.OperationKey
	} else if isMJ && !refund {
		if initial == nil || initial.State != BillingSettled {
			return nil, nil, ErrBillingOperationConflict
		}
		selectedKey = initial.OperationKey
	} else {
		selectedKey = fmt.Sprintf("task:%d:adjust:%d", task.ID, request.FinalQuota)
		if refund {
			selectedKey = fmt.Sprintf("task:%d:refund", task.ID)
		}
		if isMJ {
			selectedKey = fmt.Sprintf("mj:%d:refund", task.ID)
		}
		for _, row := range ops {
			if row.OperationKey == selectedKey && row.State == BillingSettled && task.Quota != request.FinalQuota && task.Quota != row.AppliedQuota {
				selectedKey += ":review"
			}
		}
	}
	for i := range ops {
		row := &ops[i]
		if row.OperationKey == selectedKey || row.State == BillingSettled || row.State == BillingRefunded || row.State == BillingCanceled || row.Kind == "earning_root" || row.Kind == "hold" {
			continue
		}
		if row.Kind == "request" || row.Kind == "mj_charge" {
			return nil, nil, ErrBillingOperationConflict
		}
		for _, movement := range row.Movements {
			if movement.Stage == "apply" {
				return nil, nil, ErrBillingOperationConflict
			}
		}
		if err := ReleaseAdtyFundAllocationsTx(tx, row.UserId, row.OperationKey); err != nil {
			return nil, nil, err
		}
		if err := tx.Model(row).Update("state", BillingCanceled).Error; err != nil {
			return nil, nil, err
		}
	}
	if initial == nil || selectedKey != initial.OperationKey {
		var err error
		if strings.HasSuffix(selectedKey, ":review") {
			var template BillingOperation
			for _, row := range ops {
				if row.OperationKey == strings.TrimSuffix(selectedKey, ":review") {
					template = row
				}
			}
			template.OperationKey, template.State, template.ActualQuota = selectedKey, BillingSettlePending, request.FinalQuota
			template.ReservedQuota, template.TokenReservedQuota, template.AppliedQuota, template.TokenAppliedQuota, template.Shortfall = 0, 0, 0, 0, 0
			template.Movements, template.CreatedAt, template.UpdatedAt = nil, 0, 0
			err = tx.Create(&template).Error
		} else if isMJ {
			selectedKey, err = QueueMidjourneyBillingOperationTx(tx, task.Midjourney(), refund)
		} else {
			selectedKey, err = QueueTaskBillingOperationTx(tx, task, request.FinalQuota, refund)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	var selected BillingOperation
	if err := lockForUpdate(tx).Where("operation_key = ?", selectedKey).First(&selected).Error; err != nil {
		return nil, nil, err
	}
	if selected.State != BillingSettled && selected.State != BillingRefunded {
		for _, movement := range selected.Movements {
			if movement.Stage == "apply" {
				return nil, nil, ErrBillingOperationConflict
			}
		}
		state := BillingSettlePending
		if refund {
			state = BillingRefundPending
		}
		if err := tx.Model(&selected).Updates(map[string]any{"state": state, "actual_quota": request.FinalQuota, "attempts": 0, "next_retry_at": 0}).Error; err != nil {
			return nil, nil, err
		}
	}
	result, _, err := ApplyBillingSettlementTx(tx, selectedKey)
	if err != nil {
		return nil, nil, err
	}
	if refund && result.State != BillingRefunded || !refund && result.State != BillingSettled {
		return nil, nil, ErrBillingOperationConflict
	}
	if err := tx.First(task, task.ID).Error; err != nil {
		return nil, nil, err
	}
	task.PrivateData.BillingReviewReason, task.PrivateData.PollReviewReason = "", ""
	task.PrivateData.PollFailures, task.PrivateData.PollRetryAt = 0, 0
	if isMJ && (task.FinishTime == 0 || task.Status != TaskStatusSuccess && task.Status != TaskStatusFailure) {
		task.FinishTime = time.Now().UnixMilli()
	} else if task.FinishTime == 0 {
		task.FinishTime = time.Now().Unix()
	}
	if refund {
		task.Status = TaskStatusFailure
		if isMJ && request.Evidence != "" {
			if err := task.Midjourney().clearFailedDeliveryTx(tx, task); err != nil {
				return nil, nil, err
			}
		}
	} else if task.Status != TaskStatusSuccess {
		task.Status, task.FailReason = TaskStatusSuccess, ""
	}
	task.Progress = "100%"
	task.BillingPending, task.BillingInitialPending = false, false
	if err := tx.Model(task).Select("status", "progress", "finish_time", "fail_reason", "private_data", "billing_pending", "billing_initial_pending").Updates(task).Error; err != nil {
		return nil, nil, err
	}
	if AdtyFinalizeSiteInviteFundingTx != nil && (result.Kind == "task" || result.Kind == "mj_refund" || result.SiteInviteFunding.Data != nil) {
		if err := AdtyFinalizeSiteInviteFundingTx(tx, result); err != nil {
			return nil, nil, err
		}
	}
	return task, result, nil
}
