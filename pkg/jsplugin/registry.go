package jsplugin

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const APIVersion1 = 1

const (
	maxLocalizedTextLocales       = 16
	maxMetaDescriptionRunes       = 512
	maxUsageFieldDescriptionRunes = 256
	maxCachedPluginVersions       = 64
)

var websiteHostLabelPattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

var pluginKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
var pluginVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
var localeTagPattern = regexp.MustCompile(`^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,8})*$`)

// ValidPluginKey checks the canonical identifier accepted by plugin manifests.
func ValidPluginKey(key string) bool {
	return len(key) <= 30 && pluginKeyPattern.MatchString(key)
}

// LocalizedText is locale-keyed display copy. Plugin source may use a bare
// string (normalized to {"en": s}) or a map that must include "en". API
// responses always emit an object.
type LocalizedText map[string]string

func (t LocalizedText) MarshalJSON() ([]byte, error) {
	if t == nil {
		return common.Marshal(map[string]string{})
	}
	return common.Marshal(map[string]string(t))
}

func (t *LocalizedText) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*t = nil
		return nil
	}
	switch trimmed[0] {
	case '"':
		var text string
		if err := common.Unmarshal(data, &text); err != nil {
			return err
		}
		*t = LocalizedText{"en": text}
		return nil
	case '{':
		var object map[string]string
		if err := common.Unmarshal(data, &object); err != nil {
			return err
		}
		*t = LocalizedText(object)
		return nil
	default:
		return fmt.Errorf("localized text must be a string or object")
	}
}

type Meta struct {
	RequiredCapabilities []string                    `json:"requiredCapabilities,omitempty"`
	SubmitResponseTypes  []string                    `json:"submitResponseTypes,omitempty"`
	SortPriority         int                         `json:"sortPriority,omitempty"`
	Website              string                      `json:"website,omitempty"`
	APIVersion           int                         `json:"apiVersion"`
	Key                  string                      `json:"key"`
	Name                 string                      `json:"name"`
	Icon                 string                      `json:"icon,omitempty"`
	Description          LocalizedText               `json:"description,omitempty"`
	Version              string                      `json:"version"`
	Author               AuthorMeta                  `json:"author"`
	BaseURL              string                      `json:"baseUrl,omitempty"`
	ChannelTypes         []int                       `json:"channelTypes,omitempty"`
	Models               []string                    `json:"models"`
	FetchMode            string                      `json:"fetchMode"`
	AllowedHosts         []string                    `json:"allowedHosts"`
	Upstreams            []string                    `json:"upstreams,omitempty"`
	Routes               []Route                     `json:"routes"`
	Protocols            []ProtocolClaim             `json:"protocols"`
	UsageSchema          map[string]UsageFieldSchema `json:"usageSchema,omitempty"`
	UsageExamples        []UsageExample              `json:"usageExamples,omitempty"`
	UsageProfiles        []UsageProfile              `json:"usageProfiles,omitempty"`
	Auth                 AuthMeta                    `json:"auth"`
}

// Upstream kinds a plugin driver can address. Every driver speaks to its
// vendor; a driver that also builds its own native-route URLs when the channel
// points at another New API gateway declares UpstreamKindNewAPI in
// meta.upstreams, which is what makes it bindable to a type-60 channel.
const (
	UpstreamKindVendor = "vendor"
	UpstreamKindNewAPI = "new_api"
)

// SupportsUpstream reports whether the driver handles channels of the given
// upstream kind. The vendor kind is implied for every plugin.
func (m Meta) SupportsUpstream(kind string) bool {
	return kind == UpstreamKindVendor || slices.Contains(m.Upstreams, kind)
}

// PreservesJSONOrder reports whether the plugin declared json-order@1: its
// hooks receive JSON request bodies with members in the order the client sent
// them, and its JSON request bodies go upstream as JSON.stringify writes them.
// Other plugins keep the cheaper Go-map path, whose members enumerate sorted.
func (m Meta) PreservesJSONOrder() bool {
	return slices.Contains(m.RequiredCapabilities, CapabilityJSONOrder)
}

