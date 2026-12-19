package model

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

type TaskStatus string

func (t TaskStatus) ToVideoStatus() string {
	var status string
	switch t {
	case TaskStatusNotStart, TaskStatusQueued, TaskStatusSubmitted:
		status = dto.VideoStatusQueued
	case TaskStatusInProgress:
		status = dto.VideoStatusInProgress
	case TaskStatusSuccess:
		status = dto.VideoStatusCompleted
	case TaskStatusFailure:
		status = dto.VideoStatusFailed
	default:
		status = dto.VideoStatusUnknown // Default fallback
	}
	return status
}

const (
	TaskStatusNotStart   TaskStatus = "NOT_START"
	TaskStatusSubmitted             = "SUBMITTED"
	TaskStatusQueued                = "QUEUED"
	TaskStatusInProgress            = "IN_PROGRESS"
	TaskStatusFailure               = "FAILURE"
	TaskStatusSuccess               = "SUCCESS"
	TaskStatusUnknown               = "UNKNOWN"
)

// TaskRefundLegacyCutoff separates tasks created before timeout refunds were
// introduced. Those legacy tasks are failed without an automatic refund.
const TaskRefundLegacyCutoff int64 = 1771718400 // 2026-02-22 00:00:00 UTC

type Task struct {
	ID         int64                 `json:"id" gorm:"primaryKey"`
	CreatedAt  int64                 `json:"created_at" gorm:"index"`
	UpdatedAt  int64                 `json:"updated_at"`
	TaskID     string                `json:"task_id" gorm:"type:varchar(191);index"` // 第三方id，不一定有/ song id\ Task id
	Platform   constant.TaskPlatform `json:"platform" gorm:"type:varchar(30);index"` // 平台
	UserId     int                   `json:"user_id" gorm:"index"`
	Group      string                `json:"group" gorm:"type:varchar(50)"` // 修正计费用
	ChannelId  int                   `json:"channel_id" gorm:"index"`
	Quota      int                   `json:"quota" gorm:"type:bigint;default:0"`
	Action     string                `json:"action" gorm:"type:varchar(40);index"` // 任务类型, song, lyrics, description-mode
	Status     TaskStatus            `json:"status" gorm:"type:varchar(20);index"` // 任务状态
	FailReason string                `json:"fail_reason"`
	SubmitTime int64                 `json:"submit_time" gorm:"index"`
	StartTime  int64                 `json:"start_time"`
	FinishTime int64                 `json:"finish_time"`
	Progress   string                `json:"progress" gorm:"type:varchar(30)"`
	Properties Properties            `json:"properties" gorm:"type:json"`
	Username   string                `json:"username,omitempty" gorm:"-"`
	// 禁止返回给用户，内部可能包含key等隐私信息
	PrivateData           TaskPrivateData `json:"-" gorm:"column:private_data;type:json"`
	Data                  json.RawMessage `json:"data" gorm:"type:json"`
	BillingPending        bool            `json:"-" gorm:"not null"`
	BillingInitialPending bool            `json:"-" gorm:"not null"`
	// Read-only to normal task updates; only an atomic human settlement writes it.
	BillingResolution AdtyJSONObject[TaskBillingResolution] `json:"-" gorm:"->;type:json"`
	// PostgreSQL records the first terminal, financially confirmed transition.
	// An unrelated update to a completed task must not change its commission eligibility.
	ReferralFinalizedAt int64 `json:"-" gorm:"->;not null;default:0"`
	ReferralClockUS     int64 `json:"-" gorm:"->;column:referral_clock_us;not null;default:0"`
	// PerfSampledAt is the unix time this terminal task was counted in
	// performance metrics. Zero means not sampled. The field can be stored on
	// create, but GORM will not update it, so a later Select("*") update
	// cannot clear the marker. The sampler writes the column itself, and only
	// after the sample commits. It does not create the column.
	PerfSampledAt int64 `json:"-" gorm:"->;<-:create;column:perf_sampled_at;not null;default:0"`
}

func (t *Task) SetData(data any) {
	b, _ := common.Marshal(data)
	t.Data = json.RawMessage(b)
}

type Properties struct {
	Input             string `json:"input"`
	UpstreamModelName string `json:"upstream_model_name,omitempty"`
	OriginModelName   string `json:"origin_model_name,omitempty"`
}

func (m *Properties) Scan(val any) error {
	bytesValue := jsonScanBytes(val)
	if len(bytesValue) == 0 {
		*m = Properties{}
		return nil
	}
	return common.Unmarshal(bytesValue, m)
}

