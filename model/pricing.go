package model

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

type PricingPluginVariant struct {
	PluginKey            string                               `json:"plugin_key"`
	PluginName           string                               `json:"plugin_name"`
	Icon                 string                               `json:"icon,omitempty"`
	BillingExpr          string                               `json:"billing_expr"`
	BillingMode          string                               `json:"billing_mode"`
	BillingUsageSchema   map[string]jsplugin.UsageFieldSchema `json:"billing_usage_schema"`
	BillingUsageExamples []jsplugin.UsageExample              `json:"billing_usage_examples,omitempty"`
}

type Pricing struct {
	BillingPluginVariants  []PricingPluginVariant               `json:"billing_plugin_variants,omitempty"`
	ModelName              string                               `json:"model_name"`
	Description            string                               `json:"description,omitempty"`
	Icon                   string                               `json:"icon,omitempty"`
	Tags                   string                               `json:"tags,omitempty"`
	VendorID               int                                  `json:"vendor_id,omitempty"`
	QuotaType              int                                  `json:"quota_type"`
	ModelRatio             *float64                             `json:"model_ratio,omitempty"`
	ModelPrice             float64                              `json:"model_price"`
	OwnerBy                string                               `json:"owner_by"`
	CompletionRatio        float64                              `json:"completion_ratio"`
	CacheRatio             *float64                             `json:"cache_ratio,omitempty"`
	CreateCacheRatio       *float64                             `json:"create_cache_ratio,omitempty"`
	ImageRatio             *float64                             `json:"image_ratio,omitempty"`
	AudioRatio             *float64                             `json:"audio_ratio,omitempty"`
	AudioCompletionRatio   *float64                             `json:"audio_completion_ratio,omitempty"`
	EnableGroup            []string                             `json:"enable_groups"`
	GroupRatio             map[string]float64                   `json:"group_ratio,omitempty"`
	SupportedEndpointTypes []constant.EndpointType              `json:"supported_endpoint_types"`
	BillingMode            string                               `json:"billing_mode,omitempty"`
	BillingExpr            string                               `json:"billing_expr,omitempty"`
	BillingUsageSchema     map[string]jsplugin.UsageFieldSchema `json:"billing_usage_schema,omitempty"`
	BillingUsageExamples   []jsplugin.UsageExample              `json:"billing_usage_examples,omitempty"`
	PricingVersion         string                               `json:"pricing_version,omitempty"`
}

type PricingVendor struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
}

type pricingSnapshot struct {
	pricing            []Pricing
	vendors            []PricingVendor
	supportedEndpoints map[string]common.EndpointInfo
	updatedAt          time.Time
}

var (
	currentPricingSnapshot atomic.Pointer[pricingSnapshot]
	updatePricingLock      sync.Mutex

	// 缓存映射：模型名 -> 启用分组 / 计费类型
	modelEnableGroups     = make(map[string][]string)
	modelQuotaTypeMap     = make(map[string]int)
	modelEnableGroupsLock = sync.RWMutex{}
)

var (
	modelSupportEndpointTypes = make(map[string][]constant.EndpointType)
	modelSupportEndpointsLock = sync.RWMutex{}
)

func loadPricingSnapshot() *pricingSnapshot {
	snap := currentPricingSnapshot.Load()
	if snap != nil && time.Since(snap.updatedAt) <= time.Minute && len(snap.pricing) > 0 {
		return snap
	}
	updatePricingLock.Lock()
	defer updatePricingLock.Unlock()
	snap = currentPricingSnapshot.Load()
	if snap != nil && time.Since(snap.updatedAt) <= time.Minute && len(snap.pricing) > 0 {
		return snap
	}
	return updatePricing()
}

func GetPricing() []Pricing {
	snap := loadPricingSnapshot()
	if snap == nil {
		return nil
	}
	return snap.pricing
}

func InvalidatePricingCache() {
	updatePricingLock.Lock()
	defer updatePricingLock.Unlock()
	currentPricingSnapshot.Store(nil)
	InvalidateCatalogModelShelfCache()
}

// GetVendors 返回当前定价接口使用到的供应商信息
func GetVendors() []PricingVendor {
	snap := loadPricingSnapshot()
	if snap == nil {
		return nil
	}
	return snap.vendors
}

