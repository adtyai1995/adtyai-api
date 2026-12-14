package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

// Midjourney is a projection of a Midjourney task stored in the unified tasks
// table with platform='mj'.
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

	LocalTimeout           bool    `json:"-"` // Set only by the local expiry sweep, never by a provider reason.
	TrafficExcluded        bool    `json:"-"`
	DeliveryOwnerID        int     `json:"-"`
	DeliveryScope          string  `json:"-"`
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

// MidjourneySubmission keeps the original outcome across polling and both
// timeout sweeps. A second billing row can belong to the same upstream job.
type MidjourneySubmission struct {
	Code            int    `json:"code,omitempty"`
	TrafficExcluded bool   `json:"traffic_excluded,omitempty"`
	DeliveryOwnerID int    `json:"delivery_owner_id,omitempty"`
	DeliveryScope   string `json:"delivery_scope,omitempty"`
}

type midjourneyTaskData struct {
	MidjourneySubmission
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

func (mj *Midjourney) clearArtifacts() {
	mj.ImageUrl, mj.VideoUrl, mj.VideoUrls, mj.Buttons = "", "", "", ""
	if mj.Action == constant.MjActionDescribe || mj.Action == constant.MjActionShorten {
		mj.PromptEn, mj.Properties = "", ""
	}
}

func midjourneyToTask(mj *Midjourney) Task {
	if mj.Status == TaskStatusFailure {
		mj.clearArtifacts()
	}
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
		MidjourneySubmission: MidjourneySubmission{Code: mj.Code, TrafficExcluded: mj.TrafficExcluded, DeliveryOwnerID: mj.DeliveryOwnerID, DeliveryScope: mj.DeliveryScope},
		Prompt:               mj.Prompt,
		PromptEn:             mj.PromptEn,
		Description:          mj.Description,
		State:                mj.State,
		ImageUrl:             mj.ImageUrl,
		VideoUrl:             mj.VideoUrl,
		VideoUrls:            mj.VideoUrls,
		Buttons:              mj.Buttons,
		Properties:           mj.Properties,
	})
	return t
}

