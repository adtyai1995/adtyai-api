package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	BillingSourceWallet = "wallet"
)

// safeDecimalFromFiniteFloat converts a finite float64 to decimal.Decimal
// without panicking on NaN or ±Inf. Non-finite inputs are logged and rejected.
func safeDecimalFromFiniteFloat(v float64) (decimal.Decimal, bool) {
	d, err := common.SafeDecimalFromFloat(v)
	if err != nil {
		common.SysError(common.LogText("rejected non-finite float in billing calculation: %v", v))
		return decimal.Zero, false
	}
	return d, true
}

// decimalFromFloatOrZero converts a finite float64 to decimal.Decimal and falls
// back to zero (with an error log) when given NaN or ±Inf.
func decimalFromFloatOrZero(v float64) decimal.Decimal {
	d, _ := safeDecimalFromFiniteFloat(v)
	return d
}

// resolveBillingSiteID resolves the effective billing site ID by preferring any
// explicit positive fallback IDs in order, then falling back to the request
// context's owner self-use site, frozen price snapshot, and site ID key.
func resolveBillingSiteID(c *gin.Context, fallbackSiteIDs ...int) int {
	for _, id := range fallbackSiteIDs {
		if id > 0 {
			return id
		}
	}
	if c == nil {
		return 0
	}
	if value, ok := c.Get(AdtyOwnerSelfUseContextKey); ok {
		if site, valid := value.(*model.AdtySite); valid && site != nil && site.Id > 0 {
			return site.Id
		}
	}
	if snap := AdtyFrozenPriceSnapshot(c); snap != nil && snap.SiteId > 0 {
		return snap.SiteId
	}
	if ctxSite := c.GetInt(AdtySiteIdContextKey); ctxSite > 0 {
		return ctxSite
	}
	return 0
}

func rejectRestrictedBillingFundWrite(c *gin.Context, siteID int, orderRef string, accountIDs ...int) error {
	if model.DB == nil {
		return nil
	}
	resolvedSiteID := resolveBillingSiteID(c, siteID)
	seen := make([]int, 0, len(accountIDs))
	for _, accountID := range accountIDs {
		if accountID <= 0 || slices.Contains(seen, accountID) {
			continue
		}
		seen = append(seen, accountID)
		if err := model.RejectRestrictedAdtyFundWrite(model.DB, model.AdtyFundWrite{
			SiteID:    resolvedSiteID,
			AccountID: accountID,
			OrderRef:  orderRef,
		}); err != nil {
			return err
		}
	}
	return nil
}

type freeHeartbeatEntry struct {
	stopFn func() bool
}

var (
	freeReservationHeartbeatsMu sync.Mutex
	freeReservationHeartbeats   = map[string]*freeHeartbeatEntry{}
)

func stopFreeReservationHeartbeat(opKey string) {
	takeOverFreeReservationHeartbeat(opKey, nil)
}

// takeOverFreeReservationHeartbeat atomically detaches any free-stage heartbeat
// entry and executes onTakeOver under the same mutex so a racing AfterFunc
// callback from the free stage can never delete a newly transferred session key (R5-04).
func takeOverFreeReservationHeartbeat(opKey string, onTakeOver func()) {
	if opKey == "" {
		if onTakeOver != nil {
			onTakeOver()
		}
		return
	}
	freeReservationHeartbeatsMu.Lock()
	if prev := freeReservationHeartbeats[opKey]; prev != nil {
		delete(freeReservationHeartbeats, opKey)
		if prev.stopFn != nil {
			prev.stopFn()
		}
	}
	if onTakeOver != nil {
		onTakeOver()
	}
	freeReservationHeartbeatsMu.Unlock()
}

