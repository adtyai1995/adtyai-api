package controller

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func DeleteTaskPluginVersion(c *gin.Context) {
	key := strings.TrimSpace(c.Param("key"))
	version := strings.TrimSpace(c.Param("version"))
	if key == "" || version == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if middleware.RequireSecurityProof(c, service.TaskPluginVersionOperation("delete_version", key, version)) == nil {
		return
	}
	plugin, lookupErr := model.GetTaskPluginVersion(key, version)
	if lookupErr != nil {
		if errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Override plugin version not found; factory plugins cannot be deleted")
			return
		}
		common.SysError(common.LogText("failed to load task plugin version %s@%s: %s", key, version, lookupErr.Error()))
		common.ApiErrorT(c, "Operation failed")
		return
	}
	channels, inFlight, usageErr := model.GetTaskPluginUsage(key)
	if usageErr != nil {
		common.SysError(common.LogText("failed to check task plugin usage %s: %s", key, usageErr.Error()))
		common.ApiErrorT(c, "Operation failed")
		return
	}
	needsConfirm := inFlight > 0 || (plugin.Active && !taskPluginHasFactory(key) && len(channels) > 0)
	if needsConfirm && c.Query("force") != "true" {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Plugin is still in use"), gin.H{"data": gin.H{"channels": channels, "in_flight_count": inFlight}})
		return
	}
	if plugin.Active && c.Query("force") != "true" {
		versions, listErr := model.ListTaskPluginVersions(key)
		if listErr != nil {
			common.SysError(common.LogText("failed to list task plugin versions for delete preflight %s: %s", key, listErr.Error()))
			common.ApiErrorT(c, "Operation failed")
			return
		}
		var promoted *model.TaskPlugin
		for i := range versions {
			if versions[i].Version != version {
				promoted = &versions[i]
				break
			}
		}
		if promoted != nil {
			if promoted.Enabled {
				compiled, compileErr := jsplugin.NewRegistry().Register(string(promoted.Source), jsplugin.Options{Key: promoted.Key, Version: promoted.Version})
				if compileErr != nil {
					taskPluginCompileError(c, compileErr)
					return
				}
				if preflightErr := jsplugin.DefaultRegistry.PreflightCandidate(compiled); preflightErr != nil {
					common.ApiErrorT(c, "Plugin routing conflict: {{error}}", map[string]any{"error": preflightErr.Error()})
					return
				}
			}
		} else if taskPluginHasFactory(key) {
			if preflightErr := jsplugin.DefaultRegistry.PreflightFactoryKey(key); preflightErr != nil {
				common.ApiErrorT(c, "Plugin routing conflict: {{error}}", map[string]any{"error": preflightErr.Error()})
				return
			}
		}
	}
	_, err := model.DeleteTaskPluginVersion(key, version)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Override plugin version not found; factory plugins cannot be deleted")
			return
		}
		common.SysError(common.LogText("failed to delete task plugin version %s@%s: %s", key, version, err.Error()))
		common.ApiErrorT(c, "Operation failed")
		return
	}
	if err = syncTaskPluginsOnceContext(c.Request.Context()); err != nil {
		common.ApiError(c, err)
		return
	}
	taskPluginSyncState.Lock()
	compileError := taskPluginSyncState.errors[key]
	taskPluginSyncState.Unlock()
	if compileError != "" {
		common.ApiErrorT(c, "Plugin compilation failed: {{error}}", map[string]any{"error": compileError})
		return
	}
	if c.Query("force") != "true" {
		if routingErr := jsplugin.DefaultRegistry.RoutingErrors()[key]; routingErr != "" {
			common.ApiErrorT(c, "Plugin routing conflict: {{error}}", map[string]any{"error": routingErr})
			return
		}
	}
	var data any
	if plugin.Active {
		// Deleting the active version changes which plugin, if any, serves key.
		data = gin.H{"pricing_issues": taskPluginPricingIssues(key)}
	}
	common.ApiSuccess(c, data)
}

