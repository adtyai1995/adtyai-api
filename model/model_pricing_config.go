package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PricingValues is one model's single-track billing expression configuration.
type PricingValues map[string]any

// ModelPricingDescription describes effective single-track pricing without
// adding persisted settings.
type ModelPricingDescription struct {
	Effective PricingValues `json:"effective,omitempty"`
}

type ModelPricingChange struct {
	ModelName       string        `json:"model_name"`
	ExpectedVersion string        `json:"expected_version"`
	Pricing         PricingValues `json:"pricing"`
	Reset           bool          `json:"reset,omitempty"`
}

type FailedModelPricingUpdate struct {
	ModelName string `json:"model_name"`
	Error     string `json:"error"`
}

var errNoPricingUpdates = errors.New("no valid model pricing updates")

type ModelPricingEntry struct {
	ModelPricingDescription
	PluginVariants []ModelPricingPluginVariant          `json:"plugin_variants,omitempty"`
	ModelName      string                               `json:"model_name"`
	Version        string                               `json:"version"`
	Configured     PricingValues                        `json:"configured"`
	UsageSchema    map[string]jsplugin.UsageFieldSchema `json:"usage_schema,omitempty"`
}

type ModelPricingPluginVariant struct {
	PluginKey     string                               `json:"plugin_key"`
	PluginName    string                               `json:"plugin_name"`
	Icon          string                               `json:"icon,omitempty"`
	UsageSchema   map[string]jsplugin.UsageFieldSchema `json:"usage_schema"`
	UsageExamples []jsplugin.UsageExample              `json:"usage_examples,omitempty"`
	Configured    string                               `json:"configured"`
	Effective     string                               `json:"effective"`
	Compatible    bool                                 `json:"compatible"`
	Stale         bool                                 `json:"stale,omitempty"`
}

type ModelPricingSnapshot struct {
	Entries      []ModelPricingEntry `json:"entries"`
	Options      map[string]string   `json:"options"`
	EmptyVersion string              `json:"empty_version"`
}

var ErrModelPricingConflict = common.NewMessage("Model pricing changed; reload before saving")

// Lock order is stable across instances. Single-track pricing only stores
// billing_expr, billing_mode, and plugin_billing_expr.
var modelPricingOptionKeys = []string{
	"billing_setting.billing_expr",
	"billing_setting.billing_mode",
	billing_setting.PluginBillingExprOption,
}

var modelPricingMutationMu sync.Mutex

func IsModelPricingOption(key string) bool {
	return slices.Contains(modelPricingOptionKeys, key)
}

func ModelPricingVersion(values PricingValues) string {
	encoded, _ := common.Marshal(values)
	return fmt.Sprintf("%x", sha256.Sum256(encoded))
}

func defaultPricingMaps() map[string]map[string]any {
	result := make(map[string]map[string]any, len(modelPricingOptionKeys))
	for _, key := range modelPricingOptionKeys {
		result[key] = make(map[string]any)
	}
	return result
}

func readModelPricingMaps(db *gorm.DB) (map[string]map[string]any, map[string]bool, []string, error) {
	var rows []Option
	if err := db.Where(commonKeyCol+" IN ?", modelPricingOptionKeys).Order(commonKeyCol + " ASC").Find(&rows).Error; err != nil {
		return nil, nil, nil, err
	}
	values := defaultPricingMaps()
	existing := make(map[string]bool)
	counts := make(map[string]int)
	for _, row := range rows {
		var entries map[string]any
		if err := common.UnmarshalJsonStr(row.Value, &entries); err != nil {
			return nil, nil, nil, common.NewMessage("{{key}} must be a valid JSON object", map[string]any{"key": row.Key})
		}
		if entries == nil {
			return nil, nil, nil, common.NewMessage("{{key}} must be a valid JSON object", map[string]any{"key": row.Key})
		}
		values[row.Key] = entries
		existing[row.Key] = true
		counts[row.Key]++
	}
	var duplicated []string
	for _, key := range modelPricingOptionKeys {
		if counts[key] > 1 {
			duplicated = append(duplicated, key)
		}
	}
	return values, existing, duplicated, nil
}