func GetModelSupportEndpointTypes(model string) []constant.EndpointType {
	if model == "" {
		return make([]constant.EndpointType, 0)
	}
	modelSupportEndpointsLock.RLock()
	defer modelSupportEndpointsLock.RUnlock()
	if endpoints, ok := modelSupportEndpointTypes[model]; ok {
		return endpoints
	}
	return make([]constant.EndpointType, 0)
}

func getPricingEndpointTypesForAbility(ability AbilityWithChannel, advancedCustomConfigs map[int]*dto.AdvancedCustomConfig) []constant.EndpointType {
	if ability.ChannelType != constant.ChannelTypeAdvancedCustom {
		return common.GetEndpointTypesByChannelType(ability.ChannelType, ability.Model)
	}
	if config := advancedCustomConfigs[ability.ChannelId]; config != nil {
		return config.SupportedEndpointTypesForModel(ability.Model)
	}
	return common.GetEndpointTypesByChannelType(ability.ChannelType, ability.Model)
}

// loadPricingAdvancedCustomConfigs runs inside updatePricing while
// updatePricingLock is held, and nests channelSyncLock.RLock. This defines the
// global lock order updatePricingLock -> channelSyncLock: any code path holding
// channelSyncLock must release it before touching the pricing cache (see
// InitChannelCache / CacheUpdateChannel), otherwise it deadlocks.
// The returned configs are pointers shared with the channel cache; they are
// replaced wholesale on update and never mutated in place, so reading them after
// RUnlock is safe.
func loadPricingAdvancedCustomConfigs(enableAbilities []AbilityWithChannel) map[int]*dto.AdvancedCustomConfig {
	channelIDs := make([]int, 0)
	seen := make(map[int]struct{})
	for _, ability := range enableAbilities {
		if ability.ChannelType != constant.ChannelTypeAdvancedCustom {
			continue
		}
		if _, exists := seen[ability.ChannelId]; exists {
			continue
		}
		seen[ability.ChannelId] = struct{}{}
		channelIDs = append(channelIDs, ability.ChannelId)
	}
	if len(channelIDs) == 0 {
		return nil
	}

	configs := make(map[int]*dto.AdvancedCustomConfig, len(channelIDs))
	if common.MemoryCacheEnabled {
		snap := loadChannelCacheSnapshot()
		if snap != nil && !snap.invalid {
			for _, channelID := range channelIDs {
				if config := snap.channel2advancedCustomConfig[channelID]; config != nil {
					configs[channelID] = config
				}
			}
			return configs
		}
	}

	for _, channelID := range channelIDs {
		channel, err := CacheGetChannel(channelID)
		if err != nil {
			common.SysLog(common.LogText("load advanced custom channel settings error: channel_id=%d, error=%v", channelID, err))
			continue
		}
		if channel.Type != constant.ChannelTypeAdvancedCustom {
			continue
		}
		if config := channel.GetOtherSettings().AdvancedCustom; config != nil {
			configs[channelID] = config
		}
	}
	return configs
}

func appendPricingEndpoint(endpoints []string, endpoint string) []string {
	if endpoint == "" || slices.Contains(endpoints, endpoint) {
		return endpoints
	}
	return append(endpoints, endpoint)
}

