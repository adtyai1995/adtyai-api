package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

// Midjourney is a projection of a Midjourney task stored in the unified tasks
// table with platform='midjourney'.
type Midjourney struct {
	Id          int    `json:"id"`
	Code        int    `json:"code"`
	UserId      int    `json:"user_id"`
	Action      string `json:"action"`
	MjId        string `json:"mj_id"`
	Prompt      string `json:"prompt"`
	PromptEn    string `json:"prompt_en"`
	Description string `json:"description"`
	State       string `json:"state"`
	SubmitTime  int64  `json:"submit_time"`
	StartTime   int64  `json:"start_time"`
	FinishTime  int64  `json:"finish_time"`
	ImageUrl    string `json:"image_url"`
	VideoUrl    string `json:"video_url"`
	VideoUrls   string `json:"video_urls"`
	Status      string `json:"status"`
	Progress    string `json:"progress"`
	FailReason  string `json:"fail_reason"`
	ChannelId   int    `json:"channel_id"`
	Quota       int    `json:"quota"`
	Buttons     string `json:"buttons"`
	Properties  string `json:"properties"`

	ChannelKey             string  `json:"-"`
	TokenId                int     `json:"-"`
	BillingChannelId       int     `json:"-"`
	BillingSiteId          int     `json:"-"`
	BillingSiteOwnerUserId int     `json:"-"`
	BillingSiteMarkup      float64 `json:"-"`
	BillingSiteCostFactor  float64 `json:"-"`
	BillingPriceSnapshot   string  `json:"-"`
	BillingChargePending   bool    `json:"-"`
	BillingPending         bool    `json:"-"`
	BillingOperationKey    string  `json:"-"`
	BillingPayerKind       string  `json:"-"`
	BillingPayerTeamId     int64   `json:"-"`
	BillingTokenQuota      int     `json:"-"`
}

type midjourneyTaskData struct {
	Code        int    `json:"code,omitempty"`
	Prompt      string `json:"prompt,omitempty"`
	PromptEn    string `json:"prompt_en,omitempty"`
	Description string `json:"description,omitempty"`
	State       string `json:"state,omitempty"`
	ImageUrl    string `json:"image_url,omitempty"`
	VideoUrl    string `json:"video_url,omitempty"`
	VideoUrls   string `json:"video_urls,omitempty"`
	Buttons     string `json:"buttons,omitempty"`
	Properties  string `json:"properties,omitempty"`
}

func midjourneyToTask(mj *Midjourney) Task {
	t := Task{
		ID:                    int64(mj.Id),
		TaskID:                mj.MjId,
		Platform:              constant.TaskPlatformMidjourney,
		UserId:                mj.UserId,
		Action:                mj.Action,
		SubmitTime:            mj.SubmitTime,
		StartTime:             mj.StartTime,
		FinishTime:            mj.FinishTime,
		Status:                TaskStatus(mj.Status),
		Progress:              mj.Progress,
		FailReason:            mj.FailReason,
		ChannelId:             mj.ChannelId,
		Quota:                 mj.Quota,
		BillingPending:        mj.BillingPending,
		BillingInitialPending: mj.BillingChargePending,
		PrivateData: TaskPrivateData{
			Key:                 mj.ChannelKey,
			TokenId:             mj.TokenId,
			BillingOperationKey: mj.BillingOperationKey,
			MidjourneyBilling: &MidjourneyBillingPrivateData{
				TokenId:                mj.TokenId,
				BillingChannelId:       mj.BillingChannelId,
				BillingSiteId:          mj.BillingSiteId,
				BillingSiteOwnerUserId: mj.BillingSiteOwnerUserId,
				BillingSiteMarkup:      mj.BillingSiteMarkup,
				BillingSiteCostFactor:  mj.BillingSiteCostFactor,
				BillingPriceSnapshot:   mj.BillingPriceSnapshot,
				BillingOperationKey:    mj.BillingOperationKey,
				BillingPayerKind:       mj.BillingPayerKind,
				BillingPayerTeamId:     mj.BillingPayerTeamId,
				BillingTokenQuota:      mj.BillingTokenQuota,
			},
		},
	}
	t.SetData(midjourneyTaskData{
		Code:        mj.Code,
		Prompt:      mj.Prompt,
		PromptEn:    mj.PromptEn,
		Description: mj.Description,
		State:       mj.State,
		ImageUrl:    mj.ImageUrl,
		VideoUrl:    mj.VideoUrl,
		VideoUrls:   mj.VideoUrls,
		Buttons:     mj.Buttons,
		Properties:  mj.Properties,
	})
	return t
}