// JSONTextMember names the member of a hook result (a decoded requestBody, a
// request descriptor's body) that the host also takes as JSON text, for a
// plugin that preserves JSON order; it is empty for other plugins.
func (m Meta) JSONTextMember(member string) string {
	if !m.PreservesJSONOrder() {
		return ""
	}
	return member
}

// UsageProfile replaces the plugin's default usage metadata for its models.
type UsageProfile struct {
	Models   []string                    `json:"models"`
	Schema   map[string]UsageFieldSchema `json:"schema"`
	Examples []UsageExample              `json:"examples,omitempty"`
}

// UsageForModel returns read-only usage metadata for a declared model. Aliases
// must be resolved by the host first; an unknown or ambiguous model uses the
// plugin defaults. Profile examples never inherit the default examples.
func (m Meta) UsageForModel(model string) (map[string]UsageFieldSchema, []UsageExample) {
	return m.UsageForModels(model)
}

// UsageForModels returns the usage metadata of the first candidate that a
// profile declares. Runtime callers pass the final upstream model before the
// client-facing model, so a channel mapping that sends a declared model to a
// vendor endpoint ID keeps the declared model's profile. When no candidate is
// profiled, the plugin defaults apply.
func (m Meta) UsageForModels(models ...string) (map[string]UsageFieldSchema, []UsageExample) {
	for _, model := range models {
		folded := asciiFold(model)
		for _, profile := range m.UsageProfiles {
			for _, declared := range profile.Models {
				if asciiFold(declared) == folded {
					return profile.Schema, profile.Examples
				}
			}
		}
	}
	return m.UsageSchema, m.UsageExamples
}

// ProtocolSupports reports whether the named protocol claim includes mode.
func (m Meta) ProtocolSupports(protocol, mode string) bool {
	for _, claim := range m.Protocols {
		if claim.Name == protocol {
			return slices.Contains(claim.Supports, mode)
		}
	}
	return false
}

// UsageExample is a display-only pricing sample: a labeled complete vector
// over usageSchema. It never participates in billing.
type UsageExample struct {
	Label string         `json:"label"`
	Facts map[string]any `json:"facts"`
}

type AuthorMeta struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

type AuthMeta struct {
	Type string `json:"type"`
}

// UsageFieldSchema declares how one usage fact is validated before it can
// influence billing. Numeric facts use one of the host-owned canonical units;
// boolean facts are flags; enum facts constrain non-numeric pricing selectors.
type UsageFieldSchema struct {
	Type        string                   `json:"type,omitempty"`
	Unit        string                   `json:"unit,omitempty"`
	UnitLabel   LocalizedText            `json:"unitLabel,omitempty"`
	Enum        []string                 `json:"enum,omitempty"`
	Description LocalizedText            `json:"description,omitempty"`
	EnumLabels  map[string]LocalizedText `json:"enumLabels,omitempty"`
}

type LoadedPlugin struct {
	Meta       Meta
	Engine     *Engine
	source     string
	registered *Registry
}

// MatchesSource lets pinned lookups reuse a compilation only for the bytes
// currently stored under that key and version.
func (p *LoadedPlugin) MatchesSource(source string) bool { return p != nil && p.source == source }

func (p *LoadedPlugin) SameSource(other *LoadedPlugin) bool {
	return other != nil && p.MatchesSource(other.source)
}

// RegisteredVersion excludes previously cached database overrides. Deleting
// a row must not resurrect its compiled code after a registry refresh.
func (r *Registry) RegisteredVersion(key, version string) (*LoadedPlugin, bool) {
	if p, ok := r.FactoryPlugin(key); ok && p.Meta.Version == version {
		return p, true
	}
	if p, ok := r.GetVersion(key, version); ok && p.registered == r {
		return p, true
	}
	return nil, false
}

