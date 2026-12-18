package service

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type TokenDetails struct {
	TextTokens  int
	AudioTokens int
}

type QuotaInfo struct {
	InputDetails                   TokenDetails
	OutputDetails                  TokenDetails
	ModelName                      string
	UsePrice                       bool
	ModelPrice                     float64
	ModelRatio                     float64
	GroupRatio                     float64
	GroupRatioDecimal              decimal.Decimal
	hasGroupRatioDecimal           bool
	ModelRatioDecimal              decimal.Decimal
	hasModelRatioDecimal           bool
	ModelPriceDecimal              decimal.Decimal
	hasModelPriceDecimal           bool
	CompletionRatioDecimal         decimal.Decimal
	hasCompletionRatioDecimal      bool
	AudioRatioDecimal              decimal.Decimal
	hasAudioRatioDecimal           bool
	AudioCompletionRatioDecimal    decimal.Decimal
	hasAudioCompletionRatioDecimal bool
}

func quotaInfoGroupRatio(info QuotaInfo) decimal.Decimal {
	if info.hasGroupRatioDecimal {
		return info.GroupRatioDecimal
	}
	return decimalFromFloatOrZero(info.GroupRatio)
}

func withBilledGroupRatio(info QuotaInfo, billed decimal.Decimal) QuotaInfo {
	info.GroupRatioDecimal = billed
	info.hasGroupRatioDecimal = true
	if info.GroupRatio == 0 {
		info.GroupRatio = billed.InexactFloat64()
	}
	return info
}

func quotaInfoFromPriceData(info QuotaInfo, relayInfo *relaycommon.RelayInfo) QuotaInfo {
	if relayInfo == nil {
		return info
	}
	info = withBilledGroupRatio(info, relayInfo.PriceData.GroupRatioInfo.BilledGroupRatio())
	price := relayInfo.PriceData
	if price.HasBilledModelRatio() {
		info.ModelRatioDecimal = price.BilledModelRatio()
		info.hasModelRatioDecimal = true
		if info.ModelRatio == 0 {
			info.ModelRatio = info.ModelRatioDecimal.InexactFloat64()
		}
	}
	if price.HasBilledModelPrice() {
		info.ModelPriceDecimal = price.BilledModelPrice()
		info.hasModelPriceDecimal = true
		if info.ModelPrice == 0 {
			info.ModelPrice = info.ModelPriceDecimal.InexactFloat64()
		}
	}
	if price.HasBilledCompletionRatio() {
		info.CompletionRatioDecimal = price.BilledCompletionRatio()
		info.hasCompletionRatioDecimal = true
	}
	if price.HasBilledAudioRatio() {
		info.AudioRatioDecimal = price.BilledAudioRatio()
		info.hasAudioRatioDecimal = true
	}
	if price.HasBilledAudioCompletionRatio() {
		info.AudioCompletionRatioDecimal = price.BilledAudioCompletionRatio()
		info.hasAudioCompletionRatioDecimal = true
	}
	return info
}

func calculateAudioQuotaDecimal(info QuotaInfo, toolSurcharge decimal.Decimal) decimal.Decimal {
	if info.UsePrice {
		modelPrice := info.ModelPriceDecimal
		if !info.hasModelPriceDecimal {
			modelPrice = decimalFromFloatOrZero(info.ModelPrice)
		}
		quotaPerUnit := common.QuotaPerUnitDecimal()
		groupRatio := quotaInfoGroupRatio(info)

		return modelPrice.Mul(quotaPerUnit).Mul(groupRatio).Add(toolSurcharge)
	}

	completionRatio := decimal.NewFromInt(1)
	if info.hasCompletionRatioDecimal {
		completionRatio = info.CompletionRatioDecimal
	}
	audioRatio := decimal.NewFromInt(1)
	if info.hasAudioRatioDecimal {
		audioRatio = info.AudioRatioDecimal
	}
	audioCompletionRatio := decimal.NewFromInt(1)
	if info.hasAudioCompletionRatioDecimal {
		audioCompletionRatio = info.AudioCompletionRatioDecimal
	}

	groupRatio := quotaInfoGroupRatio(info)
	modelRatio := info.ModelRatioDecimal
	if !info.hasModelRatioDecimal {
		modelRatio = decimalFromFloatOrZero(info.ModelRatio)
	}
	ratio := groupRatio.Mul(modelRatio)

	inputTextTokens := decimal.NewFromInt(int64(max(info.InputDetails.TextTokens, 0)))
	outputTextTokens := decimal.NewFromInt(int64(max(info.OutputDetails.TextTokens, 0)))
	inputAudioTokens := decimal.NewFromInt(int64(max(info.InputDetails.AudioTokens, 0)))
	outputAudioTokens := decimal.NewFromInt(int64(max(info.OutputDetails.AudioTokens, 0)))

	quota := decimal.Zero
	quota = quota.Add(inputTextTokens)
	quota = quota.Add(outputTextTokens.Mul(completionRatio))
	quota = quota.Add(inputAudioTokens.Mul(audioRatio))
	quota = quota.Add(outputAudioTokens.Mul(audioRatio).Mul(audioCompletionRatio))

	quota = quota.Mul(ratio).Add(toolSurcharge)

	// If ratio is not zero and quota is less than or equal to zero, set quota to 1
	if !ratio.IsZero() && quota.LessThanOrEqual(decimal.Zero) {
		quota = decimal.NewFromInt(1)
	}

	return quota
}

func calculateAudioQuota(info QuotaInfo) (int, *common.QuotaClamp) {
	return common.QuotaFromPositiveDecimalChecked(calculateAudioQuotaDecimal(info, decimal.Zero))
}

func normalizeAudioUsageDetails(promptTokens, completionTokens, rawTotal, rawTextIn, rawAudioIn, rawTextOut, rawAudioOut int) (textIn, audioIn, textOut, audioOut, total int) {
	prompt := max(promptTokens, 0)
	completion := max(completionTokens, 0)
	textIn = max(rawTextIn, 0)
	audioIn = max(rawAudioIn, 0)
	textOut = max(rawTextOut, 0)
	audioOut = max(rawAudioOut, 0)
	if textIn == 0 && prompt > audioIn {
		textIn = prompt - audioIn
	}
	if textOut == 0 && completion > audioOut {
		textOut = completion - audioOut
	}
	total = max(max(rawTotal, 0), prompt+completion, textIn+textOut+audioIn+audioOut)
	if textIn == 0 && audioIn == 0 && textOut == 0 && audioOut == 0 && total > 0 {
		textIn = total
	}
	return
}