func taskToMidjourney(t Task) *Midjourney {
	var data midjourneyTaskData
	if len(t.Data) > 0 {
		_ = common.Unmarshal(t.Data, &data)
	}
	mj := &Midjourney{
		Id:                   int(t.ID),
		Code:                 data.Code,
		UserId:               t.UserId,
		Action:               t.Action,
		MjId:                 t.TaskID,
		Prompt:               data.Prompt,
		PromptEn:             data.PromptEn,
		Description:          data.Description,
		State:                data.State,
		SubmitTime:           t.SubmitTime,
		StartTime:            t.StartTime,
		FinishTime:           t.FinishTime,
		ImageUrl:             data.ImageUrl,
		VideoUrl:             data.VideoUrl,
		VideoUrls:            data.VideoUrls,
		Status:               string(t.Status),
		Progress:             t.Progress,
		FailReason:           t.FailReason,
		ChannelId:            t.ChannelId,
		Quota:                t.Quota,
		Buttons:              data.Buttons,
		Properties:           data.Properties,
		BillingPending:       t.BillingPending,
		BillingChargePending: t.BillingInitialPending,
		ChannelKey:           t.PrivateData.Key,
		TokenId:              t.PrivateData.TokenId,
		BillingOperationKey:  t.PrivateData.BillingOperationKey,
	}
	if b := t.PrivateData.MidjourneyBilling; b != nil {
		mj.TokenId = b.TokenId
		mj.BillingChannelId = b.BillingChannelId
		mj.BillingSiteId = b.BillingSiteId
		mj.BillingSiteOwnerUserId = b.BillingSiteOwnerUserId
		mj.BillingSiteMarkup = b.BillingSiteMarkup
		mj.BillingSiteCostFactor = b.BillingSiteCostFactor
		mj.BillingPriceSnapshot = b.BillingPriceSnapshot
		mj.BillingOperationKey = b.BillingOperationKey
		mj.BillingPayerKind = b.BillingPayerKind
		mj.BillingPayerTeamId = b.BillingPayerTeamId
		mj.BillingTokenQuota = b.BillingTokenQuota
	}
	return mj
}

func tasksToMidjourneys(rows []Task) []*Midjourney {
	out := make([]*Midjourney, 0, len(rows))
	for _, r := range rows {
		out = append(out, taskToMidjourney(r))
	}
	return out
}

// TaskQueryParams 用于包含所有搜索条件的结构体，可以根据需求添加更多字段
type TaskQueryParams struct {
	ChannelID      string
	MjID           string
	StartTimestamp string
	EndTimestamp   string
}

func GetAllUserTask(userId int, startIdx int, num int, queryParams TaskQueryParams) []*Midjourney {
	var rows []Task
	if err := buildMidjourneyQuery(DB, userId, queryParams).Order("id desc").Limit(num).Offset(startIdx).Find(&rows).Error; err != nil {
		common.SysError(common.LogText("failed to query user midjourney tasks: %v", err))
		return nil
	}
	return tasksToMidjourneys(rows)
}

func GetAllTasks(startIdx int, num int, queryParams TaskQueryParams) []*Midjourney {
	var rows []Task
	if err := buildMidjourneyQuery(DB, 0, queryParams).Order("id desc").Limit(num).Offset(startIdx).Find(&rows).Error; err != nil {
		common.SysError(common.LogText("failed to query midjourney tasks: %v", err))
		return nil
	}
	return tasksToMidjourneys(rows)
}

