package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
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
	var completedTask *model.Task
	var completedPeers []*model.Midjourney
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
		// The locked status determines who owns the sample. A billing-only
		// correction to an already completed task must not count it again.
		wasTerminal := task != nil && (task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure)
		if !wasTerminal && task != nil && task.Platform != constant.TaskPlatformMidjourney {
			first, err := model.FirstPluginDeliveryTx(tx, task)
			if err != nil {
				return err
			}
			if first != nil {
				// Resolve this charge without replacing a committed delivery.
				if extractingPluginUsage(first) || (request.Decision == "settle") != (first.Status == model.TaskStatusSuccess) {
					return model.ErrBillingOperationConflict
				}
				if err := savePluginDeliveryForReviewTx(tx, task, first); err != nil {
					return err
				}
				wasTerminal = true
			} else if request.Decision == "settle" && !manualTaskHasDelivery(task) {
				return model.ErrBillingOperationConflict
			}
		}
		task, settled, err = model.ApplyReviewedTaskBillingTx(tx, task, ops, request)
		if err != nil {
			return err
		}
		if !wasTerminal {
			completedTask = task
			if task.Platform == constant.TaskPlatformMidjourney {
				completedPeers, err = model.FinishMidjourneyPeersTx(tx, task)
				if err != nil {
					return err
				}
			}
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
		if completedTask != nil && !completedTask.PrivateData.SubmitTrafficExcluded {
			RecordTerminalTaskTraffic(completedTask, time.Time{})
			CompleteMidjourneyDeliveries(context.Background(), completedPeers, "Composition failed")
		}
		model.FlushAdtyPostCommitTierRefresh(collector)
		model.RefreshBillingSettlement(settled)
		if auditEvent != nil {
			deliverAdtyCommittedAudit(*auditEvent)
		}
	}
	return resolution, replayed, nil
}

// Check the locked result, never the operator's free text, a request URL,
// or a synthetic content link. Existing terminal tasks only need accounting.
func manualTaskHasDelivery(task *model.Task) bool {
	plugin := taskTrafficPluginKey(task)
	name := taskModelName(task)
	kind := "video"
	if taskTrafficLatencyKind(task, plugin, name) == "image" {
		kind = "image"
	} else if plugin == "" && task.Action == "" && name == "" && task.PrivateData.Execution == nil {
		// Legacy non-media reviews have no artifact protocol.
		return true
	}
	if task.PrivateData.ResultDiscarded {
		return false
	}
	// A presenter can enumerate redacted media using only its MIME type.
	// First confirmation needs evidence from the unconfirmed snapshot.
	if plugin == "vertex-ai" {
		return vertexTaskHasMedia(task.Data)
	}
	// Direct results predate the artifact interface. A proxy URL can exist
	// even for a task that has never returned a byte of output.
	if u, err := url.Parse(strings.TrimSpace(task.PrivateData.ResultURL)); err == nil &&
		(u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" &&
		!strings.HasSuffix(u.Path, "/v1/videos/"+task.TaskID+"/content") {
		return true
	}
	if len(task.Data) == 0 {
		return false
	}
	// The pinned plugin lists the artifacts it can actually serve. Ask it
	// about a candidate view without changing the task or running a poll.
	if provider, ok := ResolveTaskPollingAdaptor(task, task.Platform).(interface {
		ListArtifacts(*model.Task) ([]types.TaskArtifact, error)
	}); ok {
		candidate := *task
		candidate.Status = model.TaskStatusSuccess
		artifacts, err := provider.ListArtifacts(&candidate)
		if err != nil {
			return false
		}
		for _, artifact := range artifacts {
			if artifact.Type == kind {
				return true
			}
		}
		return false
	}
	// Older Vidu rows can retain only the native creations response.
	if plugin == "vidu" {
		return strings.TrimSpace(gjson.GetBytes(task.Data, "creations.0.watermarked_url").Str) != "" ||
			strings.TrimSpace(gjson.GetBytes(task.Data, "creations.0.url").Str) != ""
	}
	return false
}

func vertexTaskHasMedia(data []byte) bool {
	if gjson.GetBytes(data, "error").Exists() {
		return false
	}
	if done := gjson.GetBytes(data, "done"); done.Exists() {
		if done.Type != gjson.True {
			return false
		}
		video := gjson.GetBytes(data, "response.videos.0")
		return vertexVideoEvidence(video.Get("gcsUri").Str, video.Get("bytesBase64Encoded").Str)
	}
	if gjson.GetBytes(data, "status").Str != "completed" {
		return false
	}
	for _, step := range gjson.GetBytes(data, "steps").Array() {
		if step.Get("type").Str != "model_output" {
			continue
		}
		for _, part := range step.Get("content").Array() {
			if part.Get("type").Str == "video" && vertexVideoEvidence(part.Get("uri").Str, part.Get("data").Str) {
				return true
			}
		}
	}
	return false
}

func vertexVideoEvidence(location, value string) bool {
	uri, err := url.Parse(strings.TrimSpace(location))
	if err == nil && uri.Scheme == "gs" && uri.User == nil && uri.Hostname() != "" && strings.Trim(uri.Path, "/") != "" && uri.RawQuery == "" && uri.Fragment == "" && !strings.ContainsAny(uri.Path, " \t\r\n") {
		return true
	}
	value = strings.TrimSpace(value)
	encoding := base64.StdEncoding
	if len(value)%4 != 0 {
		encoding = base64.RawStdEncoding
	}
	raw, err := encoding.DecodeString(value)
	return err == nil && len(raw) > 0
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