func (m Properties) Value() (driver.Value, error) {
	if m == (Properties{}) {
		return nil, nil
	}
	// 必须返回 string 而非 []byte:PG simple protocol 下 []byte 按 bytea 编码,
	// 写 json 列会触发 SQLSTATE 22P02。
	b, err := common.Marshal(m)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

type TaskPrivateData struct {
	Key string `json:"key,omitempty"`
	// A structured rejection can outlive the HTTP request until review or expiry.
	SubmitTrafficExcluded bool `json:"submit_traffic_excluded,omitempty"`
	// UpstreamAddresses preserves the submission's private address boundary
	// when a channel is edited or removed before task completion.
	UpstreamAddresses []string `json:"upstream_addresses,omitempty"`
	UpstreamTaskID    string   `json:"upstream_task_id,omitempty"` // 上游真实 task ID
	ResultURL         string   `json:"result_url,omitempty"`       // 任务成功后的结果 URL（视频地址等）
	// Execution records safe, immutable request provenance. It lives next to
	// other private task state so public task DTOs cannot expose it by accident.
	Execution *TaskExecutionSnapshot `json:"execution,omitempty"`
	// 计费上下文：用于异步退款/差额结算（轮询阶段读取）
	BillingSource       string              `json:"billing_source,omitempty"`  // "wallet"
	TokenId             int                 `json:"token_id,omitempty"`        // 令牌 ID，用于令牌额度退款
	NodeName            string              `json:"node_name,omitempty"`       // 发起任务的节点名，轮询结算阶段据此归属日志而非最后查询节点
	BillingContext      *TaskBillingContext `json:"billing_context,omitempty"` // 计费参数快照（用于轮询阶段重新计算）
	BillingOperationKey string              `json:"billing_operation_key,omitempty"`
	TokenConsumedQuota  *int                `json:"token_consumed_quota,omitempty"`
	// BillingReviewReason 标记「恢复链无法自动结算、已移交人工复核」的任务。
	// 没有 adaptor 就无法重算实际用量，退还是补扣只能由人判断；恢复链因此写上
	// 原因并把 billing_pending 关掉，而不是每 15 秒在同一处静默跳过（ISS-R4-0095）。
	BillingReviewReason string          `json:"billing_review_reason,omitempty"`
	CompletionBilling   *types.TaskInfo `json:"completion_billing,omitempty"`
	// ResponsesBackground records that the openai_responses create request
	// asked for background:true. Every task is durable and survives client
	// disconnect regardless; this only echoes the protocol-level request
	// attribute back on retrieval snapshots.
	ResponsesBackground bool `json:"responses_background,omitempty"`
	// PluginState is plugin-owned cross-round data. Unlike Task.Data it is
	// only replaced when a hook explicitly returns state.
	PluginState json.RawMessage `json:"plugin_state,omitempty"`
	// TrafficOutcomeExcluded keeps local plugin parsing failures out of provider health metrics.
	TrafficOutcomeExcluded bool `json:"traffic_outcome_excluded,omitempty"`
	// PollFailures counts consecutive unrecognized or transient poll outcomes.
	PollFailures int `json:"poll_failures,omitempty"`
	// PollRetryAt delays the next poll after repeated auth, transient or
	// transport failures. The task stays in the poll set and in the timeout
	// sweep; PollReviewReason tells operators why polling is backing off.
	PollRetryAt      int64  `json:"poll_retry_at,omitempty"`
	PollReviewReason string `json:"poll_review_reason,omitempty"`
	// ResultDiscarded marks an immediate terminal result whose submit route
	// declared retainResult: false. The upstream snapshot was never written
	// and every retrieval surface treats the task as not found. The zero
	// value keeps historical rows retained and retrievable.
	ResultDiscarded bool `json:"result_discarded,omitempty"`
	// MidjourneyBilling carries private billing fields for unified tasks rows
	// with platform='midjourney'.
	MidjourneyBilling *MidjourneyBillingPrivateData `json:"midjourney_billing,omitempty"`
}

// MidjourneyBillingPrivateData holds billing metadata for Midjourney tasks
// stored in the unified tasks table (platform='midjourney').
type MidjourneyBillingPrivateData struct {
	TokenId                int     `json:"token_id,omitempty"`
	BillingChannelId       int     `json:"billing_channel_id,omitempty"`
	BillingSiteId          int     `json:"billing_site_id,omitempty"`
	BillingSiteOwnerUserId int     `json:"billing_site_owner_user_id,omitempty"`
	BillingSiteMarkup      float64 `json:"billing_site_markup,omitempty"`
	BillingSiteCostFactor  float64 `json:"billing_site_cost_factor,omitempty"`
	BillingPriceSnapshot   string  `json:"billing_price_snapshot,omitempty"`
	BillingOperationKey    string  `json:"billing_operation_key,omitempty"`
	BillingPayerKind       string  `json:"billing_payer_kind,omitempty"`
	BillingPayerTeamId     int64   `json:"billing_payer_team_id,omitempty"`
	BillingTokenQuota      int     `json:"billing_token_quota,omitempty"`
}

type TaskExecutionSnapshot struct {
	RequestID   string              `json:"request_id,omitempty"`
	RequestPath string              `json:"request_path,omitempty"`
	TaskPlugin  *TaskPluginSnapshot `json:"task_plugin,omitempty"`
}

// TaskPluginSnapshot contains credential-free identity only. Plugin source,
// request/response payloads, and channel secrets must never be added here.
type TaskPluginSnapshot struct {
	Key        string                    `json:"key"`
	Name       string                    `json:"name"`
	Version    string                    `json:"version"`
	Author     *TaskPluginAuthorSnapshot `json:"author,omitempty"`
	APIVersion int                       `json:"api_version"`
	Generation uint64                    `json:"generation"`
}

func (t *Task) TaskPluginSnapshot() *TaskPluginSnapshot {
	if t == nil || t.PrivateData.Execution == nil {
		return nil
	}
	return t.PrivateData.Execution.TaskPlugin
}

// PublicTaskFailureReason masks known request credentials as well as the
// standard credential, URL-query and IP patterns used by relay errors.
func PublicTaskFailureReason(reason string, knownSecrets ...string) string {
	for _, secret := range knownSecrets {
		if secret != "" {
			reason = strings.ReplaceAll(reason, secret, "***")
		}
	}
	return common.MaskSensitiveInfo(reason)
}

func (t *Task) PublicFailReason() string {
	if t == nil || t.Status == TaskStatusSuccess {
		return ""
	}
	return t.PublicFailureReason(t.FailReason)
}

// PublicFailureReason projects task and refund errors through the same source
// boundary, while keeping unrelated documentation and result URLs readable.
func (t *Task) PublicFailureReason(reason string) string {
	addresses := append([]string(nil), t.PrivateData.UpstreamAddresses...)
	if t.ChannelId > 0 && DB != nil {
		if channel, err := CacheGetChannel(t.ChannelId); err == nil {
			addresses = append(addresses, channel.GetBaseURL(), channel.GetSetting().Proxy)
		} else if len(addresses) == 0 {
			// The original channel is gone and old tasks did not capture its
			// addresses. The raw diagnostic cannot be projected safely.
			return "Task failed"
		}
	}
	return common.MaskSensitiveInfo(PublicTaskFailureReason(reason, t.PrivateData.Key), common.PrivateUpstreamAddresses(addresses...)...)
}

type TaskPluginAuthorSnapshot struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

// TaskBillingContext 记录任务提交时的计费参数，以便轮询阶段可以重新计算额度。
type TaskBillingContext struct {
	ModelPrice      float64                      `json:"model_price,omitempty"`       // 模型单价
	GroupRatio      float64                      `json:"group_ratio,omitempty"`       // 分组倍率
	ModelRatio      float64                      `json:"model_ratio,omitempty"`       // 模型倍率
	OtherRatios     map[string]float64           `json:"other_ratios,omitempty"`      // 附加倍率（时长、分辨率等）
	OriginModelName string                       `json:"origin_model_name,omitempty"` // 模型名称，必须为OriginModelName
	PerCallBilling  bool                         `json:"per_call_billing,omitempty"`  // 按次计费：跳过轮询阶段的差额结算
	TieredSnapshot  *billingexpr.BillingSnapshot `json:"tiered_snapshot,omitempty"`
	// 二开：提交时的分站倍率 k 和拿货系数 d（任务 11.4、11.5）。k 已经乘进 GroupRatio；0 表示主站客户。
	SiteMarkup      float64 `json:"site_markup,omitempty"`
	SiteCostFactor  float64 `json:"site_cost_factor,omitempty"`
	SiteId          int     `json:"site_id,omitempty"` // 收益记给哪个站（客户之后可能随关站转到别的站）
	SiteOwnerUserId int     `json:"site_owner_user_id,omitempty"`
	// PriceSnapshot is the authoritative G.2-11 decimal snapshot. Float fields
	// above stay for compatibility; settlement must use this when present.
	PriceSnapshot *RequestPriceSnapshot `json:"price_snapshot,omitempty"`
}

// RequestedMediaKind identifies the required output, independently of any
// input image, model alias or action returned by a later poll.
func (t *Task) RequestedMediaKind() string {
	if exec := t.PrivateData.Execution; exec != nil {
		switch {
		case strings.HasSuffix(exec.RequestPath, "/images/generations"), strings.HasSuffix(exec.RequestPath, "/images/edits"):
			return "image"
		case strings.HasSuffix(exec.RequestPath, "/videos"):
			return "video"
		}
	}
	action := strings.ToLower(constant.NormalizeTaskAction(t.Action))
	switch {
	case strings.HasSuffix(action, "_to_image"):
		return "image"
	case strings.HasSuffix(action, "_to_video"), strings.HasPrefix(action, "video_"), action == constant.TaskActionRemix:
		return "video"
	}
	return ""
}

// ResultRetrievable reports whether retrieval surfaces (native query routes,
// protocol retrieve endpoints, artifact projection) may serve this task.
func (t *Task) ResultRetrievable() bool {
	return !t.PrivateData.ResultDiscarded
}

// GetUpstreamTaskID 获取上游真实 task ID（用于与 provider 通信）
// 旧数据没有 UpstreamTaskID 时，TaskID 本身就是上游 ID
func (t *Task) GetUpstreamTaskID() string {
	if t.PrivateData.UpstreamTaskID != "" {
		return t.PrivateData.UpstreamTaskID
	}
	return t.TaskID
}

// GetResultURL 获取任务结果 URL（视频地址等）
// 新数据存在 PrivateData.ResultURL 中；旧数据回退到 FailReason（历史兼容）
func (t *Task) GetResultURL() string {
	if t.PrivateData.ResultURL != "" {
		return t.PrivateData.ResultURL
	}
	return t.FailReason
}

// GenerateTaskID 生成对外暴露的 task_xxxx 格式 ID
func GenerateTaskID() string {
	key, _ := common.GenerateRandomCharsKey(32)
	return "task_" + key
}

func (p *TaskPrivateData) Scan(val any) error {
	bytesValue := jsonScanBytes(val)
	if len(bytesValue) == 0 {
		return nil
	}
	return common.Unmarshal(bytesValue, p)
}

func (p TaskPrivateData) Value() (driver.Value, error) {
	if p.Key == "" && len(p.UpstreamAddresses) == 0 && p.UpstreamTaskID == "" && p.ResultURL == "" &&
		p.Execution == nil && p.BillingSource == "" &&
		p.TokenId == 0 && p.NodeName == "" && p.BillingContext == nil && p.BillingOperationKey == "" && p.TokenConsumedQuota == nil && p.CompletionBilling == nil && p.MidjourneyBilling == nil && p.BillingReviewReason == "" &&
		!p.ResponsesBackground && len(p.PluginState) == 0 && p.PollFailures == 0 && p.PollRetryAt == 0 && p.PollReviewReason == "" &&
		!p.ResultDiscarded && !p.SubmitTrafficExcluded && !p.TrafficOutcomeExcluded {
		return nil, nil
	}
	// 同 Properties.Value:string 避免 PG simple protocol 的 bytea 编码。
	b, err := common.Marshal(p)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// SyncTaskQueryParams 用于包含所有搜索条件的结构体，可以根据需求添加更多字段
type SyncTaskQueryParams struct {
	Platform       constant.TaskPlatform
	ChannelID      string
	TaskID         string
	UserID         string
	Action         string
	Status         string
	StartTimestamp int64
	EndTimestamp   int64
	UserIDs        []int
}

// TaskInitParams carries the relay metadata needed to initialize a Task row
// without coupling the model package to relay/common.
type TaskInitParams struct {
	Platform          constant.TaskPlatform
	PublicTaskID      string
	UserId            int
	Group             string
	ChannelId         int
	ChannelType       int
	ApiKey            string
	UpstreamModelName string
	OriginModelName   string
}

func InitTask(params TaskInitParams) *Task {
	properties := Properties{}
	privateData := TaskPrivateData{}
	if params.ApiKey != "" {
		// Persist the concrete submission key for all task channels (including
		// multi_to_single multi-key channels) so background polling, artifact
		// proxying, and billing recovery reuse the exact upstream identity.
		privateData.Key = params.ApiKey
	}
	if params.ChannelType != 0 {
		if params.UpstreamModelName != "" {
			properties.UpstreamModelName = params.UpstreamModelName
		}
		if params.OriginModelName != "" {
			properties.OriginModelName = params.OriginModelName
		}
	}

	// 使用预生成的公开 ID（如果有），否则新生成
	taskID := params.PublicTaskID
	if taskID == "" {
		taskID = GenerateTaskID()
	}

	t := &Task{
		TaskID:      taskID,
		UserId:      params.UserId,
		Group:       params.Group,
		SubmitTime:  time.Now().Unix(),
		Status:      TaskStatusNotStart,
		Progress:    "0%",
		ChannelId:   params.ChannelId,
		Platform:    params.Platform,
		Properties:  properties,
		PrivateData: privateData,
	}
	return t
}

func TaskGetAllUserTask(userId int, startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	query := buildTaskQuery(DB, userId, queryParams)
	// Task lists never render the persisted upstream snapshot; the dashboard
	// loads media through the artifacts endpoint instead.
	if err := query.Omit("data").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error; err != nil {
		common.SysError(common.LogText("failed to query user tasks: %v", err))
		return nil
	}
	return tasks
}

func TaskGetAllTasks(startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	query := buildTaskQuery(DB, 0, queryParams)
	if err := query.Omit("data").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error; err != nil {
		common.SysError(common.LogText("failed to query tasks: %v", err))
		return nil
	}
	return tasks
}

// taskWithoutBillingReviewScope excludes tasks held for manual billing review at
// SQL level so review-flagged rows cannot starve limited polling or timeout scans
// or keep HasUnfinishedSyncTasks permanently true (R3-P1-12).
func taskWithoutBillingReviewScope(db *gorm.DB) *gorm.DB {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == "postgres" {
		return db.Where("private_data IS NULL OR TRIM(COALESCE(private_data::jsonb->>'billing_review_reason', '')) = ''")
	}
	return db.Where("private_data IS NULL OR private_data = '' OR TRIM(COALESCE(json_extract(private_data, '$.billing_review_reason'), '')) = ''")
}

func GetTimedOutUnfinishedTasks(cutoffUnix int64, limit int) []*Task {
	var tasks []*Task
	err := taskWithoutBillingReviewScope(DB).
		Where("platform <> ?", constant.TaskPlatformMidjourney).
		Where("billing_initial_pending = ? AND billing_pending = ?", false, false).
		Where("status NOT IN ?", []string{TaskStatusFailure, TaskStatusSuccess}).
		Where("submit_time < ?", cutoffUnix).
		Order("submit_time").
		Limit(limit).
		Find(&tasks).Error
	if err != nil {
		return nil
	}
	out := tasks[:0]
	for _, t := range tasks {
		if t != nil && strings.TrimSpace(t.PrivateData.BillingReviewReason) == "" {
			out = append(out, t)
		}
	}
	return out
}

// An unconfirmed submission can expire even at 100% progress. A dead MJ
// debit, however, needs an operator. Exclude its entire delivery family
// before LIMIT so a free replay cannot starve later jobs or cause a refund.
func timeoutTaskScope(db *gorm.DB, cutoffUnix int64) *gorm.DB {
	const owner = `COALESCE(NULLIF(CAST(data ->> 'delivery_owner_id' AS TEXT), '0'), CAST(id AS TEXT))`
	deadCharges := db.Model(&BillingOperation{}).Select("reference_id").
		Where("kind = ? AND state = ?", "mj_charge", BillingDead)
	held := db.Model(&Task{}).Select(owner).
		Where("platform = ? AND id IN (?)", constant.TaskPlatformMidjourney, deadCharges)
	return TaskWithoutBillingResolution(db.Model(&Task{})).
		Scopes(excludeBlockedPluginTimeouts).
		Where("status NOT IN ?", []TaskStatus{TaskStatusFailure, TaskStatusSuccess}).
		Where(`CASE WHEN created_at > 0 THEN created_at
			WHEN platform = ? THEN submit_time / 1000 ELSE submit_time END BETWEEN 1 AND ?`, constant.TaskPlatformMidjourney, cutoffUnix-1).
		Where("platform <> ? OR "+owner+" NOT IN (?)", constant.TaskPlatformMidjourney, held)
}

func GetTaskTimeoutCandidates(ctx context.Context, cutoffUnix int64, limit int) ([]*Task, error) {
	var tasks []*Task
	err := timeoutTaskScope(DB.WithContext(ctx), cutoffUnix).Order("id ASC").Limit(limit).Find(&tasks).Error
	return tasks, err
}

func unfinishedPollTasks(db *gorm.DB) *gorm.DB {
	return taskWithoutBillingReviewScope(db.Model(&Task{})).
		Where("platform <> ?", constant.TaskPlatformMidjourney).
		Where("billing_initial_pending = ? AND billing_pending = ?", false, false).
		Where("status NOT IN ?", []TaskStatus{TaskStatusFailure, TaskStatusSuccess})
}

func GetAllUnFinishSyncTasks(limit int) []*Task {
	var tasks []*Task
	if err := unfinishedPollTasks(DB).Order("id").Limit(limit).Find(&tasks).Error; err != nil {
		return nil
	}
	filtered := tasks[:0]
	for _, task := range tasks {
		if task != nil && strings.TrimSpace(task.PrivateData.BillingReviewReason) == "" {
			filtered = append(filtered, task)
		}
	}
	return filtered
}

// NextUnfinishedTaskPollPage rotates through a bounded snapshot of IDs. A
// persisted cursor survives restarts and hands off between scheduler nodes.
// A new task joins the next sweep, so continuous arrivals cannot delay a wrap.
func NextUnfinishedTaskPollPage(ctx context.Context, limit int) ([]*Task, error) {
	return nextUnfinishedTaskPollPage(ctx, limit, AdtyStoreOptionPrefix+"task_poll.cursor", unfinishedPollTasks)
}

func nextUnfinishedTaskPollPage(ctx context.Context, limit int, key string, scope func(*gorm.DB) *gorm.DB) ([]*Task, error) {
	if limit <= 0 {
		return nil, nil
	}
	type cursor struct {
		After   int64 `json:"after"`
		Through int64 `json:"through"`
	}
	var tasks []*Task
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var page cursor
		if _, err := ReadOptionStoreJSONForUpdate(tx, key, &page); err != nil {
			return err
		}
		if page.Through == 0 {
			if err := tx.Model(&Task{}).Select("COALESCE(MAX(id), 0)").Scan(&page.Through).Error; err != nil {
				return err
			}
		}
		if err := scope(tx).Where("id > ? AND id <= ?", page.After, page.Through).
			Order("id").Limit(limit).Find(&tasks).Error; err != nil {
			return err
		}
		if len(tasks) == limit && tasks[len(tasks)-1].ID < page.Through {
			page.After = tasks[len(tasks)-1].ID
		} else {
			page = cursor{}
		}
		return WriteOptionStoreJSON(tx, key, page)
	})
	if err != nil {
		return nil, err
	}
	filtered := tasks[:0]
	for _, task := range tasks {
		if task != nil && strings.TrimSpace(task.PrivateData.BillingReviewReason) == "" {
			filtered = append(filtered, task)
		}
	}
	return filtered, nil
}