type taskPluginActivateRequest struct {
	Version string `json:"version" binding:"required"`
}

func ActivateTaskPlugin(c *gin.Context) {
	var request taskPluginActivateRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorT(c, "Invalid request parameters: {{error}}", map[string]any{"error": err.Error()})
		return
	}
	key := strings.TrimSpace(c.Param("key"))
	if key == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if middleware.RequireSecurityProof(c, service.TaskPluginVersionOperation("activate", key, request.Version)) == nil {
		return
	}
	versions, err := model.ListTaskPluginVersions(key)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var target *model.TaskPlugin
	for i := range versions {
		if versions[i].Version == request.Version {
			target = &versions[i]
			break
		}
	}
	if target == nil {
		common.ApiErrorT(c, "Plugin version not found")
		return
	}
	compiled, err := jsplugin.NewRegistry().Register(string(target.Source), jsplugin.Options{Key: target.Key, Version: target.Version})
	if err != nil {
		taskPluginCompileError(c, err)
		return
	}
	if target.Enabled && c.Query("force") != "true" {
		if err = jsplugin.DefaultRegistry.PreflightCandidate(compiled); err != nil {
			common.ApiErrorT(c, "Plugin routing conflict: {{error}}", map[string]any{"error": err.Error()})
			return
		}
	}
	if current, ok := jsplugin.DefaultRegistry.Generation().Get(target.Key); ok && current != nil {
		jsplugin.DefaultRegistry.CacheVersion(current)
	}
	jsplugin.DefaultRegistry.CacheVersion(compiled)
	if err = model.ActivateTaskPlugin(target.Key, target.Version); err != nil {
		common.ApiError(c, err)
		return
	}
	if err = syncTaskPluginsOnceContext(c.Request.Context()); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"pricing_issues": taskPluginPricingIssues(target.Key)})
}

type taskPluginStatusRequest struct {
	Enabled *bool `json:"enabled" binding:"required"`
}

