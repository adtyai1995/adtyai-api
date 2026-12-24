package controller

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"

	"github.com/gin-gonic/gin"
)

// invalidModelMetaPage 在收成默认页之前拒绝非法分页。收成默认页会让「非法分页」看起来像第一页。
func invalidModelMetaPage(c *gin.Context) bool {
	for _, key := range []string{"p", "page_size", "ps", "size"} {
		raw := c.Query(key)
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return true
		}
	}
	return false
}

// GetAllModelsMeta 获取模型列表（分页）
func GetAllModelsMeta(c *gin.Context) {
	listModelsMeta(c, "", "")
}

// SearchModelsMeta 搜索模型列表
func SearchModelsMeta(c *gin.Context) {
	listModelsMeta(c, c.Query("keyword"), c.Query("vendor"))
}

func listModelsMeta(c *gin.Context, keyword, vendor string) {
	squareState := model.ModelSquareState(c.Query("square_state"))
	switch squareState {
	case "", model.ModelSquareVisible, model.ModelSquareUnavailable, model.ModelSquareHidden, model.ModelSquarePartial:
	default:
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid model square state"))
		return
	}

	// 分页校验对所有请求生效。它守护的是「负页码不许变成负 offset」，与是否按
	// square_state 过滤无关：只看 square_state 时才校验，等于不带的请求没有防线。
	if invalidModelMetaPage(c) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid pagination"))
		return
	}
	pageInfo := common.GetPageQuery(c)
	offset, limit := pageInfo.GetStartIdx(), pageInfo.GetPageSize()
	if squareState != "" {
		// Visibility depends on live channels and metadata rules. Filter the
		// enriched candidate set before counting and paginating the results.
		offset, limit = 0, -1
	}
	search := model.SearchModels
	if c.Query("include_channel_models") == "true" {
		search = model.SearchModelsWithChannels
	}
	modelsMeta, total, err := search(keyword, vendor, c.Query("status"), c.Query("sync_official"), offset, limit)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := enrichModels(modelsMeta); err != nil {
		common.ApiError(c, err)
		return
	}
	if squareState != "" {
		filtered := make([]*model.Model, 0, len(modelsMeta))
		for _, metadata := range modelsMeta {
			if metadata.SquareState == squareState {
				filtered = append(filtered, metadata)
			}
		}
		total = int64(len(filtered))
		start := len(filtered)
		if pageInfo.GetPage()-1 <= len(filtered)/pageInfo.GetPageSize() {
			start = (pageInfo.GetPage() - 1) * pageInfo.GetPageSize()
		}
		end := min(start+pageInfo.GetPageSize(), len(filtered))
		modelsMeta = filtered[start:end]
	}

	vendorCounts, _ := model.GetVendorModelCounts()
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(modelsMeta)
	common.ApiSuccess(c, gin.H{
		"items":         modelsMeta,
		"total":         total,
		"page":          pageInfo.GetPage(),
		"page_size":     pageInfo.GetPageSize(),
		"vendor_counts": vendorCounts,
	})
}

// GetModelMeta 根据 ID 获取单条模型信息
func GetModelMeta(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		common.ApiErrorT(c, "Invalid model ID")
		return
	}
	var m model.Model
	if err := model.DB.First(&m, id).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if err := enrichModels([]*model.Model{&m}); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, &m)
}

func writeModelMetaValidationError(c *gin.Context, err error) {
	if errors.Is(err, model.ErrModelContextInvalid) {
		common.ApiErrorT(c, "Context length must be between 0 and 100000000")
		return
	}
	if err != nil && strings.Contains(err.Error(), "catalog visibility") {
		common.ApiErrorT(c, "Invalid catalog visibility")
		return
	}
	common.ApiErrorT(c, "Invalid parameters")
}