// UsesSubmitEventDelta reports whether SSE submissions go through
// parseSubmitEventDelta: the plugin declares submit-sse-delta@1, or exports
// parseSubmitEventDelta without parseSubmitEvent. A plugin that exports both
// and declares nothing keeps the snapshot hook, as before.
func UsesSubmitEventDelta(meta Meta, engine *Engine) bool {
	return slices.Contains(meta.RequiredCapabilities, CapabilitySubmitSSEDelta) ||
		engine.HasExport("parseSubmitEventDelta") && !engine.HasExport("parseSubmitEvent")
}

// RegistrySnapshot is a read-only copy of the metadata currently stored in
// each registry layer.
type RegistrySnapshot struct {
	Factory         []Meta
	Override        []Meta
	DisabledFactory []string
}

type PreparedRoutingGeneration struct {
	Generation *RoutingGeneration
	Errors     map[string]string
}

type RoutingRebuildOutcome struct {
	Status      string    `json:"status"`
	AttemptedAt time.Time `json:"attempted_at"`
	Generation  uint64    `json:"generation"`
	Error       string    `json:"error,omitempty"`
}

type RoutingStatus struct {
	Generation  *RoutingGeneration
	LastRebuild RoutingRebuildOutcome
	Errors      map[string]string
}

type RoutingGenerationPreparer func(candidate, current *RoutingGeneration) (PreparedRoutingGeneration, error)

type cachedPluginVersion struct {
	plugin   *LoadedPlugin
	lastUsed atomic.Uint64
}

type Registry struct {
	mu              sync.RWMutex
	factory         map[string]*LoadedPlugin
	override        map[string]*LoadedPlugin
	activeOverride  map[string]*LoadedPlugin
	versions        map[string]*cachedPluginVersion
	versionUseSeq   atomic.Uint64
	disabledFactory map[string]struct{}
	masterEnabled   atomic.Bool
	generation      atomic.Pointer[RoutingGeneration]
	preparer        RoutingGenerationPreparer
	routingErrors   map[string]string
	lastRebuildErr  string
	lastRebuild     RoutingRebuildOutcome
}

func NewRegistry() *Registry {
	registry := &Registry{
		factory:        make(map[string]*LoadedPlugin),
		override:       make(map[string]*LoadedPlugin),
		activeOverride: make(map[string]*LoadedPlugin),
		versions:       make(map[string]*cachedPluginVersion),
		routingErrors:  make(map[string]string),
	}
	registry.masterEnabled.Store(true)
	generation, _ := buildRoutingGeneration(registry.factory, registry.override, 0)
	generation.enabled = true
	registry.generation.Store(generation)
	registry.lastRebuild = RoutingRebuildOutcome{
		Status:      "success",
		AttemptedAt: generation.PublishedAt,
		Generation:  generation.Number,
	}
	return registry
}

var DefaultRegistry = NewRegistry()

func (r *Registry) Get(platform string) (*LoadedPlugin, bool) {
	return r.Generation().Get(platform)
}

func (r *Registry) CacheVersion(plugin *LoadedPlugin) {
	if plugin == nil || plugin.Meta.Key == "" || plugin.Meta.Version == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recordVersionLocked(plugin)
	r.evictUnusedVersionsLocked(r.generation.Load(), r.activeOverride)
}

