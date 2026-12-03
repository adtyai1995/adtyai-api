package service

import (
	"context"
	"errors"
	"hash/fnv"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/tidwall/gjson"
)

const (
	ginKeyChannelAffinityCacheKey    = "channel_affinity_cache_key"
	ginKeyChannelAffinityTTLSeconds  = "channel_affinity_ttl_seconds"
	ginKeyChannelAffinityMeta        = "channel_affinity_meta"
	ginKeyChannelAffinityLogInfo     = "channel_affinity_log_info"
	ginKeyChannelAffinitySkipRetry   = "channel_affinity_skip_retry_on_failure"
	ginKeyChannelAffinityRetryOffset = "channel_affinity_retry_offset"

	channelAffinityCacheNamespace           = "new-api:channel_affinity:v1"
	channelAffinityUsageCacheStatsNamespace = "new-api:channel_affinity_usage_cache_stats:v1"
)

const (
	channelAffinityMaxScanKeys   = 200_000
	channelAffinityMaxRegexCache = 1024
)

type channelAffinityCacheParams struct {
	enabled           bool
	capacity          int
	defaultTTLSeconds int
	redisClient       *redis.Client
}

type channelAffinityCacheHolder struct {
	params channelAffinityCacheParams
	cache  *cachex.HybridCache[int]
}

type channelAffinityUsageCacheHolder struct {
	capacity          int
	defaultTTLSeconds int
	redisClient       *redis.Client
	cache             *cachex.HybridCache[ChannelAffinityUsageCacheCounters]
}

type channelAffinityRegexSnapshot struct {
	ordered  []string
	compiled map[string]*regexp.Regexp
}

var (
	channelAffinityCachePtr atomic.Pointer[channelAffinityCacheHolder]
	channelAffinityCacheMu  sync.Mutex

	channelAffinityUsageCacheStatsPtr atomic.Pointer[channelAffinityUsageCacheHolder]
	channelAffinityUsageCacheStatsMu  sync.Mutex

	channelAffinityRegexSnapshotPtr atomic.Pointer[channelAffinityRegexSnapshot]
	channelAffinityRegexMu          sync.Mutex
)

const channelAffinityUsageRedisIncrLua = `
local key = KEYS[1]
local hitDelta = tonumber(ARGV[1])
local cachedDelta = tonumber(ARGV[2])
local pchtDelta = tonumber(ARGV[3])
local promptDelta = tonumber(ARGV[4])
local completionDelta = tonumber(ARGV[5])
local totalTokensDelta = tonumber(ARGV[6])
local windowSec = ARGV[7]
local lastSeen = tonumber(ARGV[8])
local newMode = ARGV[9]
local ttlSec = tonumber(ARGV[10])

redis.call('HINCRBY', key, 'total', 1)
if hitDelta > 0 then redis.call('HINCRBY', key, 'hit', hitDelta) end
if cachedDelta > 0 then redis.call('HINCRBY', key, 'cached_tokens', cachedDelta) end
if pchtDelta > 0 then redis.call('HINCRBY', key, 'prompt_cache_hit_tokens', pchtDelta) end
if promptDelta > 0 then redis.call('HINCRBY', key, 'prompt_tokens', promptDelta) end
if completionDelta > 0 then redis.call('HINCRBY', key, 'completion_tokens', completionDelta) end
if totalTokensDelta > 0 then redis.call('HINCRBY', key, 'total_tokens', totalTokensDelta) end
redis.call('HSET', key, 'window_seconds', windowSec)
local curLastSeen = tonumber(redis.call('HGET', key, 'last_seen_at'))
if not curLastSeen or (lastSeen and lastSeen > curLastSeen) then
	redis.call('HSET', key, 'last_seen_at', ARGV[8])
end
if newMode ~= '' then
	local curMode = redis.call('HGET', key, 'cached_token_rate_mode')
	if not curMode or curMode == '' then
		redis.call('HSET', key, 'cached_token_rate_mode', newMode)
	elseif curMode ~= newMode and curMode ~= 'mixed' then
		redis.call('HSET', key, 'cached_token_rate_mode', 'mixed')
	end
end
if ttlSec > 0 then
	redis.call('EXPIRE', key, ttlSec)
end
return 1
`

var channelAffinityUsageRedisIncrScript = redis.NewScript(channelAffinityUsageRedisIncrLua)

type channelAffinityMeta struct {
	CacheKey       string
	TTLSeconds     int
	RuleName       string
	SkipRetry      bool
	ParamTemplate  map[string]any
	KeySourceType  string
	KeySourceKey   string
	KeySourcePath  string
	KeyHint        string
	KeyFingerprint string
	UsingGroup     string
	ModelName      string
	RequestPath    string
}

type ChannelAffinityStatsContext struct {
	RuleName       string
	UsingGroup     string
	KeyFingerprint string
	TTLSeconds     int64
}

const (
	cacheTokenRateModeCachedOverPrompt           = "cached_over_prompt"
	cacheTokenRateModeCachedOverPromptPlusCached = "cached_over_prompt_plus_cached"
	cacheTokenRateModeMixed                      = "mixed"
)

type ChannelAffinityCacheStats struct {
	Enabled       bool           `json:"enabled"`
	Total         int            `json:"total"`
	Unknown       int            `json:"unknown"`
	ByRuleName    map[string]int `json:"by_rule_name"`
	CacheCapacity int            `json:"cache_capacity"`
	CacheAlgo     string         `json:"cache_algo"`
}

func effectiveChannelAffinityCacheParamsFrom(setting *operation_setting.ChannelAffinitySetting) channelAffinityCacheParams {
	params := channelAffinityCacheParams{
		enabled:           false,
		capacity:          100_000,
		defaultTTLSeconds: 3600,
		redisClient:       common.RDB,
	}
	if setting != nil {
		params.enabled = setting.Enabled
		if setting.MaxEntries > 0 {
			params.capacity = setting.MaxEntries
		}
		if setting.DefaultTTLSeconds > 0 {
			params.defaultTTLSeconds = setting.DefaultTTLSeconds
		}
	}
	return params
}

