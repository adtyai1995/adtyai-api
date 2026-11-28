package jsplugin

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/logger"
)

func (r *Registry) recordVersionLocked(plugin *LoadedPlugin) {
	if plugin == nil || plugin.Meta.Key == "" || plugin.Meta.Version == "" {
		return
	}
	if r.versions == nil {
		r.versions = make(map[string]*cachedPluginVersion)
	}
	key := plugin.Meta.Key + "@" + plugin.Meta.Version
	entry, exists := r.versions[key]
	if !exists || entry == nil {
		entry = &cachedPluginVersion{}
		r.versions[key] = entry
	}
	entry.plugin = plugin
	entry.lastUsed.Store(r.versionUseSeq.Add(1))
}

func (r *Registry) evictUnusedVersionsLocked(generation *RoutingGeneration, activeOverride map[string]*LoadedPlugin) {
	if len(r.versions) <= maxCachedPluginVersions {
		return
	}
	pinned := make(map[string]struct{}, len(r.factory)+len(r.override)+len(activeOverride))
	mark := func(plugin *LoadedPlugin) {
		if plugin != nil && plugin.Meta.Key != "" && plugin.Meta.Version != "" {
			pinned[plugin.Meta.Key+"@"+plugin.Meta.Version] = struct{}{}
		}
	}
	for _, plugin := range r.factory {
		mark(plugin)
	}
	for _, plugin := range r.override {
		mark(plugin)
	}
	for _, plugin := range r.activeOverride {
		mark(plugin)
	}
	for _, plugin := range activeOverride {
		mark(plugin)
	}
	if current := r.generation.Load(); current != nil {
		for _, plugin := range current.plugins {
			mark(plugin)
		}
	}
	if generation != nil {
		for _, plugin := range generation.plugins {
			mark(plugin)
		}
	}
	for len(r.versions) > maxCachedPluginVersions {
		var oldestKey string
		var oldestUse uint64
		found := false
		for key, entry := range r.versions {
			if _, keep := pinned[key]; keep {
				continue
			}
			used := uint64(0)
			if entry != nil {
				used = entry.lastUsed.Load()
			}
			if !found || used < oldestUse {
				oldestKey = key
				oldestUse = used
				found = true
			}
		}
		if !found {
			break
		}
		delete(r.versions, oldestKey)
	}
}


func (r *Registry) prepareGeneration(
	factory, override map[string]*LoadedPlugin,
	enabled bool,
	tolerateConflicts bool,
	retainCurrent map[string]struct{},
) (*RoutingGeneration, map[string]string, error) {
	if !enabled {
		factory = map[string]*LoadedPlugin{}
		override = map[string]*LoadedPlugin{}
	}
	current := r.generation.Load()
	number := uint64(1)
	if current != nil {
		number = current.Number + 1
	}
	var (
		generation    *RoutingGeneration
		routingErrors map[string]string
		err           error
	)
	if tolerateConflicts {
		generation, routingErrors, err = buildRoutingGenerationAdmitting(factory, override, number, current, retainCurrent)
	} else {
		generation, err = buildRoutingGeneration(factory, override, number)
		routingErrors = make(map[string]string)
	}
	if err != nil {
		return nil, nil, err
	}
	generation.enabled = enabled
	// The preparer decides admission by whether a key is built in, which the
	// filtered factory passed here no longer tells for a switched-off key.
	generation.factoryKeys = pluginMapKeys(r.factory)
	for key := range factory {
		generation.factoryKeys[key] = struct{}{}
	}
	if r.preparer != nil {
		prepared, prepareErr := r.preparer(generation, current)
		if prepareErr != nil {
			return nil, nil, prepareErr
		}
		if prepared.Generation == nil {
			return nil, nil, fmt.Errorf("routing generation preparer returned a nil generation")
		}
		if prepared.Generation.Number != generation.Number {
			return nil, nil, fmt.Errorf("routing generation preparer changed generation number from %d to %d", generation.Number, prepared.Generation.Number)
		}
		generation = prepared.Generation
		generation.enabled = enabled
		maps.Copy(routingErrors, prepared.Errors)
	}
	return generation, routingErrors, nil
}