func GetAllUnFinishTasks() []*Midjourney {
	var rows []Task
	err := DB.Where("platform = ? AND progress != ? AND status NOT IN ? AND billing_initial_pending = ?",
		constant.TaskPlatformMidjourney, "100%", []string{"SUCCESS", "FAILURE"}, false).
		Order("id ASC").Limit(1000).Find(&rows).Error
	if err != nil {
		return nil
	}
	return tasksToMidjourneys(rows)
}

// NextUnfinishedMidjourneyPollPage uses its own persistent cursor and bounded
// sweep, so blocked older tasks and new arrivals cannot starve a later task.
func NextUnfinishedMidjourneyPollPage(ctx context.Context, limit int) ([]*Midjourney, error) {
	rows, err := nextUnfinishedTaskPollPage(ctx, limit, AdtyStoreOptionPrefix+"midjourney_poll.cursor", func(tx *gorm.DB) *gorm.DB {
		return taskWithoutBillingReviewScope(tx.Model(&Task{})).
			Where("platform = ? AND progress != ? AND status NOT IN ? AND billing_initial_pending = ?",
				constant.TaskPlatformMidjourney, "100%", []string{"SUCCESS", "FAILURE"}, false)
	})
	if err != nil {
		return nil, err
	}
	result := make([]*Midjourney, 0, len(rows))
	for _, row := range rows {
		result = append(result, taskToMidjourney(*row))
	}
	return result, nil
}

// HasUnfinishedMidjourneyTasks reports whether at least one Midjourney task is
// still in progress. It is a cheap existence check (LIMIT 1) used to decide
// whether the midjourney_poll system task needs to run; when no task is pending
// the scheduler skips creating a row entirely.
func HasUnfinishedMidjourneyTasks() bool {
	var id int64
	err := DB.Model(&Task{}).
		Where("platform = ? AND progress != ? AND status NOT IN ?",
			constant.TaskPlatformMidjourney, "100%", []string{"SUCCESS", "FAILURE"}).
		Limit(1).
		Pluck("id", &id).Error
	return err == nil && id != 0
}

func GetByOnlyMJId(mjId string) *Midjourney {
	var row Task
	if err := DB.Where("platform = ? AND task_id = ?", constant.TaskPlatformMidjourney, mjId).First(&row).Error; err != nil {
		return nil
	}
	return taskToMidjourney(row)
}

// GetMidjourneyByRowAndMJId returns the exact task a signed image link was
// issued for. Upstream ids are not unique, so the row id picks the task and the
// upstream id only has to agree with it.
func GetMidjourneyByRowAndMJId(rowID int, mjId string) *Midjourney {
	if rowID <= 0 {
		return nil
	}
	var row Task
	if err := DB.Where("id = ? AND platform = ? AND task_id = ?", rowID, constant.TaskPlatformMidjourney, mjId).First(&row).Error; err != nil {
		return nil
	}
	return taskToMidjourney(row)
}

// GetUniqueByOnlyMJId serves links issued before they carried a task row id. It
// returns nothing when more than one task shares the upstream id, because the
// link cannot say which one it was meant for.
func GetUniqueByOnlyMJId(mjId string) *Midjourney {
	var rows []Task
	if err := DB.Where("platform = ? AND task_id = ?", constant.TaskPlatformMidjourney, mjId).Order("id ASC").Limit(2).Find(&rows).Error; err != nil {
		return nil
	}
	if len(rows) != 1 {
		return nil
	}
	return taskToMidjourney(rows[0])
}

func GetByMJId(userId int, mjId string) (*Midjourney, error) {
	var rows []Task
	if err := DB.Where("platform = ? AND user_id = ? AND task_id = ?", constant.TaskPlatformMidjourney, userId, mjId).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return taskToMidjourney(rows[0]), nil
}

func GetByMJIds(userId int, mjIds []string) ([]*Midjourney, error) {
	var rows []Task
	if err := DB.Where("platform = ? AND user_id = ? AND task_id in (?)", constant.TaskPlatformMidjourney, userId, mjIds).Find(&rows).Error; err != nil {
		return nil, err
	}
	return tasksToMidjourneys(rows), nil
}