func resetChannelAffinityCacheIfDisabled(setting *operation_setting.ChannelAffinitySetting) {
	if setting != nil && setting.Enabled {
		return
	}
	if h := channelAffinityCachePtr.Load(); h != nil && h.params.enabled {
		channelAffinityCacheMu.Lock()
		if cur := channelAffinityCachePtr.Load(); cur != nil && cur.params.enabled {
			channelAffinityCachePtr.Store(nil)
		}
		channelAffinityCacheMu.Unlock()
	}
}

func getChannelAffinityCache() *cachex.HybridCache[int] {
	return getChannelAffinityCacheForSetting(operation_setting.GetChannelAffinitySetting())
}

func getChannelAffinityCacheForSetting(setting *operation_setting.ChannelAffinitySetting) *cachex.HybridCache[int] {
	params := effectiveChannelAffinityCacheParamsFrom(setting)

	if h := channelAffinityCachePtr.Load(); h != nil && h.params == params {
		return h.cache
	}

	channelAffinityCacheMu.Lock()
	defer channelAffinityCacheMu.Unlock()
	if h := channelAffinityCachePtr.Load(); h != nil && h.params == params {
		return h.cache
	}

	capSize := params.capacity
	ttlSec := params.defaultTTLSeconds
	cache := cachex.NewHybridCache[int](cachex.HybridCacheConfig[int]{
		Namespace: cachex.Namespace(channelAffinityCacheNamespace),
		Redis:     params.redisClient,
		RedisEnabled: func() bool {
			return common.RedisEnabled && common.RDB != nil
		},
		RedisCodec: cachex.IntCodec{},
		Memory: func() *cachex.LRUCache[string, int] {
			return cachex.NewLRUCache[string, int](capSize, time.Duration(ttlSec)*time.Second)
		},
	})
	channelAffinityCachePtr.Store(&channelAffinityCacheHolder{
		params: params,
		cache:  cache,
	})
	return cache
}

func GetChannelAffinityCacheStats() (ChannelAffinityCacheStats, error) {
	setting := operation_setting.GetChannelAffinitySetting()
	if setting == nil {
		return ChannelAffinityCacheStats{
			Enabled:    false,
			Total:      0,
			Unknown:    0,
			ByRuleName: map[string]int{},
		}, nil
	}

	cache := getChannelAffinityCacheForSetting(setting)
	mainCap, _ := cache.Capacity()
	mainAlgo, _ := cache.Algorithm()

	rules := setting.Rules
	ruleByName := make(map[string]operation_setting.ChannelAffinityRule, len(rules))
	for _, r := range rules {
		name := strings.TrimSpace(r.Name)
		if name == "" {
			continue
		}
		if !r.IncludeRuleName {
			continue
		}
		ruleByName[name] = r
	}

	byRuleName := make(map[string]int, len(ruleByName))
	for name := range ruleByName {
		byRuleName[name] = 0
	}

	total := 0
	unknown := 0
	prefix := channelAffinityCacheNamespace + ":"
	if err := cache.ScanKeys(channelAffinityMaxScanKeys, func(k string) bool {
		total++
		if !strings.HasPrefix(k, prefix) {
			unknown++
			return true
		}
		rest := strings.TrimPrefix(k, prefix)
		parts := strings.Split(rest, ":")
		if len(parts) < 2 {
			unknown++
			return true
		}
		ruleName := parts[0]
		rule, ok := ruleByName[ruleName]
		if !ok {
			unknown++
			return true
		}
		if rule.IncludeModelName && len(parts) < 3 {
			unknown++
			return true
		}
		if rule.IncludeUsingGroup {
			minParts := 3
			if rule.IncludeModelName {
				minParts = 4
			}
			if len(parts) < minParts {
				unknown++
				return true
			}
		}
		byRuleName[ruleName]++
		return true
	}); err != nil {
		common.SysError(common.LogText("channel affinity cache list keys failed: err=%v", err))
		return ChannelAffinityCacheStats{}, err
	}

	return ChannelAffinityCacheStats{
		Enabled:       setting.Enabled,
		Total:         total,
		Unknown:       unknown,
		ByRuleName:    byRuleName,
		CacheCapacity: mainCap,
		CacheAlgo:     mainAlgo,
	}, nil
}

func ClearChannelAffinityCacheAll() (int, error) {
	cache := getChannelAffinityCache()
	return cache.ClearAll(channelAffinityMaxScanKeys)
}