func SetTaskPluginStatus(c *gin.Context) {
	var request taskPluginStatusRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.Enabled == nil {
		common.ApiErrorT(c, "Plugin enabled status is required")
		return
	}
	key := strings.TrimSpace(c.Param("key"))
	if key == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if middleware.RequireSecurityProof(c, service.TaskPluginWriteOperation("status", key)) == nil {
		return
	}
	disabledChannels := 0
	unboundChannels := 0
	type disabledChannelRollback struct {
		id     int
		status int
	}
	type unboundChannelRollback struct {
		id             int
		restorePrimary bool
		restoreExtend  bool
	}
	var rolledBackDisabled []disabledChannelRollback
	var rolledBackUnbound []unboundChannelRollback
	restoreCascadedChannels := func() {
		for _, item := range rolledBackDisabled {
			_, _ = model.UpdateChannelStatusWithError(item.id, "", item.status, "rollback failed task plugin status change")
		}
		for _, item := range rolledBackUnbound {
			_ = model.RestoreTaskPluginBinding(item.id, key, item.restorePrimary, item.restoreExtend)
		}
		if len(rolledBackDisabled) > 0 || len(rolledBackUnbound) > 0 {
			_ = model.RefreshChannelCache()
			model.InvalidatePricingCache()
		}
	}
	defer func() {
		if unboundChannels > 0 || disabledChannels > 0 {
			_ = model.RefreshChannelCache()
		}
	}()
	if !*request.Enabled {
		channels, inFlight, usageErr := model.GetTaskPluginUsage(key)
		if usageErr != nil {
			common.ApiError(c, usageErr)
			return
		}
		cascade := c.Query("cascade") == "true"
		force := c.Query("force") == "true"
		if (len(channels) > 0 && !cascade) || (inFlight > 0 && !force) {
			common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Plugin is still in use"), gin.H{"data": gin.H{"channels": channels, "in_flight_count": inFlight}})
			return
		}
		if cascade {
			for _, channel := range channels {
				if channel.Type == constant.ChannelTypeNewAPI {
					// A gateway channel also carries ordinary traffic, so the
					// cascade only drops this plugin from its bindings.
					removedPrimary, removedExtend, unbound, unbindErr := model.UnbindTaskPluginWithRollback(channel.Id, key)
					if unbindErr != nil {
						restoreCascadedChannels()
						common.ApiError(c, unbindErr)
						return
					}
					if unbound {
						unboundChannels++
						rolledBackUnbound = append(rolledBackUnbound, unboundChannelRollback{
							id:             channel.Id,
							restorePrimary: removedPrimary,
							restoreExtend:  removedExtend,
						})
					}
					continue
				}
				changed, statusErr := model.UpdateChannelStatusWithError(channel.Id, "", common.ChannelStatusManuallyDisabled, "task plugin disabled")
				if statusErr != nil {
					restoreCascadedChannels()
					common.ApiError(c, statusErr)
					return
				}
				if changed {
					disabledChannels++
					rolledBackDisabled = append(rolledBackDisabled, disabledChannelRollback{id: channel.Id, status: common.ChannelStatusEnabled})
				}
			}
		}
	}
	activeOverride, lookupErr := model.GetTaskPluginVersion(key, "")
	hasActiveOverride := lookupErr == nil
	if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
		restoreCascadedChannels()
		common.ApiError(c, lookupErr)
		return
	}
	if *request.Enabled && c.Query("force") != "true" {
		if hasActiveOverride {
			compiled, compileErr := jsplugin.NewRegistry().Register(string(activeOverride.Source), jsplugin.Options{Key: activeOverride.Key, Version: activeOverride.Version})
			if compileErr != nil {
				restoreCascadedChannels()
				taskPluginCompileError(c, compileErr)
				return
			}
			if preflightErr := jsplugin.DefaultRegistry.PreflightCandidate(compiled); preflightErr != nil {
				restoreCascadedChannels()
				common.ApiErrorT(c, "Plugin routing conflict: {{error}}", map[string]any{"error": preflightErr.Error()})
				return
			}
		} else if taskPluginFactoryRegistered(key) {
			if preflightErr := jsplugin.DefaultRegistry.PreflightFactoryKey(key); preflightErr != nil {
				restoreCascadedChannels()
				common.ApiErrorT(c, "Plugin routing conflict: {{error}}", map[string]any{"error": preflightErr.Error()})
				return
			}
		}
	}
	response := gin.H{"plugin_enabled": *request.Enabled, "disabled_channels": disabledChannels, "unbound_channels": unboundChannels}
	var restoreFactoryOption func()
	// Switching a key off must silence every layer that can serve it. The
	// factory built-in goes into the disabled set even when an override row
	// exists; otherwise the built-in would keep routing the same models (and
	// blocking same-model uploads) right after the administrator disabled the
	// plugin. Switching on reverses both layers.
	if taskPluginFactoryRegistered(key) {
		previousKeys := setting.GetTaskPluginDisabledFactoryKeys()
		previousEncoded, err := setting.EncodeTaskPluginDisabledFactoryKeys(previousKeys)
		if err != nil {
			restoreCascadedChannels()
			common.ApiError(c, err)
			return
		}
		var existingOption model.Option
		hadOptionRow := model.DB != nil && model.DB.Where(&model.Option{Key: setting.TaskPluginDisabledFactoryKeysKey}).First(&existingOption).Error == nil

		keys := previousKeys
		if *request.Enabled {
			next := make([]string, 0, len(keys))
			for _, item := range keys {
				if item != key {
					next = append(next, item)
				}
			}
			keys = next
		} else {
			keys = append(append([]string{}, keys...), key)
		}
		encoded, err := setting.EncodeTaskPluginDisabledFactoryKeys(keys)
		if err != nil {
			restoreCascadedChannels()
			common.ApiError(c, err)
			return
		}
		if err = model.UpdateOption(setting.TaskPluginDisabledFactoryKeysKey, encoded); err != nil {
			restoreCascadedChannels()
			common.ApiError(c, err)
			return
		}
		restoreFactoryOption = func() {
			if hadOptionRow {
				_ = model.DB.Model(&model.Option{}).Where(&model.Option{Key: setting.TaskPluginDisabledFactoryKeysKey}).Update("value", existingOption.Value).Error
				restored := setting.ParseTaskPluginDisabledFactoryKeys(existingOption.Value)
				_ = setting.SetTaskPluginDisabledFactoryKeysOption(restored)
				jsplugin.DefaultRegistry.SetDisabledFactoryKeys(restored)
				return
			}
			if model.DB != nil {
				_ = model.DB.Where(&model.Option{Key: setting.TaskPluginDisabledFactoryKeysKey}).Delete(&model.Option{}).Error
			}
			restored := setting.ParseTaskPluginDisabledFactoryKeys(previousEncoded)
			_ = setting.SetTaskPluginDisabledFactoryKeysOption(restored)
			jsplugin.DefaultRegistry.SetDisabledFactoryKeys(restored)
		}
		if !hasActiveOverride {
			if *request.Enabled && c.Query("force") != "true" {
				if rebuildErr := jsplugin.DefaultRegistry.LastRebuildError(); rebuildErr != "" {
					restoreFactoryOption()
					restoreCascadedChannels()
					common.ApiErrorT(c, "Plugin routing conflict: {{error}}", map[string]any{"error": rebuildErr})
					return
				}
				if routingErr := jsplugin.DefaultRegistry.RoutingErrors()[key]; routingErr != "" {
					restoreFactoryOption()
					restoreCascadedChannels()
					common.ApiErrorT(c, "Plugin routing conflict: {{error}}", map[string]any{"error": routingErr})
					return
				}
			}
			invalidateTaskPluginOptionsCache()
			if *request.Enabled {
				response["pricing_issues"] = taskPluginPricingIssues(key)
			}
			common.ApiSuccess(c, response)
			return
		}
	}
	previousOverrideEnabled := false
	if activeOverride != nil {
		previousOverrideEnabled = activeOverride.Enabled
	}
	if err := model.SetTaskPluginEnabled(key, *request.Enabled); err != nil {
		if restoreFactoryOption != nil {
			restoreFactoryOption()
		}
		restoreCascadedChannels()
		common.ApiError(c, err)
		return
	}
	if err := syncTaskPluginsOnceContext(c.Request.Context()); err != nil {
		_ = model.SetTaskPluginEnabled(key, previousOverrideEnabled)
		if restoreFactoryOption != nil {
			restoreFactoryOption()
		}
		restoreCascadedChannels()
		common.ApiError(c, err)
		return
	}
	if *request.Enabled {
		response["pricing_issues"] = taskPluginPricingIssues(key)
	}
	common.ApiSuccess(c, response)
}

func taskPluginFactoryRegistered(key string) bool {
	snapshot := jsplugin.DefaultRegistry.Snapshot()
	for _, meta := range snapshot.Factory {
		if meta.Key == key {
			return true
		}
	}
	return false
}

func taskPluginHasFactory(key string) bool {
	if !taskPluginFactoryRegistered(key) || setting.IsTaskPluginFactoryDisabled(key) {
		return false
	}
	snapshot := jsplugin.DefaultRegistry.Snapshot()
	for _, disabled := range snapshot.DisabledFactory {
		if disabled == key {
			return false
		}
	}
	return true
}

// taskPluginPricingIssues lists, after the registry sync, the task model prices
// the plugin serving key cannot charge. The plugin change is already saved, so
// a failed read only drops the notice; the model pricing page still shows them.
func taskPluginPricingIssues(key string) []model.ModelPricingIssue {
	issues, err := model.GetModelPricingIssues(key)
	if err != nil {
		common.SysError(common.LogText("read pricing issues of task plugin %s: %v", key, err))
		return nil
	}
	return issues
}
