package controller

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const maxChannelBatchSize = 500

type ChannelTag struct {
	Tag            string  `json:"tag"`
	NewTag         *string `json:"new_tag"`
	ModelMapping   *string `json:"model_mapping"`
	Models         *string `json:"models"`
	Groups         *string `json:"groups"`
	ParamOverride  *string `json:"param_override"`
	HeaderOverride *string `json:"header_override"`
}

type ChannelBatch struct {
	Ids []int   `json:"ids"`
	Tag *string `json:"tag"`
}

type ChannelStatusBatchRequest struct {
	Ids    []int `json:"ids"`
	Status int   `json:"status"`
}

func DeleteDisabledChannel(c *gin.Context) {
	var ids []int
	if err := model.DB.Model(&model.Channel{}).
		Where("status = ? or status = ?", common.ChannelStatusAutoDisabled, common.ChannelStatusManuallyDisabled).
		Pluck("id", &ids).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	rows, err := model.DeleteDisabledChannel()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	_ = model.RefreshChannelCache()
	model.InvalidatePricingCache()
	if rows > 0 {
		service.ResetProxyClientCache()
	}
	recordManageAudit(c, "channel.delete_disabled", map[string]any{
		"count": rows,
	})
	closeActiveChannelWebSockets(ids)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    rows,
	})
	return
}