func ClearChannelAffinityCacheByRuleName(ruleName string) (int, error) {
	ruleName = strings.TrimSpace(ruleName)
	if ruleName == "" {
		return 0, common.NewMessage("rule_name cannot be empty")
	}

	setting := operation_setting.GetChannelAffinitySetting()
	if setting == nil {
		return 0, common.NewMessage("Channel affinity settings are not initialized")
	}

	var matchedRule *operation_setting.ChannelAffinityRule
	for i := range setting.Rules {
		r := &setting.Rules[i]
		if strings.TrimSpace(r.Name) != ruleName {
			continue
		}
		matchedRule = r
		break
	}
	if matchedRule == nil {
		return 0, common.NewMessage("Unknown rule name")
	}
	if !matchedRule.IncludeRuleName {
		return 0, common.NewMessage("This rule does not have include_rule_name enabled, so its cache cannot be cleared by rule")
	}

	cache := getChannelAffinityCacheForSetting(setting)
	deleted, err := cache.DeleteByPrefixLimit(ruleName, channelAffinityMaxScanKeys)
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

func rulesMatchRegexSnapshot(rules []operation_setting.ChannelAffinityRule, snap *channelAffinityRegexSnapshot) bool {
	if snap == nil {
		return false
	}
	idx := 0
	for i := range rules {
		r := &rules[i]
		for _, p := range r.ModelRegex {
			if p == "" {
				continue
			}
			if idx >= len(snap.ordered) || snap.ordered[idx] != p {
				return false
			}
			idx++
		}
		for _, p := range r.PathRegex {
			if p == "" {
				continue
			}
			if idx >= len(snap.ordered) || snap.ordered[idx] != p {
				return false
			}
			idx++
		}
		if r.ValueRegex != "" {
			if idx >= len(snap.ordered) || snap.ordered[idx] != r.ValueRegex {
				return false
			}
			idx++
		}
	}
	return idx == len(snap.ordered)
}

func getChannelAffinityRegexSnapshot(rules []operation_setting.ChannelAffinityRule) *channelAffinityRegexSnapshot {
	if snap := channelAffinityRegexSnapshotPtr.Load(); rulesMatchRegexSnapshot(rules, snap) {
		return snap
	}

	channelAffinityRegexMu.Lock()
	defer channelAffinityRegexMu.Unlock()
	if snap := channelAffinityRegexSnapshotPtr.Load(); rulesMatchRegexSnapshot(rules, snap) {
		return snap
	}

	var ordered []string
	compiled := make(map[string]*regexp.Regexp)
	addPattern := func(p string) {
		if p == "" {
			return
		}
		ordered = append(ordered, p)
		if _, exists := compiled[p]; exists {
			return
		}
		if len(compiled) >= channelAffinityMaxRegexCache {
			return
		}
		re, err := regexp.Compile(p)
		if err != nil {
			compiled[p] = nil
			return
		}
		compiled[p] = re
	}

	for i := range rules {
		r := &rules[i]
		for _, p := range r.ModelRegex {
			addPattern(p)
		}
		for _, p := range r.PathRegex {
			addPattern(p)
		}
		addPattern(r.ValueRegex)
	}

	snap := &channelAffinityRegexSnapshot{
		ordered:  ordered,
		compiled: compiled,
	}
	channelAffinityRegexSnapshotPtr.Store(snap)
	return snap
}

func matchAnyRegexSnapshot(snap *channelAffinityRegexSnapshot, patterns []string, s string) bool {
	if len(patterns) == 0 || s == "" {
		return false
	}
	for _, pattern := range patterns {
		if pattern == "" {
			continue
		}
		var re *regexp.Regexp
		if snap != nil {
			if cached, ok := snap.compiled[pattern]; ok {
				re = cached
			} else {
				compiled, err := regexp.Compile(pattern)
				if err == nil {
					re = compiled
				}
			}
		} else {
			compiled, err := regexp.Compile(pattern)
			if err == nil {
				re = compiled
			}
		}
		if re != nil && re.MatchString(s) {
			return true
		}
	}
	return false
}

func matchAnyIncludeFold(patterns []string, s string) bool {
	if len(patterns) == 0 || s == "" {
		return false
	}
	sLower := strings.ToLower(s)
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.Contains(sLower, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

func extractChannelAffinityValue(c *gin.Context, src operation_setting.ChannelAffinityKeySource) string {
	switch src.Type {
	case "context_int":
		if src.Key == "" {
			return ""
		}
		v := c.GetInt(src.Key)
		if v <= 0 {
			return ""
		}
		return strconv.Itoa(v)
	case "context_string":
		if src.Key == "" {
			return ""
		}
		return strings.TrimSpace(c.GetString(src.Key))
	case "request_header":
		if c == nil || c.Request == nil || src.Key == "" {
			return ""
		}
		return strings.TrimSpace(c.Request.Header.Get(src.Key))
	case "gjson":
		if src.Path == "" {
			return ""
		}
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return ""
		}
		body, err := storage.Bytes()
		if err != nil || len(body) == 0 {
			return ""
		}
		res := gjson.GetBytes(body, src.Path)
		if !res.Exists() {
			return ""
		}
		switch res.Type {
		case gjson.String, gjson.Number, gjson.True, gjson.False:
			return strings.TrimSpace(res.String())
		default:
			return strings.TrimSpace(res.Raw)
		}
	default:
		return ""
	}
}

func buildChannelAffinityCacheKeySuffix(rule operation_setting.ChannelAffinityRule, modelName string, usingGroup string, affinityValue string) string {
	parts := make([]string, 0, 4)
	if rule.IncludeRuleName && rule.Name != "" {
		parts = append(parts, rule.Name)
	}
	if rule.IncludeModelName && modelName != "" {
		parts = append(parts, modelName)
	}
	if rule.IncludeUsingGroup && usingGroup != "" {
		parts = append(parts, usingGroup)
	}
	parts = append(parts, affinityValue)
	return strings.Join(parts, ":")
}

func setChannelAffinityContext(c *gin.Context, meta channelAffinityMeta) {
	c.Set(ginKeyChannelAffinityCacheKey, meta.CacheKey)
	c.Set(ginKeyChannelAffinityTTLSeconds, meta.TTLSeconds)
	c.Set(ginKeyChannelAffinityMeta, meta)
}

func getChannelAffinityContext(c *gin.Context) (string, int, bool) {
	keyAny, ok := c.Get(ginKeyChannelAffinityCacheKey)
	if !ok {
		return "", 0, false
	}
	key, ok := keyAny.(string)
	if !ok || key == "" {
		return "", 0, false
	}
	ttlAny, ok := c.Get(ginKeyChannelAffinityTTLSeconds)
	if !ok {
		return key, 0, true
	}
	ttlSeconds, _ := ttlAny.(int)
	return key, ttlSeconds, true
}

func getChannelAffinityMeta(c *gin.Context) (channelAffinityMeta, bool) {
	anyMeta, ok := c.Get(ginKeyChannelAffinityMeta)
	if !ok {
		return channelAffinityMeta{}, false
	}
	meta, ok := anyMeta.(channelAffinityMeta)
	if !ok {
		return channelAffinityMeta{}, false
	}
	return meta, true
}

func GetChannelAffinityStatsContext(c *gin.Context) (ChannelAffinityStatsContext, bool) {
	if c == nil {
		return ChannelAffinityStatsContext{}, false
	}
	meta, ok := getChannelAffinityMeta(c)
	if !ok {
		return ChannelAffinityStatsContext{}, false
	}
	ruleName := strings.TrimSpace(meta.RuleName)
	keyFp := strings.TrimSpace(meta.KeyFingerprint)
	usingGroup := strings.TrimSpace(meta.UsingGroup)
	if ruleName == "" || keyFp == "" {
		return ChannelAffinityStatsContext{}, false
	}
	ttlSeconds := int64(meta.TTLSeconds)
	if ttlSeconds <= 0 {
		return ChannelAffinityStatsContext{}, false
	}
	return ChannelAffinityStatsContext{
		RuleName:       ruleName,
		UsingGroup:     usingGroup,
		KeyFingerprint: keyFp,
		TTLSeconds:     ttlSeconds,
	}, true
}

func affinityFingerprint(s string) string {
	if s == "" {
		return ""
	}
	hex := common.Sha1([]byte(s))
	if len(hex) >= 8 {
		return hex[:8]
	}
	return hex
}

func buildChannelAffinityKeyHint(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	if len(s) <= 12 {
		return s
	}
	return s[:4] + "..." + s[len(s)-4:]
}

func cloneStringAnyMap(src map[string]any) map[string]any {
	if len(src) == 0 {
		return map[string]any{}
	}
	dst := make(map[string]any, len(src))
	maps.Copy(dst, src)
	return dst
}

func mergeChannelOverride(base map[string]any, tpl map[string]any) map[string]any {
	if len(base) == 0 && len(tpl) == 0 {
		return map[string]any{}
	}
	if len(tpl) == 0 {
		return base
	}
	out := cloneStringAnyMap(base)
	for k, v := range tpl {
		if strings.EqualFold(strings.TrimSpace(k), "operations") {
			baseOps, hasBaseOps := extractParamOperations(out[k])
			tplOps, hasTplOps := extractParamOperations(v)
			if hasTplOps {
				if hasBaseOps {
					out[k] = append(tplOps, baseOps...)
				} else {
					out[k] = tplOps
				}
				continue
			}
		}
		if _, exists := out[k]; exists {
			continue
		}
		out[k] = v
	}
	return out
}

func extractParamOperations(value any) ([]any, bool) {
	switch ops := value.(type) {
	case []any:
		if len(ops) == 0 {
			return []any{}, true
		}
		cloned := make([]any, 0, len(ops))
		cloned = append(cloned, ops...)
		return cloned, true
	case []map[string]any:
		cloned := make([]any, 0, len(ops))
		for _, op := range ops {
			cloned = append(cloned, op)
		}
		return cloned, true
	default:
		return nil, false
	}
}

func appendChannelAffinityTemplateAdminInfo(c *gin.Context, meta channelAffinityMeta) {
	if c == nil {
		return
	}
	if len(meta.ParamTemplate) == 0 {
		return
	}

	templateInfo := map[string]any{
		"applied":             true,
		"rule_name":           meta.RuleName,
		"param_override_keys": len(meta.ParamTemplate),
	}
	if anyInfo, ok := c.Get(ginKeyChannelAffinityLogInfo); ok {
		if info, ok := anyInfo.(map[string]any); ok {
			info["override_template"] = templateInfo
			c.Set(ginKeyChannelAffinityLogInfo, info)
			return
		}
	}
	c.Set(ginKeyChannelAffinityLogInfo, map[string]any{
		"reason":            meta.RuleName,
		"rule_name":         meta.RuleName,
		"using_group":       meta.UsingGroup,
		"model":             meta.ModelName,
		"request_path":      meta.RequestPath,
		"key_source":        meta.KeySourceType,
		"key_key":           meta.KeySourceKey,
		"key_path":          meta.KeySourcePath,
		"key_hint":          meta.KeyHint,
		"key_fp":            meta.KeyFingerprint,
		"override_template": templateInfo,
	})
}

// matchChannelAffinityParamTemplate resolves CLI passthrough header templates
// (ParamOverrideTemplate) independently of affinity key extraction, ValueRegex,
// channel pinning, and the global channel_affinity_setting.enabled toggle.
func matchChannelAffinityParamTemplate(c *gin.Context, modelName string) (channelAffinityMeta, bool) {
	if c == nil {
		return channelAffinityMeta{}, false
	}
	setting := operation_setting.GetChannelAffinitySetting()
	if setting == nil || len(setting.Rules) == 0 {
		return channelAffinityMeta{}, false
	}
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		modelName = strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyOriginalModel))
	}
	path := ""
	if c.Request != nil && c.Request.URL != nil {
		path = c.Request.URL.Path
	}
	userAgent := ""
	if c.Request != nil {
		userAgent = c.Request.UserAgent()
	}
	regexSnap := getChannelAffinityRegexSnapshot(setting.Rules)
	for _, rule := range setting.Rules {
		if len(rule.ParamOverrideTemplate) == 0 {
			continue
		}
		if !matchAnyRegexSnapshot(regexSnap, rule.ModelRegex, modelName) {
			continue
		}
		if len(rule.PathRegex) > 0 && !matchAnyRegexSnapshot(regexSnap, rule.PathRegex, path) {
			continue
		}
		if len(rule.UserAgentInclude) > 0 && !matchAnyIncludeFold(rule.UserAgentInclude, userAgent) {
			continue
		}
		return channelAffinityMeta{
			RuleName:      rule.Name,
			ParamTemplate: cloneStringAnyMap(rule.ParamOverrideTemplate),
			ModelName:     modelName,
			RequestPath:   path,
		}, true
	}
	return channelAffinityMeta{}, false
}