func (r *Registry) publishGeneration(
	generation *RoutingGeneration,
	routingErrors map[string]string,
	activeOverride map[string]*LoadedPlugin,
) {
	for _, plugin := range r.factory {
		r.recordVersionLocked(plugin)
	}
	for _, plugin := range r.override {
		r.recordVersionLocked(plugin)
	}
	for _, plugin := range activeOverride {
		r.recordVersionLocked(plugin)
	}
	if generation != nil {
		for _, plugin := range generation.plugins {
			r.recordVersionLocked(plugin)
		}
	}
	r.evictUnusedVersionsLocked(generation, activeOverride)
	previous := r.generation.Load()
	var previousNumber uint64
	if previous != nil {
		previousNumber = previous.Number
	}
	r.routingErrors = routingErrors
	r.activeOverride = activeOverride
	r.lastRebuildErr = ""
	status := "success"
	if len(routingErrors) > 0 {
		status = "partial"
	}
	r.lastRebuild = RoutingRebuildOutcome{
		Status:      status,
		AttemptedAt: time.Now(),
		Generation:  generation.Number,
	}
	r.generation.Store(generation)
	r.masterEnabled.Store(generation.enabled)
	logger.LogDebug(
		context.Background(),
		"task_plugin subsystem=registry event=publish previous_generation=%d generation=%d status=%q plugins=%d routes=%d endpoint_bindings=%d channel_types=%d active_overrides=%d rejected=%d",
		previousNumber,
		generation.Number,
		status,
		len(generation.plugins),
		len(generation.routes),
		len(generation.protocolIndex),
		len(generation.byChannelType),
		len(activeOverride),
		len(routingErrors),
	)
	if len(routingErrors) > 0 {
		keys := make([]string, 0, len(routingErrors))
		for key := range routingErrors {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			logger.LogDebug(
				context.Background(),
				"task_plugin subsystem=registry event=plugin_rejected generation=%d plugin=%q reason=generation_admission_failed admission_reason=%q",
				generation.Number,
				key,
				taskPluginRoutingDebugReason(routingErrors[key]),
			)
		}
	}
}

func (r *Registry) recordRebuildFailure(err error) {
	r.lastRebuildErr = err.Error()
	generation := r.generation.Load()
	var generationNumber uint64
	if generation != nil {
		generationNumber = generation.Number
	}
	r.lastRebuild = RoutingRebuildOutcome{
		Status:      "failed",
		AttemptedAt: time.Now(),
		Generation:  generationNumber,
		Error:       err.Error(),
	}
	logger.LogDebug(
		context.Background(),
		"task_plugin subsystem=registry event=publish_failed retained_generation=%d retained_generation_active=true reason=%q",
		generationNumber,
		taskPluginRoutingDebugReason(err.Error()),
	)
}

func taskPluginRoutingDebugReason(message string) string {
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "channeltype"), strings.Contains(lower, "channel type"):
		return "channel_type_conflict"
	case strings.Contains(lower, "endpoint"):
		return "endpoint_conflict"
	case strings.Contains(lower, "inner gin"), strings.Contains(lower, "rebuilding public routes"):
		return "inner_router_build_failed"
	case strings.Contains(lower, "trusted prox"):
		return "trusted_proxy_configuration_failed"
	case strings.Contains(lower, "route"):
		return "route_conflict"
	case strings.Contains(lower, "nil generation"), strings.Contains(lower, "generation number"):
		return "invalid_prepared_generation"
	default:
		return "generation_rebuild_failed"
	}
}


func filterDisabledFactory(factory map[string]*LoadedPlugin, disabled map[string]struct{}) map[string]*LoadedPlugin {
	if len(disabled) == 0 {
		return factory
	}
	filtered := make(map[string]*LoadedPlugin, len(factory))
	for key, plugin := range factory {
		if _, skip := disabled[key]; skip {
			continue
		}
		filtered[key] = plugin
	}
	return filtered
}

func clonePluginMap(source map[string]*LoadedPlugin) map[string]*LoadedPlugin {
	clone := make(map[string]*LoadedPlugin, len(source))
	maps.Copy(clone, source)
	return clone
}

func samePluginMap(left, right map[string]*LoadedPlugin) bool {
	if len(left) != len(right) {
		return false
	}
	for key, plugin := range left {
		if right[key] != plugin {
			return false
		}
	}
	return true
}

func pluginMapKeys(plugins map[string]*LoadedPlugin) map[string]struct{} {
	keys := make(map[string]struct{}, len(plugins))
	for key := range plugins {
		keys[key] = struct{}{}
	}
	return keys
}

func (r *Registry) resolveActiveOverrides(
	generation *RoutingGeneration,
	override map[string]*LoadedPlugin,
) map[string]*LoadedPlugin {
	active := make(map[string]*LoadedPlugin)
	for _, plugin := range generation.plugins {
		desired, hasOverride := override[plugin.Meta.Key]
		if !hasOverride {
			continue
		}
		if plugin == desired || plugin == r.activeOverride[plugin.Meta.Key] {
			active[plugin.Meta.Key] = plugin
		}
	}
	return active
}

