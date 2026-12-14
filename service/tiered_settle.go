package service

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// TieredResultWrapper wraps billingexpr.TieredResult for use at the service layer.
type TieredResultWrapper = billingexpr.TieredResult

// BuildTieredTokenParams constructs billingexpr.TokenParams from a dto.Usage,
// normalizing P and C so they mean "tokens not separately priced by the
// expression". Sub-categories (cache, image, audio) are only subtracted
// when the expression references them via their own variable.
//
// GPT-format APIs report prompt_tokens / completion_tokens as totals that
// include all sub-categories (cache, image, audio). Claude-format APIs
// report them as text-only. This function normalizes to text-only when
// sub-categories are separately priced.
//
// A long-lived cache write (Claude 1h, OpenAI 12h) without its own price
// costs a fixed multiple of the short write price: it is billed in cc, or in
// p when cc has no price either.
func BuildTieredTokenParams(usage *dto.Usage, isClaudeUsageSemantic bool, usedVars map[string]bool) billingexpr.TokenParams {
	if usage == nil {
		return billingexpr.TokenParams{}
	}
	promptTokens := max(usage.PromptTokens, 0)
	completionTokens := max(usage.CompletionTokens, 0)
	if promptTokens == 0 && completionTokens == 0 && usage.TotalTokens > 0 {
		promptTokens = usage.TotalTokens
	}
	cachedTokens := max(usage.PromptTokensDetails.CachedTokens, 0)
	cacheCreationTotal := max(usage.PromptTokensDetails.CacheCreationTokensTotal(), 0)
	imageTokens := max(usage.PromptTokensDetails.ImageTokens, 0)

	p := float64(promptTokens)
	c := float64(completionTokens)
	cr := float64(cachedTokens)
	cc := float64(cacheCreationTotal)
	cc1h := float64(0)
	cc12h := float64(0)

	if isClaudeUsageSemantic || usage.ClaudeCacheCreation1hTokens > 0 || usage.ClaudeCacheCreation5mTokens > 0 {
		// Upstreams may report the cache-write total without a full 5m/1h
		// split; the unlabelled remainder is billed as 5m writes.
		split5m, split1h := relayconvert.NormalizeCacheCreationSplit(
			cacheCreationTotal,
			max(usage.ClaudeCacheCreation5mTokens, 0),
			max(usage.ClaudeCacheCreation1hTokens, 0),
		)
		cc = float64(max(split5m, 0))
		cc1h = float64(max(split1h, 0))
	}

	img := float64(imageTokens)
	imgCR := float64(0)
	if usedVars["img_cr"] && !isClaudeUsageSemantic {
		details := usage.PromptTokensDetails.CachedTokensDetails
		if details != nil && details.ImageTokens != nil {
			cachedImage := *details.ImageTokens
			cached := cachedTokens
			image := imageTokens
			valid := cachedImage >= 0 && cached >= cachedImage && image >= cachedImage &&
				cached <= promptTokens && image <= promptTokens-(cached-cachedImage)
			if valid {
				remaining := cached - cachedImage
				for _, count := range []*int{details.TextTokens, details.AudioTokens} {
					if count == nil {
						continue
					}
					if *count < 0 || *count > remaining {
						valid = false
						break
					}
					remaining -= *count
				}
			}
			if valid {
				imgCR = float64(cachedImage)
				cr = max(cr-imgCR, 0)
				img = max(img-imgCR, 0)
			} else {
				common.SysError(common.LogText("invalid image cache token breakdown; using aggregate cache billing"))
			}
		}
	}
	ai := float64(max(usage.PromptTokensDetails.AudioTokens, 0))
	// Realtime includes cached audio in both audio_tokens and cached_tokens.
	// When both are priced, keep the intersection at the cache rate only.
	if details := usage.PromptTokensDetails.CachedTokensDetails; !isClaudeUsageSemantic && usedVars["ai"] && usedVars["cr"] && details != nil && details.AudioTokens != nil {
		cachedAudio := *details.AudioTokens
		audio := usage.PromptTokensDetails.AudioTokens
		valid := cachedAudio >= 0 && cachedAudio <= audio && cachedTokens <= promptTokens &&
			cachedAudio <= cachedTokens && audio-cachedAudio <= promptTokens-cachedTokens
		remaining := cachedTokens - cachedAudio
		for _, count := range []*int{details.TextTokens, details.ImageTokens} {
			if count != nil {
				if *count < 0 || *count > remaining {
					valid = false
					break
				}
				remaining -= *count
			}
		}
		if valid {
			ai -= float64(cachedAudio)
		} else {
			common.SysError(common.LogText("invalid audio cache token breakdown; using aggregate cache billing"))
		}
	}
	imgO := float64(max(usage.CompletionTokenDetails.ImageTokens, 0))
	ao := float64(max(usage.CompletionTokenDetails.AudioTokens, 0))

	// len = total input context length for tier condition evaluation.
	// Non-Claude: prompt_tokens already includes everything.
	// Claude: input_tokens is text-only, so add cache read + cache creation.
	inputLen := max(p, 0)
	if isClaudeUsageSemantic {
		inputLen = p + cr + cc + cc1h
	}

	if isClaudeUsageSemantic {
		// Anthropic input excludes cache reads and writes. When they have no
		// separate price, merge those tokens into the input category instead.
		if !usedVars["cr"] {
			p += cr
		}
		if !usedVars["cc1h"] {
			cc += cc1h * hosttypes.ClaudeCacheCreation1hMultiplier
			cc1h = 0
		}
		if !usedVars["cc"] {
			p += cc
			cc = 0
		}
	} else {
		if usedVars["cr"] {
			p -= cr
		}
		// prompt_tokens counts every cache write once. A 12h write without
		// its own price joins cc at twice its count; ccTokens keeps the real
		// count that cc takes out of p, and an unpriced cc leaves p the extra.
		cc12h = float64(max(usage.PromptTokensDetails.CacheWrite12hTokens(), 0))
		cc = max(cc-cc12h, 0)
		ccTokens := cc
		if usedVars["cc12h"] {
			p -= cc12h
		} else {
			ccTokens += cc12h
			cc += cc12h * hosttypes.OpenAICacheCreation12hMultiplier
			cc12h = 0
		}
		if usedVars["cc1h"] {
			p -= cc1h
		} else if cc1h > 0 {
			ccTokens += cc1h
			cc += cc1h * hosttypes.ClaudeCacheCreation1hMultiplier
			cc1h = 0
		}
		if usedVars["cc"] {
			p -= ccTokens
		} else {
			p += cc - ccTokens
			cc = 0
		}
		if usedVars["img"] {
			p -= img
		}
		if usedVars["img_cr"] {
			p -= imgCR
		}
		if usedVars["ai"] {
			p -= ai
		}
		if usedVars["img_o"] {
			c -= imgO
		}
		if usedVars["ao"] {
			c -= ao
		}
	}

	// OpenAI cache-write usage reports unadjusted prefix counts, so cr + cc can
	// exceed the prompt and drive the remainder negative. Clamp at zero.
	if p < 0 {
		p = 0
	}
	if c < 0 {
		c = 0
	}

	return billingexpr.TokenParams{
		P:     p,
		C:     c,
		Len:   inputLen,
		CR:    cr,
		CC:    cc,
		CC1h:  cc1h,
		CC12h: cc12h,
		Img:   img,
		ImgCR: imgCR,
		ImgO:  imgO,
		AI:    ai,
		AO:    ao,
	}
}