// ApplyChannelAffinityOverrideTemplate merges per-rule channel override templates onto the selected channel override config.
func ApplyChannelAffinityOverrideTemplate(c *gin.Context, paramOverride map[string]any, modelNames ...string) (map[string]any, bool) {
	if c == nil {
		return paramOverride, false
	}
	meta, ok := getChannelAffinityMeta(c)
	if !ok || len(meta.ParamTemplate) == 0 {
		modelName := ""
		if len(modelNames) > 0 {
			modelName = modelNames[0]
		}
		matched, found := matchChannelAffinityParamTemplate(c, modelName)
		if !found || len(matched.ParamTemplate) == 0 {
			return paramOverride, false
		}
		meta = matched
	}

	mergedParam := mergeChannelOverride(paramOverride, meta.ParamTemplate)
	appendChannelAffinityTemplateAdminInfo(c, meta)
	return mergedParam, true
}

func GetPreferredChannelByAffinity(c *gin.Context, modelName string, usingGroup string) (int, bool) {
	setting := operation_setting.GetChannelAffinitySetting()
	state := RequestPolicy(c)
	if setting == nil || !setting.Enabled {
		resetChannelAffinityCacheIfDisabled(setting)
		return 0, false
	}
	path := ""
	if c != nil && c.Request != nil && c.Request.URL != nil {
		path = c.Request.URL.Path
	}
	userAgent := ""
	if c != nil && c.Request != nil {
		userAgent = c.Request.UserAgent()
	}

	regexSnap := getChannelAffinityRegexSnapshot(setting.Rules)
	for _, rule := range setting.Rules {
		if !matchAnyRegexSnapshot(regexSnap, rule.ModelRegex, modelName) {
			continue
		}
		if len(rule.PathRegex) > 0 && !matchAnyRegexSnapshot(regexSnap, rule.PathRegex, path) {
			continue
		}
		if len(rule.UserAgentInclude) > 0 && !matchAnyIncludeFold(rule.UserAgentInclude, userAgent) {
			continue
		}
		var affinityValue string
		var usedSource operation_setting.ChannelAffinityKeySource
		for _, src := range rule.KeySources {
			affinityValue = extractChannelAffinityValue(c, src)
			if affinityValue != "" {
				usedSource = src
				break
			}
		}
		if affinityValue == "" {
			continue
		}
		if rule.ValueRegex != "" && !matchAnyRegexSnapshot(regexSnap, []string{rule.ValueRegex}, affinityValue) {
			continue
		}

		ttlSeconds := rule.TTLSeconds
		if ttlSeconds <= 0 {
			ttlSeconds = setting.DefaultTTLSeconds
		}
		cacheKeySuffix := buildChannelAffinityCacheKeySuffix(rule, modelName, usingGroup, affinityValue)
		cacheKeyFull := channelAffinityCacheNamespace + ":" + cacheKeySuffix
		state.SessionMode, state.SessionModeSource = EffectiveSessionMode(setting, rule)
		state.RuleName = rule.Name
		setChannelAffinityContext(c, channelAffinityMeta{
			CacheKey:       cacheKeyFull,
			TTLSeconds:     ttlSeconds,
			RuleName:       rule.Name,
			SkipRetry:      state.SessionMode == "strict",
			ParamTemplate:  cloneStringAnyMap(rule.ParamOverrideTemplate),
			KeySourceType:  strings.TrimSpace(usedSource.Type),
			KeySourceKey:   strings.TrimSpace(usedSource.Key),
			KeySourcePath:  strings.TrimSpace(usedSource.Path),
			KeyHint:        buildChannelAffinityKeyHint(affinityValue),
			KeyFingerprint: affinityFingerprint(affinityValue),
			UsingGroup:     usingGroup,
			ModelName:      modelName,
			RequestPath:    path,
		})

		state.AddEvent(PolicyEvent{Decision: PolicyDecision{Action: "match", Reason: "session_rule_matched", Source: "session_rule"}})
		if state.SessionMode == "off" {
			return 0, false
		}
		cache := getChannelAffinityCacheForSetting(setting)
		channelID, found, err := cache.Get(cacheKeySuffix)
		if err != nil {
			common.SysError(common.LogText("channel affinity cache get failed: key=%s, err=%v", cacheKeyFull, err))
			return 0, false
		}
		if found {
			return channelID, true
		}
		return 0, false
	}
	return 0, false
}

