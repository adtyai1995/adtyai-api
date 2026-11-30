package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type tokenRequest struct {
	model.Token
	// 指针区分“未传”和显式 false：新建时未传即开启，更新时未传则保留原值。
	AllowUserQuotaQuery  *bool `json:"allow_user_quota_query"`
	RateLimitPerMinute   *int  `json:"rate_limit_per_minute"`
	RateLimitTPM         *int  `json:"rate_limit_tpm"`
	RateLimitConcurrency *int  `json:"rate_limit_concurrency"`
	remainQuotaSet       bool  `json:"-"`
	groupSet             bool  `json:"-"`
}

func unmarshalFirstOptionalInt(fields map[string]json.RawMessage, keys ...string) (*int, error) {
	for _, key := range keys {
		raw, ok := fields[key]
		if !ok || strings.TrimSpace(string(raw)) == "null" {
			continue
		}
		var value int
		if err := common.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return &value, nil
	}
	return nil, nil
}

func (r *tokenRequest) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(data, &fields); err != nil {
		return err
	}
	type tokenRequestBody tokenRequest
	var body tokenRequestBody
	if err := common.Unmarshal(data, &body); err != nil {
		return err
	}
	*r = tokenRequest(body)
	if r.RateLimitPerMinute == nil {
		val, err := unmarshalFirstOptionalInt(fields, "rpm_limit", "rpm", "per_minute")
		if err != nil {
			return err
		}
		r.RateLimitPerMinute = val
	}
	if r.RateLimitTPM == nil {
		val, err := unmarshalFirstOptionalInt(fields, "tpm_limit", "tokens_per_minute", "tpm")
		if err != nil {
			return err
		}
		r.RateLimitTPM = val
	}
	if r.RateLimitConcurrency == nil {
		val, err := unmarshalFirstOptionalInt(fields, "concurrency_limit", "max_concurrency", "concurrency")
		if err != nil {
			return err
		}
		r.RateLimitConcurrency = val
	}
	if _, ok := fields["group"]; ok {
		r.groupSet = true
	}
	raw, ok := fields["remain_quota"]
	if !ok || string(raw) == "null" {
		return nil
	}
	var remain int
	if err := common.Unmarshal(raw, &remain); err != nil {
		return err
	}
	r.RemainQuota = remain
	r.remainQuotaSet = true
	return nil
}

func validateTokenKeyLimits(c *gin.Context, r tokenRequest) bool {
	if (r.RateLimitPerMinute != nil && *r.RateLimitPerMinute < 0) ||
		(r.RateLimitTPM != nil && *r.RateLimitTPM < 0) ||
		(r.RateLimitConcurrency != nil && *r.RateLimitConcurrency < 0) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return false
	}
	return true
}

func validatePersonalTokenGroup(c *gin.Context, siteID int, group string) bool {
	group = strings.TrimSpace(group)
	if group == "" || group == "auto" {
		common.ApiErrorT(c, "Please select a concrete group for this API key")
		return false
	}
	if !ratio_setting.ContainsGroupRatio(group) || !service.SiteGroupAllowed(siteID, group) {
		common.ApiErrorT(c, "Group {{group}} is unavailable or unauthorized", map[string]any{"group": group})
		return false
	}
	return true
}

func (r tokenRequest) keyLimitPatch() model.AdtyKeyLimitPatch {
	return model.AdtyKeyLimitPatch{
		PerMinute:   r.RateLimitPerMinute,
		TPM:         r.RateLimitTPM,
		Concurrency: r.RateLimitConcurrency,
	}
}

type tokenResponse struct {
	*model.Token
	RateLimitPerMinute   int `json:"rate_limit_per_minute"`
	RateLimitTPM         int `json:"rate_limit_tpm"`
	RateLimitConcurrency int `json:"rate_limit_concurrency"`
	TPMLimit             int `json:"tpm_limit"`
	ConcurrencyLimit     int `json:"concurrency_limit"`
}

func maxTokenQuota() int {
	quota, err := common.WalletQuotaFromDecimalStrict(
		decimal.NewFromInt(1_000_000_000).Mul(common.QuotaPerUnitDecimal()),
	)
	if err != nil {
		return common.MaxWalletQuota
	}
	return quota
}