// HasUnfinishedSyncTasks schedules either normal polling or an expired task's
// independent timeout sweep, including ambiguous Midjourney submissions. Review
// tasks within their deadline do not keep empty polling jobs alive.
func HasUnfinishedSyncTasks() bool {
	var id int64
	err := taskWithoutBillingReviewScope(DB.Model(&Task{})).
		Where("platform <> ?", constant.TaskPlatformMidjourney).
		Where("billing_initial_pending = ? AND billing_pending = ?", false, false).
		Where("status != ?", TaskStatusFailure).
		Where("status != ?", TaskStatusSuccess).
		Limit(1).
		Pluck("id", &id).Error
	if err != nil || id != 0 {
		return err == nil && id != 0
	}
	if constant.TaskTimeoutMinutes <= 0 {
		return false
	}
	cutoff := time.Now().Unix() - int64(constant.TaskTimeoutMinutes)*60
	err = timeoutTaskScope(DB, cutoff).Limit(1).Pluck("id", &id).Error
	return err == nil && id != 0
}

func GetByOnlyTaskId(taskId string) (*Task, bool, error) {
	// Historical task ids are not unique. A lookup that is not scoped to one
	// user must fail closed, otherwise the dashboard can open another task's
	// artifacts and upstream media URL.
	return GetUniqueByOnlyTaskId(taskId)
}