func (r *Registry) GetVersion(key, version string) (*LoadedPlugin, bool) {
	if key == "" || version == "" {
		return nil, false
	}
	if gen := r.Generation(); gen != nil {
		if plugin, ok := gen.Get(key); ok && plugin != nil && plugin.Meta.Version == version {
			return plugin, true
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.versions != nil {
		if entry, ok := r.versions[key+"@"+version]; ok && entry != nil && entry.plugin != nil {
			entry.lastUsed.Store(r.versionUseSeq.Add(1))
			return entry.plugin, true
		}
	}
	if plugin, ok := r.override[key]; ok && plugin != nil && plugin.Meta.Version == version {
		return plugin, true
	}
	if plugin, ok := r.factory[key]; ok && plugin != nil && plugin.Meta.Version == version {
		return plugin, true
	}
	return nil, false
}

func (r *Registry) GetByChannelType(channelType int) (*LoadedPlugin, bool) {
	return r.Generation().GetByChannelType(channelType)
}

// Enabled reports the master switch position. When false the published
// routing generation contains no plugins regardless of the other layers.
func (r *Registry) Enabled() bool {
	if gen := r.generation.Load(); gen != nil {
		return gen.enabled
	}
	return r.masterEnabled.Load()
}

func (r *Registry) SetEnabled(enabled bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.masterEnabled.Load() == enabled {
		return nil
	}
	var retainCurrent map[string]struct{}
	if enabled {
		retainCurrent = pluginMapKeys(r.override)
	}
	generation, routingErrors, err := r.prepareGeneration(filterDisabledFactory(r.factory, r.disabledFactory), r.override, enabled, true, retainCurrent)
	if err != nil {
		r.recordRebuildFailure(err)
		return err
	}
	r.publishGeneration(generation, routingErrors, r.resolveActiveOverrides(generation, r.override))
	return nil
}

func (r *Registry) SetDisabledFactoryKeys(keys []string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	next := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		next[key] = struct{}{}
	}
	if len(next) == len(r.disabledFactory) {
		same := true
		for key := range next {
			if _, ok := r.disabledFactory[key]; !ok {
				same = false
				break
			}
		}
		if same {
			return
		}
	}

	retainCurrent := pluginMapKeys(r.override)
	generation, routingErrors, err := r.prepareGeneration(filterDisabledFactory(r.factory, next), r.override, r.masterEnabled.Load(), true, retainCurrent)
	if err != nil {
		r.recordRebuildFailure(err)
		return
	}
	r.disabledFactory = next
	r.publishGeneration(generation, routingErrors, r.resolveActiveOverrides(generation, r.override))
}

func (r *Registry) Unregister(key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.override[key]; !exists {
		return nil
	}
	overridePlugins := clonePluginMap(r.override)
	delete(overridePlugins, key)
	retainCurrent := pluginMapKeys(overridePlugins)
	generation, routingErrors, err := r.prepareGeneration(filterDisabledFactory(r.factory, r.disabledFactory), overridePlugins, r.masterEnabled.Load(), true, retainCurrent)
	if err != nil {
		r.recordRebuildFailure(err)
		return err
	}
	r.override = overridePlugins
	r.publishGeneration(generation, routingErrors, r.resolveActiveOverrides(generation, overridePlugins))
	return nil
}

// ReplaceOverrides atomically publishes a complete override layer.
func (r *Registry) ReplaceOverrides(plugins []*LoadedPlugin) error {
	overridePlugins := make(map[string]*LoadedPlugin, len(plugins))
	for _, plugin := range plugins {
		if plugin == nil {
			return fmt.Errorf("cannot publish a nil plugin")
		}
		if _, exists := overridePlugins[plugin.Meta.Key]; exists {
			return fmt.Errorf("duplicate override plugin key %q", plugin.Meta.Key)
		}
		overridePlugins[plugin.Meta.Key] = plugin
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if samePluginMap(r.override, overridePlugins) {
		return nil
	}
	retainCurrent := pluginMapKeys(overridePlugins)
	generation, routingErrors, err := r.prepareGeneration(filterDisabledFactory(r.factory, r.disabledFactory), overridePlugins, r.masterEnabled.Load(), true, retainCurrent)
	if err != nil {
		r.recordRebuildFailure(err)
		return err
	}
	r.override = overridePlugins
	r.publishGeneration(generation, routingErrors, r.resolveActiveOverrides(generation, overridePlugins))
	return nil
}

func (r *Registry) Generation() *RoutingGeneration {
	return r.generation.Load()
}

// PreflightCandidate validates candidate against the live routing generation
// (model/channelType/protocol/native-route conflicts) and, when a generation
// preparer is installed, dry-runs the preparer without publishing so static
// host route conflicts and Gin radix-tree incompatibilities are caught before
// saving or enabling a plugin.
func (r *Registry) PreflightCandidate(candidate *LoadedPlugin) error {
	if candidate == nil {
		return fmt.Errorf("cannot preflight a nil plugin")
	}
	r.mu.RLock()
	current := r.generation.Load()
	preparer := r.preparer
	factoryKeys := pluginMapKeys(r.factory)
	r.mu.RUnlock()

	if err := PreflightRoutingConflict(current, candidate); err != nil {
		return err
	}
	if preparer == nil {
		return nil
	}
	effective := make(map[string]*LoadedPlugin)
	nextNumber := uint64(1)
	if current != nil {
		for _, plugin := range current.Plugins() {
			effective[plugin.Meta.Key] = plugin
		}
		nextNumber = current.Number + 1
	}
	effective[candidate.Meta.Key] = candidate
	trial, err := buildRoutingGenerationFromPlugins(effective, nextNumber)
	if err != nil {
		return err
	}
	trial.factoryKeys = cloneStringSet(factoryKeys)
	if current != nil {
		trial.enabled = current.enabled
	}
	prepared, err := preparer(trial, current)
	if err != nil {
		return err
	}
	if msg := prepared.Errors[candidate.Meta.Key]; msg != "" {
		return fmt.Errorf("%s", msg)
	}
	if current != nil {
		for _, existing := range current.Plugins() {
			if existing == nil || existing.Meta.Key == candidate.Meta.Key {
				continue
			}
			if msg := prepared.Errors[existing.Meta.Key]; msg != "" {
				return fmt.Errorf("conflicts with active plugin %q: %s", existing.Meta.Key, msg)
			}
		}
	}
	return nil
}

// FactoryPlugin returns the registered built-in factory plugin for key, if any.
func (r *Registry) FactoryPlugin(key string) (*LoadedPlugin, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	plugin, ok := r.factory[strings.TrimSpace(key)]
	return plugin, ok && plugin != nil
}

// PreflightFactoryKey checks whether re-enabling (or falling back to) the
// registered factory plugin for key would conflict with the live generation.
func (r *Registry) PreflightFactoryKey(key string) error {
	plugin, ok := r.FactoryPlugin(key)
	if !ok {
		return nil
	}
	return r.PreflightCandidate(plugin)
}

func (r *Registry) OverridePlugins() map[string]*LoadedPlugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return clonePluginMap(r.override)
}

func (r *Registry) ActiveOverridePlugins() map[string]*LoadedPlugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return clonePluginMap(r.activeOverride)
}