func buildMaskedTokenResponseWithLimit(token *model.Token, limits model.AdtyKeyLimits) *tokenResponse {
	if token == nil {
		return nil
	}
	maskedToken := *token
	maskedToken.Key = token.GetMaskedKey()
	maskedToken.Status = token.EffectiveStatus(common.GetTimestamp())
	return &tokenResponse{
		Token:                &maskedToken,
		RateLimitPerMinute:   limits.PerMinute,
		RateLimitTPM:         limits.TPM,
		RateLimitConcurrency: limits.Concurrency,
		TPMLimit:             limits.TPM,
		ConcurrencyLimit:     limits.Concurrency,
	}
}

func buildMaskedTokenResponse(token *model.Token) *tokenResponse {
	if token == nil {
		return nil
	}
	limits, _ := model.GetAdtyKeyLimits(token.Id)
	return buildMaskedTokenResponseWithLimit(token, limits)
}

func buildMaskedTokenResponses(tokens []*model.Token) []*tokenResponse {
	tokenIDs := make([]int, 0, len(tokens))
	for _, token := range tokens {
		if token != nil && token.Id > 0 {
			tokenIDs = append(tokenIDs, token.Id)
		}
	}
	limitsMap, _ := model.GetAdtyKeyLimitsBatch(tokenIDs)
	maskedTokens := make([]*tokenResponse, 0, len(tokens))
	for _, token := range tokens {
		if token == nil {
			continue
		}
		maskedTokens = append(maskedTokens, buildMaskedTokenResponseWithLimit(token, limitsMap[token.Id]))
	}
	return maskedTokens
}

func tokenRequestSiteID(c *gin.Context) int {
	if siteID := service.AdtyRequestSiteID(c); siteID > 0 {
		return siteID
	}
	if siteID := common.GetContextKeyInt(c, constant.ContextKeyUserSiteId); siteID > 0 {
		return siteID
	}
	if userID := c.GetInt("id"); userID > 0 {
		if user, err := model.GetUserMetadataCache(userID); err == nil && user != nil && user.SiteId > 0 {
			return user.SiteId
		}
	}
	return 0
}