func realtimeUsageToDTOUsage(usage *dto.RealtimeUsage) *dto.Usage {
	if usage == nil {
		return &dto.Usage{}
	}
	return &dto.Usage{
		PromptTokens:           usage.InputTokens,
		CompletionTokens:       usage.OutputTokens,
		TotalTokens:            usage.TotalTokens,
		PromptTokensDetails:    usage.InputTokenDetails.Clone(),
		CompletionTokenDetails: usage.OutputTokenDetails,
		InputTokens:            usage.InputTokens,
		OutputTokens:           usage.OutputTokens,
	}
}

func buildRealtimeTieredParams(relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage) billingexpr.TokenParams {
	var usedVars map[string]bool
	if relayInfo != nil && relayInfo.TieredBillingSnapshot != nil {
		usedVars = billingexpr.UsedVarsByHash(relayInfo.TieredBillingSnapshot.ExprString, relayInfo.TieredBillingSnapshot.ExprHash)
	}
	return BuildTieredTokenParams(realtimeUsageToDTOUsage(usage), false, usedVars)
}

const realtimeTieredAccumContextKey = "adty_realtime_tiered_accum"

type realtimeTieredAccumulator struct {
	mu                  sync.Mutex
	turns               int
	totalBeforeGroupDec decimal.Decimal
	fallbackQuota       int
	hasFallback         bool
	matchedTier         string
	billingUnit         billingexpr.BillingUnit
	requestRules        []billingexpr.RequestRuleTrace
	crossedTier         bool
}

func isRealtimeLengthTieredExpr(relayInfo *relaycommon.RelayInfo) bool {
	if relayInfo == nil || relayInfo.TieredBillingSnapshot == nil || relayInfo.TieredBillingSnapshot.BillingMode != "tiered_expr" {
		return false
	}
	snap := relayInfo.TieredBillingSnapshot
	return billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash)["len"]
}

func recordRealtimeTieredTurn(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage, turnQuota int, turnRes *billingexpr.TieredResult) {
	if ctx == nil || !isRealtimeLengthTieredExpr(relayInfo) {
		return
	}
	if usage == nil || (usage.TotalTokens <= 0 && usage.InputTokens <= 0 && usage.OutputTokens <= 0) {
		return
	}
	var accum *realtimeTieredAccumulator
	if raw, ok := ctx.Get(realtimeTieredAccumContextKey); ok {
		accum, _ = raw.(*realtimeTieredAccumulator)
	}
	if accum == nil {
		accum = &realtimeTieredAccumulator{
			billingUnit: billingexpr.BillingUnitToken,
		}
		ctx.Set(realtimeTieredAccumContextKey, accum)
	}
	accum.mu.Lock()
	defer accum.mu.Unlock()
	accum.turns++
	if turnRes != nil {
		beforeGroup := turnRes.ActualQuotaBeforeGroupDec
		if beforeGroup.IsZero() && turnRes.ActualQuotaBeforeGroup != 0 {
			beforeGroup = decimalFromFloatOrZero(turnRes.ActualQuotaBeforeGroup)
		}
		accum.totalBeforeGroupDec = accum.totalBeforeGroupDec.Add(beforeGroup)
		if turnRes.MatchedTier != "" {
			accum.matchedTier = turnRes.MatchedTier
		}
		if turnRes.BillingUnit != "" {
			accum.billingUnit = turnRes.BillingUnit
		}
		if len(turnRes.RequestRules) > 0 {
			accum.requestRules = append([]billingexpr.RequestRuleTrace(nil), turnRes.RequestRules...)
		}
		if turnRes.CrossedTier {
			accum.crossedTier = true
		}
	} else {
		accum.hasFallback = true
		accum.fallbackQuota += max(turnQuota, 0)
	}
}

func settleAccumulatedRealtimeTiered(ctx *gin.Context, relayInfo *relaycommon.RelayInfo) (ok bool, quota int, result *billingexpr.TieredResult) {
	if ctx == nil || !isRealtimeLengthTieredExpr(relayInfo) {
		return false, 0, nil
	}
	raw, exists := ctx.Get(realtimeTieredAccumContextKey)
	if !exists {
		return false, 0, nil
	}
	accum, okType := raw.(*realtimeTieredAccumulator)
	if !okType || accum == nil {
		return false, 0, nil
	}
	accum.mu.Lock()
	defer accum.mu.Unlock()
	if accum.turns == 0 {
		return false, 0, nil
	}

	snap := relayInfo.TieredBillingSnapshot
	groupRatioDec := textBilledGroupRatio(relayInfo, snap.GroupRatio)
	if rawRatio := strings.TrimSpace(snap.GroupRatioDecimal); rawRatio != "" {
		if parsed, err := decimal.NewFromString(rawRatio); err == nil && !parsed.IsNegative() {
			groupRatioDec = parsed
		}
	}
	totalDec := accum.totalBeforeGroupDec.Mul(groupRatioDec)
	if accum.hasFallback {
		totalDec = totalDec.Add(decimal.NewFromInt(int64(accum.fallbackQuota)))
	}
	afterGroup, clamp := common.QuotaFromPositiveDecimalChecked(totalDec)
	noteQuotaClamp(relayInfo, clamp)

	unit := accum.billingUnit
	if unit == "" {
		unit = billingexpr.BillingUnitToken
	}
	res := &billingexpr.TieredResult{
		BillingUnit:               unit,
		ActualQuotaBeforeGroup:    accum.totalBeforeGroupDec.InexactFloat64(),
		ActualQuotaBeforeGroupDec: accum.totalBeforeGroupDec,
		ActualQuotaAfterGroup:     afterGroup,
		MatchedTier:               accum.matchedTier,
		RequestRules:              append([]billingexpr.RequestRuleTrace(nil), accum.requestRules...),
		CrossedTier:               accum.crossedTier,
		Clamp:                     clamp,
	}
	return true, afterGroup, res
}