func (t *Task) Midjourney() *Midjourney {
	var data midjourneyTaskData
	if len(t.Data) > 0 {
		_ = common.Unmarshal(t.Data, &data)
	}
	mj := &Midjourney{
		Id:                   int(t.ID),
		Code:                 data.Code,
		TrafficExcluded:      data.TrafficExcluded,
		DeliveryOwnerID:      data.DeliveryOwnerID,
		DeliveryScope:        data.DeliveryScope,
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
	if mj.Status == TaskStatusFailure {
		mj.clearArtifacts()
	}
	return mj
}

func tasksToMidjourneys(rows []Task) []*Midjourney {
	out := make([]*Midjourney, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Midjourney())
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

// An unresolved initial debit (including a dead letter) holds money, not
// delivery. The original upstream account must still be polled for its result.
func unfinishedMidjourneyTasks(tx *gorm.DB) *gorm.DB {
	return TaskWithoutBillingResolution(tx.Model(&Task{})).
		Where("platform = ? AND progress <> ? AND status NOT IN ?",
			constant.TaskPlatformMidjourney, "100%", []string{TaskStatusSuccess, TaskStatusFailure})
}

func GetAllUnFinishTasks() []*Midjourney {
	var rows []Task
	err := unfinishedMidjourneyTasks(DB).
		Order("id ASC").Limit(1000).Find(&rows).Error
	if err != nil {
		return nil
	}
	return tasksToMidjourneys(rows)
}

// NextUnfinishedMidjourneyPollPage uses its own persistent cursor and bounded
// sweep, so blocked older tasks and new arrivals cannot starve a later task.
func NextUnfinishedMidjourneyPollPage(ctx context.Context, limit int) ([]*Midjourney, error) {
	rows, err := nextUnfinishedTaskPollPage(ctx, limit, AdtyStoreOptionPrefix+"midjourney_poll.cursor", unfinishedMidjourneyTasks)
	if err != nil {
		return nil, err
	}
	result := make([]*Midjourney, 0, len(rows))
	for _, row := range rows {
		result = append(result, row.Midjourney())
	}
	return result, nil
}

// HasUnfinishedMidjourneyTasks reports whether at least one Midjourney task is
// still in progress. It is a cheap existence check (LIMIT 1) used to decide
// whether the midjourney_poll system task needs to run; when no task is pending
// the scheduler skips creating a row entirely.
func HasUnfinishedMidjourneyTasks() bool {
	var id int64
	err := unfinishedMidjourneyTasks(DB).
		Limit(1).
		Pluck("id", &id).Error
	return err == nil && id != 0
}

func GetByOnlyMJId(mjId string) *Midjourney {
	var row Task
	if err := DB.Where("platform = ? AND task_id = ?", constant.TaskPlatformMidjourney, mjId).First(&row).Error; err != nil {
		return nil
	}
	return row.Midjourney()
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
	return row.Midjourney()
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
	return rows[0].Midjourney()
}

var ErrAmbiguousMidjourneyID = errors.New("ambiguous_midjourney_task_id")

func GetByMJId(userId int, mjId string) (*Midjourney, error) {
	rows, err := LookupMidjourneyJobs(userId, []string{mjId})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// A public MJ id carries neither the account nor the action. Collapse only
// linked charges. Never choose the first of two distinct jobs for a derivative.
func LookupMidjourneyJobs(userId int, ids []string) ([]*Midjourney, error) {
	rows, err := GetByMJIds(userId, ids)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]int)
	jobs := rows[:0]
	for _, row := range rows {
		if !row.sharesDelivery() {
			continue
		}
		if owner, ok := seen[row.MjId]; ok {
			if owner != row.deliveryOwner() {
				return nil, ErrAmbiguousMidjourneyID
			}
			continue
		}
		seen[row.MjId] = row.deliveryOwner()
		jobs = append(jobs, row)
	}
	return jobs, nil
}

// GetByMJIds returns individual accounting rows. Protocol callers should use
// LookupMidjourneyJobs to resolve the public identity across reservations.
func GetByMJIds(userId int, mjIds []string) ([]*Midjourney, error) {
	var rows []Task
	if err := DB.Where("platform = ? AND user_id = ? AND task_id in (?)", constant.TaskPlatformMidjourney, userId, mjIds).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return tasksToMidjourneys(rows), nil
}

// A request can be accepted even when inserting its task fails. Keep the
// delivery identity and whether the HTTP error already owned the sample on
// the unbound reservation, without storing a prompt or an account key.
type midjourneyOrphan struct {
	MidjourneySubmission
	Action     string `json:"action"`
	SubmitTime int64  `json:"submit_time"`
	ChannelID  int    `json:"channel_id"`
	JobID      string `json:"job_id,omitempty"`
	Failed     bool   `json:"failed,omitempty"`
	FinishTime int64  `json:"finish_time,omitempty"`
}

func (saved midjourneyOrphan) task(op *BillingOperation) *Midjourney {
	mj := &Midjourney{
		UserId: op.UserId, MjId: saved.JobID, ChannelId: saved.ChannelID, Action: saved.Action,
		SubmitTime: saved.SubmitTime, Code: saved.Code, Progress: "0%", DeliveryScope: saved.DeliveryScope,
		TrafficExcluded: saved.TrafficExcluded, BillingOperationKey: op.OperationKey,
		BillingChannelId: saved.ChannelID, BillingSiteId: op.SiteId, BillingSiteOwnerUserId: op.SiteOwnerUserId,
		BillingSiteMarkup: op.SiteMarkup, BillingSiteCostFactor: op.SiteCostFactor, BillingPriceSnapshot: op.PriceSnapshot,
		BillingPayerKind: op.PayerKind, BillingPayerTeamId: op.PayerTeamId, TokenId: op.TokenId,
		Quota: op.AppliedQuota, BillingTokenQuota: op.TokenAppliedQuota,
	}
	if op.State != BillingSettled && op.State != BillingRefunded {
		mj.BillingChargePending = true
		mj.Quota, mj.BillingTokenQuota = op.ReservedQuota, op.TokenReservedQuota
	}
	return mj
}

func (op *BillingOperation) UnboundMidjourney() (*Midjourney, error) {
	var saved midjourneyOrphan
	if err := common.UnmarshalJsonStr(op.BillingContext, &saved); err != nil {
		return nil, err
	}
	return saved.task(op), nil
}

func (mj *Midjourney) QueueUnboundSettlement(quota int) error {
	if quota <= 0 {
		return ErrBillingOperationConflict
	}
	saved := midjourneyOrphan{
		MidjourneySubmission: MidjourneySubmission{Code: mj.Code, TrafficExcluded: mj.TrafficExcluded},
		Action:               mj.Action, SubmitTime: mj.SubmitTime, ChannelID: mj.GetBillingChannelId(),
	}
	if mj.sharesDelivery() {
		saved.JobID, saved.DeliveryScope = mj.MjId, mj.deliveryScope()
	}
	if mj.Status == TaskStatusFailure {
		saved.Failed, saved.FinishTime = true, mj.FinishTime
	}
	data, err := common.Marshal(saved)
	if err != nil {
		return err
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockMidjourneyJobTx(tx, mj.UserId, saved.ChannelID, saved.JobID); err != nil {
			return err
		}
		task, _, err := LockTaskBillingReviewTx(tx, TaskBillingTarget{OperationKey: mj.BillingOperationKey})
		if err != nil {
			return err
		}
		if task != nil {
			return ErrBillingOperationConflict
		}
		write := tx.Model(&BillingOperation{}).Where("operation_key = ? AND state = ? AND reference_id = 0", mj.BillingOperationKey, BillingReserved).
			Updates(map[string]any{"actual_quota": quota, "state": BillingSettlePending, "billing_context": string(data)})
		if write.Error != nil {
			return write.Error
		}
		if write.RowsAffected != 1 {
			return ErrBillingOperationConflict
		}
		return nil
	})
}