func GetAllTokens(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	tokens, err := model.GetAllUserTokens(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	total, _ := model.CountUserTokens(userId)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func SearchTokens(c *gin.Context) {
	userId := c.GetInt("id")
	keyword := c.Query("keyword")
	token := c.Query("token")

	pageInfo := common.GetPageQuery(c)

	tokens, total, err := model.SearchUserTokens(userId, keyword, token, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func GetToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiErrorT(c, "Invalid token ID")
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildMaskedTokenResponse(token))
}

func GetTokenKey(c *gin.Context) {
	if c.GetBool("use_access_token") {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Browser session required for security verification."), gin.H{"code": "AUTH_SESSION_REQUIRED"})
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if middleware.RequireSecurityProof(c, service.APIKeyReadOperation(id)) == nil {
		return
	}
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params := tokenAuditParams(c)
	params["id"], params["name"] = token.Id, token.Name
	if !persistTokenReadAudit(c, "token.key_view", params) {
		return
	}
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	common.ApiSuccess(c, gin.H{
		"key": token.GetFullKey(),
	})
}

func GetTokenUsage(c *gin.Context) {
	var token *model.Token
	if cached, ok := c.Get("token_obj"); ok {
		token, _ = cached.(*model.Token)
	}
	if token == nil {
		tokenKey := strings.TrimSpace(c.GetString("token_key"))
		if tokenKey == "" {
			authHeader := c.GetHeader("Authorization")
			if authHeader == "" {
				common.ApiErrorStatus(c, http.StatusUnauthorized, common.NewMessage("No Authorization header"))
				return
			}

			parts := strings.Split(authHeader, " ")
			if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
				common.ApiErrorStatus(c, http.StatusUnauthorized, common.NewMessage("Invalid Bearer token"))
				return
			}
			tokenKey = strings.Split(strings.TrimPrefix(parts[1], "sk-"), "-")[0]
		}

		var err error
		token, err = model.GetTokenByKey(tokenKey, false)
		if err != nil {
			common.SysError(common.LogText("failed to get token by key: %s", err.Error()))
			common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
			return
		}
	}

	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}

	data := gin.H{
		"object":               "token_usage",
		"name":                 token.Name,
		"total_granted":        token.RemainQuota + token.UsedQuota,
		"total_used":           token.UsedQuota,
		"total_available":      token.RemainQuota,
		"unlimited_quota":      token.UnlimitedQuota,
		"model_limits":         token.GetModelLimitsMap(),
		"model_limits_enabled": token.ModelLimitsEnabled,
		"expires_at":           expiredAt,
	}
	// 用户额度只在令牌允许时返回；团队 Key 返回团队共享余额绝不泄露成员个人钱包。
	if token.AllowUserQuotaQuery {
		teamQuota, isTeamKey, teamErr := service.AdtyTeamSharedQuotaForToken(token.Id)
		if teamErr != nil {
			common.SysError(common.LogText("failed to get team quota for token: %s", teamErr.Error()))
			common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
			return
		}
		if isTeamKey {
			data["team_quota"] = gin.H{
				"total_available": teamQuota,
			}
			data["user_quota"] = gin.H{
				"total_available": teamQuota,
				"total_used":      0,
				"scope":           "team",
			}
		} else {
			userQuota, err := model.GetUserQuota(token.UserId, false)
			var userUsedQuota int
			if err == nil {
				userUsedQuota, err = model.GetUserUsedQuota(token.UserId)
			}
			if err != nil {
				common.SysError(common.LogText("failed to get user quota: %s", err.Error()))
				common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
				return
			}
			data["user_quota"] = gin.H{
				"total_available": userQuota,
				"total_used":      userUsedQuota,
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    true,
		"message": "ok",
		"data":    data,
	})
}

func AddToken(c *gin.Context) {
	addPersonalToken(c)
}

func normalizeTokenName(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	for _, r := range trimmed {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return "", false
		}
	}
	return trimmed, true
}

const (
	maxTokenModelLimitsBytes = 32 * 1024
	maxTokenModelLimitsItems = 1000
	maxTokenAllowIpsBytes    = 8 * 1024
	maxTokenAllowIpsItems    = 256
)

func validateTokenTextFieldLimits(c *gin.Context, modelLimits string, allowIps *string) bool {
	if len(modelLimits) > maxTokenModelLimitsBytes {
		common.ApiErrorT(c, "Invalid parameters")
		return false
	}
	if strings.TrimSpace(modelLimits) != "" {
		count := 0
		for _, part := range strings.Split(modelLimits, ",") {
			if strings.TrimSpace(part) != "" {
				count++
				if count > maxTokenModelLimitsItems {
					common.ApiErrorT(c, "Invalid parameters")
					return false
				}
			}
		}
	}
	if allowIps != nil {
		if len(*allowIps) > maxTokenAllowIpsBytes {
			common.ApiErrorT(c, "Invalid parameters")
			return false
		}
		if strings.TrimSpace(*allowIps) != "" {
			count := 0
			for _, line := range strings.Split(*allowIps, "\n") {
				for _, part := range strings.Split(line, ",") {
					if strings.TrimSpace(part) != "" {
						count++
						if count > maxTokenAllowIpsItems {
							common.ApiErrorT(c, "Invalid parameters")
							return false
						}
					}
				}
			}
		}
	}
	return true
}

func addPersonalToken(c *gin.Context) {
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	token := request.Token
	cleanName, ok := normalizeTokenName(token.Name)
	if !ok {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	token.Name = cleanName
	if len(token.Name) > 50 {
		common.ApiErrorT(c, "Token name is too long")
		return
	}
	params := tokenAuditParams(c)
	params["name"] = token.Name
	// 非无限额度时，检查额度值是否超出有效范围
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorT(c, "Quota value cannot be negative")
			return
		}
		maxQuotaValue := maxTokenQuota()
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorT(c, "Quota value exceeds valid range, maximum is {{max}}", map[string]any{"max": logger.FormatQuota(maxQuotaValue)})
			return
		}
	}
	// 检查用户令牌数量是否已达上限
	maxTokens := operation_setting.GetMaxUserTokens()
	siteID := tokenRequestSiteID(c)
	if !validateTokenKeyLimits(c, request) {
		return
	}
	if !validateTokenTextFieldLimits(c, token.ModelLimits, token.AllowIps) {
		return
	}
	token.Group = strings.TrimSpace(token.Group)
	if !validatePersonalTokenGroup(c, siteID, token.Group) {
		return
	}
	key, err := common.GenerateKey()
	if err != nil {
		common.ApiErrorT(c, "Failed to generate token")
		common.SysLog(common.LogText("failed to generate token key: %s", err.Error()))
		return
	}
	cleanToken := model.Token{
		UserId:             c.GetInt("id"),
		Name:               token.Name,
		Key:                key,
		CreatedTime:        common.GetTimestamp(),
		AccessedTime:       common.GetTimestamp(),
		ExpiredTime:        token.ExpiredTime,
		RemainQuota:        token.RemainQuota,
		UnlimitedQuota:     token.UnlimitedQuota,
		ModelLimitsEnabled: token.ModelLimitsEnabled,
		ModelLimits:        token.ModelLimits,
		AllowIps:           token.AllowIps,
		Group:              token.Group,
	}
	cleanToken.AllowUserQuotaQuery = request.AllowUserQuotaQuery == nil || *request.AllowUserQuotaQuery
	event := prepareTokenMutationAudit(c, "token.create", params)
	err = cleanToken.InsertWithLimitAndKeyLimit(maxTokens, request.keyLimitPatch(), event)
	if err != nil {
		if errors.Is(err, model.ErrTokenLimit) {
			common.ApiErrorT(c, "Maximum number of tokens reached ({{max}})", map[string]any{"max": maxTokens})
			return
		}
		common.ApiError(c, err)
		return
	}
	params["id"] = cleanToken.Id
	deliverCommittedAudits(c, []model.AuditLog{event})
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func DeleteToken(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params := tokenAuditParams(c)
	params["id"], params["name"] = token.Id, token.Name
	event := prepareTokenMutationAudit(c, "token.delete", params)
	err = token.Delete(event)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	deliverCommittedAudits(c, []model.AuditLog{event})
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func UpdateToken(c *gin.Context) {
	userId := c.GetInt("id")
	statusOnly := c.Query("status_only")
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	token := request.Token
	params := tokenAuditParams(c)
	if token.Id > 0 {
		params["id"] = token.Id
	}
	if statusOnly == "" {
		cleanName, ok := normalizeTokenName(token.Name)
		if !ok {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		token.Name = cleanName
	}
	if len(token.Name) > 50 {
		common.ApiErrorT(c, "Token name is too long")
		return
	}
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorT(c, "Quota value cannot be negative")
			return
		}
		maxQuotaValue := maxTokenQuota()
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorT(c, "Quota value exceeds valid range, maximum is {{max}}", map[string]any{"max": logger.FormatQuota(maxQuotaValue)})
			return
		}
	}
	cleanToken, err := model.GetTokenByIds(token.Id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["name"] = cleanToken.Name
	previousRemainQuota := cleanToken.RemainQuota
	resolveSiteID := func(_ *model.Token) int {
		return tokenRequestSiteID(c)
	}
	validateGroupErr := func(siteID int, group string) error {
		group = strings.TrimSpace(group)
		if group == "" || group == "auto" {
			return common.NewMessage("Please select a concrete group for this API key")
		}
		if !ratio_setting.ContainsGroupRatio(group) || !service.SiteGroupAllowed(siteID, group) {
			return common.NewMessage("Group {{group}} is unavailable or unauthorized", map[string]any{"group": group})
		}
		return nil
	}

	var event model.AuditLog
	if statusOnly != "" {
		if token.Status != common.TokenStatusEnabled && token.Status != common.TokenStatusDisabled {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		event = prepareTokenMutationAudit(c, "token.status_update", params)
		updated, err := model.UpdateTokenStatus(userId, token.Id, token.Status, func(current *model.Token) error {
			if current.ExpiredTime != -1 && current.ExpiredTime <= common.GetTimestamp() {
				return common.NewMessage("Token has expired and cannot be enabled. Please modify the expiration time or set it to never expire")
			}
			if !current.UnlimitedQuota && current.RemainQuota <= 0 {
				return common.NewMessage("Token quota is exhausted and cannot be enabled. Please modify the remaining quota or set it to unlimited")
			}
			return validateGroupErr(resolveSiteID(current), current.Group)
		}, event)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		cleanToken = updated
	} else {
		if !validateTokenKeyLimits(c, request) {
			return
		}
		if !validateTokenTextFieldLimits(c, token.ModelLimits, token.AllowIps) {
			return
		}
		event = prepareTokenMutationAudit(c, "token.update", params)
		updated, _, _, err := model.ApplyTokenMetadataUpdate(userId, token.Id, model.TokenMetadataUpdate{
			Name:                 token.Name,
			ExpiredTime:          token.ExpiredTime,
			RemainQuota:          token.RemainQuota,
			RemainQuotaSet:       request.remainQuotaSet,
			PreviousRemainQuota:  previousRemainQuota,
			UnlimitedQuota:       token.UnlimitedQuota,
			ModelLimitsEnabled:   token.ModelLimitsEnabled,
			ModelLimits:          token.ModelLimits,
			AllowIps:             token.AllowIps,
			AllowUserQuotaQuery:  request.AllowUserQuotaQuery,
			Group:                token.Group,
			GroupSet:             request.groupSet,
			RequestedStatus:      token.Status,
			ValidateEnabledGroup: validateGroupErr,
			ResolveSiteID:        resolveSiteID,
		}, request.keyLimitPatch(), event)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		cleanToken = updated
	}
	params["name"] = cleanToken.Name
	deliverCommittedAudits(c, []model.AuditLog{event})
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	if latest, readErr := model.GetTokenByIds(cleanToken.Id, userId); readErr == nil {
		cleanToken = latest
	} else {
		common.SysError(common.LogText("failed to read committed token projection: token=%d error=%s", cleanToken.Id, readErr.Error()))
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    buildMaskedTokenResponse(cleanToken),
	})
}