func updatePricing() *pricingSnapshot {
	//modelRatios := common.GetModelRatios()
	enableAbilities, err := GetAllEnableAbilityWithChannels()
	if err != nil {
		common.SysLog(common.LogText("GetAllEnableAbilityWithChannels error: %v", err))
		return currentPricingSnapshot.Load()
	}
	// 预加载模型元数据与供应商一次，避免循环查询
	var allMeta []Model
	_ = DB.Order("id ASC").Find(&allMeta).Error
	names := make([]string, 0, len(enableAbilities))
	for _, ability := range enableAbilities {
		names = append(names, ability.Model)
	}
	metaMap := resolveModelMetadata(allMeta, names)

	// 预加载供应商
	var vendors []Vendor
	_ = DB.Find(&vendors).Error
	vendorMap := make(map[int]*Vendor)
	for i := range vendors {
		vendorMap[vendors[i].Id] = &vendors[i]
	}

	// 初始化默认供应商映射
	initDefaultVendorMapping(metaMap, vendorMap, enableAbilities)

	// 构建对前端友好的供应商列表
	newVendors := make([]PricingVendor, 0, len(vendorMap))
	for _, v := range vendorMap {
		newVendors = append(newVendors, PricingVendor{
			ID:          v.Id,
			Name:        v.Name,
			Description: v.Description,
			Icon:        v.Icon,
		})
	}

	modelGroupsMap := make(map[string]*types.Set[string])

	for _, ability := range enableAbilities {
		groups, ok := modelGroupsMap[ability.Model]
		if !ok {
			groups = types.NewSet[string]()
			modelGroupsMap[ability.Model] = groups
		}
		groups.Add(ability.Group)
	}

	//这里使用切片而不是Set，因为一个模型可能支持多个端点类型，并且第一个端点是优先使用端点
	modelSupportEndpointsStr := make(map[string][]string)
	advancedCustomConfigs := loadPricingAdvancedCustomConfigs(enableAbilities)

	// 先根据已有能力填充原生端点
	for _, ability := range enableAbilities {
		endpoints := modelSupportEndpointsStr[ability.Model]
		channelTypes := getPricingEndpointTypesForAbility(ability, advancedCustomConfigs)
		for _, channelType := range channelTypes {
			if !slices.Contains(endpoints, string(channelType)) {
				endpoints = append(endpoints, string(channelType))
			}
		}
		modelSupportEndpointsStr[ability.Model] = endpoints
	}

	// 再补充模型自定义端点：若配置有效则追加到已有推断，不再裁剪渠道真实能力
	for modelName, meta := range metaMap {
		if strings.TrimSpace(meta.Endpoints) == "" {
			continue
		}
		var raw map[string]any
		if err := common.Unmarshal([]byte(meta.Endpoints), &raw); err == nil {
			endpoints := modelSupportEndpointsStr[modelName]
			for k, v := range raw {
				switch v.(type) {
				case string, map[string]any:
					endpoints = appendPricingEndpoint(endpoints, k)
				}
			}
			if len(endpoints) > 0 {
				modelSupportEndpointsStr[modelName] = endpoints
			}
		}
	}

	newModelSupportEndpointTypes := make(map[string][]constant.EndpointType, len(modelSupportEndpointsStr))
	for model, endpoints := range modelSupportEndpointsStr {
		supportedEndpoints := make([]constant.EndpointType, 0, len(endpoints))
		for _, endpointStr := range endpoints {
			endpointType := constant.EndpointType(endpointStr)
			supportedEndpoints = append(supportedEndpoints, endpointType)
		}
		newModelSupportEndpointTypes[model] = supportedEndpoints
	}

	modelSupportEndpointsLock.Lock()
	modelSupportEndpointTypes = newModelSupportEndpointTypes
	modelSupportEndpointsLock.Unlock()

	// 构建不可变 supportedEndpoints 快照（默认 + 自定义覆盖）
	newSupportedEndpoints := make(map[string]common.EndpointInfo)
	// 1. 默认端点
	for _, endpoints := range newModelSupportEndpointTypes {
		for _, et := range endpoints {
			if info, ok := common.GetDefaultEndpointInfo(et); ok {
				if _, exists := newSupportedEndpoints[string(et)]; !exists {
					newSupportedEndpoints[string(et)] = info
				}
			}
		}
	}
	// 2. 自定义端点（models 表）覆盖默认
	for _, meta := range metaMap {
		if strings.TrimSpace(meta.Endpoints) == "" {
			continue
		}
		var raw map[string]any
		if err := common.Unmarshal([]byte(meta.Endpoints), &raw); err == nil {
			for k, v := range raw {
				switch val := v.(type) {
				case string:
					newSupportedEndpoints[k] = common.EndpointInfo{Path: val, Method: "POST"}
				case map[string]any:
					ep := common.EndpointInfo{Method: "POST"}
					if p, ok := val["path"].(string); ok {
						ep.Path = p
					}
					if m, ok := val["method"].(string); ok {
						ep.Method = strings.ToUpper(m)
					}
					newSupportedEndpoints[k] = ep
				default:
					// ignore unsupported types
				}
			}
		}
	}

	newPricing := make([]Pricing, 0, len(modelGroupsMap))
	pluginGeneration := jsplugin.DefaultRegistry.Generation()
	for model, groups := range modelGroupsMap {
		pricing := Pricing{
			ModelName:              model,
			EnableGroup:            groups.Items(),
			SupportedEndpointTypes: newModelSupportEndpointTypes[model],
		}

		// 补充模型元数据（描述、标签、供应商、状态）
		if meta, ok := metaMap[model]; ok {
			// 若模型被禁用(status!=1)，则直接跳过，不返回给前端
			if meta.Status != 1 {
				continue
			}
			pricing.Description = meta.Description
			pricing.Icon = meta.Icon
			pricing.Tags = meta.Tags
			pricing.VendorID = meta.VendorID
		}
		if expr, ok := billing_setting.GetBillingExpr(model); ok && strings.TrimSpace(expr) != "" {
			pricing.BillingMode = billing_setting.BillingModeTieredExpr
			pricing.BillingExpr = expr
		} else if target, resolved := ResolveTaskModelAlias(pluginGeneration, model); resolved && target.Declared != "" {
			if expr, ok := billing_setting.GetBillingExpr(target.Declared); ok && strings.TrimSpace(expr) != "" {
				pricing.BillingMode = billing_setting.BillingModeTieredExpr
				pricing.BillingExpr = expr
			}
		}
		populateReadOnlyPricingFieldsFromExpr(&pricing)
		usageModel := model
		plugin, ok := pluginGeneration.GetByModel(model)
		if !ok {
			if target, resolved := ResolveTaskModelAlias(pluginGeneration, model); resolved {
				plugin, ok = pluginGeneration.Get(target.PluginKey)
				usageModel = target.Declared
			}
		}
		if ok && plugin != nil {
			usageSchema, usageExamples := plugin.Meta.UsageForModel(usageModel)
			pricing.BillingUsageSchema = jsplugin.CloneUsageSchema(usageSchema)
			pricing.BillingUsageExamples = jsplugin.CloneUsageExamples(usageExamples)
		}
		providers := pluginGeneration.PluginsByModel(model)
		hasProviderOverride := false
		for _, provider := range providers {
			if _, configured := billing_setting.GetPluginBillingExpr(provider.Meta.Key, model); configured {
				hasProviderOverride = true
				break
			}
		}
		tieredModel := pricing.BillingMode == billing_setting.BillingModeTieredExpr
		if hasProviderOverride || (tieredModel && (len(providers) >= 2 || billingexpr.UsesChatQuantities(pricing.BillingExpr))) {
			for _, provider := range providers {
				schema, examples := provider.Meta.UsageForModel(model)
				if schema == nil {
					schema = map[string]jsplugin.UsageFieldSchema{}
				}
				expression, overridden, hasExpression := billing_setting.ResolveTaskBillingExpr(provider.Meta.Key, model, "")
				mode := billing_setting.BillingModeRatio
				if hasExpression || billing_setting.GetBillingMode(model) == billing_setting.BillingModeTieredExpr {
					mode = billing_setting.BillingModeTieredExpr
				}
				if mode == billing_setting.BillingModeTieredExpr && (!billing_setting.TaskExprCompatible(expression, schema) || !billing_setting.TaskPriceExpr(expression, overridden, false)) {
					expression = ""
				}
				pricing.BillingPluginVariants = append(pricing.BillingPluginVariants, PricingPluginVariant{
					PluginKey: provider.Meta.Key, PluginName: provider.Meta.Name, Icon: provider.Meta.Icon,
					BillingExpr: expression, BillingMode: mode,
					BillingUsageSchema: jsplugin.CloneUsageSchema(schema), BillingUsageExamples: jsplugin.CloneUsageExamples(examples),
				})
			}
		}
		newPricing = append(newPricing, pricing)
	}

	// 防止大更新后数据不通用
	if len(newPricing) > 0 {
		newPricing[0].PricingVersion = "5a90f2b86c08bd983a9a2e6d66c255f4eaef9c4bc934386d2b6ae84ef0ff1f1f"
	}

	// 刷新缓存映射，供高并发快速查询
	modelEnableGroupsLock.Lock()
	modelEnableGroups = make(map[string][]string)
	modelQuotaTypeMap = make(map[string]int)
	for _, p := range newPricing {
		modelEnableGroups[p.ModelName] = p.EnableGroup
		modelQuotaTypeMap[p.ModelName] = p.QuotaType
	}
	modelEnableGroupsLock.Unlock()

	snap := &pricingSnapshot{
		pricing:            newPricing,
		vendors:            newVendors,
		supportedEndpoints: newSupportedEndpoints,
		updatedAt:          time.Now(),
	}
	currentPricingSnapshot.Store(snap)
	InvalidateCatalogModelShelfCache()
	return snap
}