// RevalidateRealtimeTurnAccess re-checks user status, API key status/expiry/quota,
// team status/membership/key binding, site status, locked group allowance, and
// positive payer balance before each Realtime WebSocket turn (GAP-P1-19 #3 / A.6.5).
func RevalidateRealtimeTurnAccess(ctx *gin.Context, relayInfo *relaycommon.RelayInfo) error {
	if relayInfo == nil || relayInfo.UserId <= 0 || model.DB == nil {
		return nil
	}
	now := common.GetTimestamp()
	var user model.User
	if err := model.DB.Select("id", "status", "site_id", "quota").First(&user, relayInfo.UserId).Error; err != nil {
		return fmt.Errorf("realtime turn denied: user unavailable: %w", err)
	}
	if user.Status != common.UserStatusEnabled {
		return errors.New("realtime turn denied: user is disabled")
	}
	if relayInfo.OriginModelName != "" && !model.CatalogModelCallable(relayInfo.OriginModelName) {
		return errors.New("realtime turn denied: model is shelved")
	}

	isTeam := relayInfo.BillingPayerKind == model.BillingPayerTeam
	var teamID int64
	var teamLeaderID int
	if !relayInfo.IsPlayground && relayInfo.TokenId > 0 {
		var tok model.Token
		if err := model.DB.First(&tok, relayInfo.TokenId).Error; err != nil {
			return fmt.Errorf("realtime turn denied: token unavailable: %w", err)
		}
		if tok.UserId != relayInfo.UserId {
			return errors.New("realtime turn denied: token owner mismatch")
		}
		if tok.Status != common.TokenStatusEnabled {
			return errors.New("realtime turn denied: token is disabled")
		}
		if tok.ExpiredTime != -1 && tok.ExpiredTime < now {
			return errors.New("realtime turn denied: token has expired")
		}
		if tok.ModelLimitsEnabled && relayInfo.OriginModelName != "" && !TokenModelLimitAllows(tok.GetModelLimitsMap(), relayInfo.OriginModelName) {
			return errors.New("realtime turn denied: token is not allowed to use model")
		}
		if allowIps := tok.GetIpLimits(); len(allowIps) > 0 && ctx != nil && ctx.Request != nil {
			ip := net.ParseIP(ctx.ClientIP())
			if ip == nil || !common.IsIpInCIDRList(ip, allowIps) {
				return errors.New("realtime turn denied: client IP is not allowed")
			}
		}
		if !tok.UnlimitedQuota {
			remain, _ := model.TokenQuotaForBilling(&tok)
			if remain <= 0 {
				return errors.New("realtime turn denied: token quota exhausted")
			}
		}
		if tok.Group != "" && relayInfo.UsingGroup != "" && tok.Group != relayInfo.UsingGroup {
			return errors.New("realtime turn denied: token group changed")
		}
		if tok.TeamId > 0 {
			if !isTeam || tok.TeamId != relayInfo.BillingPayerTeamID {
				return errors.New("realtime turn denied: payer changed; reconnect")
			}
			if tok.TeamKeyStatus != model.AdtyTeamMemberActive {
				return errors.New("realtime turn denied: team key is no longer active")
			}
			teamID = tok.TeamId
		} else if isTeam {
			return errors.New("realtime turn denied: team key unbound")
		}
	}

	billingSiteID := user.SiteId
	if isTeam {
		if teamID <= 0 {
			return errors.New("realtime turn denied: team binding missing")
		}
		var team model.AdtyTeam
		if err := model.DB.Select("id", "status", "site_id", "shared_quota", "leader_user_id").First(&team, teamID).Error; err != nil {
			return fmt.Errorf("realtime turn denied: team unavailable: %w", err)
		}
		if team.Status != model.AdtyTeamStatusActive {
			return errors.New("realtime turn denied: team is not active")
		}
		var leader model.User
		if err := model.DB.Select("id", "status").Where("id = ?", team.LeaderUserId).First(&leader).Error; err != nil {
			return fmt.Errorf("realtime turn denied: team leader unavailable: %w", err)
		}
		if leader.Status != common.UserStatusEnabled {
			return model.ErrBillingTeamUnavailable
		}
		teamLeaderID = team.LeaderUserId
		if team.SharedQuota <= 0 {
			return errors.New("realtime turn denied: team quota exhausted")
		}
		hasMemberTable, tblErr := model.AdtyTableExists(model.DB, &model.AdtyTeamMember{})
		if tblErr != nil {
			return tblErr
		}
		if hasMemberTable {
			var memberCount int64
			if err := model.DB.Model(&model.AdtyTeamMember{}).
				Where("team_id = ? AND user_id = ? AND status = ?", team.Id, relayInfo.UserId, model.AdtyTeamMemberActive).
				Count(&memberCount).Error; err != nil {
				return err
			}
			if memberCount == 0 {
				return errors.New("realtime turn denied: user is no longer an active team member")
			}
		}
		billingSiteID = team.SiteId
	} else {
		userQuota, err := model.GetUserQuota(relayInfo.UserId, false)
		if err != nil {
			return err
		}
		scoped, scopeErr := model.AdtyOwnerScopedWallet(model.DB, &model.BillingOperation{
			UserId:    relayInfo.UserId,
			PayerKind: model.BillingPayerPersonal,
		}, userQuota)
		if scopeErr != nil {
			return scopeErr
		}
		if scoped <= 0 {
			return errors.New("realtime turn denied: user quota exhausted")
		}
	}

	if billingSiteID > 0 {
		if !resellerSetting().Enabled {
			return errors.New("realtime turn denied: reseller sites are disabled")
		}
		var site model.AdtySite
		if err := model.DB.Select("id", "status").First(&site, billingSiteID).Error; err != nil {
			return fmt.Errorf("realtime turn denied: site unavailable: %w", err)
		}
		if !AdtySiteServesCustomers(&site) {
			return errors.New("realtime turn denied: site is not serving customers")
		}
		if relayInfo.UsingGroup != "" && !SiteGroupAllowed(billingSiteID, relayInfo.UsingGroup) {
			return errors.New("realtime turn denied: group is no longer allowed on site")
		}
	}
	if relayInfo.UsingGroup != "" && !ratio_setting.ContainsGroupRatio(relayInfo.UsingGroup) {
		return errors.New("realtime turn denied: group is deprecated")
	}
	accounts := []int{relayInfo.UserId}
	if isTeam && teamLeaderID > 0 {
		accounts = append(accounts, teamLeaderID)
	}
	orderRef := ""
	if session, ok := relayInfo.Billing.(*BillingSession); ok && session != nil {
		orderRef = session.operationKey
	}
	if err := rejectRestrictedBillingFundWrite(ctx, billingSiteID, orderRef, accounts...); err != nil {
		return err
	}
	return nil
}

func PreWssConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage) error {
	return preWssConsumeQuota(ctx, relayInfo, usage, false)
}

// A terminal without usage can be followed by a measured terminal for the
// same ID. Charge the estimate now, but freeze the per-turn tier only when
// we have the measurement or the socket has drained.
func PreWssEstimatedQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage) error {
	return preWssConsumeQuota(ctx, relayInfo, usage, true)
}

func FinalizeRealtimeEstimate(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage) {
	if isRealtimeLengthTieredExpr(relayInfo) {
		_, quota, res := TryTieredSettle(relayInfo, buildRealtimeTieredParams(relayInfo, usage))
		recordRealtimeTieredTurn(ctx, relayInfo, usage, quota, res)
	}
}

func preWssConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage, provisional bool) error {
	// R3-P1-11: Record completed length-tiered realtime turns BEFORE
	// RevalidateRealtimeTurnAccess so an access denial after turn N completes
	// still bills turns 1..N during PostWssConsumeQuota instead of zero-billing turn N.
	var tieredSettled bool
	var quota int
	if !relayInfo.PriceData.UsePrice && !isFixedPriceSettlement(relayInfo, nil) {
		if tieredOk, tieredQuota, tieredRes := TryTieredSettle(relayInfo, buildRealtimeTieredParams(relayInfo, usage)); tieredOk {
			tieredSettled = true
			quota = tieredQuota
			if !provisional {
				recordRealtimeTieredTurn(ctx, relayInfo, usage, tieredQuota, tieredRes)
			}
		}
	}
	if err := RevalidateRealtimeTurnAccess(ctx, relayInfo); err != nil {
		return err
	}
	if relayInfo.PriceData.UsePrice || isFixedPriceSettlement(relayInfo, nil) {
		return nil
	}

	if !tieredSettled {
		modelName := relayInfo.GetBillingModelName()
		if modelName == "" {
			modelName = relayInfo.OriginModelName
		}
		var textInputTokens, audioInputTokens, textOutTokens, audioOutTokens int
		if usage != nil {
			textInputTokens, audioInputTokens, textOutTokens, audioOutTokens, _ = normalizeAudioUsageDetails(
				usage.InputTokens, usage.OutputTokens, usage.TotalTokens,
				usage.InputTokenDetails.TextTokens, usage.InputTokenDetails.AudioTokens,
				usage.OutputTokenDetails.TextTokens, usage.OutputTokenDetails.AudioTokens,
			)
		}
		quotaInfo := QuotaInfo{
			InputDetails: TokenDetails{
				TextTokens:  textInputTokens,
				AudioTokens: audioInputTokens,
			},
			OutputDetails: TokenDetails{
				TextTokens:  textOutTokens,
				AudioTokens: audioOutTokens,
			},
			ModelName:  modelName,
			UsePrice:   relayInfo.PriceData.UsePrice,
			ModelPrice: relayInfo.PriceData.ModelPrice,
			ModelRatio: relayInfo.PriceData.ModelRatio,
			GroupRatio: relayInfo.PriceData.GroupRatioInfo.GroupRatio,
		}
		quotaInfo = quotaInfoFromPriceData(quotaInfo, relayInfo)
		if snap := AdtyFrozenPriceSnapshot(ctx); snap != nil {
			quotaInfo = applySnapshotToQuotaInfo(quotaInfo, snap)
		} else {
			if !quotaInfo.hasGroupRatioDecimal || quotaInfo.GroupRatioDecimal.IsZero() && !relayInfo.PriceData.GroupRatioInfo.HasBilledGroupRatio() {
				actualGroupRatioDec := ratio_setting.GetGroupRatioDecimal(relayInfo.UsingGroup)
				actualGroupRatioDec, _ = AdtyApplySiteMarkupDecimal(ctx, relayInfo.UserId, relayInfo.UsingGroup, actualGroupRatioDec, modelName) // 二开：任务 11.4
				quotaInfo = withBilledGroupRatio(quotaInfo, actualGroupRatioDec)
			}
		}

		var clamp *common.QuotaClamp
		quota, clamp = calculateAudioQuota(quotaInfo)
		noteQuotaClamp(relayInfo, clamp)
	}

	userQuota, err := model.GetUserQuota(relayInfo.UserId, false)
	if err != nil {
		return err
	}

	var token *model.Token
	if !relayInfo.IsPlayground && relayInfo.TokenId > 0 {
		token, err = model.GetTokenByKey(strings.TrimPrefix(relayInfo.TokenKey, "sk-"), false)
		if err != nil {
			return err
		}
	}

	if relayInfo.Billing == nil && quota > 0 {
		if apiErr := PreConsumeBilling(ctx, 0, relayInfo); apiErr != nil {
			return apiErr
		}
	}

	availableQuota := int64(userQuota)
	isTeamKey := false
	teamLeaderID := 0
	teamSiteID := 0
	var op *model.BillingOperation
	if session, ok := relayInfo.Billing.(*BillingSession); ok && session.operationKey != "" {
		loadedOp, opErr := model.GetBillingOperation(session.operationKey)
		if opErr != nil && !errors.Is(opErr, gorm.ErrRecordNotFound) {
			return opErr
		}
		if opErr == nil && loadedOp != nil {
			op = loadedOp
			if op.PayerKind == model.BillingPayerTeam && op.PayerTeamId > 0 {
				var team model.AdtyTeam
				if err := model.DB.Select("id", "shared_quota", "site_id", "leader_user_id").First(&team, op.PayerTeamId).Error; err != nil {
					return err
				}
				availableQuota = team.SharedQuota
				teamLeaderID = team.LeaderUserId
				teamSiteID = team.SiteId
				isTeamKey = true
			}
		}
	}
	if !isTeamKey && relayInfo.TokenId > 0 && !relayInfo.IsPlayground {
		teamQuota, teamBound, teamErr := adtyTeamSharedQuotaForToken(relayInfo.TokenId)
		if teamErr != nil {
			return teamErr
		}
		if teamBound {
			availableQuota = teamQuota
			isTeamKey = true
			var teamRow struct {
				SiteId       int
				LeaderUserId int
			}
			if err := model.DB.Table("tokens").
				Select("adty_teams.site_id, adty_teams.leader_user_id").
				Joins("JOIN adty_teams ON adty_teams.id = tokens.team_id").
				Where("tokens.id = ? AND tokens.team_key_status = ?", relayInfo.TokenId, model.AdtyTeamMemberActive).
				Limit(1).Scan(&teamRow).Error; err != nil {
				return err
			}
			teamSiteID = teamRow.SiteId
			teamLeaderID = teamRow.LeaderUserId
		}
	}
	if relayInfo.Billing != nil && quota > 0 && relayInfo.UserId > 0 {
		opSiteID := 0
		orderRef := ""
		if op != nil {
			opSiteID = op.SiteId
			orderRef = op.OperationKey
		}
		siteID := resolveBillingSiteID(ctx, teamSiteID, opSiteID)
		accounts := []int{relayInfo.UserId}
		if isTeamKey && teamLeaderID > 0 {
			accounts = append(accounts, teamLeaderID)
		}
		if err := rejectRestrictedBillingFundWrite(ctx, siteID, orderRef, accounts...); err != nil {
			return relaytypes.NewErrorWithStatusCode(err, relaytypes.ErrorCodeAccessDenied, http.StatusForbidden, relaytypes.ErrOptionWithSkipRetry())
		}
	}
	if !isTeamKey {
		if op != nil {
			scoped, scopeErr := model.AdtyOwnerScopedWallet(model.DB, op, userQuota)
			if scopeErr != nil {
				return scopeErr
			}
			availableQuota = int64(scoped)
		} else {
			scoped, scopeErr := model.AdtyOwnerScopedWallet(model.DB, &model.BillingOperation{UserId: relayInfo.UserId}, userQuota)
			if scopeErr != nil {
				return scopeErr
			}
			availableQuota = int64(scoped)
		}
	}

	if availableQuota < int64(quota) {
		return fmt.Errorf("user quota is not enough, user quota: %s, need quota: %s", logger.FormatQuota(int(min(availableQuota, int64(math.MaxInt)))), logger.FormatQuota(quota))
	}

	if token != nil {
		tokenRemainQuota, _ := model.TokenQuotaForBilling(token)
		if !token.UnlimitedQuota && tokenRemainQuota < quota {
			return fmt.Errorf("token quota is not enough, token remain quota: %s, need quota: %s", logger.FormatQuota(tokenRemainQuota), logger.FormatQuota(quota))
		}
	}

	shortfallBefore := relayInfo.BillingShortfall
	result, err := postConsumeQuotaWithResult(relayInfo, quota, 0, false, ctx)
	holdErr := adtyNoteBillingShortfall(ctx, relayInfo, shortfallBefore)
	if err != nil {
		return err
	}
	charged := quota - result.Shortfall
	if session, ok := relayInfo.Billing.(*BillingSession); ok && session.operationKey != "" {
		session.mu.Lock()
		relayInfo.RealtimeAlreadyCharged += max(0, charged)
		relayInfo.RealtimeTokenAlreadyCharged += result.TokenCharged
		session.realtimeShortfall += result.Shortfall
		session.mu.Unlock()
	} else if charged > 0 {
		relayInfo.RealtimeAlreadyCharged += charged
	}
	logger.LogInfo(ctx, common.LogText("realtime streaming consume quota success, quota: %d", quota))
	return holdErr
}

func PostWssConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, modelName string,
	usage *dto.RealtimeUsage, extraContent []*common.Message) error {
	if usage == nil {
		usage = &dto.RealtimeUsage{}
	}

	var tieredResult *billingexpr.TieredResult
	tieredOk, tieredQuota, tieredRes := settleAccumulatedRealtimeTiered(ctx, relayInfo)
	if !tieredOk {
		tieredOk, tieredQuota, tieredRes = TryTieredSettle(relayInfo, buildRealtimeTieredParams(relayInfo, usage))
	}
	if tieredOk {
		tieredResult = tieredRes
	}

	useTimeSeconds := time.Now().Unix() - relayInfo.StartTime.Unix()
	var textInputTokens, audioInputTokens, textOutTokens, audioOutTokens int
	if usage != nil {
		textInputTokens, audioInputTokens, textOutTokens, audioOutTokens, _ = normalizeAudioUsageDetails(
			usage.InputTokens, usage.OutputTokens, usage.TotalTokens,
			usage.InputTokenDetails.TextTokens, usage.InputTokenDetails.AudioTokens,
			usage.OutputTokenDetails.TextTokens, usage.OutputTokenDetails.AudioTokens,
		)
	}

	tokenName := ctx.GetString("token_name")
	// 结算与预扣必须用同一个计价身份。modelName 是渠道映射后的上游名，用它查倍率会让同一次
	// 结算横跨两张价目表（ISS-R4-0096）；与 PostAudioConsumeQuota 一样统一取 billing 身份。
	billingModelName := relayInfo.GetBillingModelName()

	modelRatio := relayInfo.PriceData.ModelRatio
	groupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	modelPrice := relayInfo.PriceData.ModelPrice
	usePrice := relayInfo.PriceData.UsePrice

	quotaInfo := QuotaInfo{
		InputDetails: TokenDetails{
			TextTokens:  textInputTokens,
			AudioTokens: audioInputTokens,
		},
		OutputDetails: TokenDetails{
			TextTokens:  textOutTokens,
			AudioTokens: audioOutTokens,
		},
		ModelName:  billingModelName,
		UsePrice:   usePrice,
		ModelPrice: modelPrice,
		ModelRatio: modelRatio,
		GroupRatio: groupRatio,
	}
	quotaInfo = quotaInfoFromPriceData(quotaInfo, relayInfo)
	if snap := AdtyFrozenPriceSnapshot(ctx); snap != nil {
		quotaInfo = applySnapshotToQuotaInfo(quotaInfo, snap)
	}
	completionRatio := quotaInfo.CompletionRatioDecimal
	if !quotaInfo.hasCompletionRatioDecimal {
		completionRatio = decimal.NewFromInt(1)
	}
	audioRatio := quotaInfo.AudioRatioDecimal
	if !quotaInfo.hasAudioRatioDecimal {
		audioRatio = decimal.NewFromInt(1)
	}
	audioCompletionRatio := quotaInfo.AudioCompletionRatioDecimal
	if !quotaInfo.hasAudioCompletionRatioDecimal {
		audioCompletionRatio = decimal.NewFromInt(1)
	}
	modelRatio = quotaInfo.ModelRatio
	groupRatio = quotaInfoGroupRatio(quotaInfo).InexactFloat64()
	modelPrice = quotaInfo.ModelPrice
	usePrice = quotaInfo.UsePrice

	var quota int
	if tieredOk {
		quota = tieredQuota
	} else {
		var clamp *common.QuotaClamp
		quota, clamp = calculateAudioQuota(quotaInfo)
		noteQuotaClamp(relayInfo, clamp)
	}

	totalTokens := max(usage.TotalTokens, usage.InputTokens+usage.OutputTokens, textInputTokens+textOutTokens+audioInputTokens+audioOutTokens)
	fixedPriceBilling := tieredOk && isFixedPriceSettlement(relayInfo, tieredResult)
	usePriceBilling := usePrice && modelPrice > 0
	var logContent []*common.Message
	if !usePrice {
		logContent = append(logContent, common.NewMessage("Model ratio {{model_ratio}}, completion ratio {{completion_ratio}}, audio ratio {{audio_ratio}}, audio completion ratio {{audio_completion_ratio}}, group ratio {{group_ratio}}", map[string]any{
			"model_ratio":            fmt.Sprintf("%.2f", modelRatio),
			"completion_ratio":       fmt.Sprintf("%.2f", completionRatio.InexactFloat64()),
			"audio_ratio":            fmt.Sprintf("%.2f", audioRatio.InexactFloat64()),
			"audio_completion_ratio": fmt.Sprintf("%.2f", audioCompletionRatio.InexactFloat64()),
			"group_ratio":            fmt.Sprintf("%.2f", groupRatio),
		}))
	} else {
		logContent = append(logContent, common.NewMessage("Model price {{model_price}}, group ratio {{group_ratio}}", map[string]any{
			"model_price": fmt.Sprintf("%.2f", modelPrice),
			"group_ratio": fmt.Sprintf("%.2f", groupRatio),
		}))
	}

	// record all the consume log even if quota is 0
	if totalTokens == 0 && !fixedPriceBilling && !usePriceBilling {
		// in this case, must be some error happened
		// we cannot just return, because we may have to return the pre-consumed quota
		quota = 0
		logContent = append(logContent, common.NewMessage("Possibly an upstream timeout"))
		logger.LogError(ctx, common.LogText("total tokens is 0, cannot consume quota, userId %d, channelId %d, tokenId %d, model %s， pre-consumed quota %d",
			relayInfo.UserId, relayInfo.ChannelId, relayInfo.TokenId, modelName, relayInfo.FinalPreConsumedQuota))
	}

	if err := SettleBilling(ctx, relayInfo, quota); err != nil {
		logger.LogError(ctx, common.LogText("error settling billing: %s", err.Error()))
		if unsettledBilling(relayInfo) {
			return err
		}
	}
	if totalTokens != 0 || fixedPriceBilling || usePriceBilling {
		model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, quota)
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, quota)
	}

	logModel := relayInfo.OriginModelName
	if logModel == "" {
		logModel = modelName
	}
	logContent = append(logContent, extraContent...)
	other := GenerateWssOtherInfo(ctx, relayInfo, usage, modelRatio, groupRatio,
		completionRatio.InexactFloat64(), audioRatio.InexactFloat64(), audioCompletionRatio.InexactFloat64(), modelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	if tieredOk {
		InjectTieredBillingInfo(other, relayInfo, tieredResult)
	}
	attachQuotaSaturation(ctx, relayInfo, other)
	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		ChannelId:        relayInfo.ChannelId,
		PromptTokens:     max(usage.InputTokens, 0),
		CompletionTokens: max(usage.OutputTokens, 0),
		ModelName:        logModel,
		TokenName:        tokenName,
		Quota:            quota,
		Content:          logContent,
		TokenId:          relayInfo.TokenId,
		UseTimeSeconds:   int(useTimeSeconds),
		IsStream:         relayInfo.IsStream,
		Group:            relayInfo.UsingGroup,
		Other:            other,
	})
	return nil
}

func PostAudioConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage, extraContent []*common.Message) error {
	originUsage := usage
	billingUsage := effectiveBillingUsage(usage)
	if billingUsage == nil {
		est := max(relayInfo.GetEstimatePromptTokens(), 0)
		billingUsage = &dto.Usage{PromptTokens: est, TotalTokens: est}
	}
	if originUsage != nil {
		ObserveChannelAffinityUsageCacheByRelayFormat(ctx, billingUsage, relayInfo.GetFinalRequestRelayFormat())
	}

	var tieredUsedVars map[string]bool
	if snap := relayInfo.TieredBillingSnapshot; snap != nil {
		tieredUsedVars = billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash)
	}
	var tieredResult *billingexpr.TieredResult
	tieredOk, tieredQuota, tieredRes := TryTieredSettle(relayInfo, BuildTieredTokenParams(billingUsage, false, tieredUsedVars))
	if tieredOk {
		tieredResult = tieredRes
	}
	fixedPriceBilling := tieredOk && isFixedPriceSettlement(relayInfo, tieredRes)

	promptTokens := max(billingUsage.PromptTokens, 0)
	if promptTokens == 0 && billingUsage.InputTokens > 0 {
		promptTokens = billingUsage.InputTokens
	}
	completionTokens := max(billingUsage.CompletionTokens, 0)
	if completionTokens == 0 && billingUsage.OutputTokens > 0 {
		completionTokens = billingUsage.OutputTokens
	}
	rawTextIn := billingUsage.PromptTokensDetails.TextTokens
	rawAudioIn := billingUsage.PromptTokensDetails.AudioTokens
	if billingUsage.InputTokensDetails != nil {
		if rawTextIn == 0 {
			rawTextIn = billingUsage.InputTokensDetails.TextTokens
		}
		if rawAudioIn == 0 {
			rawAudioIn = billingUsage.InputTokensDetails.AudioTokens
		}
	}
	rawTextOut := billingUsage.CompletionTokenDetails.TextTokens
	rawAudioOut := billingUsage.CompletionTokenDetails.AudioTokens
	if billingUsage.OutputTokensDetails != nil {
		if rawTextOut == 0 {
			rawTextOut = billingUsage.OutputTokensDetails.TextTokens
		}
		if rawAudioOut == 0 {
			rawAudioOut = billingUsage.OutputTokensDetails.AudioTokens
		}
	}

	useTimeSeconds := time.Now().Unix() - relayInfo.StartTime.Unix()
	textInputTokens, audioInputTokens, textOutTokens, audioOutTokens, totalTokens := normalizeAudioUsageDetails(
		promptTokens, completionTokens, billingUsage.TotalTokens,
		rawTextIn, rawAudioIn,
		rawTextOut, rawAudioOut,
	)

	tokenName := ctx.GetString("token_name")
	billingModelName := relayInfo.GetBillingModelName()

	modelRatio := relayInfo.PriceData.ModelRatio
	groupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	modelPrice := relayInfo.PriceData.ModelPrice
	usePrice := relayInfo.PriceData.UsePrice

	quotaInfo := QuotaInfo{
		InputDetails: TokenDetails{
			TextTokens:  textInputTokens,
			AudioTokens: audioInputTokens,
		},
		OutputDetails: TokenDetails{
			TextTokens:  textOutTokens,
			AudioTokens: audioOutTokens,
		},
		ModelName:  billingModelName,
		UsePrice:   usePrice,
		ModelPrice: modelPrice,
		ModelRatio: modelRatio,
		GroupRatio: groupRatio,
	}
	quotaInfo = quotaInfoFromPriceData(quotaInfo, relayInfo)
	if snap := AdtyFrozenPriceSnapshot(ctx); snap != nil {
		quotaInfo = applySnapshotToQuotaInfo(quotaInfo, snap)
	}
	completionRatio := quotaInfo.CompletionRatioDecimal
	if !quotaInfo.hasCompletionRatioDecimal {
		completionRatio = decimal.NewFromInt(1)
	}
	audioRatio := quotaInfo.AudioRatioDecimal
	if !quotaInfo.hasAudioRatioDecimal {
		audioRatio = decimal.NewFromInt(1)
	}
	audioCompletionRatio := quotaInfo.AudioCompletionRatioDecimal
	if !quotaInfo.hasAudioCompletionRatioDecimal {
		audioCompletionRatio = decimal.NewFromInt(1)
	}
	modelRatio = quotaInfo.ModelRatio
	groupRatio = quotaInfoGroupRatio(quotaInfo).InexactFloat64()
	modelPrice = quotaInfo.ModelPrice
	usePrice = quotaInfo.UsePrice

	toolSummary := textQuotaSummary{
		ModelName:  billingModelName,
		GroupRatio: groupRatio,
	}
	toolSummary.ToolCallSurchargeQuota = calculateTextToolCallSurcharge(ctx, relayInfo, &toolSummary)

	var quota int
	if tieredOk {
		quota = composeTieredTextQuota(relayInfo, toolSummary, tieredQuota, tieredRes)
	} else {
		quotaDecimal := calculateAudioQuotaDecimal(quotaInfo, toolSummary.ToolCallSurchargeQuota)
		var clamp *common.QuotaClamp
		quota, clamp = common.QuotaFromPositiveDecimalChecked(quotaDecimal)
		noteQuotaClamp(relayInfo, clamp)
	}

	var logContent []*common.Message
	if !usePrice {
		logContent = append(logContent, common.NewMessage("Model ratio {{model_ratio}}, completion ratio {{completion_ratio}}, audio ratio {{audio_ratio}}, audio completion ratio {{audio_completion_ratio}}, group ratio {{group_ratio}}", map[string]any{
			"model_ratio":            fmt.Sprintf("%.2f", modelRatio),
			"completion_ratio":       fmt.Sprintf("%.2f", completionRatio.InexactFloat64()),
			"audio_ratio":            fmt.Sprintf("%.2f", audioRatio.InexactFloat64()),
			"audio_completion_ratio": fmt.Sprintf("%.2f", audioCompletionRatio.InexactFloat64()),
			"group_ratio":            fmt.Sprintf("%.2f", groupRatio),
		}))
	} else {
		logContent = append(logContent, common.NewMessage("Model price {{model_price}}, group ratio {{group_ratio}}", map[string]any{
			"model_price": fmt.Sprintf("%.2f", modelPrice),
			"group_ratio": fmt.Sprintf("%.2f", groupRatio),
		}))
	}
	for _, item := range toolSummary.ToolSurchargeItems {
		q := decimalFromFloatOrZero(item.Price).
			Mul(decimal.NewFromInt(int64(item.Count))).
			Div(decimal.NewFromInt(1000)).
			Mul(textBilledGroupRatio(relayInfo, groupRatio)).
			Mul(common.QuotaPerUnitDecimal())
		logContent = append(logContent, common.NewMessage("{{name}} called {{count}} times, cost {{quota}}", map[string]any{
			"name":  item.Name,
			"count": item.Count,
			"quota": logger.FormatQuota(common.QuotaFromDecimal(q)),
		}))
	}

	// record all the consume log even if quota is 0
	billedModelPrice := quotaInfo.ModelPriceDecimal
	if !quotaInfo.hasModelPriceDecimal {
		billedModelPrice = decimalFromFloatOrZero(quotaInfo.ModelPrice)
	}
	usePriceBilling := quotaInfo.UsePrice && billedModelPrice.IsPositive()
	hasToolSurcharge := !toolSummary.ToolCallSurchargeQuota.IsZero()
	billable := totalTokens != 0 || fixedPriceBilling || usePriceBilling || hasToolSurcharge || (tieredOk && quota > 0)
	if !billable {
		// in this case, must be some error happened
		// we cannot just return, because we may have to return the pre-consumed quota
		quota = 0
		logContent = append(logContent, common.NewMessage("Possibly an upstream timeout"))
		logger.LogError(ctx, common.LogText("total tokens is 0, cannot consume quota, userId %d, channelId %d, tokenId %d, model %s， pre-consumed quota %d",
			relayInfo.UserId, relayInfo.ChannelId, relayInfo.TokenId, billingModelName, relayInfo.FinalPreConsumedQuota))
	}

	if err := SettleBilling(ctx, relayInfo, quota); err != nil {
		logger.LogError(ctx, common.LogText("error settling billing: %s", err.Error()))
		if unsettledBilling(relayInfo) {
			return err
		}
	}
	if billable {
		model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, quota)
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, quota)
	}

	logModel := billingModelName
	logContent = append(logContent, extraContent...)
	logUsage := *billingUsage
	logUsage.PromptTokensDetails.TextTokens = textInputTokens
	logUsage.PromptTokensDetails.AudioTokens = audioInputTokens
	logUsage.CompletionTokenDetails.TextTokens = textOutTokens
	logUsage.CompletionTokenDetails.AudioTokens = audioOutTokens
	other := GenerateAudioOtherInfo(ctx, relayInfo, &logUsage, modelRatio, groupRatio,
		completionRatio.InexactFloat64(), audioRatio.InexactFloat64(), audioCompletionRatio.InexactFloat64(), modelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	appendUsageBillingPathForLog(other, common.GetContextKeyBool(ctx, constant.ContextKeyLocalCountTokens), originUsage)
	appendToolSurchargeLogInfo(other, toolSummary.ToolSurchargeItems)
	if tieredOk {
		InjectTieredBillingInfo(other, relayInfo, tieredResult)
	}
	attachQuotaSaturation(ctx, relayInfo, other)
	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		ChannelId:        relayInfo.ChannelId,
		PromptTokens:     promptTokens,
		CompletionTokens: completionTokens,
		ModelName:        logModel,
		TokenName:        tokenName,
		Quota:            quota,
		Content:          logContent,
		TokenId:          relayInfo.TokenId,
		UseTimeSeconds:   int(useTimeSeconds),
		IsStream:         relayInfo.IsStream,
		Group:            relayInfo.UsingGroup,
		Other:            other,
	})
	relayInfo.PerformanceOutputTokens = int64(completionTokens)
	return nil
}