// CreateModelMeta 新建模型
func CreateModelMeta(c *gin.Context) {
	if err := adtyAuthorizeAdminActions(c, authz.AdtyModelCreate); err != nil {
		denyAdtyAdminAction(c)
		return
	}
	var m model.Model
	if err := c.ShouldBindJSON(&m); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	m.Id = 0
	m.ModelName = strings.TrimSpace(m.ModelName)
	if m.ModelName == "" {
		common.ApiErrorT(c, "Model name cannot be empty")
		return
	}
	if m.Status == 0 {
		if err := adtyAuthorizeAdminActions(c, authz.AdtyModelCreate, authz.AdtyModelDelete); err != nil {
			denyAdtyAdminAction(c)
			return
		}
	}
	if err := model.ValidateMetadataValues(model.MetadataValues{Endpoints: m.Endpoints, Status: m.Status, NameRule: m.NameRule}); err != nil {
		writeModelMetaValidationError(c, err)
		return
	}
	if err := model.ValidateModelContextLength(m.ContextLength); err != nil {
		writeModelMetaValidationError(c, err)
		return
	}
	// 名称冲突检查
	if dup, err := model.IsModelNameDuplicated(0, m.ModelName); err != nil {
		common.ApiError(c, err)
		return
	} else if dup {
		common.ApiErrorT(c, "Model name already exists")
		return
	}

	if err := m.Insert(); err != nil {
		if errors.Is(err, model.ErrModelNameDuplicated) {
			common.ApiErrorT(c, "Model name already exists")
			return
		}
		common.ApiError(c, err)
		return
	}
	model.RefreshPricing()
	m.HasMetadata = m.Id > 0
	common.ApiSuccess(c, &m)
}

// UpdateModelMeta 更新模型
func UpdateModelMeta(c *gin.Context) {
	statusOnly := c.Query("status_only") == "true"

	var m model.Model
	if err := c.ShouldBindJSON(&m); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	m.ModelName = strings.TrimSpace(m.ModelName)
	if m.Id <= 0 {
		common.ApiErrorT(c, "Missing model ID")
		return
	}
	// 改元数据要「模型·编辑」；把目录里的模型撤成 status=0（下架）与删除是同一个
	// 业务动作——公开目录里看不到、也下不了单——所以要同一档权限（ISS-R4-0117 / R5-07）。
	if err := adtyAuthorizeAdminActions(c, adtyModelUpdatePermissions(m.Id, m.Status, statusOnly, m.ModelName, m.NameRule)...); err != nil {
		denyAdtyAdminAction(c)
		return
	}

	if statusOnly {
		if m.Status != 0 && m.Status != 1 {
			common.ApiErrorT(c, "Invalid catalog visibility")
			return
		}
		// 只更新状态，防止误清空其他字段
		if err := model.DB.Model(&model.Model{}).Where("id = ?", m.Id).Update("status", m.Status).Error; err != nil {
			common.ApiError(c, err)
			return
		}
	} else {
		if m.ModelName == "" {
			common.ApiErrorT(c, "Model name cannot be empty")
			return
		}
		if err := model.ValidateMetadataValues(model.MetadataValues{Endpoints: m.Endpoints, Status: m.Status, NameRule: m.NameRule}); err != nil {
			writeModelMetaValidationError(c, err)
			return
		}
		if err := model.ValidateModelContextLength(m.ContextLength); err != nil {
			writeModelMetaValidationError(c, err)
			return
		}
		// 名称冲突检查
		if dup, err := model.IsModelNameDuplicated(m.Id, m.ModelName); err != nil {
			common.ApiError(c, err)
			return
		} else if dup {
			common.ApiErrorT(c, "Model name already exists")
			return
		}

		if err := m.Update(); err != nil {
			if errors.Is(err, model.ErrModelNameDuplicated) {
				common.ApiErrorT(c, "Model name already exists")
				return
			}
			common.ApiError(c, err)
			return
		}
	}
	model.RefreshPricing()
	m.HasMetadata = m.Id > 0
	common.ApiSuccess(c, &m)
}

