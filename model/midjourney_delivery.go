package model

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"gorm.io/gorm"
)

// A provider can publish SUCCESS before publishing the result. Leave the
// task pollable until the output for this action is available.
func (mj *Midjourney) HasDelivery() bool {
	switch mj.Action {
	case constant.MjActionDescribe, constant.MjActionShorten:
		if strings.TrimSpace(mj.PromptEn) != "" {
			return true
		}
		var props dto.Properties
		return common.UnmarshalJsonStr(mj.Properties, &props) == nil && (strings.TrimSpace(props.FinalPrompt) != "" || strings.TrimSpace(props.FinalZhPrompt) != "")
	case constant.MjActionUpload:
		var urls []string
		if common.UnmarshalJsonStr(mj.Properties, &urls) != nil {
			return false
		}
		for _, url := range urls {
			if strings.TrimSpace(url) != "" {
				return true
			}
		}
		return false
	case constant.MjActionVideo:
		if strings.TrimSpace(mj.VideoUrl) != "" {
			return true
		}
		var urls []dto.ImgUrls
		if common.UnmarshalJsonStr(mj.VideoUrls, &urls) == nil {
			for _, u := range urls {
				if strings.TrimSpace(u.Url) != "" {
					return true
				}
			}
		}
		return false
	default:
		return strings.TrimSpace(mj.ImageUrl) != ""
	}
}

func (mj *Midjourney) terminal() bool {
	return mj.Status == TaskStatusSuccess || mj.Status == TaskStatusFailure
}

// Serialize submissions, terminal writes and decisions before locking any
// single billing family. Account keys stay out of SQL, including lock names.
func lockMidjourneyJobTx(tx *gorm.DB, user, channel int, id string) error {
	if id == "" || tx.Dialector.Name() != "postgres" {
		return nil
	}
	lock := fmt.Sprintf("mj:submit:%d:%d:%s", user, channel, id)
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", lock).Error
}

func (mj *Midjourney) deliveryOwner() int {
	if mj.DeliveryOwnerID != 0 {
		return mj.DeliveryOwnerID
	}
	return mj.Id
}

func (mj *Midjourney) sharesDelivery() bool {
	return strings.TrimSpace(mj.MjId) != "" && (AcceptedMidjourneyCode(mj.Code) || mj.Code == 0 && !mj.TrafficExcluded)
}

func midjourneyAccount(key string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(key), "Bearer "))
}

// Bind the account fingerprint to this job without recording a key on the ledger.
func (mj *Midjourney) deliveryScope() string {
	if mj.DeliveryScope != "" {
		return mj.DeliveryScope
	}
	key := midjourneyAccount(mj.ChannelKey)
	return common.GenerateHMAC(fmt.Sprintf("mj:%d:%d:%s:%s\x00%s", mj.UserId, mj.ChannelId, mj.Action, mj.MjId, key))
}

func (mj *Midjourney) deliveryRowsTx(tx *gorm.DB) ([]*Midjourney, error) {
	if !mj.sharesDelivery() {
		return nil, nil
	}
	var rows []Task
	if err := tx.Where("platform = ? AND user_id = ? AND channel_id = ? AND task_id = ?", constant.TaskPlatformMidjourney, mj.UserId, mj.ChannelId, mj.MjId).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	var peers []*Midjourney
	scope := mj.deliveryScope()
	ownerID := mj.deliveryOwner()
	for _, row := range rows {
		other := row.Midjourney()
		if row.Action != mj.Action || !other.sharesDelivery() || other.deliveryScope() != scope {
			continue
		}
		// Only the submission path can link billing rows. Historical rows
		// with no recorded link keep their independent financial decisions.
		if ownerID == 0 {
			ownerID = other.deliveryOwner()
		}
		if ownerID != other.deliveryOwner() {
			continue
		}
		peers = append(peers, other)
	}
	return peers, nil
}

func (mj *Midjourney) copyDelivery(result *Midjourney) {
	mj.Status, mj.Progress, mj.FailReason = result.Status, "100%", result.FailReason
	mj.FinishTime, mj.ImageUrl, mj.VideoUrl, mj.VideoUrls = result.FinishTime, result.ImageUrl, result.VideoUrl, result.VideoUrls
	mj.PromptEn, mj.Properties, mj.Buttons = result.PromptEn, result.Properties, result.Buttons
}