func registerFreeReservationHeartbeat(c *gin.Context, opKey string) {
	if opKey == "" {
		return
	}
	freeReservationHeartbeatsMu.Lock()
	if prev := freeReservationHeartbeats[opKey]; prev != nil {
		delete(freeReservationHeartbeats, opKey)
		if prev.stopFn != nil {
			prev.stopFn()
		}
	}
	entry := &freeHeartbeatEntry{}
	freeReservationHeartbeats[opKey] = entry
	activeBillingReservations.Store(opKey, struct{}{})
	if c != nil && c.Request != nil {
		entry.stopFn = context.AfterFunc(c.Request.Context(), func() {
			freeReservationHeartbeatsMu.Lock()
			if freeReservationHeartbeats[opKey] == entry {
				delete(freeReservationHeartbeats, opKey)
				activeBillingReservations.Delete(opKey)
			}
			freeReservationHeartbeatsMu.Unlock()
		})
	}
	freeReservationHeartbeatsMu.Unlock()
}

// FreezeRequestBillingPayer persists the acceptance identity even when the
// model is free and attaches a zero-reserve durable BillingSession so later
// surcharges settle on the root operation and failures close it cleanly (R10-01).
// Zero reservation leaves genuinely free requests available at zero balance.
func FreezeRequestBillingPayer(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	if AdtyTeamPriceBlocked(c) {
		return types.NewErrorWithStatusCode(ErrAdtyTeamInvalid, types.ErrorCodeModelPriceError, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if info == nil {
		return types.NewError(model.ErrBillingOperationConflict, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	if info.RequestId == "" {
		info.RequestId = common.NewRequestId()
	}
	AdtyFreezeRequestPriceSnapshot(c, info)
	if info.Billing != nil {
		return SyncBillingGroupSnapshotWithContext(c, info)
	}
	session, apiErr := NewFreeBillingSession(c, info)
	if apiErr != nil {
		return apiErr
	}
	info.Billing = session
	if snapErr := SyncBillingGroupSnapshotWithContext(c, info); snapErr != nil {
		return snapErr
	}
	return nil
}

func buildRequestBillingSpec(c *gin.Context, info *relaycommon.RelayInfo) model.BillingOperation {
	spec := model.BillingOperation{
		OperationKey:   "request:" + info.RequestId,
		UserId:         info.UserId,
		TokenId:        info.TokenId,
		TokenUnlimited: info.TokenUnlimited,
		LeaseOwner:     billingProcessLeaseOwner,
	}
	if info.IsPlayground {
		spec.TokenId = 0
	}
	if c != nil {
		if snap := AdtyFrozenPriceSnapshot(c); snap != nil {
			applySnapshotToBillingOperation(&spec, snap)
		} else if k, d, ok := AdtySiteMarkupFromContext(c); ok {
			spec.SiteId, spec.SiteMarkup, spec.SiteCostFactor = c.GetInt(AdtySiteIdContextKey), k, d
		}
	}
	return spec
}

// PreConsumeBilling 创建 BillingSession 并执行预扣费。
// 会话存储在 relayInfo.Billing 上，供后续 Settle / Refund 使用。
// 会话已存在时（任务重试换到另一个渠道）把预扣补到 preConsumedQuota，
// 和首次预扣一样必须由余额覆盖。
func PreConsumeBilling(c *gin.Context, preConsumedQuota int, relayInfo *relaycommon.RelayInfo) *types.NewAPIError {
	if AdtyTeamPriceBlocked(c) {
		return types.NewErrorWithStatusCode(ErrAdtyTeamInvalid, types.ErrorCodeModelPriceError, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if c != nil && relayInfo != nil {
		AdtyFreezeRequestPriceSnapshot(c, relayInfo)
	}
	if relayInfo != nil && relayInfo.UserId > 0 {
		if err := rejectRestrictedBillingFundWrite(c, 0, "", relayInfo.UserId); err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
	}
	if relayInfo != nil && relayInfo.QuotaClamp != nil {
		return types.NewErrorWithStatusCode(
			relayInfo.QuotaClamp,
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if preConsumedQuota < 0 {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("pre-consume quota cannot be negative: %d", preConsumedQuota),
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if relayInfo != nil && relayInfo.Billing != nil {
		if err := relayInfo.Billing.ReserveBeforeSubmit(preConsumedQuota); err != nil {
			var apiErr *types.NewAPIError
			if errors.As(err, &apiErr) {
				return apiErr
			}
			return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
		return nil
	}
	session, apiErr := NewBillingSession(c, relayInfo, preConsumedQuota)
	if apiErr != nil {
		return apiErr
	}
	relayInfo.Billing = session
	if snapErr := SyncBillingGroupSnapshotWithContext(c, relayInfo); snapErr != nil {
		return snapErr
	}
	return nil
}

// ---------------------------------------------------------------------------
// SettleBilling — 后结算辅助函数
// ---------------------------------------------------------------------------

// unsettledBilling 表示结算失败时钱包差额还没提交，预扣仍然要退。
// 令牌调整失败发生在钱包已经提交之后，这时不能再把整笔预扣退掉。
func unsettledBilling(relayInfo *relaycommon.RelayInfo) bool {
	if relayInfo == nil || relayInfo.Billing == nil {
		return true
	}
	if session, ok := relayInfo.Billing.(*BillingSession); ok && session.operationKey != "" {
		session.mu.Lock()
		defer session.mu.Unlock()
		// A pending durable decision must be reported as a settlement failure,
		// while NeedsRefund separately prevents a competing refund decision.
		return !session.settled
	}
	return relayInfo.Billing.NeedsRefund()
}

// SettleBilling 执行计费结算。如果 RelayInfo 上有 BillingSession 则通过 session 结算，
// 否则回退到旧的 PostConsumeQuota 路径（兼容按次计费等场景）。
func SettleBilling(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, actualQuota int) error {
	if actualQuota < 0 {
		return fmt.Errorf("actual quota cannot be negative: %d", actualQuota)
	}
	session, durable := relayInfo.Billing.(*BillingSession)
	durable = durable && session.operationKey != ""
	if !durable && relayInfo.RealtimeAlreadyCharged > 0 {
		// 流式阶段已经从钱包扣过的额度要减掉。最终用量更小（含超时后的 0）时差额为负，结算退回多扣的部分。
		actualQuota -= relayInfo.RealtimeAlreadyCharged
		relayInfo.RealtimeAlreadyCharged = 0
		if actualQuota < 0 {
			if _, err := postConsumeQuotaWithResult(relayInfo, actualQuota, 0, false, ctx); err != nil {
				return err
			}
			actualQuota = 0
		}
	}
	if relayInfo.Billing != nil {
		preConsumed := relayInfo.Billing.GetPreConsumedQuota()
		if durable {
			preConsumed += relayInfo.RealtimeAlreadyCharged
		}
		delta := actualQuota - preConsumed

		if delta > 0 {
			logger.LogInfo(ctx, common.LogText("charging the difference after pre-consume: %s (actual %s, pre-consumed %s)",
				logger.FormatQuota(delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else if delta < 0 {
			logger.LogInfo(ctx, common.LogText("refunding the difference after pre-consume: %s (actual %s, pre-consumed %s)",
				logger.FormatQuota(-delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else {
			logger.LogInfo(ctx, common.LogText("pre-consumed quota matches the actual quota, no adjustment: %s (per-request billing)",
				logger.FormatQuota(actualQuota),
			))
		}

		shortfallBefore := relayInfo.BillingShortfall
		err := relayInfo.Billing.Settle(actualQuota)
		holdErr := adtyNoteBillingShortfall(ctx, relayInfo, shortfallBefore)
		if err != nil {
			return err
		}
		if holdErr != nil {
			return holdErr
		}

		// 发送额度通知（团队 Key 扣减团队共享余额，不触发成员个人低余额告警）
		if actualQuota != 0 && relayInfo.BillingPayerKind != model.BillingPayerTeam {
			checkAndSendQuotaNotify(relayInfo, actualQuota-preConsumed, preConsumed)
		}
		return nil
	}

	// 回退：无 BillingSession 时使用旧路径
	quotaDelta := actualQuota - relayInfo.FinalPreConsumedQuota
	if quotaDelta != 0 {
		shortfallBefore := relayInfo.BillingShortfall
		_, err := postConsumeQuotaWithResult(relayInfo, quotaDelta, relayInfo.FinalPreConsumedQuota, true, ctx)
		holdErr := adtyNoteBillingShortfall(ctx, relayInfo, shortfallBefore)
		if err != nil {
			return err
		}
		return holdErr
	}
	return nil
}