// GetUniqueByOnlyTaskId resolves a public task identifier only when exactly one
// row owns it. Historical task identifiers were not globally unique, so
// capability-based reads must fail closed instead of selecting an arbitrary
// tenant's row.
func GetUniqueByOnlyTaskId(taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var tasks []*Task
	if err := DB.Where("task_id = ?", taskId).Order("id").Limit(2).Find(&tasks).Error; err != nil {
		return nil, false, err
	}
	if len(tasks) != 1 {
		return nil, false, nil
	}
	return tasks[0], true, nil
}

func GetByTaskId(userId int, taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = DB.Where("user_id = ? and task_id = ?", userId, taskId).
		Order("id desc").
		First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

func GetByTaskIdsForPlatforms(userID int, platforms []constant.TaskPlatform, taskIDs []string) ([]*Task, error) {
	if len(platforms) == 0 || len(taskIDs) == 0 {
		return nil, nil
	}
	var tasks []*Task
	err := DB.
		Where("user_id = ? AND platform IN ? AND task_id IN ?", userID, platforms, taskIDs).
		Find(&tasks).Error
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

// GetTaskForProtocolObservation reloads one public task through the ownership
// boundary used by long-lived plugin protocol observers. A missing task,
// foreign user, and wrong plugin platform are deliberately indistinguishable.
func GetTaskForProtocolObservation(ctx context.Context, userID int, platform constant.TaskPlatform, taskID string) (*Task, bool, error) {
	if taskID == "" {
		return nil, false, nil
	}
	var task Task
	err := DB.WithContext(ctx).
		Where("user_id = ? AND platform = ? AND task_id = ?", userID, platform, taskID).
		First(&task).Error
	exists, err := RecordExist(err)
	if err != nil || !exists {
		return nil, exists, err
	}
	return &task, true, nil
}

func (Task *Task) Insert() error {
	return Task.InsertWithContext(context.Background())
}

// InsertWithContext creates the row. omitColumns are left out of the INSERT
// (for example "data" when the submit route discards the upstream snapshot)
// while the in-memory task keeps its values for presentation.
func (Task *Task) InsertWithContext(ctx context.Context, omitColumns ...string) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return Task.InsertTx(tx, omitColumns...)
	})
}

