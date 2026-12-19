package controller

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type OpenAIModel struct {
	ID         string         `json:"id"`
	Object     string         `json:"object"`
	Created    int64          `json:"created"`
	OwnedBy    string         `json:"owned_by"`
	Metadata   map[string]any `json:"metadata,omitempty"`
	Permission []struct {
		ID                 string `json:"id"`
		Object             string `json:"object"`
		Created            int64  `json:"created"`
		AllowCreateEngine  bool   `json:"allow_create_engine"`
		AllowSampling      bool   `json:"allow_sampling"`
		AllowLogprobs      bool   `json:"allow_logprobs"`
		AllowSearchIndices bool   `json:"allow_search_indices"`
		AllowView          bool   `json:"allow_view"`
		AllowFineTuning    bool   `json:"allow_fine_tuning"`
		Organization       string `json:"organization"`
		Group              string `json:"group"`
		IsBlocking         bool   `json:"is_blocking"`
	} `json:"permission"`
	Root   string `json:"root"`
	Parent string `json:"parent"`
}

type OpenAIModelsResponse struct {
	Data    []OpenAIModel `json:"data"`
	Success bool          `json:"success"`
}

func parseStatusFilter(statusParam string) int {
	switch strings.ToLower(statusParam) {
	case "enabled", "1":
		return common.ChannelStatusEnabled
	case "disabled", "0":
		return 0
	default:
		return -1
	}
}

const channelSecretPlaceholder = "[redacted]"

func clearChannelInfo(channel *model.Channel) {
	if channel.ChannelInfo.IsMultiKey {
		channel.ChannelInfo.MultiKeyDisabledReason = nil
		channel.ChannelInfo.MultiKeyDisabledTime = nil
	}
}

func isSensitiveChannelHeaderName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	switch lower {
	case "authorization", "proxy-authorization", "x-api-key", "api-key", "x-goog-api-key",
		"cookie", "set-cookie", "x-auth-token", "x-access-token", "ocp-apim-subscription-key",
		"x-subscription-key", "mj-api-secret":
		return true
	}
	return strings.Contains(lower, "auth") ||
		strings.Contains(lower, "token") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "key") ||
		strings.Contains(lower, "password") ||
		strings.Contains(lower, "cookie")
}

func sanitizeProxyURLForRead(rawProxy string) string {
	trimmed := strings.TrimSpace(rawProxy)
	if trimmed == "" {
		return rawProxy
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		if strings.Contains(trimmed, "@") {
			return channelSecretPlaceholder
		}
		return rawProxy
	}
	if parsed.User == nil {
		return rawProxy
	}
	username := parsed.User.Username()
	if _, hasPass := parsed.User.Password(); hasPass {
		if username != "" {
			parsed.User = url.UserPassword(username, channelSecretPlaceholder)
		} else {
			parsed.User = url.User(channelSecretPlaceholder)
		}
	} else {
		parsed.User = url.User(channelSecretPlaceholder)
	}
	return parsed.String()
}

func sanitizeChannelSettingForRead(setting *string) {
	if setting == nil || strings.TrimSpace(*setting) == "" {
		return
	}
	var obj map[string]any
	if err := common.UnmarshalJsonStr(*setting, &obj); err != nil || obj == nil {
		return
	}
	changed := false
	for key, value := range obj {
		// The runtime decoder matches struct tags case-insensitively, so every
		// spelling of "proxy" must be redacted, not only the lowercase one.
		if !strings.EqualFold(key, "proxy") {
			continue
		}
		rawProxy, ok := value.(string)
		if !ok || strings.TrimSpace(rawProxy) == "" {
			continue
		}
		sanitized := sanitizeProxyURLForRead(rawProxy)
		if sanitized == rawProxy {
			continue
		}
		obj[key] = sanitized
		changed = true
	}
	if !changed {
		return
	}
	if encoded, err := common.Marshal(obj); err == nil {
		s := string(encoded)
		*setting = s
	}
}