type postConsumeQuotaResult struct {
	FundingApplied bool
	TokenApplied   bool
	TokenCharged   int
	// Shortfall 二开（余额下限）：扣费最多扣到 0，没扣到的部分由平台承担。
	Shortfall int
}

func postConsumeViolationFeeQuota(relayInfo *relaycommon.RelayInfo, quota int, preConsumedQuota int, sendEmail bool, contexts ...*gin.Context) error {
	_, err := postConsumeDirectWithPrefix("violation", relayInfo, quota, preConsumedQuota, sendEmail, contexts...)
	return err
}

func postConsumeQuotaWithResult(relayInfo *relaycommon.RelayInfo, quota int, preConsumedQuota int, sendEmail bool, contexts ...*gin.Context) (result postConsumeQuotaResult, err error) {
	return postConsumeDirectWithPrefix("direct", relayInfo, quota, preConsumedQuota, sendEmail, contexts...)
}

func postConsumeDirectWithPrefix(prefix string, relayInfo *relaycommon.RelayInfo, quota int, preConsumedQuota int, sendEmail bool, contexts ...*gin.Context) (result postConsumeQuotaResult, err error) {
	if relayInfo == nil {
		return result, model.ErrBillingOperationConflict
	}
	if relayInfo.RequestId == "" {
		relayInfo.RequestId = common.NewRequestId()
	}
	if prefix == "" {
		prefix = "direct"
	}
	key := fmt.Sprintf("%s:%s:%d", prefix, relayInfo.RequestId, relayInfo.BillingDirectSequence)
	spec := model.BillingOperation{OperationKey: key, UserId: relayInfo.UserId, TokenId: relayInfo.TokenId, TokenUnlimited: relayInfo.TokenUnlimited,
		EarningRootKey: "request:" + relayInfo.RequestId}
	if relayInfo.IsPlayground {
		spec.TokenId = 0
	}
	if len(contexts) > 0 && contexts[0] != nil {
		c := contexts[0]
		if k, d, ok := AdtySiteMarkupFromContext(c); ok {
			spec.SiteId, spec.SiteMarkup, spec.SiteCostFactor = c.GetInt(AdtySiteIdContextKey), k, d
		}
		applySnapshotToBillingOperation(&spec, AdtyFrozenPriceSnapshot(c))
		c.Set(adtyDurableBillingContextKey, true)
		c.Set(adtyBillingOperationContextKey, key)
	}
	if err = model.QueueDirectBillingDelta(spec, quota); err != nil {
		return result, err
	}
	// R4-020: Advance sequence immediately once the operation row commits so a
	// transient ApplyBillingSettlement error never collides with subsequent chunks.
	relayInfo.BillingDirectSequence++
	op, _, applyErr := model.ApplyBillingSettlement(key)
	if applyErr != nil {
		return result, applyErr
	}
	if len(contexts) > 0 && contexts[0] != nil {
		contexts[0].Set(usageBillingContextKey, op)
	}
	if op.PayerKind != "" {
		relayInfo.BillingPayerKind = op.PayerKind
	}
	result.FundingApplied, result.TokenApplied, result.Shortfall = true, spec.TokenId > 0, op.Shortfall
	result.TokenCharged = op.TokenAppliedQuota
	relayInfo.BillingShortfall += op.Shortfall
	projectBillingEarnings(key)

	if sendEmail && op.PayerKind != model.BillingPayerTeam && relayInfo.BillingPayerKind != model.BillingPayerTeam {
		if (quota + preConsumedQuota) != 0 {
			checkAndSendQuotaNotify(relayInfo, quota, preConsumedQuota)
		}
	}

	return result, nil
}