// Polling can span pages. An actionless reply must still be unambiguous
// across all jobs on this upstream account, including earlier completions.
func MidjourneyPollIdentities(channel int, key string, ids []string) (map[string]map[string]int, error) {
	var rows []Task
	err := DB.Select("id", "user_id", "task_id", "action", "data", "private_data").Where("platform = ? AND channel_id = ? AND task_id IN ?", constant.TaskPlatformMidjourney, channel, ids).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	jobs := make(map[string]map[string]int)
	for _, row := range rows {
		mj := row.Midjourney()
		if !mj.sharesDelivery() || (mj.ChannelKey != "" && midjourneyAccount(mj.ChannelKey) != midjourneyAccount(key)) {
			continue
		}
		byAction := jobs[mj.MjId]
		if byAction == nil {
			byAction = make(map[string]int)
			jobs[mj.MjId] = byAction
		}
		action := strings.ToUpper(mj.Action)
		if owner, ok := byAction[action]; ok && owner != mj.deliveryOwner() {
			byAction[action] = 0
		} else {
			byAction[action] = mj.deliveryOwner()
		}
	}
	return jobs, nil
}

func (mj *Midjourney) MatchesPoll(identities map[string]map[string]int, action string) bool {
	byAction := identities[mj.MjId]
	if action == "" && len(byAction) != 1 {
		return false
	}
	if action != "" && mj.Action != "" && !strings.EqualFold(action, mj.Action) {
		return false
	}
	return byAction[strings.ToUpper(mj.Action)] == mj.deliveryOwner()
}

func AcceptedMidjourneyCode(code int) bool {
	return code == 1 || code == 21 || code == 22
}

func (midjourney *Midjourney) Insert() error {
	return DB.Transaction(midjourney.insertTx)
}

func (midjourney *Midjourney) insertTx(tx *gorm.DB) error {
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
			"billing_pending":         row.Status == TaskStatusFailure && (quota > 0 || billingTokenQuota > 0),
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
		out = append(out, *r.Midjourney())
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