// InsertTx attaches the initial charge in the same transaction as the task.
func (Task *Task) InsertTx(tx *gorm.DB, omitColumns ...string) error {
	if Task.PrivateData.BillingOperationKey != "" {
		if _, _, err := LockTaskBillingReviewTx(tx, TaskBillingTarget{OperationKey: Task.PrivateData.BillingOperationKey}); err != nil {
			return err
		}
	}
	if bc := Task.PrivateData.BillingContext; bc != nil && bc.SiteId > 0 {
		owner := BillingOperation{OperationKey: "task-accept", EarningRootKey: Task.PrivateData.BillingOperationKey, UserId: Task.UserId, SiteId: bc.SiteId}
		if err := freezeBillingSiteOwnerTx(tx, &owner, true); err != nil {
			return err
		}
		bc.SiteOwnerUserId = owner.SiteOwnerUserId
	}
	Task.BillingInitialPending = Task.PrivateData.BillingOperationKey != ""
	insert := tx
	if len(omitColumns) > 0 {
		insert = insert.Omit(omitColumns...)
	}
	if err := insert.Create(Task).Error; err != nil {
		return err
	}
	if !Task.BillingInitialPending {
		return nil
	}
	result := tx.Model(&BillingOperation{}).Where("operation_key = ? AND user_id = ? AND state = ?", Task.PrivateData.BillingOperationKey, Task.UserId, BillingReserved).
		Updates(map[string]any{"reference_id": Task.ID, "actual_quota": Task.Quota, "state": BillingSettlePending})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrBillingOperationConflict
	}
	return nil
}

