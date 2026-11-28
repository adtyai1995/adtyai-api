package controller

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

const maxChannelBatchSize = 500

type ChannelTag struct {
	Tag            string  `json:"tag"`
	NewTag         *string `json:"new_tag"`
	Priority       *int64  `json:"priority"`
	Weight         *uint   `json:"weight"`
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
	_ = model.RefreshChannelCache()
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
	_ = model.RefreshChannelCache()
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
		if taggedChannels[i].Type == constant.ChannelTypeTaskPlugin || len(taggedChannels[i].GetSetting().TaskPluginBindings()) > 0 {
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
		if trimmed != "" {
			var parsed map[string]any
			if err := common.Unmarshal([]byte(trimmed), &parsed); err != nil || parsed == nil {
				common.ApiErrorT(c, "Parameter override must be valid JSON format")
				return
			}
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
	err = model.EditChannelByTag(channelTag.Tag, channelTag.NewTag, channelTag.ModelMapping, channelTag.Models, channelTag.Groups, channelTag.Priority, channelTag.Weight, channelTag.ParamOverride, channelTag.HeaderOverride)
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
	changedCount := 0
	var disabledIDs []int
	defer func() {
		if changedCount > 0 {
			_ = model.RefreshChannelCache()
			model.InvalidatePricingCache()
		}
		if len(disabledIDs) > 0 {
			closeActiveChannelWebSockets(disabledIDs)
		}
	}()
	for _, id := range req.Ids {
		changed, err := model.UpdateChannelStatusWithError(id, "", req.Status, "manual batch operation")
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if changed {
			changedCount++
			if req.Status != common.ChannelStatusEnabled {
				disabledIDs = append(disabledIDs, id)
			}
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

func BatchSetChannelTag(c *gin.Context) {
	channelBatch := ChannelBatch{}
	err := c.ShouldBindJSON(&channelBatch)
	if err != nil || len(channelBatch.Ids) == 0 || len(channelBatch.Ids) > maxChannelBatchSize {
		common.ApiErrorT(c, "Invalid parameters")
		return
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