func (midjourney *Midjourney) Insert() error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if midjourney.BillingOperationKey != "" {
			if _, _, err := LockTaskBillingReviewTx(tx, TaskBillingTarget{OperationKey: midjourney.BillingOperationKey}); err != nil {
				return err
			}
		}
		if midjourney.BillingSiteId > 0 {
			owner, err := CurrentAdtySiteFinancialOwnerTx(tx, midjourney.BillingSiteId)
			if err != nil {
				return err
			}
			midjourney.BillingSiteOwnerUserId = owner
		}
		row := midjourneyToTask(midjourney)
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		midjourney.Id = int(row.ID)
		// R9-05: Atomically bind the pre-reserved BillingOperation to this
		// persisted Midjourney row in the same transaction (mirroring Task.InsertWithContext)
		// so a crash or DB hiccup before SettleMidjourneyTaskBilling cannot
		// leave reference_id=0 eligible for lease-expiry auto-refund or starve recovery.
		if midjourney.BillingChargePending && midjourney.BillingOperationKey != "" {
			hasOpTable, err := AdtyTableExists(tx, &BillingOperation{})
			if err != nil {
				return err
			}
			if hasOpTable {
				var existing []BillingOperation
				if err := lockForUpdate(tx).Where("operation_key = ?", midjourney.BillingOperationKey).Limit(1).Find(&existing).Error; err != nil {
					return err
				}
				if len(existing) > 0 {
					cur := existing[0]
					if cur.UserId != midjourney.UserId || cur.State != BillingReserved {
						return ErrBillingOperationConflict
					}
					updates := map[string]any{
						"kind":         "mj_charge",
						"reference_id": int64(midjourney.Id),
						"actual_quota": midjourney.Quota,
						"state":        BillingSettlePending,
					}
					if cur.EarningRootKey == "" {
						updates["earning_root_key"] = midjourney.BillingOperationKey
					}
					res := tx.Model(&BillingOperation{}).
						Where("operation_key = ? AND state = ?", midjourney.BillingOperationKey, BillingReserved).
						Updates(updates)
					if res.Error != nil {
						return res.Error
					}
					if res.RowsAffected != 1 {
						return ErrBillingOperationConflict
					}
				}
			}
		}
		return nil
	})
}

func (midjourney *Midjourney) Update() error {
	row := midjourneyToTask(midjourney)
	return TaskWithoutBillingResolution(DB.Model(&row)).Select("*").Updates(&row).Error
}

func (midjourney *Midjourney) GetBillingChannelId() int {
	if midjourney.BillingChannelId > 0 {
		return midjourney.BillingChannelId
	}
	return midjourney.ChannelId
}