func (r *Registry) SetGenerationPreparer(preparer RoutingGenerationPreparer) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	previous := r.preparer
	r.preparer = preparer
	retainCurrent := pluginMapKeys(r.override)
	generation, routingErrors, err := r.prepareGeneration(filterDisabledFactory(r.factory, r.disabledFactory), r.override, r.masterEnabled.Load(), true, retainCurrent)
	if err != nil {
		r.preparer = previous
		r.recordRebuildFailure(err)
		return err
	}
	r.publishGeneration(generation, routingErrors, r.resolveActiveOverrides(generation, r.override))
	return nil
}

func (r *Registry) RoutingErrors() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	errorsCopy := make(map[string]string, len(r.routingErrors))
	maps.Copy(errorsCopy, r.routingErrors)
	return errorsCopy
}

func (r *Registry) LastRebuildError() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.lastRebuildErr
}

func (r *Registry) LastRebuildOutcome() RoutingRebuildOutcome {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.lastRebuild
}

func (r *Registry) RoutingStatus() RoutingStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	errorsCopy := make(map[string]string, len(r.routingErrors))
	maps.Copy(errorsCopy, r.routingErrors)
	return RoutingStatus{
		Generation:  r.generation.Load(),
		LastRebuild: r.lastRebuild,
		Errors:      errorsCopy,
	}
}