func isValidClientHeaderPlaceholderName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for i := range len(name) {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func isAllowedHeaderPlaceholder(token string) bool {
	if token == "{api_key}" {
		return true
	}
	if strings.HasPrefix(token, "{client_header:") && strings.HasSuffix(token, "}") {
		headerName := token[len("{client_header:") : len(token)-1]
		return isValidClientHeaderPlaceholderName(headerName)
	}
	return false
}

func isSafeHeaderTemplateValue(trimmed string) bool {
	if trimmed == "" || trimmed == channelSecretPlaceholder {
		return true
	}
	// Only explicit safe template placeholders are exempt from redaction:
	// {api_key} or {client_header:<Header-Name>}, optionally prefixed by a plain auth scheme.
	if isAllowedHeaderPlaceholder(trimmed) {
		return true
	}
	if prefix, rest, ok := strings.Cut(trimmed, " "); ok && isAllowedHeaderPlaceholder(strings.TrimSpace(rest)) {
		return isPlainAuthSchemePrefix(prefix)
	}
	return false
}

func isSafeAdvancedCustomAuthValue(trimmed string) bool {
	if trimmed == "" || trimmed == channelSecretPlaceholder || trimmed == "{api_key}" {
		return true
	}
	if prefix, rest, ok := strings.Cut(trimmed, " "); ok && strings.TrimSpace(rest) == "{api_key}" {
		return isPlainAuthSchemePrefix(prefix)
	}
	return false
}

func isPlainAuthSchemePrefix(prefix string) bool {
	if prefix == "" || len(prefix) > 16 {
		return false
	}
	for i := range len(prefix) {
		c := prefix[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func sanitizeHeaderOverrideForRead(headerOverride *string) {
	if headerOverride == nil || strings.TrimSpace(*headerOverride) == "" {
		return
	}
	var obj map[string]any
	if err := common.UnmarshalJsonStr(*headerOverride, &obj); err != nil || obj == nil {
		return
	}
	changed := false
	for k, v := range obj {
		if !isSensitiveChannelHeaderName(k) {
			continue
		}
		strVal, isStr := v.(string)
		if !isStr {
			if v != nil {
				obj[k] = channelSecretPlaceholder
				changed = true
			}
			continue
		}
		trimmed := strings.TrimSpace(strVal)
		if isSafeHeaderTemplateValue(trimmed) {
			continue
		}
		obj[k] = channelSecretPlaceholder
		changed = true
	}
	if !changed {
		return
	}
	if encoded, err := common.Marshal(obj); err == nil {
		s := string(encoded)
		*headerOverride = s
	}
}

func sanitizeChannelOtherSettingsForRead(otherSettings *string) {
	if otherSettings == nil || strings.TrimSpace(*otherSettings) == "" {
		return
	}
	var obj map[string]any
	if err := common.UnmarshalJsonStr(*otherSettings, &obj); err != nil || obj == nil {
		return
	}
	advCustom, ok := obj["advanced_custom"].(map[string]any)
	if !ok || advCustom == nil {
		return
	}
	routes, ok := advCustom["advanced_routes"].([]any)
	if !ok || len(routes) == 0 {
		return
	}
	changed := false
	for _, rawRoute := range routes {
		route, ok := rawRoute.(map[string]any)
		if !ok || route == nil {
			continue
		}
		auth, ok := route["auth"].(map[string]any)
		if !ok || auth == nil {
			continue
		}
		authType, _ := auth["type"].(string)
		if strings.EqualFold(strings.TrimSpace(authType), "none") {
			continue
		}
		val, hasVal := auth["value"]
		if !hasVal || val == nil {
			continue
		}
		strVal, isStr := val.(string)
		if !isStr {
			auth["value"] = channelSecretPlaceholder
			changed = true
			continue
		}
		if isSafeAdvancedCustomAuthValue(strings.TrimSpace(strVal)) {
			continue
		}
		auth["value"] = channelSecretPlaceholder
		changed = true
	}
	if !changed {
		return
	}
	if encoded, err := common.Marshal(obj); err == nil {
		*otherSettings = string(encoded)
	}
}

func sanitizeParamOverrideForRead(paramOverride *string) {
	if paramOverride == nil || strings.TrimSpace(*paramOverride) == "" {
		return
	}
	var obj map[string]any
	if err := common.UnmarshalJsonStr(*paramOverride, &obj); err != nil || obj == nil {
		return
	}
	ops, ok := obj["operations"].([]any)
	if !ok || len(ops) == 0 {
		return
	}
	changed := false
	for _, rawOp := range ops {
		op, ok := rawOp.(map[string]any)
		if !ok || op == nil {
			continue
		}
		mode, _ := op["mode"].(string)
		if !strings.EqualFold(strings.TrimSpace(mode), "set_header") {
			continue
		}
		path, _ := op["path"].(string)
		if !isSensitiveChannelHeaderName(path) {
			continue
		}
		val, hasVal := op["value"]
		if !hasVal || val == nil {
			continue
		}
		strVal, isStr := val.(string)
		if !isStr {
			op["value"] = channelSecretPlaceholder
			changed = true
			continue
		}
		if isSafeHeaderTemplateValue(strings.TrimSpace(strVal)) {
			continue
		}
		op["value"] = channelSecretPlaceholder
		changed = true
	}
	if !changed {
		return
	}
	if encoded, err := common.Marshal(obj); err == nil {
		s := string(encoded)
		*paramOverride = s
	}
}

func advancedCustomRouteAuthKey(route map[string]any) (method, incomingPath, upstreamPath, authType, authName string) {
	method, _ = route["method"].(string)
	incomingPath, _ = route["incoming_path"].(string)
	upstreamPath, _ = route["upstream_path"].(string)
	if auth, ok := route["auth"].(map[string]any); ok && auth != nil {
		authType, _ = auth["type"].(string)
		authName, _ = auth["name"].(string)
	}
	return strings.ToUpper(strings.TrimSpace(method)), strings.TrimSpace(incomingPath), strings.TrimSpace(upstreamPath),
		strings.ToLower(strings.TrimSpace(authType)), strings.ToLower(strings.TrimSpace(authName))
}

func paramOverrideOpConditionFingerprint(op map[string]any) string {
	logic, _ := op["logic"].(string)
	condJSON := ""
	if conds, exists := op["conditions"]; exists && conds != nil {
		if b, err := common.Marshal(conds); err == nil {
			condJSON = string(b)
		}
	}
	return strings.ToUpper(strings.TrimSpace(logic)) + "|" + condJSON
}

func restoreRedactedOtherSettings(incomingSettings *string, originSettings string) {
	if incomingSettings == nil || strings.TrimSpace(*incomingSettings) == "" || strings.TrimSpace(originSettings) == "" {
		return
	}
	var incomingObj, originObj map[string]any
	if common.UnmarshalJsonStr(*incomingSettings, &incomingObj) != nil || incomingObj == nil ||
		common.UnmarshalJsonStr(originSettings, &originObj) != nil || originObj == nil {
		return
	}
	inAdv, ok1 := incomingObj["advanced_custom"].(map[string]any)
	origAdv, ok2 := originObj["advanced_custom"].(map[string]any)
	if !ok1 || !ok2 || inAdv == nil || origAdv == nil {
		return
	}
	inRoutes, ok1 := inAdv["advanced_routes"].([]any)
	origRoutes, ok2 := origAdv["advanced_routes"].([]any)
	if !ok1 || !ok2 || len(inRoutes) == 0 || len(origRoutes) == 0 {
		return
	}
	usedOrigIdx := make(map[int]bool, len(origRoutes))
	changed := false
	for idx, rawIn := range inRoutes {
		inRoute, ok := rawIn.(map[string]any)
		if !ok || inRoute == nil {
			continue
		}
		inAuth, ok := inRoute["auth"].(map[string]any)
		if !ok || inAuth == nil {
			continue
		}
		valStr, ok := inAuth["value"].(string)
		if !ok || strings.TrimSpace(valStr) != channelSecretPlaceholder {
			continue
		}
		inMethod, inPath, inUp, inType, inName := advancedCustomRouteAuthKey(inRoute)
		restored, found := any(nil), false
		// Prefer the same index when full route identity matches and hasn't been claimed.
		if idx < len(origRoutes) && !usedOrigIdx[idx] {
			if origRoute, ok := origRoutes[idx].(map[string]any); ok && origRoute != nil {
				oMethod, oPath, oUp, oType, oName := advancedCustomRouteAuthKey(origRoute)
				if oMethod == inMethod && oPath == inPath && oUp == inUp && oType == inType && oName == inName {
					if origAuth, ok := origRoute["auth"].(map[string]any); ok && origAuth != nil {
						if origVal, exists := origAuth["value"]; exists && origVal != nil {
							restored, found = origVal, true
							usedOrigIdx[idx] = true
						}
					}
				}
			}
		}
		if !found {
			for oIdx, rawOrig := range origRoutes {
				if usedOrigIdx[oIdx] {
					continue
				}
				origRoute, ok := rawOrig.(map[string]any)
				if !ok || origRoute == nil {
					continue
				}
				oMethod, oPath, oUp, oType, oName := advancedCustomRouteAuthKey(origRoute)
				if oMethod == inMethod && oPath == inPath && oUp == inUp && oType == inType && oName == inName {
					if origAuth, ok := origRoute["auth"].(map[string]any); ok && origAuth != nil {
						if origVal, exists := origAuth["value"]; exists && origVal != nil {
							restored, found = origVal, true
							usedOrigIdx[oIdx] = true
							break
						}
					}
				}
			}
		}
		if !found {
			for oIdx, rawOrig := range origRoutes {
				if usedOrigIdx[oIdx] {
					continue
				}
				origRoute, ok := rawOrig.(map[string]any)
				if !ok || origRoute == nil {
					continue
				}
				oMethod, oPath, _, oType, oName := advancedCustomRouteAuthKey(origRoute)
				if oMethod == inMethod && oPath == inPath && oType == inType && oName == inName {
					if origAuth, ok := origRoute["auth"].(map[string]any); ok && origAuth != nil {
						if origVal, exists := origAuth["value"]; exists && origVal != nil {
							restored, found = origVal, true
							usedOrigIdx[oIdx] = true
							break
						}
					}
				}
			}
		}
		if found {
			inAuth["value"] = restored
			changed = true
		}
	}
	if changed {
		if encoded, err := common.Marshal(incomingObj); err == nil {
			*incomingSettings = string(encoded)
		}
	}
}

func restoreRedactedParamOverride(incomingParamOverride **string, originParamOverride *string) {
	if incomingParamOverride == nil || *incomingParamOverride == nil || strings.TrimSpace(**incomingParamOverride) == "" ||
		originParamOverride == nil || strings.TrimSpace(*originParamOverride) == "" {
		return
	}
	var incomingObj, originObj map[string]any
	if common.UnmarshalJsonStr(**incomingParamOverride, &incomingObj) != nil || incomingObj == nil ||
		common.UnmarshalJsonStr(*originParamOverride, &originObj) != nil || originObj == nil {
		return
	}
	inOps, ok1 := incomingObj["operations"].([]any)
	origOps, ok2 := originObj["operations"].([]any)
	if !ok1 || !ok2 || len(inOps) == 0 || len(origOps) == 0 {
		return
	}
	usedOrigIdx := make(map[int]bool, len(origOps))
	changed := false
	for idx, rawIn := range inOps {
		inOp, ok := rawIn.(map[string]any)
		if !ok || inOp == nil {
			continue
		}
		mode, _ := inOp["mode"].(string)
		if !strings.EqualFold(strings.TrimSpace(mode), "set_header") {
			continue
		}
		path, _ := inOp["path"].(string)
		if !isSensitiveChannelHeaderName(path) {
			continue
		}
		valStr, ok := inOp["value"].(string)
		if !ok || strings.TrimSpace(valStr) != channelSecretPlaceholder {
			continue
		}
		inCond := paramOverrideOpConditionFingerprint(inOp)
		restored, found := any(nil), false
		if idx < len(origOps) && !usedOrigIdx[idx] {
			if origOp, ok := origOps[idx].(map[string]any); ok && origOp != nil {
				oMode, _ := origOp["mode"].(string)
				oPath, _ := origOp["path"].(string)
				if strings.EqualFold(strings.TrimSpace(oMode), "set_header") &&
					strings.EqualFold(strings.TrimSpace(oPath), strings.TrimSpace(path)) &&
					paramOverrideOpConditionFingerprint(origOp) == inCond {
					if origVal, exists := origOp["value"]; exists && origVal != nil {
						restored, found = origVal, true
						usedOrigIdx[idx] = true
					}
				}
			}
		}
		if !found {
			for oIdx, rawOrig := range origOps {
				if usedOrigIdx[oIdx] {
					continue
				}
				origOp, ok := rawOrig.(map[string]any)
				if !ok || origOp == nil {
					continue
				}
				oMode, _ := origOp["mode"].(string)
				oPath, _ := origOp["path"].(string)
				if strings.EqualFold(strings.TrimSpace(oMode), "set_header") &&
					strings.EqualFold(strings.TrimSpace(oPath), strings.TrimSpace(path)) &&
					paramOverrideOpConditionFingerprint(origOp) == inCond {
					if origVal, exists := origOp["value"]; exists && origVal != nil {
						restored, found = origVal, true
						usedOrigIdx[oIdx] = true
						break
					}
				}
			}
		}
		if !found {
			for oIdx, rawOrig := range origOps {
				if usedOrigIdx[oIdx] {
					continue
				}
				origOp, ok := rawOrig.(map[string]any)
				if !ok || origOp == nil {
					continue
				}
				oMode, _ := origOp["mode"].(string)
				oPath, _ := origOp["path"].(string)
				if strings.EqualFold(strings.TrimSpace(oMode), "set_header") &&
					strings.EqualFold(strings.TrimSpace(oPath), strings.TrimSpace(path)) {
					if origVal, exists := origOp["value"]; exists && origVal != nil {
						restored, found = origVal, true
						usedOrigIdx[oIdx] = true
						break
					}
				}
			}
		}
		if found {
			inOp["value"] = restored
			changed = true
		}
	}
	if changed {
		if encoded, err := common.Marshal(incomingObj); err == nil {
			s := string(encoded)
			*incomingParamOverride = &s
		}
	}
}

// sanitizeChannelForRead redacts embedded proxy credentials, sensitive header
// overrides, advanced_custom literal auth values, and sensitive param_override
// set_header values on channel read/list/update responses so ChannelRead users
// never receive plaintext upstream secrets.
func sanitizeChannelForRead(channel *model.Channel) {
	if channel == nil {
		return
	}
	clearChannelInfo(channel)
	sanitizeChannelSettingForRead(channel.Setting)
	sanitizeHeaderOverrideForRead(channel.HeaderOverride)
	sanitizeChannelOtherSettingsForRead(&channel.OtherSettings)
	sanitizeParamOverrideForRead(channel.ParamOverride)
}

// restoreRedactedChannelSecrets restores masked proxy credentials, sensitive
// header_override placeholders, advanced_custom literal auth values, and
// sensitive param_override set_header values sent back unchanged from read
// responses during UpdateChannel so routine edits do not overwrite live
// secrets with "[redacted]".
func restoreRedactedChannelSecrets(channel *PatchChannel, origin *model.Channel, requestData map[string]any) {
	if channel == nil || origin == nil {
		return
	}
	if _, ok := requestData["setting"]; ok && channel.Setting != nil && strings.TrimSpace(*channel.Setting) != "" {
		originProxy := origin.GetSetting().Proxy
		if originProxy != "" {
			sanitizedOriginProxy := sanitizeProxyURLForRead(originProxy)
			var obj map[string]any
			if err := common.UnmarshalJsonStr(*channel.Setting, &obj); err == nil && obj != nil {
				restoredAny := false
				for key, value := range obj {
					if !strings.EqualFold(key, "proxy") {
						continue
					}
					incomingProxy, hasProxy := value.(string)
					if hasProxy && (incomingProxy == sanitizedOriginProxy || incomingProxy == channelSecretPlaceholder) {
						obj[key] = originProxy
						restoredAny = true
					}
				}
				if restoredAny {
					if encoded, err := common.Marshal(obj); err == nil {
						restored := string(encoded)
						channel.Setting = &restored
					}
				}
			}
		}
	}
	if _, ok := requestData["header_override"]; ok && channel.HeaderOverride != nil && strings.TrimSpace(*channel.HeaderOverride) != "" && origin.HeaderOverride != nil && strings.TrimSpace(*origin.HeaderOverride) != "" {
		var incoming map[string]any
		var origMap map[string]any
		if err := common.UnmarshalJsonStr(*channel.HeaderOverride, &incoming); err == nil && incoming != nil &&
			common.UnmarshalJsonStr(*origin.HeaderOverride, &origMap) == nil && origMap != nil {
			changed := false
			for k, v := range incoming {
				if strVal, ok := v.(string); ok && strings.TrimSpace(strVal) == channelSecretPlaceholder {
					if origVal, exists := origMap[k]; exists {
						incoming[k] = origVal
						changed = true
					}
				}
			}
			if changed {
				if encoded, err := common.Marshal(incoming); err == nil {
					restored := string(encoded)
					channel.HeaderOverride = &restored
				}
			}
		}
	}
	if _, ok := requestData["settings"]; ok {
		restoreRedactedOtherSettings(&channel.OtherSettings, origin.OtherSettings)
	}
	if _, ok := requestData["param_override"]; ok {
		restoreRedactedParamOverride(&channel.ParamOverride, origin.ParamOverride)
	}
}

func channelIDsFromChannels(channels []*model.Channel) []int {
	ids := make([]int, 0, len(channels))
	for _, channel := range channels {
		if channel != nil && channel.Id > 0 {
			ids = append(ids, channel.Id)
		}
	}
	return ids
}

func closeActiveChannelWebSockets(channelIDs []int) {
	service.CloseActiveWebSocketsForChannels(channelIDs, service.ChannelDisabledCloseReason)
}

func applyChannelStatusFilter(query *gorm.DB, statusFilter int) *gorm.DB {
	if statusFilter == common.ChannelStatusEnabled {
		return query.Where("status = ?", common.ChannelStatusEnabled)
	}
	if statusFilter == 0 {
		return query.Where("status != ?", common.ChannelStatusEnabled)
	}
	return query
}

func GetChannelOps(c *gin.Context) {
	snapshot := model.CurrentRequestPolicy()
	automaticDisable, source := snapshot.AutoDisable, "global"
	if value, present := c.GetQuery("auto_ban"); present {
		autoBan, err := strconv.ParseBool(value)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		automaticDisable = snapshot.AutoDisable && autoBan
		if snapshot.AutoDisable {
			source = "global_and_channel"
			if !autoBan {
				source = "channel"
			}
		}
	}
	common.ApiSuccess(c, gin.H{
		"retry_times":    snapshot.RetryTimes,
		"request_policy": gin.H{"automatic_disable": automaticDisable, "source": source},
	})
}

func GetChannelDefaultBaseURLs(c *gin.Context) {
	baseURLs := make(map[int]string)
	for channelType, baseURL := range constant.ChannelBaseURLs {
		if baseURL != "" {
			baseURLs[channelType] = baseURL
		}
	}
	common.ApiSuccess(c, baseURLs)
}

func GetAllChannels(c *gin.Context) {
	listChannels(c, "", "")
}

func SearchChannels(c *gin.Context) {
	listChannels(c, c.Query("keyword"), c.Query("model"))
}

func listChannels(c *gin.Context, keyword, modelKeyword string) {
	pageInfo := common.GetPageQuery(c)
	idSort, _ := strconv.ParseBool(c.Query("id_sort"))
	order := model.NewChannelSortOptions(c.Query("sort_by"), c.Query("sort_order"), idSort)
	tagMode, _ := strconv.ParseBool(c.Query("tag_mode"))
	query := model.DB.WithContext(c.Request.Context()).Model(&model.Channel{})
	query = model.ApplyChannelGroupFilter(query, c.Query("group"))
	query = applyChannelStatusFilter(query, parseStatusFilter(c.Query("status")))
	switch source := model.ChannelSource(c.Query("channel_source")); source {
	case "", "all":
	case model.ChannelSourceOfficialPool, model.ChannelSourceUpstreamRelay:
		query = query.Where("channel_source = ?", source)
	case "missing":
		query = query.Where("(channel_source IS NULL OR channel_source = '')")
	default:
		common.ApiErrorT(c, "Select a valid channel source.")
		return
	}
	if tagMode {
		query = query.Where("tag IS NOT NULL AND tag != ''")
		if keyword != "" || modelKeyword != "" {
			// Search finds matching tags. Expand each tag within the same
			// source, group and status scope, even on subsequent pages.
			matched := model.ApplyChannelSearch(query.Session(&gorm.Session{}), keyword, modelKeyword)
			query = query.Where("tag IN (?)", matched.Select("tag"))
		}
	} else {
		query = model.ApplyChannelSearch(query, keyword, modelKeyword)
	}

	// The type menu counts matching channels before narrowing to one type.
	var counts []struct {
		Type  int64
		Count int64
	}
	if err := query.Session(&gorm.Session{}).Select("type, count(*) as count").Group("type").Find(&counts).Error; err != nil {
		writeChannelSafeError(c, "failed to count channel types", err, "Failed to count channel types. Please try again later")
		return
	}
	typeCounts := make(map[int64]int64, len(counts))
	var total int64
	for _, result := range counts {
		typeCounts[result.Type] = result.Count
		total += result.Count
	}
	if channelType, err := strconv.Atoi(c.Query("type")); err == nil && channelType >= 0 {
		query = query.Where("type = ?", channelType)
		total = typeCounts[int64(channelType)]
	}

	offset, limit := pageInfo.GetStartIdx(), pageInfo.GetPageSize()
	channels := make([]*model.Channel, 0)
	if tagMode {
		var err error
		total, err = model.CountChannelTags(query.Session(&gorm.Session{}))
		if err != nil {
			writeChannelSafeError(c, "failed to count tags", err, "Failed to count tags. Please try again later")
			return
		}
		tags, err := model.GetPaginatedChannelTags(query.Session(&gorm.Session{}), offset, limit, order)
		if err != nil {
			writeChannelSafeError(c, "failed to get paginated tags", err, "Failed to fetch tags. Please try again later")
			return
		}
		if len(tags) > 0 {
			var rows []*model.Channel
			if err := order.Apply(query.Where("tag IN ?", tags)).Omit("key").Find(&rows).Error; err != nil {
				writeChannelSafeError(c, "failed to get channels by tag", err, "Failed to fetch channels with this tag. Please try again later")
				return
			}
			byTag := make(map[string][]*model.Channel, len(tags))
			for _, row := range rows {
				byTag[*row.Tag] = append(byTag[*row.Tag], row)
			}
			for _, tag := range tags {
				channels = append(channels, byTag[*tag]...)
			}
		}
	} else if err := order.Apply(query).Limit(limit).Offset(offset).Omit("key").Find(&channels).Error; err != nil {
		writeChannelSafeError(c, "failed to get channels", err, "Failed to fetch channels. Please try again later")
		return
	}
	for _, channel := range channels {
		sanitizeChannelForRead(channel)
	}
	common.ApiSuccess(c, gin.H{
		"items":       channels,
		"total":       total,
		"page":        pageInfo.GetPage(),
		"page_size":   limit,
		"type_counts": typeCounts,
	})
}

func writeChannelSafeError(c *gin.Context, logPrefix string, err error, fallbackKey string) {
	var msg *common.Message
	if errors.As(err, &msg) {
		common.ApiError(c, msg)
		return
	}
	common.SysError(common.LogText("%s: %s", logPrefix, err.Error()))
	common.ApiErrorT(c, fallbackKey)
}

func FixChannelsAbilities(c *gin.Context) {
	success, fails, err := model.FixAbility()
	if err != nil {
		writeChannelSafeError(c, "failed to fix channel abilities", err, "Failed to fix abilities")
		return
	}
	model.InvalidatePricingCache()
	recordManageAudit(c, "channel.fix_abilities", map[string]any{
		"success": success,
		"fails":   fails,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"success": success,
			"fails":   fails,
		},
	})
}

func GetChannel(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}
	channel, err := model.GetChannelById(id, false)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Channel does not exist")
			return
		}
		writeChannelSafeError(c, "failed to get channel", err, "Failed to fetch channel. Please try again later")
		return
	}
	if channel != nil {
		sanitizeChannelForRead(channel)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    channel,
	})
	return
}