type taskSnapshot struct {
	Status       TaskStatus
	Progress     string
	StartTime    int64
	FinishTime   int64
	FailReason   string
	ResultURL    string
	Data         json.RawMessage
	PluginState  json.RawMessage
	PollFailures int
}

func (s taskSnapshot) Equal(other taskSnapshot) bool {
	return s.Status == other.Status &&
		s.Progress == other.Progress &&
		s.StartTime == other.StartTime &&
		s.FinishTime == other.FinishTime &&
		s.FailReason == other.FailReason &&
		s.ResultURL == other.ResultURL &&
		bytes.Equal(s.Data, other.Data) &&
		bytes.Equal(s.PluginState, other.PluginState) &&
		s.PollFailures == other.PollFailures
}

func (t *Task) Snapshot() taskSnapshot {
	return taskSnapshot{
		Status:       t.Status,
		Progress:     t.Progress,
		StartTime:    t.StartTime,
		FinishTime:   t.FinishTime,
		FailReason:   t.FailReason,
		ResultURL:    t.PrivateData.ResultURL,
		Data:         t.Data,
		PluginState:  t.PrivateData.PluginState,
		PollFailures: t.PrivateData.PollFailures,
	}
}

func (Task *Task) Update() error {
	return TaskWithoutBillingResolution(DB.Model(Task)).Select("*").Updates(Task).Error
}