// InsertSubmission returns existing rows that received their first terminal
// result. A replay (21) needs no new row. Every other accepted charge keeps
// its own reservation, payer, timestamps and eventual refund.
func (mj *Midjourney) InsertSubmission() ([]*Midjourney, error) {
	var completed []*Midjourney
	err := DB.Transaction(func(tx *gorm.DB) error {
		owner, changed, err := mj.reconcileDeliveryTx(tx)
		if err != nil {
			return err
		}
		completed = changed
		if owner != 0 {
			if mj.Code == 21 {
				return nil
			}
			mj.TrafficExcluded, mj.DeliveryOwnerID = true, owner
		}
		return mj.insertTx(tx)
	})
	return completed, err
}

// The first terminal result owns the job even when the original submission
// had to be reconstructed from a reservation after an insert failure.
func (mj *Midjourney) reconcileDeliveryTx(tx *gorm.DB) (int, []*Midjourney, error) {
	if !mj.sharesDelivery() {
		return 0, nil, nil
	}
	if err := lockMidjourneyJobTx(tx, mj.UserId, mj.ChannelId, mj.MjId); err != nil {
		return 0, nil, err
	}
	rows, err := mj.deliveryRowsTx(tx)
	if err != nil {
		return 0, nil, err
	}
	return mj.reconcileRowsTx(tx, rows)
}

func (mj *Midjourney) reconcileRowsTx(tx *gorm.DB, rows []*Midjourney) (int, []*Midjourney, error) {
	if len(rows) > 0 && mj.ChannelKey == "" {
		mj.ChannelKey = rows[0].ChannelKey
	}
	rows, err := mj.rebindOrphansTx(tx, rows, true)
	if err != nil || len(rows) == 0 {
		return 0, nil, err
	}
	owner := rows[0]
	if owner.terminal() {
		mj.copyDelivery(owner)
	}
	if !mj.terminal() {
		return owner.deliveryOwner(), nil, nil
	}
	changed, err := mj.finishRowsTx(tx, rows)
	return owner.deliveryOwner(), changed, err
}

// A replay supplies the missing account and job identity after an insert
// failed. Reattach only the exact reservations, each with its own payer.
// Do not infer a successful delivery from a settled debit.
func (mj *Midjourney) rebindOrphansTx(tx *gorm.DB, rows []*Midjourney, beforeDecision bool) ([]*Midjourney, error) {
	// Older tasks without a user or action cannot own a reservation.
	if mj.UserId <= 0 || mj.Action == "" {
		return rows, nil
	}
	var orphans []BillingOperation
	scope := mj.deliveryScope()
	err := tx.Where("user_id = ? AND reference_id = 0 AND kind = ? AND task_delivery_required = ?", mj.UserId, "request", true).
		Where("operation_key LIKE ? AND billing_context LIKE ? AND state IN ?", "mj:%", "%"+scope+"%", []string{BillingSettled, BillingSettlePending, BillingDead}).
		Order("operation_key").Find(&orphans).Error
	if err != nil {
		return nil, err
	}
	for i := range orphans {
		op := &orphans[i]
		var saved midjourneyOrphan
		if err := common.UnmarshalJsonStr(op.BillingContext, &saved); err != nil {
			return nil, err
		}
		if saved.JobID != mj.MjId || saved.Action != mj.Action || saved.ChannelID != mj.ChannelId || saved.DeliveryScope != scope {
			continue
		}
		if err := lockTaskBillingDecisionTx(tx, op.OperationKey); err != nil {
			return nil, err
		}
		restored := saved.task(op)
		restored.ChannelKey, restored.DeliveryScope = mj.ChannelKey, mj.DeliveryScope
		if len(rows) > 0 {
			restored.DeliveryOwnerID, restored.TrafficExcluded = rows[0].deliveryOwner(), true
		}
		if saved.Failed && beforeDecision {
			mj.LocalTimeout = false
			mj.copyDelivery(&Midjourney{Status: TaskStatusFailure, FinishTime: saved.FinishTime})
		}
		if err := restored.bindOperationTx(tx, op); err != nil {
			return nil, err
		}
		rows = append(rows, restored)
	}
	return rows, nil
}

func (restored *Midjourney) bindOperationTx(tx *gorm.DB, op *BillingOperation) error {
	row := midjourneyToTask(restored)
	row.CreatedAt = op.CreatedAt
	if err := tx.Create(&row).Error; err != nil {
		return err
	}
	restored.Id = int(row.ID)
	write := tx.Model(op).Where("reference_id = 0 AND state = ?", op.State).
		Updates(map[string]any{"reference_id": row.ID, "kind": "mj_charge"})
	if write.Error != nil {
		return write.Error
	}
	if write.RowsAffected != 1 {
		return ErrBillingOperationConflict
	}
	return nil
}