func modelPricingValues(values map[string]map[string]any, name string) PricingValues {
	result := make(PricingValues)
	for _, key := range modelPricingOptionKeys {
		if key == billing_setting.PluginBillingExprOption {
			variants := make(map[string]any)
			for variant, expression := range values[key] {
				if plugin, modelName, ok := billing_setting.SplitPluginBillingExprKey(variant); ok && modelName == name {
					variants[plugin] = expression
				}
			}
			if len(variants) > 0 {
				result[key] = variants
			}
			continue
		}
		if value, exists := values[key][name]; exists {
			result[key] = value
		}
	}
	return result
}

// deleteModelPricing removes a model from every pricing option, including plugin::model overrides.
func deleteModelPricing(values map[string]map[string]any, names map[string]struct{}) {
	for key, entries := range values {
		if key == billing_setting.PluginBillingExprOption {
			for variant := range entries {
				if _, modelName, ok := billing_setting.SplitPluginBillingExprKey(variant); ok {
					if _, drop := names[modelName]; drop {
						delete(entries, variant)
					}
				}
			}
			continue
		}
		for name := range names {
			delete(entries, name)
		}
	}
}

// replaceModelPricing writes one complete model draft into the option maps.
// Plugin expressions are grouped in the draft and flattened only in storage.
func replaceModelPricing(values map[string]map[string]any, name string, draft PricingValues) {
	for _, key := range modelPricingOptionKeys {
		if key == billing_setting.PluginBillingExprOption {
			for variant := range values[key] {
				if _, modelName, ok := billing_setting.SplitPluginBillingExprKey(variant); ok && modelName == name {
					delete(values[key], variant)
				}
			}
			variants, _ := draft[key].(map[string]any)
			for plugin, expr := range variants {
				values[key][billing_setting.PluginBillingExprKey(plugin, name)] = expr
			}
			continue
		}
		delete(values[key], name)
		if value, exists := draft[key]; exists {
			values[key][name] = value
		}
	}
	// Ensure billing_mode stays aligned with billing_expr when present.
	if expr, ok := values["billing_setting.billing_expr"][name].(string); ok && strings.TrimSpace(expr) != "" {
		values["billing_setting.billing_mode"][name] = billing_setting.BillingModeTieredExpr
	} else {
		delete(values["billing_setting.billing_expr"], name)
		delete(values["billing_setting.billing_mode"], name)
	}
}

func effectiveModelPricing(values map[string]map[string]any, name string) PricingValues {
	result := modelPricingValues(values, name)
	if expr, ok := result["billing_setting.billing_expr"].(string); ok && strings.TrimSpace(expr) != "" {
		result["billing_setting.billing_mode"] = billing_setting.BillingModeTieredExpr
		return result
	}
	if expression, ok := billing_setting.GetBuiltinBillingExpr(name); ok && strings.TrimSpace(expression) != "" {
		result["billing_setting.billing_mode"] = billing_setting.BillingModeTieredExpr
		result["billing_setting.billing_expr"] = expression
		return result
	}
	delete(result, "billing_setting.billing_mode")
	delete(result, "billing_setting.billing_expr")
	return result
}

// PreviewModelPricing resolves a complete editable draft using single-track
// expression defaults without write side effects.
func PreviewModelPricing(name string, draft PricingValues) (PricingValues, error) {
	if draft == nil {
		return nil, common.NewMessage("Pricing draft is required")
	}
	values, _, _, err := readModelPricingMaps(DB)
	if err != nil {
		return nil, err
	}
	if err := validateModelPricingWithSnapshot(captureTaskAliasSnapshot(), name, draft, modelPricingValues(values, name)); err != nil {
		return nil, err
	}
	replaceModelPricing(values, name, draft)
	return effectiveModelPricing(values, name), nil
}