// UpdateWithStatus performs a conditional UPDATE guarded by fromStatus (CAS).
// Returns (true, nil) if this caller won the update, (false, nil) if
// another process already moved the task out of fromStatus.
//
// Uses Model().Select("*").Updates() instead of Save() because GORM's Save
// falls back to INSERT ON CONFLICT when the WHERE-guarded UPDATE matches
// zero rows, which silently bypasses the CAS guard.
func (t *Task) UpdateWithStatus(fromStatus TaskStatus) (bool, error) {
	return t.UpdateWithStatusTx(DB, fromStatus)
}

func (t *Task) UpdateWithStatusTx(tx *gorm.DB, fromStatus TaskStatus) (bool, error) {
	return t.updateWithStatusTx(tx, fromStatus, false)
}

// UpdatePluginDeliveryUnderReviewTx persists inherited plugin delivery facts for
// a task locked under LockTaskBillingReviewTx whose initial request debit may
// still be pending or dead (billing_initial_pending = true). It never mutates
// billing_initial_pending or quota.
func (t *Task) UpdatePluginDeliveryUnderReviewTx(tx *gorm.DB, fromStatus TaskStatus) (bool, error) {
	return t.updateWithStatusTx(tx, fromStatus, true)
}

func (t *Task) updateWithStatusTx(tx *gorm.DB, fromStatus TaskStatus, allowInitialPending bool) (bool, error) {
	fromTerminal := fromStatus == TaskStatusSuccess || fromStatus == TaskStatusFailure
	if fromTerminal && t.Status != fromStatus {
		return false, fmt.Errorf("cannot transition task %s out of terminal status %s to %s", t.TaskID, fromStatus, t.Status)
	}
	terminal := t.Status == TaskStatusSuccess || t.Status == TaskStatusFailure
	hasBilling := t.Quota > 0 || t.PrivateData.BillingOperationKey != "" || t.PrivateData.BillingContext != nil || t.PrivateData.TokenConsumedQuota != nil && *t.PrivateData.TokenConsumedQuota > 0
	if !fromTerminal && fromStatus != t.Status && terminal && hasBilling {
		t.BillingPending = true
		if t.PrivateData.CompletionBilling == nil && t.Status == TaskStatusFailure {
			t.PrivateData.CompletionBilling = types.FailTaskInfo(t.FailReason)
		}
	}
	query := TaskWithoutBillingResolution(tx.Model(t)).Where("status = ?", fromStatus)
	if !allowInitialPending {
		query = query.Where("billing_initial_pending = ?", false)
	}
	var result *gorm.DB
	switch {
	case allowInitialPending:
		result = query.Select("*").Omit("billing_initial_pending", "quota").Updates(t)
	case !terminal && !fromTerminal:
		result = query.Where("billing_pending = ?", false).Select("*").Omit("billing_initial_pending", "billing_pending", "quota").Updates(t)
	default:
		result = query.Select("*").Updates(t)
	}
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// TaskBulkUpdateByID performs an unconditional bulk UPDATE by primary key IDs.
// WARNING: This function has NO CAS (Compare-And-Swap) guard — it will overwrite
// any concurrent status changes. DO NOT use in billing/quota lifecycle flows
// (e.g., timeout, success, failure transitions that trigger refunds or settlements).
// For status transitions that involve billing, use Task.UpdateWithStatus() instead.
func TaskBulkUpdateByID(ids []int64, params map[string]any) error {
	if len(ids) == 0 {
		return nil
	}
	return TaskWithoutBillingResolution(DB.Model(&Task{})).
		Where("id in (?)", ids).
		Updates(params).Error
}

// TaskCountAllTasks returns total tasks that match the given query params (admin usage)
func TaskCountAllTasks(queryParams SyncTaskQueryParams) int64 {
	var total int64
	if err := buildTaskQuery(DB, 0, queryParams).Count(&total).Error; err != nil {
		common.SysError(common.LogText("failed to count tasks: %v", err))
		return 0
	}
	return total
}

// TaskCountAllUserTask returns total tasks for given user
func TaskCountAllUserTask(userId int, queryParams SyncTaskQueryParams) int64 {
	var total int64
	if err := buildTaskQuery(DB, userId, queryParams).Count(&total).Error; err != nil {
		common.SysError(common.LogText("failed to count user tasks: %v", err))
		return 0
	}
	return total
}
func (t *Task) ToOpenAIVideo() *dto.OpenAIVideo {
	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = t.TaskID
	openAIVideo.Status = t.Status.ToVideoStatus()
	openAIVideo.Model = t.Properties.OriginModelName
	openAIVideo.SetProgressStr(t.Progress)
	openAIVideo.CreatedAt = t.CreatedAt
	if t.Status == TaskStatusSuccess {
		if t.FinishTime != 0 {
			openAIVideo.CompletedAt = t.FinishTime
		} else {
			openAIVideo.CompletedAt = t.UpdatedAt
		}
	}
	return openAIVideo
}

// EnsureTaskPerfSampledAt adds tasks.perf_sampled_at when the master migration
// runs. Sampling must not create this column. Call it only after AutoMigrate
// has included Task. A missing column makes task reads and inserts fail once
// the field is on the struct, so migration failure must stop startup.
func EnsureTaskPerfSampledAt(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	hasTaskTable, err := AdtyTableExists(db, &Task{})
	if err != nil {
		return err
	}
	if !hasTaskTable {
		return nil
	}
	hasPerfCol, err := AdtyColumnExists(db, &Task{}, "perf_sampled_at")
	if err != nil {
		return err
	}
	if hasPerfCol {
		return nil
	}
	if err := db.Migrator().AddColumn(&Task{}, "PerfSampledAt"); err != nil {
		return fmt.Errorf("add tasks.perf_sampled_at: %w", err)
	}
	return nil
}