// GetSupportedEndpointMap 返回全局端点到路径的不可变快照映射
func GetSupportedEndpointMap() map[string]common.EndpointInfo {
	snap := loadPricingSnapshot()
	if snap == nil {
		return map[string]common.EndpointInfo{}
	}
	return snap.supportedEndpoints
}

// GetPricingBundle atomically returns pricing, vendors, and supported endpoints
// from a single immutable snapshot.
func GetPricingBundle() ([]Pricing, []PricingVendor, map[string]common.EndpointInfo) {
	snap := loadPricingSnapshot()
	if snap == nil {
		return nil, nil, map[string]common.EndpointInfo{}
	}
	return snap.pricing, snap.vendors, snap.supportedEndpoints
}

// GetModelQuotaTypes 返回指定模型的计费类型集合（来自缓存）
func GetModelQuotaTypes(modelName string) []int {
	GetPricing()

	modelEnableGroupsLock.RLock()
	quota, ok := modelQuotaTypeMap[modelName]
	modelEnableGroupsLock.RUnlock()
	if !ok {
		return []int{}
	}
	return []int{quota}
}

type readOnlyPricingFields struct {
	quotaType            int
	modelPrice           float64
	modelRatio           *float64
	completionRatio      float64
	cacheRatio           *float64
	createCacheRatio     *float64
	imageRatio           *float64
	audioRatio           *float64
	audioCompletionRatio *float64
}