// adtyModelUpdatePermissions 是一次模型更新要的权限：编辑元数据要「模型·编辑」，
// 把还在目录里的模型撤成 status=0 还要「模型·删除」。
//
// 下架对用户的效果和删除一样（`FillModelSquareStates` 判成 hidden，公开目录里看不到、
// 也下不了单），所以两者按同一档授权（约定 D 第 1 条）。只让「请求里带了 status」
// 走删除也不行：`Model.Update` 是无条件写 status 的，整个请求体漏掉 status 字段
// （反序列化成 0）同样是下架。
func adtyModelUpdatePermissions(id, status int, statusOnly bool, modelName string, nameRule int) []authz.Permission {
	permissions := []authz.Permission{authz.AdtyModelWrite}
	if !adtyModelUpdateHides(id, status, statusOnly, modelName, nameRule) {
		return permissions
	}
	return append(permissions, authz.AdtyModelDelete)
}

// adtyModelUpdateHides 判断这次更新是不是一次新的下架（含把既有隐藏记录改名或改匹配规则以覆盖在售模型）。
func adtyModelUpdateHides(id, status int, statusOnly bool, modelName string, nameRule int) bool {
	if status != 0 {
		return false
	}
	var current model.Model
	if err := model.DB.Select("id", "status", "model_name", "name_rule").First(&current, id).Error; err != nil {
		return false
	}
	if current.Status != 0 {
		return true
	}
	if !statusOnly && (strings.TrimSpace(modelName) != strings.TrimSpace(current.ModelName) || nameRule != current.NameRule) {
		return true
	}
	return false
}

// DeleteModelMeta 删除模型
func DeleteModelMeta(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		common.ApiErrorT(c, "Invalid model ID")
		return
	}
	removeFromChannels, err := strconv.ParseBool(c.DefaultQuery("remove_from_channels", "false"))
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	removePricing, err := strconv.ParseBool(c.DefaultQuery("remove_pricing", "false"))
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if removePricing && c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Model pricing is managed by a super administrator"))
		return
	}
	permissions := []authz.Permission{authz.AdtyModelDelete}
	if removeFromChannels {
		permissions = append(permissions, authz.ChannelWrite)
	}
	if err := adtyAuthorizeAdminActions(c, permissions...); err != nil {
		denyAdtyAdminAction(c)
		return
	}
	if removePricing && middleware.RequireSecurityProof(c, service.AdtyModelPricingDeleteOperation([]int{id}, removeFromChannels)) == nil {
		return
	}
	result, err := model.DeleteModelMetadata([]int{id}, model.ModelDeleteOptions{
		RemoveFromChannels: removeFromChannels, RemovePricing: removePricing,
		CanBindTaskPlugin: canActWithPermission(c, authz.TaskPluginBind),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "model.delete", map[string]any{"model_ids": []int{id}, "remove_from_channels": removeFromChannels, "remove_pricing": removePricing, "updated_channels": result.UpdatedChannels})
	common.ApiSuccess(c, result)
}