func refreshTieredBillingGroup(relayInfo *relaycommon.RelayInfo) (*billingexpr.BillingSnapshot, error) {
	if relayInfo == nil {
		return nil, nil
	}
	snap := relayInfo.TieredBillingSnapshot
	if snap == nil || snap.BillingMode != "tiered_expr" {
		return nil, nil
	}

	groupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	billedGroupRatio := relayInfo.PriceData.GroupRatioInfo.BilledGroupRatio()
	billedGroupRatioStr := billedGroupRatio.String()
	if snap.GroupRatio == groupRatio && snap.GroupRatioDecimal == billedGroupRatioStr {
		return snap, nil
	}

	var beforeGroupDec decimal.Decimal
	parsedBeforeGroup := false
	if snap.EstimatedQuotaBeforeGroupDecimal != "" {
		if parsed, parseErr := decimal.NewFromString(snap.EstimatedQuotaBeforeGroupDecimal); parseErr == nil {
			beforeGroupDec = parsed
			parsedBeforeGroup = true
		}
	}
	if !parsedBeforeGroup {
		var ok bool
		beforeGroupDec, ok = safeDecimalFromFiniteFloat(snap.EstimatedQuotaBeforeGroup)
		if !ok {
			return nil, errors.New("invalid tiered billing estimated quota")
		}
	}
	estimatedQuota, err := common.QuotaFromPositiveDecimalStrict(beforeGroupDec.Mul(billedGroupRatio))
	if err != nil {
		return nil, err
	}
	snap.GroupRatio = groupRatio
	snap.GroupRatioDecimal = billedGroupRatioStr
	snap.EstimatedQuotaAfterGroup = estimatedQuota
	return snap, nil
}