func cloneOptionalFloat(v *float64) *float64 {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}

func (f readOnlyPricingFields) applyTo(pricing *Pricing) {
	pricing.QuotaType = f.quotaType
	pricing.ModelPrice = f.modelPrice
	pricing.ModelRatio = cloneOptionalFloat(f.modelRatio)
	pricing.CompletionRatio = f.completionRatio
	pricing.CacheRatio = cloneOptionalFloat(f.cacheRatio)
	pricing.CreateCacheRatio = cloneOptionalFloat(f.createCacheRatio)
	pricing.ImageRatio = cloneOptionalFloat(f.imageRatio)
	pricing.AudioRatio = cloneOptionalFloat(f.audioRatio)
	pricing.AudioCompletionRatio = cloneOptionalFloat(f.audioCompletionRatio)
}

const maxReadOnlyPricingProbeCacheSize = 2048

var (
	readOnlyPricingProbeCacheMu sync.RWMutex
	readOnlyPricingProbeCache   = make(map[string]readOnlyPricingFields)
)

// populateReadOnlyPricingFieldsFromExpr derives legacy display/compatibility
// fields (quota_type, model_price, model_ratio, completion_ratio, cache/image/
// audio ratios) purely read-only from the single-track billing expression so
// `/api/pricing` preserves its response schema without legacy ratio tables.
func populateReadOnlyPricingFieldsFromExpr(pricing *Pricing) {
	if pricing == nil || strings.TrimSpace(pricing.BillingExpr) == "" {
		return
	}
	expr := pricing.BillingExpr
	exprHash := billingexpr.ExprHashString(expr)
	usedVars := billingexpr.UsedVarsByHash(expr, exprHash)
	usesTimeProbe := usedVars["hour"] || usedVars["minute"] || usedVars["weekday"] || usedVars["month"] || usedVars["day"]

	if !usesTimeProbe {
		readOnlyPricingProbeCacheMu.RLock()
		cached, hit := readOnlyPricingProbeCache[exprHash]
		readOnlyPricingProbeCacheMu.RUnlock()
		if hit {
			cached.applyTo(pricing)
			return
		}
	}

	fields, ok := probeReadOnlyPricingFields(expr, exprHash, usedVars)
	if !ok {
		return
	}
	if !usesTimeProbe {
		readOnlyPricingProbeCacheMu.Lock()
		if len(readOnlyPricingProbeCache) >= maxReadOnlyPricingProbeCacheSize {
			readOnlyPricingProbeCache = make(map[string]readOnlyPricingFields)
		}
		readOnlyPricingProbeCache[exprHash] = fields
		readOnlyPricingProbeCacheMu.Unlock()
	}
	fields.applyTo(pricing)
}

