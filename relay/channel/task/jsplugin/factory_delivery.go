package jsplugin

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
)

func fieldText(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func mediaURL(value any) string {
	raw := fieldText(value)
	if raw == "" || len(raw) > 64<<10 || strings.ContainsAny(raw, " \t\r\n\\") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return raw
}

// Only operate on freshly decoded input. The original vendor snapshot remains
// intact, including the order needed for a later JSON media download.
func (a *TaskAdaptor) selectFactoryOutput(data map[string]any, id, action string) error {
	switch a.factory {
	case "kling":
		entry, _ := data["data"].(map[string]any)
		if entries, ok := data["data"].([]any); ok {
			for _, v := range entries {
				item, _ := v.(map[string]any)
				if item["id"] == id {
					if entry != nil {
						return fmt.Errorf("ambiguous Kling task result")
					}
					entry = item
				}
			}
			if entry == nil {
				return fmt.Errorf("Kling task result not found")
			}
			data["data"] = []any{entry}
		}
		if entryID := fieldText(entry["id"]); entryID != "" && entryID != id && entry["task_id"] == nil {
			return fmt.Errorf("Kling task result does not match request")
		}
		if !a.archived {
			return nil
		}
		container, field := entry, "outputs"
		if result, ok := entry["task_result"].(map[string]any); ok {
			container, field = result, "videos"
		}
		if videos, ok := container[field].([]any); ok {
			container[field] = firstPlayable(videos, field == "outputs", []string{"url", "watermark_url", "watermarked_url"})
		}
	case "vidu":
		if items, ok := data["creations"].([]any); ok && a.archived {
			data["creations"] = firstPlayable(items, false, []string{"watermarked_url", "url"})
		}
	case "doubao":
		if a.archived && !strings.HasSuffix(action, "_to_3d") {
			if content, ok := data["content"].(map[string]any); ok {
				delete(content, "file_url")
			}
		}
	case "alibaba":
		if a.archived && !strings.HasSuffix(action, "_to_image") {
			output, _ := data["output"].(map[string]any)
			if mediaURL(output["video_url"]) != "" {
				delete(output, "choices")
				if _, ok := output["results"].([]any); ok {
					delete(output, "results")
				}
			}
		}
	case "jimeng":
		if a.archived {
			if obj, ok := data["data"].(map[string]any); ok && mediaURL(obj["video_url"]) == "" {
				delete(obj, "video_url")
			}
		}
	}
	return nil
}

// These archived drivers consult element zero, including in buildContentRequest.
func firstPlayable(items []any, typed bool, fields []string) []any {
	for _, value := range items {
		item, _ := value.(map[string]any)
		if item == nil || (typed && item["type"] != "video") {
			continue
		}
		found := false
		for _, k := range fields {
			if mediaURL(item[k]) == "" {
				delete(item, k)
			} else {
				found = true
			}
		}
		if found {
			return []any{item}
		}
	}
	return []any{}
}

// NativeView runs before the selected native renderer. The public ID has
// already replaced the matching vendor ID in this separate presentation copy.
func (a *TaskAdaptor) NativeView(task *model.Task) (dto.TaskView, error) {
	view, err := service.BuildTaskPluginView(task)
	if err != nil {
		return view, err
	}
	data, _ := view.Data.(map[string]any)
	if (a.factory == "kling" && task.PrivateData.UpstreamTaskID != "") || a.archived && (a.factory == "alibaba" || a.factory == "doubao") {
		if err = a.selectFactoryOutput(data, task.TaskID, task.Action); err != nil {
			return view, err
		}
	}
	if a.archived && a.factory == "vertex-ai" && data != nil {
		delete(data, "video_artifact")
		if task.Status == model.TaskStatusSuccess {
			items, err := a.ListArtifacts(task)
			if err != nil {
				return view, err
			}
			for _, item := range items {
				if item.Type == "video" {
					data["video_artifact"] = true
					break
				}
			}
		}
	}
	if a.archived && task.Status == model.TaskStatusFailure {
		switch a.factory {
		case "jimeng":
			if d, ok := data["data"].(map[string]any); ok && d["status"] == "done" {
				delete(d, "status")
			}
		case "xai":
			if data["status"] == "done" {
				view.Data = nil
			}
		}
	}
	return view, nil
}

// Verify evidence before SUCCESS becomes a durable billing and traffic fact.
// The archived driver still owns status decoding, accounting and query mode.
func (a *TaskAdaptor) delivered(task *model.Task, payload any, result *relaycommon.TaskInfo) bool {
	if a.factory == "" {
		return a.pluginDelivered(task, payload, result)
	}
	data, _ := payload.(map[string]any)
	switch a.factory {
	case "vertex-ai":
		return a.vertexDelivery(data, result)
	case "hailuo":
		if _, ok := data["task"].(map[string]any); !ok {
			return fieldText(data["file_id"]) != ""
		}
	case "xai":
		video, _ := data["video"].(map[string]any)
		// The driver only returns SUCCESS on a failed job if the vendor charged it.
		return data["status"] == "failed" || video["respect_moderation"] == false || mediaURL(video["url"]) != ""
	case "alibaba":
		if task != nil && strings.HasSuffix(task.Action, "_to_image") && mediaURL(result.Url) == "" {
			return validInline(fieldText(result.Url))
		}
	}
	return mediaURL(result.Url) != ""
}

// Custom drivers can expose a normalized location or a typed artifact. Check
// only this task's terminal snapshot, never a URL left by an earlier poll.
func (a *TaskAdaptor) pluginDelivered(task *model.Task, payload any, result *relaycommon.TaskInfo) bool {
	if task == nil {
		return true
	}
	kind := task.RequestedMediaKind()
	// Older rows can predate execution snapshots and normalized actions.
	if kind == "" && task.Action == "" && (task.PrivateData.Execution == nil || task.PrivateData.Execution.RequestPath == "") && len(a.plugin.Meta.Protocols) == 1 {
		switch a.plugin.Meta.Protocols[0].Name {
		case "openai_image":
			kind = "image"
		case "openai_video":
			kind = "video"
		}
	}
	if kind == "" {
		return true
	}
	if direct := mediaURL(result.Url); direct != "" {
		u, _ := url.Parse(direct)
		if !strings.HasSuffix(u.Path, "/v1/videos/"+task.TaskID+"/content") {
			return true
		}
	}
	if strings.HasPrefix(result.Url, "data:"+kind+"/") && validInline(result.Url) || storageURI(result.Url) != "" {
		return true
	}
	if kind == "image" {
		data, _ := payload.(map[string]any)
		if imageEntry(data) {
			return true
		}
		entries, _ := data["data"].([]any)
		for _, entry := range entries {
			if imageEntry(entry) {
				return true
			}
		}
	}
	if payload == nil && len(result.PluginState) == 0 {
		return false
	}
	candidate := *task
	candidate.Status = model.TaskStatusSuccess
	candidate.SetData(payload)
	if len(result.PluginState) > 0 {
		candidate.PrivateData.PluginState = result.PluginState
	}
	artifacts, err := a.ListArtifacts(&candidate)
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

func imageEntry(value any) bool {
	item, _ := value.(map[string]any)
	return mediaURL(item["url"]) != "" || validInline(fieldText(item["b64_json"]))
}

func validInline(raw string) bool {
	if strings.HasPrefix(raw, "data:") {
		_, raw, _ = strings.Cut(raw, ";base64,")
	}
	if raw == "" {
		return false
	}
	enc := base64.StdEncoding
	if len(raw)%4 != 0 {
		enc = base64.RawStdEncoding
	}
	n, err := io.Copy(io.Discard, base64.NewDecoder(enc, strings.NewReader(raw)))
	return err == nil && n > 0
}

func storageURI(value any) string {
	raw := fieldText(value)
	u, err := url.Parse(raw)
	if err != nil || strings.ContainsAny(raw, " \t\r\n\\") || u.Scheme != "gs" || u.Port() != "" || u.User != nil || u.Hostname() == "" || strings.Trim(u.Path, "/") == "" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return raw
}

type vertexSelection struct {
	Step int `json:"step"`
	Part int `json:"part"`
}

// Vertex strips inline bytes before persistence. Keep the original path so
// redaction cannot cause a different part to win on a later download.
func (a *TaskAdaptor) vertexDelivery(data map[string]any, result *relaycommon.TaskInfo) bool {
	if steps, ok := data["steps"].([]any); ok {
		for i, raw := range steps {
			step, _ := raw.(map[string]any)
			if step["type"] != "model_output" {
				continue
			}
			parts, _ := step["content"].([]any)
			for j, item := range parts {
				part, _ := item.(map[string]any)
				if part["type"] != "video" {
					continue
				}
				uri := storageURI(part["uri"])
				if uri == "" && !validInline(fieldText(part["data"])) {
					continue
				}
				result.RemoteUrl = uri
				result.PluginState, _ = common.Marshal(vertexSelection{Step: i, Part: j})
				return true
			}
		}
		return false
	}
	response, _ := data["response"].(map[string]any)
	videos, _ := response["videos"].([]any)
	if len(videos) == 0 {
		return false
	}
	video, _ := videos[0].(map[string]any)
	if uri := storageURI(video["gcsUri"]); uri != "" {
		result.RemoteUrl = uri
		return true
	}
	if video == nil || !validInline(fieldText(video["bytesBase64Encoded"])) && !(a.channelType() == constant.ChannelTypeNewAPI && data["video_artifact"] == true) {
		return false
	}
	result.PluginState = []byte(`{"inline":true}`)
	return true
}

// The archived Vertex hooks look for the first video in the redacted copy.
// Hide only non-selected placeholders, leaving indices in the full response
// unchanged. Pre-upgrade rows without a selection retain their media type.
func selectStoredVertexVideo(data map[string]any, state map[string]any) string {
	if steps, ok := data["steps"].([]any); ok {
		step, hasStep := state["step"].(float64)
		part, hasPart := state["part"].(float64)
		for i, raw := range steps {
			block, _ := raw.(map[string]any)
			if block["type"] != "model_output" {
				continue
			}
			content, _ := block["content"].([]any)
			for j, v := range content {
				item, _ := v.(map[string]any)
				if item["type"] != "video" {
					continue
				}
				if hasStep && hasPart && (float64(i) != step || float64(j) != part) {
					delete(item, "type")
					continue
				}
				if uri := storageURI(item["uri"]); uri != "" {
					return uri
				}
				if hasStep && hasPart || strings.HasPrefix(fieldText(item["mime_type"]), "video/") || validInline(fieldText(item["data"])) {
					delete(item, "uri")
					return ""
				}
				delete(item, "type")
			}
		}
		return ""
	}
	response, _ := data["response"].(map[string]any)
	videos, _ := response["videos"].([]any)
	if len(videos) == 0 {
		return ""
	}
	v, _ := videos[0].(map[string]any)
	if uri := storageURI(v["gcsUri"]); uri != "" {
		return uri
	}
	if v != nil && (state["inline"] == true || validInline(fieldText(v["bytesBase64Encoded"])) || strings.HasPrefix(fieldText(v["mimeType"]), "video/")) {
		delete(v, "gcsUri")
		if fieldText(v["mimeType"]) == "" {
			v["mimeType"] = "video/mp4"
		}
	} else {
		delete(response, "videos")
	}
	return ""
}

// A storage URI is delivered directly to the owner. It is never fetched as
// an HTTP URL, or substituted with a gateway URL that has no content.
func (a *TaskAdaptor) StorageURI(task *model.Task) string {
	if a.factory != "vertex-ai" || task.Status != model.TaskStatusSuccess {
		return ""
	}
	var data, state map[string]any
	if common.Unmarshal(task.Data, &data) != nil {
		return ""
	}
	if len(task.PrivateData.PluginState) != 0 && common.Unmarshal(task.PrivateData.PluginState, &state) != nil {
		return ""
	}
	return selectStoredVertexVideo(data, state)
}