func DisableTagChannels(c *gin.Context) {
	channelTag := ChannelTag{}
	err := c.ShouldBindJSON(&channelTag)
	if err != nil || channelTag.Tag == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	channels, err := model.GetChannelsByTag(channelTag.Tag, false, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	ids := channelIDsFromChannels(channels)
	err = model.DisableChannelByTag(channelTag.Tag)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	model.InvalidatePricingCache()
	recordManageAudit(c, "channel.tag_disable", map[string]any{
		"tag": channelTag.Tag,
	})
	closeActiveChannelWebSockets(ids)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func EnableTagChannels(c *gin.Context) {
	channelTag := ChannelTag{}
	err := c.ShouldBindJSON(&channelTag)
	if err != nil || channelTag.Tag == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	err = model.EnableChannelByTag(channelTag.Tag)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	model.InvalidatePricingCache()
	recordManageAudit(c, "channel.tag_enable", map[string]any{
		"tag": channelTag.Tag,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func modelMappingIsStringObject(raw string) bool {
	if raw == "" {
		return true
	}
	var mapping map[string]string
	if err := common.Unmarshal([]byte(raw), &mapping); err != nil || mapping == nil {
		return false
	}
	return true
}

func EditTagChannels(c *gin.Context) {
	channelTag := ChannelTag{}
	err := c.ShouldBindJSON(&channelTag)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if channelTag.Tag == "" {
		common.ApiErrorT(c, "Tag cannot be empty")
		return
	}
	// R9-03 / P1-15: Bulk-editing a tag containing TaskPlugin channels or NewAPI
	// channels bound to task plugins requires TaskPluginBind.
	var taggedChannels []model.Channel
	if err := model.DB.Select("id", "type", "setting").Where("tag = ?", channelTag.Tag).Find(&taggedChannels).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	requiresPluginBind := false
	for i := range taggedChannels {
		if channelRequiresTaskPluginBind(&taggedChannels[i]) {
			requiresPluginBind = true
			break
		}
	}
	if requiresPluginBind && !canActWithPermission(c, authz.TaskPluginBind) {
		common.ApiErrorT(c, "Task plugin channels require the task_plugin.bind permission")
		return
	}
	if (channelTag.ParamOverride != nil || channelTag.HeaderOverride != nil) &&
		!canActWithPermission(c, authz.ChannelSensitiveWrite) {
		common.ApiErrorT(c, "Unauthorized, insufficient privileges")
		return
	}
	if channelTag.Models != nil {
		for _, m := range strings.Split(*channelTag.Models, ",") {
			m = strings.TrimSpace(m)
			if len(m) > 255 {
				common.ApiErrorT(c, "Model name is too long: {{model}}", map[string]any{"model": m})
				return
			}
		}
	}
	if channelTag.ParamOverride != nil {
		trimmed := strings.TrimSpace(*channelTag.ParamOverride)
		if err := (&model.Channel{ParamOverride: &trimmed}).ValidateParamOverride(); err != nil {
			common.ApiError(c, err)
			return
		}
		channelTag.ParamOverride = common.GetPointer[string](trimmed)
	}
	if channelTag.HeaderOverride != nil {
		trimmed := strings.TrimSpace(*channelTag.HeaderOverride)
		if trimmed != "" {
			var parsed map[string]any
			if err := common.Unmarshal([]byte(trimmed), &parsed); err != nil || parsed == nil {
				common.ApiErrorT(c, "Header override must be valid JSON format")
				return
			}
		}
		channelTag.HeaderOverride = common.GetPointer[string](trimmed)
	}
	if channelTag.ModelMapping != nil {
		trimmed := strings.TrimSpace(*channelTag.ModelMapping)
		if !modelMappingIsStringObject(trimmed) {
			common.ApiErrorT(c, "Model mapping must be a JSON object of strings")
			return
		}
		channelTag.ModelMapping = common.GetPointer[string](trimmed)
	}
	if channelTag.Groups != nil {
		tmp := model.Channel{Group: *channelTag.Groups}
		tmp.NormalizeGroup()
		if err := validateChannelGroups(tmp.GetGroups()); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	err = model.EditChannelByTag(channelTag.Tag, channelTag.NewTag, channelTag.ModelMapping, channelTag.Models, channelTag.Groups, channelTag.ParamOverride, channelTag.HeaderOverride)
	if err != nil {
		writeChannelMutationError(c, err)
		return
	}
	_ = model.RefreshChannelCache()
	model.InvalidatePricingCache()
	recordManageAudit(c, "channel.tag_edit", map[string]any{
		"tag": channelTag.Tag,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func DeleteChannelBatch(c *gin.Context) {
	channelBatch := ChannelBatch{}
	err := c.ShouldBindJSON(&channelBatch)
	if err != nil || len(channelBatch.Ids) == 0 || len(channelBatch.Ids) > maxChannelBatchSize {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	deletedCount, err := model.BatchDeleteChannels(channelBatch.Ids)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	_ = model.RefreshChannelCache()
	model.InvalidatePricingCache()
	if deletedCount > 0 {
		service.ResetProxyClientCache()
	}
	recordManageAudit(c, "channel.delete_batch", map[string]any{
		"count": deletedCount,
	})
	closeActiveChannelWebSockets(channelBatch.Ids)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    deletedCount,
	})
	return
}

func BatchUpdateChannelStatus(c *gin.Context) {
	req := ChannelStatusBatchRequest{}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Ids) == 0 || len(req.Ids) > maxChannelBatchSize || !isManageableChannelStatus(req.Status) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if req.Status == common.ChannelStatusEnabled {
		channels, err := model.GetChannelsByIds(req.Ids)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		for _, ch := range channels {
			if ch != nil && len(ch.GetGroups()) == 0 {
				common.ApiError(c, model.ErrChannelNoGroup)
				return
			}
		}
	}
	changedIDs, err := model.BatchUpdateChannelsStatus(req.Ids, req.Status, "manual batch operation")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	changedCount := len(changedIDs)
	if changedCount > 0 {
		model.InvalidatePricingCache()
		if req.Status != common.ChannelStatusEnabled {
			closeActiveChannelWebSockets(changedIDs)
		}
	}
	recordManageAudit(c, "channel.status_update_batch", map[string]any{
		"count":  changedCount,
		"total":  len(req.Ids),
		"status": req.Status,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    changedCount,
	})
}

func BatchSetChannelSource(c *gin.Context) {
	// This endpoint accepts only IDs and a source. In particular, a client
	// cannot accidentally send a cost default or a full channel edit here.
	var fields map[string]common.RawMessage
	var ids []int
	var source model.ChannelSource
	data, err := c.GetRawData()
	if err != nil || common.ValidateJSONNoDuplicateOrFoldedKeys(data, nil) != nil ||
		common.Unmarshal(data, &fields) != nil || len(fields) != 2 ||
		common.Unmarshal(fields["ids"], &ids) != nil || len(ids) == 0 || len(ids) > maxChannelBatchSize ||
		common.Unmarshal(fields["channel_source"], &source) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if source != model.ChannelSourceOfficialPool && source != model.ChannelSourceUpstreamRelay {
		common.ApiErrorT(c, "Select a valid channel source.")
		return
	}
	seen := make(map[int]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		seen[id] = true
	}

	var event model.AuditLog
	missing := make([]int, 0, len(ids))
	hasTaskPluginBind := canActWithPermission(c, authz.TaskPluginBind)
	err = model.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		channels, err := model.LockChannelSources(tx, ids)
		if err != nil {
			return err
		}
		if len(channels) != len(ids) {
			return common.NewMessage("Channel does not exist")
		}
		for i := range channels {
			if !hasTaskPluginBind && channelRequiresTaskPluginBind(&channels[i]) {
				return common.NewMessage("Task plugin channels require the task_plugin.bind permission")
			}
			if channels[i].ChannelSource == "" {
				missing = append(missing, channels[i].Id)
			}
		}
		if len(missing) == 0 {
			return nil
		}
		if err := tx.Model(&model.Channel{}).Where("id IN ?", missing).UpdateColumn("channel_source", source).Error; err != nil {
			return err
		}
		event = prepareManageAuditChange(c, c.GetInt("id"), "channel.source_batch_set", map[string]any{
			"ids": missing, "count": len(missing), "channel_source": source,
		}, gin.H{"channel_source": ""}, gin.H{"channel_source": source}, "", "")
		event.Content = fmt.Sprintf("Set missing source to %s for %d channels", source, len(missing))
		return model.AppendAuditIntentTx(tx, event)
	})
	if err != nil {
		writeChannelSafeError(c, "failed to set channel sources", err, "Failed to update channel")
		return
	}
	if len(missing) > 0 {
		_ = model.RefreshChannelCache()
		deliverCommittedAudits(c, []model.AuditLog{event})
	}
	common.ApiSuccess(c, len(missing))
}

func BatchSetChannelTag(c *gin.Context) {
	channelBatch := ChannelBatch{}
	err := c.ShouldBindJSON(&channelBatch)
	if err != nil || len(channelBatch.Ids) == 0 || len(channelBatch.Ids) > maxChannelBatchSize {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if !canActWithPermission(c, authz.TaskPluginBind) {
		var targetChannels []model.Channel
		if err := model.DB.Select("id", "type", "setting").Where("id IN ?", channelBatch.Ids).Find(&targetChannels).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		for i := range targetChannels {
			if channelRequiresTaskPluginBind(&targetChannels[i]) {
				common.ApiErrorT(c, "Task plugin channels require the task_plugin.bind permission")
				return
			}
		}
	}
	err = model.BatchSetChannelTag(channelBatch.Ids, channelBatch.Tag)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	_ = model.RefreshChannelCache()
	model.InvalidatePricingCache()
	recordManageAudit(c, "channel.tag_batch_set", map[string]any{
		"count": len(channelBatch.Ids),
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    len(channelBatch.Ids),
	})
	return
}

func GetTagModels(c *gin.Context) {
	tag := c.Query("tag")
	if tag == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Tag cannot be empty"))
		return
	}

	channels, err := model.GetChannelsByTag(tag, false, false) // idSort=false, selectAll=false
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, err)
		return
	}

	// 同一标签下各渠道的模型列表可能不同。返回并集，保存时才不会用最长的一条盖掉其他渠道独有的模型。
	seen := make(map[string]struct{})
	models := make([]string, 0)
	for _, channel := range channels {
		for _, modelName := range strings.Split(channel.Models, ",") {
			modelName = strings.TrimSpace(modelName)
			if modelName == "" {
				continue
			}
			if _, ok := seen[modelName]; ok {
				continue
			}
			seen[modelName] = struct{}{}
			models = append(models, modelName)
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    strings.Join(models, ","),
	})
	return
}
