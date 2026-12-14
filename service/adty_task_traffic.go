package service

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/tidwall/gjson"
)

// Legacy tasks can store a channel type in Platform. Only consult the
// current registry when there is no recorded plugin identity.
func taskTrafficPluginKey(task *model.Task) string {
	if pinned := task.TaskPluginSnapshot(); pinned != nil && pinned.Key != "" {
		return pinned.Key
	}
	platform := string(task.Platform)
	if channelType, err := strconv.Atoi(platform); err == nil {
		if plugin, ok := jsplugin.DefaultRegistry.GetByChannelType(channelType); ok {
			return plugin.Meta.Key
		}
	}
	return platform
}

// Task submissions wrap the sanitized vendor response in fail_to_fetch_task.
// Recover only structured error identifiers for attribution. The response and
// retry policy continue to use the original TaskError.
func taskUpstreamError(body []byte) (code, typ string) {
	code = gjson.GetBytes(body, "error.code").Str
	if code == "" {
		code = gjson.GetBytes(body, "error.status").Str
	}
	if code == "" {
		code = gjson.GetBytes(body, "output.code").Str
	}
	if code == "" {
		code = gjson.GetBytes(body, "code").Str
	}
	typ = gjson.GetBytes(body, "error.type").Str
	if typ == "" {
		typ = gjson.GetBytes(body, "type").Str
	}
	return code, typ
}

func taskTrafficFailure(status int, code, typ string) bool {
	for _, id := range []string{code, typ} {
		switch strings.ToLower(strings.TrimSpace(id)) {
		case "canceled", "cancelled", "request_canceled", "request_cancelled", "task_canceled", "task_cancelled",
			"moderation_blocked", "moderation_error", "content_moderation", "content_moderation_error", "content_policy_error", "datainspectionfailed", "inappropriatecontent":
			return false
		}
	}
	return trafficFailure(status, code, typ)
}

// taskTrafficOutcome returns (delivered, count). The plugin status controls
// settlement. The stored vendor result distinguishes charged failures and
// cancellations without re-running hooks or changing version-pinned tasks.
func taskTrafficOutcome(task *model.Task, plugin string) (bool, bool) {
	success := task.Status == model.TaskStatusSuccess
	if success && plugin != "xai" {
		return true, true
	}
	data := task.Data
	status := gjson.GetBytes(data, "status").Str
	switch plugin {
	case "alibaba":
		status = gjson.GetBytes(data, "output.task_status").Str
	case "hailuo":
		status = gjson.GetBytes(data, "task.status").Str
	case "xai":
		// native.videoStatus strips usage and projects charged failures as
		// done + respect_moderation=false, retaining the original error. Give
		// that error the same attribution as on the vendor-facing gateway.
		if status == "failed" || status == "done" {
			message := gjson.GetBytes(data, "error.message").Str
			if strings.Contains(message, ContentViolatesUsageMarker) || strings.Contains(message, CSAMViolationMarker) {
				return false, false
			}
			if status == "failed" || gjson.GetBytes(data, "error").IsObject() {
				code, typ := taskUpstreamError(data)
				return false, taskTrafficFailure(0, code, typ)
			}
			if gjson.GetBytes(data, "video.respect_moderation").Type == gjson.False {
				return false, false
			}
			// Match xAI listArtifacts. The host-generated proxy URL alone
			// says nothing about whether a video can be retrieved.
			return success && strings.TrimSpace(gjson.GetBytes(data, "video.url").Str) != "", true
		}
	}
	if strings.EqualFold(status, "cancelled") || strings.EqualFold(status, "canceled") {
		return false, false
	}
	if success {
		return true, true
	}
	code, typ := taskUpstreamError(data)
	return false, taskTrafficFailure(0, code, typ)
}