// UpdateWithStatus performs a conditional UPDATE guarded by fromStatus (CAS).
// Terminal statuses (SUCCESS, FAILURE) are immutable and can never be overwritten.
// Returns (true, nil) if this caller won the update, (false, nil) if
// another process already moved the task out of fromStatus or it is terminal.
func (midjourney *Midjourney) UpdateWithStatus(fromStatus string) (bool, error) {
	if fromStatus == "SUCCESS" || fromStatus == "FAILURE" {
		return false, nil
	}
	if midjourney.Status != fromStatus && (midjourney.Status == "FAILURE" || midjourney.Progress == "100%") && (midjourney.Quota > 0 || midjourney.BillingTokenQuota > 0) {
		midjourney.BillingPending = true
	}
	row := midjourneyToTask(midjourney)
	result := TaskWithoutBillingResolution(DB.Model(&Task{})).
		Where("id = ? AND platform = ? AND status = ? AND status NOT IN ?",
			row.ID, constant.TaskPlatformMidjourney, fromStatus, []string{"SUCCESS", "FAILURE"}).
		Updates(map[string]any{
			"task_id":                 row.TaskID,
			"user_id":                 row.UserId,
			"action":                  row.Action,
			"submit_time":             row.SubmitTime,
			"start_time":              row.StartTime,
			"finish_time":             row.FinishTime,
			"status":                  row.Status,
			"progress":                row.Progress,
			"fail_reason":             row.FailReason,
			"channel_id":              row.ChannelId,
			"quota":                   row.Quota,
			"data":                    row.Data,
			"private_data":            row.PrivateData,
			"billing_pending":         row.BillingPending,
			"billing_initial_pending": row.BillingInitialPending,
		})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// UpdateMidjourneyBillingConflict stamps a billing conflict on a Midjourney task
// row inside tasks and clears billing_pending so recovery never starves healthy tasks.
func UpdateMidjourneyBillingConflict(id int, failReason string) error {
	return TaskWithoutBillingResolution(DB.Model(&Task{})).
		Where("id = ? AND platform = ?", id, constant.TaskPlatformMidjourney).
		Updates(map[string]any{"billing_pending": false, "fail_reason": failReason}).Error
}

// RepairMidjourneyBillingState updates the settled quota/token billing fields
// on a Midjourney task row inside tasks and clears pending billing flags.
func RepairMidjourneyBillingState(id int, quota, tokenId, billingTokenQuota int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var row Task
		if err := lockForUpdate(tx).Where("id = ? AND platform = ?", id, constant.TaskPlatformMidjourney).First(&row).Error; err != nil {
			return err
		}
		if row.BillingResolution.Data != nil {
			return nil
		}
		if row.PrivateData.MidjourneyBilling == nil {
			row.PrivateData.MidjourneyBilling = &MidjourneyBillingPrivateData{}
		}
		row.PrivateData.TokenId = tokenId
		row.PrivateData.MidjourneyBilling.TokenId = tokenId
		row.PrivateData.MidjourneyBilling.BillingTokenQuota = billingTokenQuota
		return tx.Model(&row).Updates(map[string]any{
			"quota":                   quota,
			"private_data":            row.PrivateData,
			"billing_initial_pending": false,
			"billing_pending":         false,
		}).Error
	})
}

// ClearMidjourneyBillingPending clears billing_pending on a Midjourney task row.
func ClearMidjourneyBillingPending(ctx context.Context, id int64) error {
	return TaskWithoutBillingResolution(DB.WithContext(ctx).Model(&Task{})).
		Where("id = ? AND platform = ?", id, constant.TaskPlatformMidjourney).
		Update("billing_pending", false).Error
}

// ListPendingRecoveryMidjourneyTasks returns Midjourney rows in tasks requiring billing recovery.
func ListPendingRecoveryMidjourneyTasks(ctx context.Context, limit int) ([]Midjourney, error) {
	var rows []Task
	if err := DB.WithContext(ctx).
		Where("platform = ?", constant.TaskPlatformMidjourney).
		Where("(billing_pending = ? OR billing_initial_pending = ?)", true, true).
		Where("(fail_reason IS NULL OR fail_reason NOT LIKE ?)", "billing_conflict:%").
		Where("NOT EXISTS (SELECT 1 FROM billing_operations bo WHERE bo.state IN (?, ?, ?) AND bo.kind IN (?, ?) AND bo.reference_id = tasks.id)",
			BillingDead, BillingSettlePending, BillingRefundPending, "mj_charge", "mj_refund").
		Order("id").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]Midjourney, 0, len(rows))
	for _, r := range rows {
		out = append(out, *taskToMidjourney(r))
	}
	return out, nil
}

// CountAllTasks returns total midjourney tasks for admin query
func CountAllTasks(queryParams TaskQueryParams) int64 {
	var total int64
	if err := buildMidjourneyQuery(DB, 0, queryParams).Count(&total).Error; err != nil {
		common.SysError(common.LogText("failed to count midjourney tasks: %v", err))
		return 0
	}
	return total
}

// CountAllUserTask returns total midjourney tasks for user
func CountAllUserTask(userId int, queryParams TaskQueryParams) int64 {
	var total int64
	if err := buildMidjourneyQuery(DB, userId, queryParams).Count(&total).Error; err != nil {
		common.SysError(common.LogText("failed to count user midjourney tasks: %v", err))
		return 0
	}
	return total
}