func ShouldSkipRetryAfterChannelAffinityFailure(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, ok := c.Get(ginKeyChannelAffinitySkipRetry)
	if !ok {
		return false
	}
	b, ok := v.(bool)
	return ok && b
}

func ClearCurrentChannelAffinityCache(c *gin.Context) bool {
	if c == nil {
		return false
	}
	cacheKey, _, ok := getChannelAffinityContext(c)
	if !ok || cacheKey == "" {
		return false
	}

	cache := getChannelAffinityCache()
	deleted, err := cache.DeleteMany([]string{cacheKey})
	if err != nil {
		common.SysError(common.LogText("channel affinity cache delete current failed: err=%v", err))
		return false
	}
	c.Set(ginKeyChannelAffinitySkipRetry, false)
	for _, ok := range deleted {
		if ok {
			return true
		}
	}
	return false
}

func ShouldKeepChannelAffinityOnChannelDisabled() bool {
	setting := operation_setting.GetChannelAffinitySetting()
	if setting == nil {
		return false
	}
	return setting.KeepOnChannelDisabled
}

func MarkChannelAffinityUsed(c *gin.Context, selectedGroup string, channelID int) {
	if c == nil || channelID <= 0 {
		return
	}
	meta, ok := getChannelAffinityMeta(c)
	if !ok {
		return
	}
	c.Set(ginKeyChannelAffinitySkipRetry, meta.SkipRetry)
	// Affinity consumes an attempt, but does not visit a normal priority tier.
	c.Set(ginKeyChannelAffinityRetryOffset, 1)
	info := map[string]any{
		"reason":         meta.RuleName,
		"rule_name":      meta.RuleName,
		"using_group":    meta.UsingGroup,
		"selected_group": selectedGroup,
		"model":          meta.ModelName,
		"request_path":   meta.RequestPath,
		"channel_id":     channelID,
		"key_source":     meta.KeySourceType,
		"key_key":        meta.KeySourceKey,
		"key_path":       meta.KeySourcePath,
		"key_hint":       meta.KeyHint,
		"key_fp":         meta.KeyFingerprint,
	}
	c.Set(ginKeyChannelAffinityLogInfo, info)
}