const maxTokenBatchSize = 100

type TokenBatch struct {
	Ids []int `json:"ids"`
}

func DeleteTokenBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	params := tokenBatchAuditParams(c, tokenBatch.Ids)
	if len(tokenBatch.Ids) == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if len(tokenBatch.Ids) > maxTokenBatchSize {
		common.ApiErrorT(c, "Too many items in batch request, maximum is {{max}}", map[string]any{"max": maxTokenBatchSize})
		return
	}
	userId := c.GetInt("id")
	event := prepareTokenMutationAudit(c, "token.delete_batch", params)
	count, err := model.BatchDeleteTokens(tokenBatch.Ids, userId, event)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["count"] = count
	deliverCommittedAudits(c, []model.AuditLog{event})
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    count,
	})
}

func GetTokenKeysBatch(c *gin.Context) {
	if c.GetBool("use_access_token") {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Browser session required for security verification."), gin.H{"code": "AUTH_SESSION_REQUIRED"})
		return
	}
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if len(tokenBatch.Ids) == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if len(tokenBatch.Ids) > maxTokenBatchSize {
		common.ApiErrorT(c, "Too many items in batch request, maximum is {{max}}", map[string]any{"max": maxTokenBatchSize})
		return
	}
	if middleware.RequireSecurityProof(c, service.APIKeyReadBatchOperation(tokenBatch.Ids)) == nil {
		return
	}
	params := tokenBatchAuditParams(c, tokenBatch.Ids)
	userId := c.GetInt("id")
	tokens, err := model.GetTokenKeysByIds(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	keysMap := make(map[int]string)
	returnedIDs := make([]int, 0, len(tokens))
	for _, t := range tokens {
		keysMap[t.Id] = t.GetFullKey()
		returnedIDs = append(returnedIDs, t.Id)
	}
	params["count"] = len(tokens)
	params["returned_ids"] = returnedIDs
	if !persistTokenReadAudit(c, "token.key_view_batch", params) {
		return
	}
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	common.ApiSuccess(c, gin.H{"keys": keysMap})
}

// Credential access requires durable evidence before the response can expose it.
func persistTokenReadAudit(c *gin.Context, action string, params model.AuditFields) bool {
	event := prepareManageAudit(c, c.GetInt("id"), action, map[string]any(params))
	event.Category = model.AuditCategorySecurity
	event.Other.AdminInfo = nil
	if err := model.AppendAuditIntentTx(model.DB, event); err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service temporarily unavailable"))
		return false
	}
	deliverCommittedAudits(c, []model.AuditLog{event})
	return true
}

func prepareTokenMutationAudit(c *gin.Context, action string, params model.AuditFields) model.AuditLog {
	event := prepareManageAudit(c, c.GetInt("id"), action, map[string]any(params))
	event.Category = model.AuditCategorySecurity
	event.Other.AdminInfo = nil
	return event
}