func GetModelPricingSnapshot(names []string) (*ModelPricingSnapshot, error) {
	values, _, _, err := readModelPricingMaps(DB)
	if err != nil {
		return nil, err
	}
	builtins := billing_setting.GetBuiltinBillingExprCopy()
	if len(names) == 0 {
		nameSet := make(map[string]bool)
		for key, entries := range values {
			for name := range entries {
				if key == billing_setting.PluginBillingExprOption {
					_, modelName, ok := billing_setting.SplitPluginBillingExprKey(name)
					if !ok {
						continue
					}
					name = modelName
				}
				nameSet[name] = true
			}
		}
		enabled, enabledErr := GetEnabledModels()
		if enabledErr != nil {
			return nil, enabledErr
		}
		for _, name := range enabled {
			if _, builtin := builtins[name]; builtin {
				nameSet[name] = true
			}
		}
		maps.DeleteFunc(builtins, func(name, _ string) bool { return !nameSet[name] })
		for name := range nameSet {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	result := &ModelPricingSnapshot{Entries: make([]ModelPricingEntry, 0, len(names)), Options: make(map[string]string), EmptyVersion: ModelPricingVersion(PricingValues{})}
	generation := jsplugin.DefaultRegistry.Generation()
	for _, name := range names {
		configured := modelPricingValues(values, name)
		entry := ModelPricingEntry{
			ModelName:               name,
			Version:                 ModelPricingVersion(configured),
			Configured:              configured,
			ModelPricingDescription: ModelPricingDescription{Effective: effectiveModelPricing(values, name)},
		}
		if plugin, ok := generation.GetByModel(name); ok {
			entry.UsageSchema, _ = plugin.Meta.UsageForModel(name)
		} else if target, ok := ResolveTaskModelAlias(generation, name); ok {
			if plugin, ok := generation.Get(target.PluginKey); ok {
				entry.UsageSchema, _ = plugin.Meta.UsageForModel(target.Declared)
			}
		}
		plugins := generation.PluginsByModel(name)
		configuredVariants, _ := configured[billing_setting.PluginBillingExprOption].(map[string]any)
		if len(plugins) > 0 || len(configuredVariants) > 0 {
			keys := make(map[string]bool, len(plugins)+len(configuredVariants))
			for _, plugin := range plugins {
				keys[plugin.Meta.Key] = true
			}
			for key := range configuredVariants {
				keys[key] = true
			}
			for _, key := range slices.Sorted(maps.Keys(keys)) {
				configuredValue, overridden := configuredVariants[key]
				configuredExpr, _ := configuredValue.(string)
				plugin, exists := generation.Get(key)
				if !exists || !slices.Contains(plugin.Meta.Models, name) {
					variant := ModelPricingPluginVariant{
						PluginKey: key, PluginName: key, Configured: configuredExpr,
						UsageSchema: map[string]jsplugin.UsageFieldSchema{}, Stale: true,
					}
					if exists {
						variant.PluginName, variant.Icon = plugin.Meta.Name, plugin.Meta.Icon
					}
					entry.PluginVariants = append(entry.PluginVariants, variant)
					continue
				}
				schema, examples := plugin.Meta.UsageForModel(name)
				if schema == nil {
					schema = map[string]jsplugin.UsageFieldSchema{}
				}
				expression := configuredExpr
				if !overridden && entry.Effective["billing_setting.billing_mode"] == billing_setting.BillingModeTieredExpr {
					expression, _ = entry.Effective["billing_setting.billing_expr"].(string)
				}
				entry.PluginVariants = append(entry.PluginVariants, ModelPricingPluginVariant{
					PluginKey: plugin.Meta.Key, PluginName: plugin.Meta.Name, Icon: plugin.Meta.Icon,
					UsageSchema: schema, UsageExamples: examples, Configured: configuredExpr, Effective: expression,
					Compatible: billing_setting.TaskExprCompatible(expression, schema) && billing_setting.TaskPriceExpr(expression, overridden, false),
				})
			}
		}
		result.Entries = append(result.Entries, entry)
	}
	// Preserve display defaults in snapshot options; per-model writes do not persist built-ins.
	for name, expression := range builtins {
		if _, ok := values["billing_setting.billing_expr"][name]; !ok {
			values["billing_setting.billing_mode"][name] = billing_setting.BillingModeTieredExpr
			values["billing_setting.billing_expr"][name] = expression
		}
	}
	for key, entries := range values {
		encoded, err := common.Marshal(entries)
		if err != nil {
			return nil, err
		}
		result.Options[key] = string(encoded)
	}
	return result, nil
}

// Reasons a plugin provider cannot charge a task model with the saved prices.
const (
	ModelPricingIssueUnconfigured = "unconfigured"
	ModelPricingIssueIncompatible = "incompatible"
	ModelPricingIssueStale        = "stale"
)

type ModelPricingIssue struct {
	ModelName  string `json:"model_name"`
	PluginKey  string `json:"plugin_key"`
	PluginName string `json:"plugin_name"`
	Reason     string `json:"reason"`
}

func GetModelPricingIssues(pluginKey string) ([]ModelPricingIssue, error) {
	generation := jsplugin.DefaultRegistry.Generation()
	enabled, err := GetEnabledModels()
	if err != nil {
		return nil, err
	}
	served := make(map[string]bool)
	for _, name := range enabled {
		if declared, ok := generation.CanonicalModel(name); ok {
			served[declared] = true
		} else if target, ok := ResolveTaskModelAlias(generation, name); ok && target.Declared != "" {
			served[target.Declared] = true
		}
	}
	names := make(map[string]bool)
	for _, plugin := range generation.Plugins() {
		if pluginKey == "" || plugin.Meta.Key == pluginKey {
			for _, name := range plugin.Meta.Models {
				if served[name] {
					names[name] = true
				}
			}
		}
	}
	stopped := make(map[string][]string)
	for key := range billing_setting.GetPluginBillingExprCopy() {
		plugin, name, ok := billing_setting.SplitPluginBillingExprKey(key)
		if !ok || (pluginKey != "" && plugin != pluginKey) {
			continue
		}
		names[name] = true
		if _, live := generation.Get(plugin); live {
			continue
		}
		if _, read := stopped[plugin]; read {
			continue
		}
		models, err := installedTaskPluginModels(plugin)
		if err != nil {
			return nil, err
		}
		stopped[plugin] = models
	}
	issues := make([]ModelPricingIssue, 0)
	if len(names) == 0 {
		return issues, nil
	}
	snapshot, err := GetModelPricingSnapshot(slices.Collect(maps.Keys(names)))
	if err != nil {
		return nil, err
	}
	for _, entry := range snapshot.Entries {
		for _, variant := range entry.PluginVariants {
			if pluginKey != "" && variant.PluginKey != pluginKey {
				continue
			}
			reason := ModelPricingIssueUnconfigured
			switch {
			case variant.Stale && slices.Contains(stopped[variant.PluginKey], entry.ModelName):
				continue
			case variant.Stale:
				reason = ModelPricingIssueStale
			case !served[entry.ModelName], variant.Compatible:
				continue
			case variant.Effective != "" && !billingexpr.UsesFixedPricing(variant.Effective) && billing_setting.TaskPriceExpr(variant.Effective, variant.Configured != "", false):
				reason = ModelPricingIssueIncompatible
			}
			issues = append(issues, ModelPricingIssue{ModelName: entry.ModelName, PluginKey: variant.PluginKey, PluginName: variant.PluginName, Reason: reason})
		}
	}
	return issues, nil
}

func installedTaskPluginModels(key string) ([]string, error) {
	row, err := GetTaskPluginVersion(key, "")
	if err == nil {
		loaded, compileErr := jsplugin.CompilePlugin(string(row.Source), jsplugin.Options{Key: row.Key, Version: row.Version})
		if compileErr != nil {
			return nil, nil
		}
		return loaded.Meta.Models, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	for _, meta := range jsplugin.DefaultRegistry.Snapshot().Factory {
		if meta.Key == key {
			return meta.Models, nil
		}
	}
	return nil, nil
}

func ValidateModelPricing(name string, values PricingValues) error {
	variants := make(map[string]any)
	for key, expression := range billing_setting.GetPluginBillingExprCopy() {
		if plugin, modelName, ok := billing_setting.SplitPluginBillingExprKey(key); ok && modelName == name {
			variants[plugin] = expression
		}
	}
	previous := PricingValues{billing_setting.PluginBillingExprOption: variants}
	if expression, ok := billing_setting.GetBillingExpr(name); ok {
		previous["billing_setting.billing_expr"] = expression
	}
	return validateModelPricingWithSnapshot(captureTaskAliasSnapshot(), name, values, previous)
}

func validateModelPricingWithSnapshot(snapshot taskAliasSnapshot, name string, values, previous PricingValues) error {
	if strings.TrimSpace(name) == "" {
		return common.NewMessage("Model name is required")
	}
	generation := snapshot.generation
	if generation == nil {
		generation = jsplugin.DefaultRegistry.Generation()
	}
	previousVariants, _ := previous[billing_setting.PluginBillingExprOption].(map[string]any)
	variants := map[string]any{}
	if value, exists := values[billing_setting.PluginBillingExprOption]; exists {
		var ok bool
		variants, ok = value.(map[string]any)
		if !ok || variants == nil {
			return common.NewMessage("Plugin billing expressions must be a valid object")
		}
		for key, value := range variants {
			expression, ok := value.(string)
			if !ok || strings.TrimSpace(expression) == "" {
				return common.NewMessage("Model {{model}} plugin {{plugin}}: billing expression is required", map[string]any{"model": name, "plugin": key})
			}
			plugin, exists := generation.Get(key)
			declared := exists && slices.Contains(plugin.Meta.Models, name)
			if previousVariants[key] == expression && (!declared || !generation.SharedModel(name)) {
				continue
			}
			if !declared {
				return common.NewMessage("Model {{model}}: plugin {{plugin}} does not declare this model", map[string]any{"model": name, "plugin": key})
			}
			schema, _ := plugin.Meta.UsageForModel(name)
			if err := billing_setting.SmokeTestTaskExpr(expression, schema); err != nil {
				return common.NewMessage("Model {{model}} plugin {{plugin}}: {{error}}", map[string]any{"model": name, "plugin": key, "error": err.Error()})
			}
		}
	}
	for key, value := range values {
		if key == billing_setting.PluginBillingExprOption {
			continue
		}
		if !IsModelPricingOption(key) {
			return common.NewMessage("Unsupported pricing field: {{key}}", map[string]any{"key": key})
		}
		if key == "billing_setting.billing_mode" {
			if value != billing_setting.BillingModeTieredExpr {
				return common.NewMessage("Invalid billing mode")
			}
			continue
		}
		if key == "billing_setting.billing_expr" {
			expression, ok := value.(string)
			if !ok || strings.TrimSpace(expression) == "" {
				return common.NewMessage("Billing expression is required")
			}
			if err := billingexpr.CompileFromCache(expression); err != nil {
				return common.NewMessage("Model {{model}}: {{error}}", map[string]any{"model": name, "error": err.Error()})
			}
			unchanged := previous[key] == expression
			if !unchanged && billingexpr.UsedVars(expression)["u"] && billingexpr.UsesChatQuantities(expression) {
				return common.NewMessage("Model {{model}}: an expression cannot read both u() usage facts and chat request quantities such as token counts or image_count", map[string]any{"model": name})
			}
			var err error
			if plugins := generation.PluginsByModel(name); len(plugins) > 0 {
				chatPrice := false
				for _, plugin := range plugins {
					_, overridden := variants[plugin.Meta.Key]
					_, wasOverridden := previousVariants[plugin.Meta.Key]
					if overridden || (unchanged && !wasOverridden && len(plugins) == 1) {
						continue
					}
					if !billing_setting.TaskPriceExpr(expression, false, false) {
						chatPrice = true
						continue
					}
					schema, _ := plugin.Meta.UsageForModel(name)
					if err = billing_setting.SmokeTestTaskExpr(expression, schema); err != nil {
						return common.NewMessage("Model {{model}} plugin {{plugin}}: {{error}}", map[string]any{"model": name, "plugin": plugin.Meta.Key, "error": err.Error()})
					}
				}
				if chatPrice && !unchanged {
					err = billing_setting.SmokeTestExpr(expression)
				}
			} else if target, resolved := snapshot.resolve(name); resolved {
				plugin, ok := generation.Get(target.PluginKey)
				switch {
				case !ok:
					err = billing_setting.SmokeTestExpr(expression)
				case !billing_setting.TaskPriceExpr(expression, false, false):
					if !unchanged {
						err = billing_setting.SmokeTestExpr(expression)
					}
				case !unchanged || generation.SharedModel(target.Declared):
					schema, _ := plugin.Meta.UsageForModel(target.Declared)
					err = billing_setting.SmokeTestTaskExpr(expression, schema)
				}
			} else if !unchanged || len(billingexpr.UsedUsageKeys(expression)) == 0 {
				err = billing_setting.SmokeTestExpr(expression)
			}
			if err != nil {
				return common.NewMessage("Model {{model}}: {{error}}", map[string]any{"model": name, "error": err.Error()})
			}
		}
	}
	if values["billing_setting.billing_mode"] == billing_setting.BillingModeTieredExpr {
		if _, exists := values["billing_setting.billing_expr"]; !exists {
			if _, builtin := billing_setting.GetBuiltinBillingExpr(name); !builtin {
				return common.NewMessage("Billing expression is required")
			}
		}
	}
	return nil
}

func UpdateModelPricing(changes []ModelPricingChange) error {
	if len(changes) == 0 {
		return common.NewMessage("Select model pricing changes before saving")
	}
	seen := make(map[string]bool)
	for _, change := range changes {
		if seen[change.ModelName] {
			return common.NewMessage("Duplicate model pricing change")
		}
		seen[change.ModelName] = true
		if change.ExpectedVersion == "" {
			return ErrModelPricingConflict
		}
	}
	return mutateModelPricingOptions(func(_ *gorm.DB, snapshot taskAliasSnapshot, values map[string]map[string]any) error {
		defaults := defaultPricingMaps()
		for _, change := range changes {
			previous := modelPricingValues(values, change.ModelName)
			if ModelPricingVersion(previous) != change.ExpectedVersion {
				return fmt.Errorf("%w: %s", ErrModelPricingConflict, change.ModelName)
			}
			pricing := change.Pricing
			if change.Reset {
				pricing = modelPricingValues(defaults, change.ModelName)
			}
			if err := validateModelPricingWithSnapshot(snapshot, change.ModelName, pricing, previous); err != nil {
				return err
			}
			replaceModelPricing(values, change.ModelName, pricing)
		}
		return nil
	})
}

func UpdateModelPricingPartial(changes []ModelPricingChange) (updated []string, failed []FailedModelPricingUpdate, err error) {
	if len(changes) == 0 {
		return nil, nil, common.NewMessage("Select model pricing changes before saving")
	}
	updated = make([]string, 0, len(changes))
	failed = make([]FailedModelPricingUpdate, 0)
	err = mutateModelPricingOptions(func(_ *gorm.DB, snapshot taskAliasSnapshot, values map[string]map[string]any) error {
		defaults := defaultPricingMaps()
		seen := make(map[string]bool, len(changes))
		for _, change := range changes {
			if strings.TrimSpace(change.ModelName) == "" {
				failed = append(failed, FailedModelPricingUpdate{
					ModelName: change.ModelName,
					Error:     common.NewMessage("Model name is required").Error(),
				})
				continue
			}
			if seen[change.ModelName] {
				failed = append(failed, FailedModelPricingUpdate{
					ModelName: change.ModelName,
					Error:     common.NewMessage("Duplicate model pricing change").Error(),
				})
				continue
			}
			seen[change.ModelName] = true
			previous := modelPricingValues(values, change.ModelName)
			if change.ExpectedVersion == "" || ModelPricingVersion(previous) != change.ExpectedVersion {
				failed = append(failed, FailedModelPricingUpdate{
					ModelName: change.ModelName,
					Error:     fmt.Errorf("%w: %s", ErrModelPricingConflict, change.ModelName).Error(),
				})
				continue
			}
			pricing := change.Pricing
			if change.Reset {
				pricing = modelPricingValues(defaults, change.ModelName)
			}
			if vErr := validateModelPricingWithSnapshot(snapshot, change.ModelName, pricing, previous); vErr != nil {
				failed = append(failed, FailedModelPricingUpdate{
					ModelName: change.ModelName,
					Error:     vErr.Error(),
				})
				continue
			}
			replaceModelPricing(values, change.ModelName, pricing)
			updated = append(updated, change.ModelName)
		}
		sort.Strings(updated)
		sort.Slice(failed, func(i, j int) bool {
			return failed[i].ModelName < failed[j].ModelName
		})
		if len(updated) == 0 {
			return errNoPricingUpdates
		}
		return nil
	})
	if errors.Is(err, errNoPricingUpdates) {
		return updated, failed, nil
	}
	if err != nil {
		return nil, nil, err
	}
	InvalidatePricingCache()
	return updated, failed, nil
}

func UpdateModelPricingOptions(updates map[string]string, audits ...func(*gorm.DB) error) error {
	return updateModelPricingOptionsWithPreLockKeys(updates, nil, audits...)
}

func updateModelPricingOptionsWithPreLockKeys(updates map[string]string, extraPreLockKeys []string, audits ...func(*gorm.DB) error) error {
	return mutateModelPricingOptionsWithPreLockKeys(extraPreLockKeys, func(tx *gorm.DB, snapshot taskAliasSnapshot, values map[string]map[string]any) error {
		for _, audit := range audits {
			if err := audit(tx); err != nil {
				return err
			}
		}
		previous := maps.Clone(values)
		names := make(map[string]bool)
		for key, raw := range updates {
			if !IsModelPricingOption(key) {
				return common.NewMessage("Unsupported pricing field: {{key}}", map[string]any{"key": key})
			}
			var entries map[string]any
			if err := common.UnmarshalJsonStr(raw, &entries); err != nil {
				return common.NewMessage("{{key}} must be a valid JSON object", map[string]any{"key": key})
			}
			if entries == nil {
				return common.NewMessage("{{key}} must be a valid JSON object", map[string]any{"key": key})
			}
			for _, entriesForKey := range []map[string]any{values[key], entries} {
				for name := range entriesForKey {
					if key == billing_setting.PluginBillingExprOption {
						_, modelName, ok := billing_setting.SplitPluginBillingExprKey(name)
						if !ok {
							return common.NewMessage("Invalid plugin billing expression key: {{key}}", map[string]any{"key": name})
						}
						name = modelName
					}
					names[name] = true
				}
			}
			values[key] = entries
		}
		for name := range names {
			if err := validateModelPricingWithSnapshot(snapshot, name, modelPricingValues(values, name), modelPricingValues(previous, name)); err != nil {
				return err
			}
		}
		return nil
	})
}

func mutateModelPricingOptions(mutate func(*gorm.DB, taskAliasSnapshot, map[string]map[string]any) error) error {
	return mutateModelPricingOptionsWithPreLockKeys(nil, mutate)
}

func mutateModelPricingOptionsWithPreLockKeys(extraPreLockKeys []string, mutate func(*gorm.DB, taskAliasSnapshot, map[string]map[string]any) error) error {
	modelPricingMutationMu.Lock()
	defer modelPricingMutationMu.Unlock()
	snapshot := captureTaskAliasSnapshot()
	sortedKeys := slices.Clone(modelPricingOptionKeys)
	slices.Sort(sortedKeys)
	allLockKeys := make([]string, 0, len(sortedKeys)+len(extraPreLockKeys))
	allLockKeys = append(allLockKeys, sortedKeys...)
	for _, k := range extraPreLockKeys {
		if k != "" {
			allLockKeys = append(allLockKeys, k)
		}
	}
	slices.Sort(allLockKeys)
	allLockKeys = slices.Compact(allLockKeys)
	var committed map[string]map[string]any
	err := DB.Transaction(func(tx *gorm.DB) error {
		defaults := defaultPricingMaps()
		for _, key := range allLockKeys {
			seedVal := ""
			if defMap, isPricing := defaults[key]; isPricing {
				encoded, err := common.Marshal(defMap)
				if err != nil {
					return err
				}
				seedVal = string(encoded)
			} else if adtyGroupConfigOption(key) {
				seedVal = "{}"
			}
			row := Option{Key: key, Value: seedVal}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
		}
		// R7-P2-02: Lock all involved option rows (pricing + caller extra keys) in one
		// canonical key ASC pass BEFORE reading pricing maps or running callbacks that
		// lock adty_groups/adty_sites.
		var lockedRows []Option
		if err := lockForUpdate(tx).Where(commonKeyCol+" IN ?", allLockKeys).Order(commonKeyCol + " ASC").Find(&lockedRows).Error; err != nil {
			return err
		}
		values, _, duplicated, err := readModelPricingMaps(lockForUpdate(tx))
		if err != nil {
			return err
		}
		if len(duplicated) > 0 {
			common.SysError(common.LogText("options table has duplicate pricing keys [%s]; the table is missing a primary key", strings.Join(duplicated, ", ")))
		}
		if err := mutate(tx, snapshot, values); err != nil {
			return err
		}
		for _, key := range sortedKeys {
			encoded, err := common.Marshal(values[key])
			if err != nil {
				return err
			}
			if err := tx.Model(&Option{}).Where(commonKeyCol+" = ?", key).Update("value", string(encoded)).Error; err != nil {
				return err
			}
		}
		committed = values
		return nil
	})
	if err != nil {
		return err
	}
	for _, key := range modelPricingOptionKeys {
		encoded, _ := common.Marshal(committed[key])
		if err := updateOptionMap(key, string(encoded)); err != nil {
			return err
		}
	}
	RefreshPricing()
	publishOptionsReload()
	return nil
}