func (r *Registry) Snapshot() RegistrySnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()

	snapshot := RegistrySnapshot{
		Factory:         make([]Meta, 0, len(r.factory)),
		Override:        make([]Meta, 0, len(r.override)),
		DisabledFactory: make([]string, 0, len(r.disabledFactory)),
	}
	for _, plugin := range r.factory {
		snapshot.Factory = append(snapshot.Factory, cloneMeta(plugin.Meta))
	}
	for _, plugin := range r.override {
		snapshot.Override = append(snapshot.Override, cloneMeta(plugin.Meta))
	}
	for key := range r.disabledFactory {
		snapshot.DisabledFactory = append(snapshot.DisabledFactory, key)
	}
	sort.Slice(snapshot.Factory, func(i, j int) bool { return snapshot.Factory[i].Key < snapshot.Factory[j].Key })
	sort.Slice(snapshot.Override, func(i, j int) bool { return snapshot.Override[i].Key < snapshot.Override[j].Key })
	sort.Strings(snapshot.DisabledFactory)
	return snapshot
}

func cloneMeta(meta Meta) Meta {
	meta.SubmitResponseTypes = slices.Clone(meta.SubmitResponseTypes)
	meta.RequiredCapabilities = slices.Clone(meta.RequiredCapabilities)
	meta.ChannelTypes = append([]int(nil), meta.ChannelTypes...)
	meta.Models = append([]string{}, meta.Models...)
	meta.AllowedHosts = append([]string(nil), meta.AllowedHosts...)
	meta.Upstreams = slices.Clone(meta.Upstreams)
	meta.Routes = append([]Route(nil), meta.Routes...)
	for index := range meta.Routes {
		meta.Routes[index].Models = append([]string(nil), meta.Routes[index].Models...)
	}
	meta.Protocols = append([]ProtocolClaim(nil), meta.Protocols...)
	for index := range meta.Protocols {
		meta.Protocols[index].Models = append([]string(nil), meta.Protocols[index].Models...)
		meta.Protocols[index].Supports = append([]string(nil), meta.Protocols[index].Supports...)
	}
	if meta.Description != nil {
		meta.Description = maps.Clone(meta.Description)
	}
	meta.UsageSchema = CloneUsageSchema(meta.UsageSchema)
	meta.UsageExamples = CloneUsageExamples(meta.UsageExamples)
	meta.UsageProfiles = append([]UsageProfile(nil), meta.UsageProfiles...)
	for index := range meta.UsageProfiles {
		profile := &meta.UsageProfiles[index]
		profile.Models = append([]string(nil), profile.Models...)
		profile.Schema = CloneUsageSchema(profile.Schema)
		profile.Examples = CloneUsageExamples(profile.Examples)
	}
	return meta
}

// CloneUsageSchema copies schema fields and localized metadata for independent readers.
func CloneUsageSchema(schema map[string]UsageFieldSchema) map[string]UsageFieldSchema {
	if schema == nil {
		return nil
	}
	cloned := make(map[string]UsageFieldSchema, len(schema))
	for key, field := range schema {
		if field.Enum != nil {
			field.Enum = append([]string{}, field.Enum...)
		}
		if field.Description != nil {
			field.Description = maps.Clone(field.Description)
		}
		field.UnitLabel = maps.Clone(field.UnitLabel)
		if field.EnumLabels != nil {
			labels := make(map[string]LocalizedText, len(field.EnumLabels))
			for value, label := range field.EnumLabels {
				labels[value] = maps.Clone(label)
			}
			field.EnumLabels = labels
		}
		cloned[key] = field
	}
	return cloned
}

// CloneUsageExamples copies example facts for independent readers.
func CloneUsageExamples(examples []UsageExample) []UsageExample {
	if examples == nil {
		return nil
	}
	cloned := make([]UsageExample, len(examples))
	for index, example := range examples {
		cloned[index] = UsageExample{Label: example.Label}
		if example.Facts == nil {
			continue
		}
		facts := make(map[string]any, len(example.Facts))
		maps.Copy(facts, example.Facts)
		cloned[index].Facts = facts
	}
	return cloned
}