// SyncBillingGroupSnapshotWithContext refreshes the persisted billing_operations
// price_snapshot both when a BillingSession already exists and when only a zero-quota
// free-group reservation ("request:" + RequestId) exists (R4-15).
func SyncBillingGroupSnapshotWithContext(c *gin.Context, relayInfo *relaycommon.RelayInfo) *types.NewAPIError {
	if relayInfo == nil {
		return nil
	}
	if session, ok := relayInfo.Billing.(*BillingSession); ok && session.operationKey != "" {
		spec := session.durableSpec()
		if !session.invitePromiseCovers(spec) {
			return wrapDurableReserveError(model.ErrBillingOperationConflict)
		}
		if err := model.UpdateBillingOperationGroupSnapshot(spec); err != nil {
			return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
		return nil
	}
	if relayInfo.RequestId != "" && c != nil {
		spec := buildRequestBillingSpec(c, relayInfo)
		if err := model.UpdateBillingOperationGroupSnapshot(spec); err != nil {
			return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
	}
	return nil
}

// PrepareTieredBillingForSelectedGroup refreshes routing-dependent billing
// state before an upstream attempt. An existing session reserves any higher
// estimate before sending. If the initial group was free and skipped
// pre-consume, switching to a paid group creates the session at that point.
func PrepareTieredBillingForSelectedGroup(c *gin.Context, relayInfo *relaycommon.RelayInfo) *types.NewAPIError {
	if AdtyTeamPriceBlocked(c) {
		return types.NewErrorWithStatusCode(ErrAdtyTeamInvalid, types.ErrorCodeModelPriceError, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	snap, err := refreshTieredBillingGroup(relayInfo)
	if err != nil {
		return types.NewErrorWithStatusCode(
			err,
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if snap == nil {
		if err := SyncBillingGroupSnapshotWithContext(c, relayInfo); err != nil {
			return err
		}
		// Non-tiered models: if auto_group switched to a higher-cost or paid
		// group on retry, ensure pre-consume covers the new group's estimate.
		if relayInfo == nil || relayInfo.PriceData.FreeModel || !relayInfo.PriceData.GroupRatioInfo.BilledGroupRatio().IsPositive() {
			return nil
		}
		targetQuota := relayInfo.PriceData.QuotaToPreConsume
		if targetQuota <= 0 && relayInfo.PriceData.Quota > 0 {
			targetQuota = relayInfo.PriceData.Quota
		}
		if relayInfo.Billing == nil {
			return PreConsumeBilling(c, targetQuota, relayInfo)
		}
		if targetQuota > relayInfo.Billing.GetPreConsumedQuota() || relayInfo.Billing.GetPreConsumedQuota() == 0 {
			if err := relayInfo.Billing.Reserve(targetQuota); err != nil {
				var apiErr *types.NewAPIError
				if errors.As(err, &apiErr) {
					return apiErr
				}
				return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			}
			relayInfo.FinalPreConsumedQuota = relayInfo.Billing.GetPreConsumedQuota()
		}
		return nil
	}
	if snap.GroupRatio == 0 {
		// Paid-to-free keeps FreeModel as-is: FreeModel means "pre-consume was
		// skipped", which is not true once a session exists, and settlement
		// already yields 0 for a zero group ratio.
		relayInfo.PriceData.QuotaToPreConsume = snap.EstimatedQuotaAfterGroup
		AdtyRefreshFrozenPriceSnapshotForGroup(c, relayInfo)
		if err := SyncBillingGroupSnapshotWithContext(c, relayInfo); err != nil {
			return err
		}
		return nil
	}

	// The selected group is paid; clear a FreeModel flag frozen when the
	// initial group was free (unless the model itself is explicitly fixed(0))
	// and update QuotaToPreConsume before refreshing the frozen snapshot and DB
	// row so memory, Gin context, and billing_operations stay consistent.
	isZeroFixed := snap.EstimatedBillingUnit == billingexpr.BillingUnitRequest &&
		snap.EstimatedFixedPrice != nil && *snap.EstimatedFixedPrice == 0
	if !isZeroFixed {
		relayInfo.PriceData.FreeModel = false
	}
	relayInfo.PriceData.QuotaToPreConsume = snap.EstimatedQuotaAfterGroup
	AdtyRefreshFrozenPriceSnapshotForGroup(c, relayInfo)
	if err := SyncBillingGroupSnapshotWithContext(c, relayInfo); err != nil {
		return err
	}

	if relayInfo.Billing == nil {
		return PreConsumeBilling(c, snap.EstimatedQuotaAfterGroup, relayInfo)
	}
	if err := relayInfo.Billing.Reserve(snap.EstimatedQuotaAfterGroup); err != nil {
		// 二开（余额下限）：补预扣余额不够时原样返回额度不足（403），不包成数据错误。
		var apiErr *types.NewAPIError
		if errors.As(err, &apiErr) {
			return apiErr
		}
		return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	relayInfo.FinalPreConsumedQuota = relayInfo.Billing.GetPreConsumedQuota()
	return nil
}

// TryTieredSettle checks if the request uses tiered_expr billing and, if so,
// computes the actual quota using the captured BillingSnapshot. Returns:
//   - ok=true, quota, result  when tiered billing applies
//   - ok=false, 0, nil        when it doesn't (caller should fall through to existing logic)
func TryTieredSettle(relayInfo *relaycommon.RelayInfo, params billingexpr.TokenParams) (ok bool, quota int, result *billingexpr.TieredResult) {
	snap := relayInfo.TieredBillingSnapshot
	if snap == nil || snap.BillingMode != "tiered_expr" {
		return false, 0, nil
	}

	requestInput := billingexpr.RequestInput{}
	if relayInfo.BillingRequestInput != nil {
		requestInput = *relayInfo.BillingRequestInput
	}
	if relayInfo.BillingImageCount != nil {
		requestInput.ImageCount = relayInfo.BillingImageCount
	} else if snap.EstimatedImageCount != nil {
		requestInput.ImageCount = snap.EstimatedImageCount
	}
	if requestInput.AcceptedAt.IsZero() && requestInput.AcceptedUnix == 0 {
		if snap.AcceptedAt > 0 {
			requestInput.AcceptedUnix = snap.AcceptedAt
		} else if !relayInfo.StartTime.IsZero() {
			requestInput.AcceptedAt = relayInfo.StartTime.UTC()
			requestInput.AcceptedUnix = relayInfo.StartTime.UTC().Unix()
		}
	}
	if requestInput.BusinessTimezone == "" && snap.BusinessTimezone != "" {
		requestInput.BusinessTimezone = snap.BusinessTimezone
	}

	tr, err := billingexpr.ComputeTieredQuotaWithRequest(snap, params, requestInput)
	if err != nil {
		quota = relayInfo.FinalPreConsumedQuota
		if quota <= 0 {
			quota = snap.EstimatedQuotaAfterGroup
		}
		common.SysError(common.LogText("tiered billing evaluation failed: request_id=%q model=%q expr_hash=%q; retaining quota=%d", relayInfo.RequestId, snap.ModelName, snap.ExprHash, quota))
		return true, quota, nil
	}

	// Surface any single-request saturation from settlement onto RelayInfo so the
	// consume log records it under admin_info, regardless of which caller
	// (text, audio, WSS) consumes the returned quota. First non-nil wins.
	noteQuotaClamp(relayInfo, tr.Clamp)

	return true, tr.ActualQuotaAfterGroup, &tr
}

// A failed evaluation retains the reservation and its estimated billing unit.
// Successful evaluations always use the actual branch, including zero prices.
func isFixedPriceSettlement(info *relaycommon.RelayInfo, result *billingexpr.TieredResult) bool {
	if result != nil {
		return result.BillingUnit == billingexpr.BillingUnitRequest
	}
	snap := info.TieredBillingSnapshot
	return snap != nil && snap.BillingMode == "tiered_expr" && snap.EstimatedBillingUnit == billingexpr.BillingUnitRequest
}