// A sibling may have finished before the failed insert was recorded. Scan
// past jobs with no matching account; never guess a key to resume polling.
func RecoverMidjourneySubmissions(ctx context.Context, limit int) ([]*Midjourney, error) {
	db := DB.WithContext(ctx)
	var completed []*Midjourney
	var cursor string
	for limit > 0 {
		var page []BillingOperation
		err := db.Where("reference_id = 0 AND kind = ? AND task_delivery_required = ? AND state IN ?", "request", true, []string{BillingSettled, BillingSettlePending, BillingDead}).
			Where("operation_key LIKE ? AND operation_key > ? AND (billing_context LIKE ? OR billing_context LIKE ?)", "mj:%", cursor, `%"failed":true%`, `%"delivery_scope":%`).Order("operation_key").Limit(limit).Find(&page).Error
		if err != nil || len(page) == 0 {
			return completed, err
		}
		for i := range page {
			op := &page[i]
			cursor = op.OperationKey
			var saved midjourneyOrphan
			if err := common.UnmarshalJsonStr(op.BillingContext, &saved); err != nil {
				return completed, err
			}
			job := saved.task(op)
			var changed []*Midjourney
			var owner int
			err := db.Transaction(func(tx *gorm.DB) error {
				if saved.JobID == "" {
					if !saved.Failed {
						return nil
					}
					// A missing provider ID cannot be shared. Bind by reservation only.
					task, ops, err := LockTaskBillingReviewTx(tx, TaskBillingTarget{OperationKey: op.OperationKey})
					if err != nil || task != nil {
						return err
					}
					for j := range ops {
						current := &ops[j]
						if current.OperationKey != op.OperationKey || current.ReferenceId != 0 || current.State != op.State {
							continue
						}
						job.Status, job.Progress, job.FinishTime = TaskStatusFailure, "100%", saved.FinishTime
						job.BillingPending = job.Quota > 0 || job.BillingTokenQuota > 0
						if err := job.bindOperationTx(tx, current); err != nil {
							return err
						}
						owner, changed = job.Id, []*Midjourney{job}
					}
					return nil
				}
				if saved.DeliveryScope == "" {
					return nil
				}
				if err := lockMidjourneyJobTx(tx, job.UserId, job.ChannelId, job.MjId); err != nil {
					return err
				}
				rows, err := job.deliveryRowsTx(tx)
				if err != nil || len(rows) == 0 && !saved.Failed {
					return err
				}
				owner, changed, err = job.reconcileRowsTx(tx, rows)
				return err
			})
			if err != nil {
				return completed, err
			}
			if owner != 0 {
				limit--
			}
			completed = append(completed, changed...)
		}
	}
	return completed, nil
}

func (mj *Midjourney) finishRowsTx(tx *gorm.DB, rows []*Midjourney) ([]*Midjourney, error) {
	// Expiry of a free replay must not refund a sibling under review.
	// Explicit provider failures still finish delivery while the debit waits.
	if mj.LocalTimeout {
		var pending []int
		for _, peer := range rows {
			if peer.BillingChargePending {
				pending = append(pending, peer.Id)
			}
		}
		if len(pending) > 0 {
			var held int64
			if err := tx.Model(&BillingOperation{}).Where("reference_id IN ? AND kind = ? AND state = ?", pending, "mj_charge", BillingDead).Count(&held).Error; err != nil {
				return nil, err
			}
			if held > 0 {
				return nil, ErrBillingOperationConflict
			}
		}
	}
	var completed []*Midjourney
	for _, peer := range rows {
		if peer.Id == mj.Id || peer.terminal() {
			continue
		}
		from := peer.Status
		peer.copyDelivery(mj)
		won, err := peer.writeProgressTx(tx, from)
		if err != nil {
			return nil, err
		}
		if won {
			completed = append(completed, peer)
		}
	}
	return completed, nil
}

// FinishMidjourneyPeersTx propagates the winning result before commit. The
// caller already holds the job lock. Refund each peer from its own ledger.
func FinishMidjourneyPeersTx(tx *gorm.DB, task *Task) ([]*Midjourney, error) {
	return task.Midjourney().finishPeersTx(tx)
}

func FinishExpiredMidjourneyTx(tx *gorm.DB, task *Task) ([]*Midjourney, error) {
	mj := task.Midjourney()
	mj.LocalTimeout = true
	if err := mj.clearFailedDeliveryTx(tx, task); err != nil {
		return nil, err
	}
	return mj.finishPeersTx(tx)
}