func AppendChannelAffinityAdminInfo(c *gin.Context, other *model.LogOther) {
	if c == nil || other == nil {
		return
	}
	anyInfo, ok := c.Get(ginKeyChannelAffinityLogInfo)
	if !ok || anyInfo == nil {
		return
	}
	// The hint can be the whole session value for short keys; logs keep only
	// the fingerprint.
	if info, ok := anyInfo.(map[string]any); ok {
		sanitized := cloneStringAnyMap(info)
		delete(sanitized, "key_hint")
		anyInfo = sanitized
	}
	other.SetAdmin("channel_affinity", anyInfo)
}

func RecordChannelAffinity(c *gin.Context, channelID int) {
	if channelID <= 0 {
		return
	}
	setting := operation_setting.GetChannelAffinitySetting()
	if RequestPolicy(c).SessionMode == "off" {
		return
	}
	if setting == nil || !setting.Enabled {
		resetChannelAffinityCacheIfDisabled(setting)
		return
	}
	if setting.SwitchOnSuccess && c != nil {
		if successChannelID := c.GetInt("channel_id"); successChannelID > 0 {
			channelID = successChannelID
		}
	}
	cacheKey, ttlSeconds, ok := getChannelAffinityContext(c)
	if !ok {
		return
	}
	if ttlSeconds <= 0 {
		ttlSeconds = setting.DefaultTTLSeconds
	}
	if ttlSeconds <= 0 {
		ttlSeconds = 3600
	}
	cache := getChannelAffinityCacheForSetting(setting)
	if err := cache.SetWithTTL(cacheKey, channelID, time.Duration(ttlSeconds)*time.Second); err != nil {
		common.SysError(common.LogText("channel affinity cache set failed: key=%s, err=%v", cacheKey, err))
	}
}

type ChannelAffinityUsageCacheStats struct {
	RuleName            string `json:"rule_name"`
	UsingGroup          string `json:"using_group"`
	KeyFingerprint      string `json:"key_fp"`
	CachedTokenRateMode string `json:"cached_token_rate_mode"`

	Hit           int64 `json:"hit"`
	Total         int64 `json:"total"`
	WindowSeconds int64 `json:"window_seconds"`

	PromptTokens         int64 `json:"prompt_tokens"`
	CompletionTokens     int64 `json:"completion_tokens"`
	TotalTokens          int64 `json:"total_tokens"`
	CachedTokens         int64 `json:"cached_tokens"`
	PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens"`
	LastSeenAt           int64 `json:"last_seen_at"`
}

type ChannelAffinityUsageCacheCounters struct {
	CachedTokenRateMode string `json:"cached_token_rate_mode"`

	Hit           int64 `json:"hit"`
	Total         int64 `json:"total"`
	WindowSeconds int64 `json:"window_seconds"`

	PromptTokens         int64 `json:"prompt_tokens"`
	CompletionTokens     int64 `json:"completion_tokens"`
	TotalTokens          int64 `json:"total_tokens"`
	CachedTokens         int64 `json:"cached_tokens"`
	PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens"`
	LastSeenAt           int64 `json:"last_seen_at"`
}

var channelAffinityUsageCacheStatsLocks [64]sync.Mutex

// ObserveChannelAffinityUsageCacheByRelayFormat records usage cache stats with a stable rate mode derived from relay format.
func ObserveChannelAffinityUsageCacheByRelayFormat(c *gin.Context, usage *dto.Usage, relayFormat types.RelayFormat) {
	ObserveChannelAffinityUsageCacheFromContext(c, usage, cachedTokenRateModeByRelayFormat(relayFormat))
}

func ObserveChannelAffinityUsageCacheFromContext(c *gin.Context, usage *dto.Usage, cachedTokenRateMode string) {
	statsCtx, ok := GetChannelAffinityStatsContext(c)
	if !ok {
		return
	}
	observeChannelAffinityUsageCache(statsCtx, usage, cachedTokenRateMode)
}

func channelAffinityUsageRedisHashKey(entryKey string) string {
	return channelAffinityUsageCacheStatsNamespace + ":h:" + entryKey
}