// GetChannelKey 获取渠道密钥（需要通过安全验证中间件）
// 此函数依赖 SecureVerificationRequired 中间件，确保用户已通过安全验证
func GetChannelKey(c *gin.Context) {
	if c.GetBool("use_access_token") {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Browser session required for security verification."), gin.H{"code": "AUTH_SESSION_REQUIRED"})
		return
	}
	channelId, err := strconv.Atoi(c.Param("id"))
	if err != nil || channelId <= 0 {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}

	// 获取渠道信息（包含密钥）
	channel, err := model.GetChannelById(channelId, true)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiErrorT(c, "Channel does not exist")
		return
	}
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}

	// 记录操作审计日志（高危：查看渠道密钥，审计意图必须落库成功才放行明文密钥 — R11-014）
	if !recordManageAudit(c, "channel.key_view", map[string]any{
		"id":   channelId,
		"name": channel.Name,
	}) {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service temporarily unavailable"))
		return
	}

	// 返回渠道密钥
	common.ApiSuccessT(c, "Fetched successfully", map[string]any{
		"key": channel.Key,
	})
}

// maxTaskExtendPluginKeys bounds the plugins one New API channel can be
// extended with; it comfortably covers every built-in and installed plugin.
const maxTaskExtendPluginKeys = 32