func probeReadOnlyPricingFields(expr, exprHash string, usedVars map[string]bool) (readOnlyPricingFields, bool) {
	var fields readOnlyPricingFields
	if usedVars["u"] {
		// Task usage expressions return USD per custom usage facts; keep quota_type=1.
		fields.quotaType = 1
		return fields, true
	}
	oneMillion := decimal.NewFromInt(1_000_000)
	if billingexpr.UsesFixedPricingByHash(expr, exprHash) {
		if _, trace, err := billingexpr.RunExprByHash(expr, exprHash, billingexpr.TokenParams{}); err == nil && trace.BillingUnit == billingexpr.BillingUnitRequest && !trace.CostDec.IsNegative() {
			fields.quotaType = 1
			fields.modelPrice = trace.CostDec.Div(oneMillion).InexactFloat64()
			return fields, true
		}
	}
	// Evaluate base-tier $/1M token rates using a 1M probe in each lane at
	// Len=1000 (standard context tier).
	probeRate := func(params billingexpr.TokenParams) (decimal.Decimal, bool) {
		params.Len = 1000
		_, trace, err := billingexpr.RunExprByHash(expr, exprHash, params)
		if err != nil || trace.CostDec.IsNegative() {
			return decimal.Zero, false
		}
		return trace.CostDec.Div(oneMillion), true
	}
	pUSD, okP := probeRate(billingexpr.TokenParams{P: 1_000_000})
	if !okP {
		return readOnlyPricingFields{}, false
	}
	cUSD, _ := probeRate(billingexpr.TokenParams{C: 1_000_000})
	two := decimal.NewFromInt(2)
	modelRatio := pUSD.Div(two).InexactFloat64()
	fields.quotaType = 0
	fields.modelRatio = &modelRatio
	if pUSD.IsPositive() {
		fields.completionRatio = cUSD.Div(pUSD).InexactFloat64()
	} else if cUSD.IsPositive() {
		fields.completionRatio = cUSD.Div(two).InexactFloat64()
	} else {
		fields.completionRatio = 1
	}
	if usedVars["cr"] && pUSD.IsPositive() {
		if crUSD, ok := probeRate(billingexpr.TokenParams{CR: 1_000_000}); ok {
			r := crUSD.Div(pUSD).InexactFloat64()
			fields.cacheRatio = &r
		}
	}
	if usedVars["cc"] && pUSD.IsPositive() {
		if ccUSD, ok := probeRate(billingexpr.TokenParams{CC: 1_000_000}); ok {
			r := ccUSD.Div(pUSD).InexactFloat64()
			fields.createCacheRatio = &r
		}
	}
	if usedVars["img"] && pUSD.IsPositive() {
		if imgUSD, ok := probeRate(billingexpr.TokenParams{Img: 1_000_000}); ok {
			r := imgUSD.Div(pUSD).InexactFloat64()
			fields.imageRatio = &r
		}
	}
	var aiUSD decimal.Decimal
	var hasAI bool
	if usedVars["ai"] && pUSD.IsPositive() {
		if rate, ok := probeRate(billingexpr.TokenParams{AI: 1_000_000}); ok {
			aiUSD, hasAI = rate, true
			r := rate.Div(pUSD).InexactFloat64()
			fields.audioRatio = &r
		}
	}
	if usedVars["ao"] {
		if aoUSD, ok := probeRate(billingexpr.TokenParams{AO: 1_000_000}); ok {
			base := pUSD
			if hasAI && aiUSD.IsPositive() {
				base = aiUSD
			}
			if base.IsPositive() {
				r := aoUSD.Div(base).InexactFloat64()
				fields.audioCompletionRatio = &r
			}
		}
	}
	return fields, true
}