func GetChannelAffinityUsageCacheStats(ruleName, usingGroup, keyFp string) ChannelAffinityUsageCacheStats {
	ruleName = strings.TrimSpace(ruleName)
	usingGroup = strings.TrimSpace(usingGroup)
	keyFp = strings.TrimSpace(keyFp)

	entryKey := channelAffinityUsageCacheEntryKey(ruleName, usingGroup, keyFp)
	if entryKey == "" {
		return ChannelAffinityUsageCacheStats{
			RuleName:       ruleName,
			UsingGroup:     usingGroup,
			KeyFingerprint: keyFp,
		}
	}

	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		fields, err := common.RDB.HGetAll(ctx, channelAffinityUsageRedisHashKey(entryKey)).Result()
		cancel()
		if err == nil && len(fields) > 0 {
			parseInt64 := func(k string) int64 {
				v, _ := strconv.ParseInt(fields[k], 10, 64)
				return v
			}
			return ChannelAffinityUsageCacheStats{
				CachedTokenRateMode:  normalizeCachedTokenRateMode(fields["cached_token_rate_mode"]),
				RuleName:             ruleName,
				UsingGroup:           usingGroup,
				KeyFingerprint:       keyFp,
				Hit:                  parseInt64("hit"),
				Total:                parseInt64("total"),
				WindowSeconds:        parseInt64("window_seconds"),
				PromptTokens:         parseInt64("prompt_tokens"),
				CompletionTokens:     parseInt64("completion_tokens"),
				TotalTokens:          parseInt64("total_tokens"),
				CachedTokens:         parseInt64("cached_tokens"),
				PromptCacheHitTokens: parseInt64("prompt_cache_hit_tokens"),
				LastSeenAt:           parseInt64("last_seen_at"),
			}
		}
	}

	cache := getChannelAffinityUsageCacheStatsCache()
	v, found, err := cache.Get(entryKey)
	if err != nil || !found {
		return ChannelAffinityUsageCacheStats{
			RuleName:       ruleName,
			UsingGroup:     usingGroup,
			KeyFingerprint: keyFp,
		}
	}
	return ChannelAffinityUsageCacheStats{
		CachedTokenRateMode:  v.CachedTokenRateMode,
		RuleName:             ruleName,
		UsingGroup:           usingGroup,
		KeyFingerprint:       keyFp,
		Hit:                  v.Hit,
		Total:                v.Total,
		WindowSeconds:        v.WindowSeconds,
		PromptTokens:         v.PromptTokens,
		CompletionTokens:     v.CompletionTokens,
		TotalTokens:          v.TotalTokens,
		CachedTokens:         v.CachedTokens,
		PromptCacheHitTokens: v.PromptCacheHitTokens,
		LastSeenAt:           v.LastSeenAt,
	}
}

func incrChannelAffinityUsageRedisPipeline(
	ctx context.Context,
	rdb *redis.Client,
	hashKey string,
	hitDelta, cachedTokens, promptCacheHitTokens, promptTokens, completionTokens, totalTokens, windowSeconds, nowUnix int64,
	currentMode string,
) error {
	pipe := rdb.Pipeline()
	pipe.HIncrBy(ctx, hashKey, "total", 1)
	if hitDelta > 0 {
		pipe.HIncrBy(ctx, hashKey, "hit", hitDelta)
	}
	if cachedTokens > 0 {
		pipe.HIncrBy(ctx, hashKey, "cached_tokens", cachedTokens)
	}
	if promptCacheHitTokens > 0 {
		pipe.HIncrBy(ctx, hashKey, "prompt_cache_hit_tokens", promptCacheHitTokens)
	}
	if promptTokens > 0 {
		pipe.HIncrBy(ctx, hashKey, "prompt_tokens", promptTokens)
	}
	if completionTokens > 0 {
		pipe.HIncrBy(ctx, hashKey, "completion_tokens", completionTokens)
	}
	if totalTokens > 0 {
		pipe.HIncrBy(ctx, hashKey, "total_tokens", totalTokens)
	}
	pipe.HSet(ctx, hashKey, "window_seconds", windowSeconds)
	pipe.HSet(ctx, hashKey, "last_seen_at", nowUnix)
	if currentMode != "" {
		pipe.HSetNX(ctx, hashKey, "cached_token_rate_mode", currentMode)
	}
	if windowSeconds > 0 {
		pipe.Expire(ctx, hashKey, time.Duration(windowSeconds)*time.Second)
	}
	_, err := pipe.Exec(ctx)
	return err
}

func observeChannelAffinityUsageCache(statsCtx ChannelAffinityStatsContext, usage *dto.Usage, cachedTokenRateMode string) {
	entryKey := channelAffinityUsageCacheEntryKey(statsCtx.RuleName, statsCtx.UsingGroup, statsCtx.KeyFingerprint)
	if entryKey == "" {
		return
	}

	windowSeconds := statsCtx.TTLSeconds
	if windowSeconds <= 0 {
		return
	}

	currentMode := normalizeCachedTokenRateMode(cachedTokenRateMode)
	hit, cachedTokens, promptCacheHitTokens := usageCacheSignals(usage)
	promptTokens := int64(usagePromptTokens(usage))
	completionTokens := int64(usageCompletionTokens(usage))
	totalTokens := int64(usageTotalTokens(usage))
	nowUnix := time.Now().Unix()

	if common.RedisEnabled && common.RDB != nil {
		hitDelta := int64(0)
		if hit {
			hitDelta = 1
		}
		hashKey := channelAffinityUsageRedisHashKey(entryKey)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := channelAffinityUsageRedisIncrScript.Run(
			ctx,
			common.RDB,
			[]string{hashKey},
			hitDelta,
			cachedTokens,
			promptCacheHitTokens,
			promptTokens,
			completionTokens,
			totalTokens,
			windowSeconds,
			nowUnix,
			currentMode,
			windowSeconds,
		).Err()
		if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			err = incrChannelAffinityUsageRedisPipeline(
				ctx,
				common.RDB,
				hashKey,
				hitDelta,
				cachedTokens,
				promptCacheHitTokens,
				promptTokens,
				completionTokens,
				totalTokens,
				windowSeconds,
				nowUnix,
				currentMode,
			)
		}
		cancel()
		if err != nil {
			common.SysError(common.LogText("channel affinity usage stats redis update failed: key=%s, err=%v", hashKey, err))
		}
		return
	}

	cache := getChannelAffinityUsageCacheStatsCache()
	ttl := time.Duration(windowSeconds) * time.Second

	lock := channelAffinityUsageCacheStatsLock(entryKey)
	lock.Lock()
	defer lock.Unlock()

	prev, found, err := cache.Get(entryKey)
	if err != nil {
		return
	}
	next := prev
	if !found {
		next = ChannelAffinityUsageCacheCounters{}
	}
	if currentMode != "" {
		if next.CachedTokenRateMode == "" {
			next.CachedTokenRateMode = currentMode
		} else if next.CachedTokenRateMode != currentMode && next.CachedTokenRateMode != cacheTokenRateModeMixed {
			next.CachedTokenRateMode = cacheTokenRateModeMixed
		}
	}
	next.Total++
	if hit {
		next.Hit++
	}
	next.WindowSeconds = windowSeconds
	next.LastSeenAt = nowUnix
	next.CachedTokens += cachedTokens
	next.PromptCacheHitTokens += promptCacheHitTokens
	next.PromptTokens += promptTokens
	next.CompletionTokens += completionTokens
	next.TotalTokens += totalTokens
	_ = cache.SetWithTTL(entryKey, next, ttl)
}