func validateChannelGroups(groups []string) error {
	for _, group := range groups {
		if model.IsReservedAdtyGroupID(group) {
			return common.NewMessage("Group {{group}} is reserved and cannot be used", map[string]any{"group": strings.ToLower(strings.TrimSpace(group))})
		}
	}
	return nil
}

func writeChannelMutationError(c *gin.Context, err error) {
	if errors.Is(err, model.ErrAdtyGroupNotFound) {
		common.ApiErrorT(c, "Group not found")
		return
	}
	common.ApiError(c, err)
}

func channelGroupsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	sa := slices.Clone(a)
	sb := slices.Clone(b)
	slices.Sort(sa)
	slices.Sort(sb)
	return slices.Equal(sa, sb)
}

// validateChannel 通用的渠道校验函数
func validateChannel(channel *model.Channel, isAdd bool) error {
	if channel == nil {
		return common.NewMessage("Channel cannot be empty")
	}
	if err := channel.ValidateParamOverride(); err != nil {
		return err
	}
	// R10-P2-06: Enforce the 23-type active catalog on creation and 27 retained
	// backend constants on update so retired/unknown integer channel types cannot be persisted.
	if isAdd {
		if !constant.IsActiveChannelType(channel.Type) {
			return common.NewMessage("Invalid parameters")
		}
	} else if channel.Type != 0 && !constant.IsSupportedChannelType(channel.Type) {
		return common.NewMessage("Invalid parameters")
	}

	if err := channel.ValidateRoutingConfiguration(); err != nil {
		return err
	}

	rawGroup := channel.Group
	channel.NormalizeGroup()
	groups := channel.GetGroups()
	if isAdd && len(groups) == 0 {
		return model.ErrChannelNoGroup
	}
	if !isAdd && rawGroup != "" && len(groups) == 0 {
		return model.ErrChannelNoGroup
	}
	if err := validateChannelGroups(groups); err != nil {
		return err
	}

	// 校验 channel settings
	if err := channel.ValidateSettings(); err != nil {
		return common.NewMessage("Invalid channel settings format: {{error}}", map[string]any{"error": err.Error()})
	}
	if channel.Type == constant.ChannelTypeTaskPlugin {
		pluginKey := strings.TrimSpace(channel.GetSetting().TaskPluginKey)
		if pluginKey == "" {
			return common.NewMessage("Task plugin key is required")
		}
		if len(pluginKey) > 30 {
			return common.NewMessage("Task plugin key must not exceed 30 characters")
		}
		plugin, ok := jsplugin.DefaultRegistry.Get(pluginKey)
		if !ok {
			return common.NewMessage("Task plugin {{key}} is not registered", map[string]any{"key": pluginKey})
		}
		if channel.BaseURL == nil || strings.TrimSpace(*channel.BaseURL) == "" {
			// The plugin default is persisted onto the channel instead of being
			// resolved per request, so the destination host stays an auditable
			// channel property that only an administrator edit can change.
			if plugin.Meta.BaseURL == "" {
				return common.NewMessage("Base URL is required for task plugin channels")
			}
			defaultBaseURL := plugin.Meta.BaseURL
			channel.BaseURL = &defaultBaseURL
		}
	}

	setting := channel.GetSetting()
	if channel.Type != constant.ChannelTypeTaskPlugin && channel.Type != constant.ChannelTypeNewAPI && strings.TrimSpace(setting.TaskPluginKey) != "" {
		return common.NewMessage("Invalid parameters")
	}
	if channel.Type != constant.ChannelTypeNewAPI && len(setting.TaskExtendPluginKeys) > 0 {
		return common.NewMessage("task_extend_plugin_keys is only supported on New API channels")
	}
	if channel.Type == constant.ChannelTypeNewAPI {
		if len(setting.TaskExtendPluginKeys) > maxTaskExtendPluginKeys {
			return common.NewMessage("task_extend_plugin_keys must not exceed {{limit}} plugins", map[string]any{"limit": maxTaskExtendPluginKeys})
		}
		// The single key stays valid on a New API channel, so both bindings are
		// checked as one set.
		keys := setting.TaskExtendPluginKeys
		if setting.TaskPluginKey != "" {
			keys = append([]string{setting.TaskPluginKey}, keys...)
		}
		bound := make(map[string]struct{}, len(keys))
		for _, key := range keys {
			if key == "" || key != strings.TrimSpace(key) {
				return common.NewMessage("Task plugin key {{key}} is invalid", map[string]any{"key": key})
			}
			if len(key) > 30 {
				return common.NewMessage("Task plugin key must not exceed 30 characters")
			}
			if _, duplicate := bound[key]; duplicate {
				return common.NewMessage("Task plugin {{key}} is bound more than once", map[string]any{"key": key})
			}
			plugin, ok := jsplugin.DefaultRegistry.Get(key)
			if !ok {
				return common.NewMessage("Task plugin {{key}} is not registered", map[string]any{"key": key})
			}
			if !plugin.Meta.SupportsUpstream(jsplugin.UpstreamKindNewAPI) {
				return common.NewMessage("Task plugin {{key}} does not support a New API upstream and cannot be bound to a New API channel", map[string]any{"key": key})
			}
			bound[key] = struct{}{}
		}
	}

	if channel.Type == constant.ChannelTypeNewAPI && strings.TrimSpace(channel.GetBaseURL()) == "" {
		return common.NewMessage("New API channel base URL cannot be empty")
	}
	if channel.Type == constant.ChannelTypeVLLM && strings.TrimSpace(channel.GetBaseURL()) == "" {
		return common.NewMessage("vLLM channel base URL cannot be empty")
	}
	if channel.Type == constant.ChannelTypeSGLang && strings.TrimSpace(channel.GetBaseURL()) == "" {
		return common.NewMessage("SGLang channel base URL cannot be empty")
	}

	// 如果是添加操作，检查 channel 和 key 是否为空
	if isAdd {
		if channel.Key == "" {
			return common.NewMessage("Channel cannot be empty")
		}
	}
	// abilities.model 是 varchar(255)。更新也要先拒绝，避免渠道行已经写上超长模型名、能力表再插入失败。
	for _, m := range channel.GetModels() {
		if len(m) > 255 {
			return common.NewMessage("Model name is too long: {{model}}", map[string]any{"model": m})
		}
	}
	if err := service.ValidateStatusCodeMapping(channel.GetStatusCodeMapping()); err != nil {
		return err
	}

	// VertexAI 特殊校验
	if channel.Type == constant.ChannelTypeVertexAi {
		if channel.Other == "" {
			return common.NewMessage("Deployment region cannot be empty")
		}

		regionMap, err := common.StrToMap(channel.Other)
		if err != nil {
			return common.NewMessage("Deployment region must be valid JSON, for example {{example}}", map[string]any{"example": `{"default": "us-central1", "region2": "us-east1"}`})
		}

		if regionMap["default"] == nil {
			return common.NewMessage("Deployment region must include a default field")
		}

		switch channel.GetOtherSettings().VertexAPIVersion {
		case "", "v1", "v1beta1":
		default:
			return common.NewMessage("Vertex AI API version must be v1 or v1beta1")
		}
	}

	// Codex OAuth key validation (optional, only when JSON object is provided)
	if channel.Type == constant.ChannelTypeCodex {
		trimmedKey := strings.TrimSpace(channel.Key)
		if isAdd || trimmedKey != "" {
			if !strings.HasPrefix(trimmedKey, "{") {
				return common.NewMessage("Codex key must be a valid JSON object")
			}
			var keyMap map[string]any
			if err := common.Unmarshal([]byte(trimmedKey), &keyMap); err != nil {
				return common.NewMessage("Codex key must be a valid JSON object")
			}
			if v, ok := keyMap["access_token"]; !ok || v == nil || strings.TrimSpace(fmt.Sprintf("%v", v)) == "" {
				return common.NewMessage("Codex key JSON must include access_token")
			}
			if v, ok := keyMap["account_id"]; !ok || v == nil || strings.TrimSpace(fmt.Sprintf("%v", v)) == "" {
				return common.NewMessage("Codex key JSON must include account_id")
			}
		}
	}

	return nil
}