func (mj *Midjourney) clearFailedDeliveryTx(tx *gorm.DB, task *Task) error {
	task.Data = midjourneyToTask(mj).Data
	return tx.Model(task).Update("data", task.Data).Error
}

func (mj *Midjourney) finishPeersTx(tx *gorm.DB) ([]*Midjourney, error) {
	rows, err := mj.deliveryRowsTx(tx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	rows, err = mj.rebindOrphansTx(tx, rows, false)
	if err != nil {
		return nil, err
	}
	return mj.finishRowsTx(tx, rows)
}

func (mj *Midjourney) UpdateWithStatus(fromStatus string) (bool, error) {
	won, _, err := mj.UpdateDelivery(fromStatus)
	return won, err
}

// UpdateDelivery applies a poll or timeout only if the caller still owns
// the observed status. Return the other newly terminal rows for post-commit work.
func (mj *Midjourney) UpdateDelivery(fromStatus string) (bool, []*Midjourney, error) {
	if fromStatus == TaskStatusSuccess || fromStatus == TaskStatusFailure || mj.Status == TaskStatusSuccess && !mj.HasDelivery() {
		return false, nil, nil
	}
	var completed []*Midjourney
	var won bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockMidjourneyJobTx(tx, mj.UserId, mj.ChannelId, mj.MjId); err != nil {
			return err
		}
		var rows []*Midjourney
		var err error
		if mj.terminal() && mj.sharesDelivery() {
			rows, err = mj.deliveryRowsTx(tx)
			if err != nil {
				return err
			}
			for _, row := range rows {
				if row.Id == mj.Id && (row.terminal() || mj.LocalTimeout && row.Status != fromStatus) {
					return nil
				}
			}
			// A stored failure from an earlier failed insert precedes this
			// response. Resolve it under the job lock before the winning CAS.
			rows, err = mj.rebindOrphansTx(tx, rows, true)
			if err != nil {
				return err
			}
		}
		won, err = mj.writeProgressTx(tx, fromStatus)
		if err != nil || !won || !mj.terminal() {
			return err
		}
		completed, err = mj.finishRowsTx(tx, rows)
		return err
	})
	return won, completed, err
}

// Never write an in-flight poll's copy of the payer or quota over settlement.
func (mj *Midjourney) writeProgressTx(tx *gorm.DB, fromStatus string) (bool, error) {
	row := midjourneyToTask(mj)
	updates := map[string]any{
		"submit_time": row.SubmitTime, "start_time": row.StartTime, "finish_time": row.FinishTime,
		"status": row.Status, "progress": row.Progress, "fail_reason": row.FailReason, "data": row.Data,
	}
	if mj.terminal() {
		mj.BillingPending = mj.Status == TaskStatusFailure && (mj.Quota > 0 || mj.BillingTokenQuota > 0)
		if !mj.BillingPending && mj.Status == TaskStatusSuccess && AdtyFinalizeSiteInviteFundingTx != nil && mj.BillingSiteId > 0 && mj.BillingOperationKey != "" {
			pendingInvite, err := hasPendingMidjourneySiteInviteFundingTx(tx, mj.UserId, mj.BillingOperationKey)
			if err != nil {
				return false, err
			}
			mj.BillingPending = pendingInvite
		}
		updates["billing_pending"] = mj.BillingPending
	}
	query := TaskWithoutBillingResolution(tx.Model(&Task{})).Where("id = ? AND platform = ? AND status NOT IN ?", row.ID, constant.TaskPlatformMidjourney, []string{TaskStatusSuccess, TaskStatusFailure})
	// A concurrent progress-only write cannot invalidate a provider terminal.
	if !mj.terminal() || mj.LocalTimeout {
		query = query.Where("status = ?", fromStatus)
	}
	res := query.Updates(updates)
	return res.RowsAffected == 1, res.Error
}

func hasPendingMidjourneySiteInviteFundingTx(tx *gorm.DB, userID int, opKey string) (bool, error) {
	if tx == nil || userID <= 0 || opKey == "" {
		return false, nil
	}
	hasTable, err := AdtyTableExists(tx, &BillingOperation{})
	if err != nil || !hasTable {
		return false, err
	}
	var op BillingOperation
	if err := tx.Select("site_invite_funding").
		Where("operation_key = ? AND user_id = ?", opKey, userID).
		Limit(1).Find(&op).Error; err != nil {
		return false, err
	}
	snap := op.SiteInviteFunding.Data
	return snap != nil && snap.Reason == "" && !snap.Posted &&
		(snap.EarningsUSD.IsPositive() || snap.MarginUSD.IsPositive()), nil
}