func normalizeCachedTokenRateMode(mode string) string {
	switch mode {
	case cacheTokenRateModeCachedOverPrompt:
		return cacheTokenRateModeCachedOverPrompt
	case cacheTokenRateModeCachedOverPromptPlusCached:
		return cacheTokenRateModeCachedOverPromptPlusCached
	case cacheTokenRateModeMixed:
		return cacheTokenRateModeMixed
	default:
		return ""
	}
}

func cachedTokenRateModeByRelayFormat(relayFormat types.RelayFormat) string {
	switch relayFormat {
	case types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatOpenAIResponsesCompaction:
		return cacheTokenRateModeCachedOverPrompt
	case types.RelayFormatClaude:
		return cacheTokenRateModeCachedOverPromptPlusCached
	default:
		return ""
	}
}

func channelAffinityUsageCacheEntryKey(ruleName, usingGroup, keyFp string) string {
	ruleName = strings.TrimSpace(ruleName)
	usingGroup = strings.TrimSpace(usingGroup)
	keyFp = strings.TrimSpace(keyFp)
	if ruleName == "" || keyFp == "" {
		return ""
	}
	return ruleName + "\n" + usingGroup + "\n" + keyFp
}

func usageCacheSignals(usage *dto.Usage) (hit bool, cachedTokens int64, promptCacheHitTokens int64) {
	if usage == nil {
		return false, 0, 0
	}

	cached := int64(0)
	if usage.PromptTokensDetails.CachedTokens > 0 {
		cached = int64(usage.PromptTokensDetails.CachedTokens)
	} else if usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens > 0 {
		cached = int64(usage.InputTokensDetails.CachedTokens)
	}
	pcht := int64(0)
	if usage.PromptCacheHitTokens > 0 {
		pcht = int64(usage.PromptCacheHitTokens)
	}
	return cached > 0 || pcht > 0, cached, pcht
}

func usagePromptTokens(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	if usage.PromptTokens > 0 {
		return usage.PromptTokens
	}
	return usage.InputTokens
}

func usageCompletionTokens(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	if usage.CompletionTokens > 0 {
		return usage.CompletionTokens
	}
	return usage.OutputTokens
}

func usageTotalTokens(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	if usage.TotalTokens > 0 {
		return usage.TotalTokens
	}
	pt := usagePromptTokens(usage)
	ct := usageCompletionTokens(usage)
	if pt > 0 || ct > 0 {
		return pt + ct
	}
	return 0
}

func getChannelAffinityUsageCacheStatsCache() *cachex.HybridCache[ChannelAffinityUsageCacheCounters] {
	params := effectiveChannelAffinityCacheParamsFrom(operation_setting.GetChannelAffinitySetting())

	if h := channelAffinityUsageCacheStatsPtr.Load(); h != nil &&
		h.capacity == params.capacity &&
		h.defaultTTLSeconds == params.defaultTTLSeconds &&
		h.redisClient == params.redisClient {
		return h.cache
	}

	channelAffinityUsageCacheStatsMu.Lock()
	defer channelAffinityUsageCacheStatsMu.Unlock()
	if h := channelAffinityUsageCacheStatsPtr.Load(); h != nil &&
		h.capacity == params.capacity &&
		h.defaultTTLSeconds == params.defaultTTLSeconds &&
		h.redisClient == params.redisClient {
		return h.cache
	}

	capSize := params.capacity
	ttlSec := params.defaultTTLSeconds
	cache := cachex.NewHybridCache[ChannelAffinityUsageCacheCounters](cachex.HybridCacheConfig[ChannelAffinityUsageCacheCounters]{
		Namespace: cachex.Namespace(channelAffinityUsageCacheStatsNamespace),
		Redis:     params.redisClient,
		RedisEnabled: func() bool {
			return common.RedisEnabled && common.RDB != nil
		},
		RedisCodec: cachex.JSONCodec[ChannelAffinityUsageCacheCounters]{},
		Memory: func() *cachex.LRUCache[string, ChannelAffinityUsageCacheCounters] {
			return cachex.NewLRUCache[string, ChannelAffinityUsageCacheCounters](capSize, time.Duration(ttlSec)*time.Second)
		},
	})
	channelAffinityUsageCacheStatsPtr.Store(&channelAffinityUsageCacheHolder{
		capacity:          capSize,
		defaultTTLSeconds: ttlSec,
		redisClient:       params.redisClient,
		cache:             cache,
	})
	return cache
}

func channelAffinityUsageCacheStatsLock(key string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	idx := h.Sum32() % uint32(len(channelAffinityUsageCacheStatsLocks))
	return &channelAffinityUsageCacheStatsLocks[idx]
}