func BatchDeleteModelMeta(c *gin.Context) {
	var request struct {
		ModelIDs           []int `json:"model_ids"`
		RemoveFromChannels bool  `json:"remove_from_channels"`
		RemovePricing      bool  `json:"remove_pricing"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if request.RemovePricing && c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Model pricing is managed by a super administrator"))
		return
	}
	permissions := []authz.Permission{authz.AdtyModelDelete}
	if request.RemoveFromChannels {
		permissions = append(permissions, authz.ChannelWrite)
	}
	if err := adtyAuthorizeAdminActions(c, permissions...); err != nil {
		denyAdtyAdminAction(c)
		return
	}
	if request.RemovePricing && middleware.RequireSecurityProof(c, service.AdtyModelPricingDeleteOperation(request.ModelIDs, request.RemoveFromChannels)) == nil {
		return
	}
	result, err := model.DeleteModelMetadata(request.ModelIDs, model.ModelDeleteOptions{
		RemoveFromChannels: request.RemoveFromChannels, RemovePricing: request.RemovePricing,
		CanBindTaskPlugin: canActWithPermission(c, authz.TaskPluginBind),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "model.delete_batch", map[string]any{"model_ids": request.ModelIDs, "remove_from_channels": request.RemoveFromChannels, "remove_pricing": request.RemovePricing, "updated_channels": result.UpdatedChannels})
	common.ApiSuccess(c, result)
}

// enrichModels keeps configured endpoints intact and derives connections from
// enabled routes, including hidden or unpriced models absent from the catalog.
func enrichModels(models []*model.Model) error {
	if len(models) == 0 {
		return nil
	}
	configured, err := model.GetConfiguredModelChannels()
	if err != nil {
		return err
	}
	for _, metadata := range models {
		if metadata == nil {
			continue
		}
		metadata.HasMetadata = metadata.Id > 0
		channelIDs := make(map[int]struct{})
		for name, ids := range configured {
			if metadata.MatchesName(name) {
				for _, id := range ids {
					channelIDs[id] = struct{}{}
				}
			}
		}
		metadata.ConfiguredChannelCount = len(channelIDs)
	}
	connections, err := model.GetModelConnections()
	if err != nil {
		return err
	}
	if err := model.FillModelSquareStates(models, configured, connections); err != nil {
		return err
	}
	for _, metadata := range models {
		if metadata == nil {
			continue
		}
		channels := make(map[int]model.BoundChannel)
		groups := make(map[string]bool)
		names := make(map[string]bool)
		endpoints := make(map[string]bool)
		quotas := make(map[int]bool)
		for _, connection := range connections {
			name := connection.Model
			if !metadata.MatchesName(name) {
				continue
			}
			names[name] = true
			groups[connection.Group] = true
			channels[connection.ChannelId] = model.BoundChannel{Name: connection.ChannelName, Type: connection.ChannelType}
			for _, endpoint := range model.GetModelSupportEndpointTypes(name) {
				endpoints[string(endpoint)] = true
			}
			for _, quota := range model.GetModelQuotaTypes(name) {
				quotas[quota] = true
			}
		}
		metadata.BoundChannels = nil
		metadata.EnableGroups = nil
		metadata.SupportedEndpoints = nil
		metadata.QuotaTypes = nil
		metadata.MatchedModels = nil
		for _, channel := range channels {
			metadata.BoundChannels = append(metadata.BoundChannels, channel)
		}
		sort.Slice(metadata.BoundChannels, func(i, j int) bool {
			a, b := metadata.BoundChannels[i], metadata.BoundChannels[j]
			if a.Name == b.Name {
				return a.Type < b.Type
			}
			return a.Name < b.Name
		})
		for group := range groups {
			metadata.EnableGroups = append(metadata.EnableGroups, group)
		}
		for endpoint := range endpoints {
			metadata.SupportedEndpoints = append(metadata.SupportedEndpoints, endpoint)
		}
		for quota := range quotas {
			metadata.QuotaTypes = append(metadata.QuotaTypes, quota)
		}
		sort.Strings(metadata.EnableGroups)
		sort.Strings(metadata.SupportedEndpoints)
		sort.Ints(metadata.QuotaTypes)
		if metadata.NameRule != model.NameRuleExact {
			for name := range names {
				metadata.MatchedModels = append(metadata.MatchedModels, name)
			}
			sort.Strings(metadata.MatchedModels)
			metadata.MatchedCount = len(names)
		} else if metadata.ContextLength == 0 {
			if resolved, err := model.ResolveModelContextLength(metadata.ModelName); err == nil && resolved > 0 {
				metadata.ContextLength = resolved
			}
		}
	}
	return nil
}