func checkAndSendQuotaNotify(relayInfo *relaycommon.RelayInfo, quota int, preConsumedQuota int) {
	if relayInfo == nil || relayInfo.BillingPayerKind == model.BillingPayerTeam {
		return
	}
	userID := relayInfo.UserId
	userEmail := relayInfo.UserEmail
	userQuota := relayInfo.UserQuota
	userSetting := relayInfo.UserSetting
	if userSetting.QuotaWarningEnabled != nil {
		enabled := *userSetting.QuotaWarningEnabled
		userSetting.QuotaWarningEnabled = &enabled
	}
	common.Go(func() {
		// userQuota is the balance before this request; quota plus
		// preConsumedQuota is what the request finally cost.
		balanceAfter := userQuota - (quota + preConsumedQuota)
		if !quotaReminderDue(userSetting, int64(userQuota), int64(balanceAfter)) {
			return
		}
		lang := notifyDeliveryLanguage(userSetting)
		prompt := i18n.Translate(lang, i18n.MsgNotifyQuotaLowTitle)
		// 二开：充值链接指向用户所属站点（任务 11.3）
		site := AdtySiteForUser(userID)
		content, values := quotaNotifyContent(lang, userSetting.NotifyType, prompt, logger.FormatQuota(balanceAfter), AdtySitePublicBaseURL(site))
		// R3-058 / R7-P2-03: Apply Root-customized quota_exceed template with subsite brand override.
		threshold := common.GetQuotaRemindThreshold()
		if userSetting.QuotaWarningThreshold != 0 {
			if parsedThreshold, clamp := common.WalletQuotaRoundChecked(userSetting.QuotaWarningThreshold); clamp == nil && parsedThreshold > 0 {
				threshold = parsedThreshold
			}
		}
		customTitle, customContent := ResolveAdtyNoticeTemplateForSiteNotify(
			site, appdto.NotifyTypeQuotaExceed, lang, prompt, "", []any{logger.FormatQuota(balanceAfter), logger.FormatQuota(threshold)},
		)
		if customContent != "" {
			// R4-048: Keep values intact so sendEmailNotify preserves the top-up CTA
			// button (values[2]) and SendWebhookNotify preserves structured data.Values.
			prompt, content = customTitle, customContent
		}
		err := NotifyUser(userID, userEmail, userSetting, appdto.NewNotify(appdto.NotifyTypeQuotaExceed, prompt, content, values))
		if err != nil {
			common.SysError(common.LogText("failed to send quota notify to user %d: %s", userID, err.Error()))
		}
	})
}

// quotaReminderDue reports whether a charge that moved a balance (wallet or
// subscription) from before to after earns a low-balance reminder. The site
// and the user must both have reminders on, and the charge must cross the
// user's threshold, or the site default when the user set none. A balance
// already below the threshold earns nothing more until a top-up lifts it back
// above, so a user gets one reminder per drop.
func quotaReminderDue(userSetting appdto.UserSetting, before int64, after int64) bool {
	if !common.GetQuotaRemindEnabled() {
		return false
	}
	if userSetting.QuotaWarningEnabled != nil && !*userSetting.QuotaWarningEnabled {
		return false
	}
	threshold := float64(common.GetQuotaRemindThreshold())
	if userSetting.QuotaWarningThreshold != 0 {
		threshold = userSetting.QuotaWarningThreshold
	}
	return float64(before) >= threshold && float64(after) < threshold
}

// quotaNotifyContent renders a low-quota notice in the user's saved language
// with the top-up link for email delivery.
func quotaNotifyContent(lang string, notifyType string, prompt string, remaining string, baseURL string) (string, []any) {
	topUpLink := strings.TrimRight(baseURL, "/") + "/wallet"
	switch notifyType {
	case "", appdto.NotifyTypeEmail:
		return i18n.Translate(lang, i18n.MsgNotifyQuotaLowPlain, map[string]any{"Prompt": prompt, "Quota": remaining}), []any{prompt, remaining, topUpLink}
	default:
		return i18n.Translate(lang, i18n.MsgNotifyQuotaLowEmail, map[string]any{"Prompt": prompt, "Quota": remaining, "Link": topUpLink}), []any{prompt, remaining, topUpLink, topUpLink}
	}
}
