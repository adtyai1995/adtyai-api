package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

// ---------------------------------------------------------------------------
// BillingSession — 统一计费会话
// ---------------------------------------------------------------------------

// BillingSession 封装单次请求的预扣费/结算/退款生命周期。
// 实现 relaycommon.BillingSettler 接口。
type BillingSession struct {
	relayInfo         *relaycommon.RelayInfo
	preConsumedQuota  int    // 实际预扣额度
	tokenConsumed     int    // 令牌额度实际扣减量
	fundingSettled    bool   // 持久化结算决定已提交，不再接受竞争退款
	settled           bool   // Settle 全部完成（资金 + 令牌）
	refunded          bool   // Refund 已调用
	balanceVerified   bool   // 已通过付费请求正余额准入校验（免费会话初始为 false）
	lang              string // 请求声明的语言，为空表示未声明
	mu                sync.Mutex
	operationKey      string
	requestContext    *gin.Context
	realtimeShortfall int
	inviteCeiling     int64
	inviteSiteID      int
	heartbeatStop     func() bool
	heartbeatTimer    *time.Timer
	heartbeatDetached bool
}

func (s *BillingSession) stopReservationHeartbeatLocked() {
	s.heartbeatDetached = false
	if s.heartbeatStop != nil {
		s.heartbeatStop()
		s.heartbeatStop = nil
	}
	if s.heartbeatTimer != nil {
		s.heartbeatTimer.Stop()
		s.heartbeatTimer = nil
	}
	if s.operationKey != "" {
		activeBillingReservations.Delete(s.operationKey)
	}
}

// DetachReservationHeartbeat detaches the reservation heartbeat from the client
// request context for detached upstream task submissions (context.WithoutCancel)
// so an early client disconnect cannot cause RecoverBillingOperations to refund
// the reservation while upstream submission is still in flight (R3-12).
func (s *BillingSession) DetachReservationHeartbeat(maxTTL time.Duration) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.operationKey == "" || s.settled || s.refunded || s.fundingSettled {
		return
	}
	s.heartbeatDetached = true
	if s.heartbeatStop != nil {
		s.heartbeatStop()
		s.heartbeatStop = nil
	}
	if s.heartbeatTimer != nil {
		s.heartbeatTimer.Stop()
		s.heartbeatTimer = nil
	}
	activeBillingReservations.Store(s.operationKey, struct{}{})
	if maxTTL <= 0 {
		maxTTL = 4 * time.Minute
	}
	opKey := s.operationKey
	s.heartbeatTimer = time.AfterFunc(maxTTL, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.heartbeatDetached {
			activeBillingReservations.Delete(opKey)
		}
	})
}

// Settle 根据实际消耗额度提交持久化结算决定，再原子调整钱包与令牌。
// 缺少 operationKey 的非法会话一律 fail-closed 返回冲突错误，禁止静默放行。
func (s *BillingSession) Settle(actualQuota int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.operationKey == "" || actualQuota < 0 {
		return model.ErrBillingOperationConflict
	}
	if s.settled {
		return nil
	}
	if err := model.QueueBillingSettlement(s.operationKey, actualQuota, false, s.relayInfo.RealtimeAlreadyCharged, s.relayInfo.RealtimeTokenAlreadyCharged); err != nil {
		return err
	}
	// The durable intent owns this reservation from here, including if an
	// apply fails. A failure handler must not issue a competing full refund.
	s.fundingSettled = true
	s.stopReservationHeartbeatLocked()
	row, _, err := model.ApplyBillingSettlement(s.operationKey)
	if err != nil {
		return err
	}
	s.relayInfo.BillingShortfall = max(0, s.relayInfo.BillingShortfall-s.realtimeShortfall) + row.Shortfall
	s.settled = true
	if s.requestContext != nil {
		s.requestContext.Set(adtyBillingOperationContextKey, s.operationKey)
	}
	projectBillingEarnings(s.operationKey)
	return nil
}

// Refund 持久化退款决定并幂等退还所有预扣费；失败由恢复任务继续处理。
func (s *BillingSession) Refund(c *gin.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.operationKey == "" {
		common.SysError(common.LogText("billing refund rejected: missing operation key"))
		return
	}
	if s.settled || s.refunded || s.fundingSettled {
		return
	}
	if err := model.QueueBillingSettlement(s.operationKey, 0, true); err != nil {
		common.SysError(common.LogText("queue billing refund failed: %s", err.Error()))
		return
	}
	s.refunded = true
	s.stopReservationHeartbeatLocked()
	if _, _, err := model.ApplyBillingSettlement(s.operationKey); err != nil {
		common.SysError(common.LogText("billing refund remains pending: %s", err.Error()))
	}
}

// NeedsRefund 返回是否存在需要退还的预扣状态。
func (s *BillingSession) NeedsRefund() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.needsRefundLocked()
}

func (s *BillingSession) needsRefundLocked() bool {
	if s.settled || s.refunded || s.fundingSettled {
		// fundingSettled 时资金来源已提交结算，不能再退预扣费
		return false
	}
	return s.preConsumedQuota > 0 || s.tokenConsumed > 0 || s.inviteCeiling > 0
}

// GetPreConsumedQuota 返回实际预扣的额度。
func (s *BillingSession) GetPreConsumedQuota() int {
	return s.preConsumedQuota
}

func (s *BillingSession) Reserve(targetQuota int) error {
	return s.reserve(targetQuota)
}

// ReserveBeforeSubmit 在发起上游请求前补扣，钱包余额必须覆盖差额。
func (s *BillingSession) ReserveBeforeSubmit(targetQuota int) error {
	return s.reserve(targetQuota)
}

func wrapDurableReserveError(err error) *types.NewAPIError {
	code, status := types.ErrorCodeUpdateDataError, http.StatusInternalServerError
	if errors.Is(err, model.ErrAdtyFundWriteRestricted) || errors.Is(err, model.ErrBillingTeamUnavailable) {
		code, status = types.ErrorCodeAccessDenied, http.StatusForbidden
	}
	if errors.Is(err, model.ErrBillingWalletInsufficient) {
		code, status = types.ErrorCodeInsufficientUserQuota, http.StatusForbidden
	}
	if errors.Is(err, model.ErrBillingTokenInsufficient) {
		code, status = types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden
	}
	return types.NewErrorWithStatusCode(err, code, status, types.ErrOptionWithSkipRetry())
}

func (s *BillingSession) reserve(targetQuota int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.operationKey == "" || s.settled || s.refunded || s.fundingSettled {
		return model.ErrBillingOperationConflict
	}
	requirePositive := !s.balanceVerified
	row, err := model.ReserveBillingOperationChecked(s.durableSpec(), targetQuota, requirePositive)
	if err != nil {
		return wrapDurableReserveError(err)
	}
	if requirePositive || row.ReservedQuota > 0 {
		s.balanceVerified = true
	}
	s.preConsumedQuota, s.tokenConsumed = row.ReservedQuota, row.TokenReservedQuota
	if row.PayerKind != "" {
		s.relayInfo.BillingPayerKind = row.PayerKind
		s.relayInfo.BillingPayerTeamID = row.PayerTeamId
	}
	s.syncRelayInfo()
	return nil
}

// ---------------------------------------------------------------------------
// PreConsume — 统一持久化预扣费入口
// ---------------------------------------------------------------------------

func (s *BillingSession) preConsume(c *gin.Context, quota int) *types.NewAPIError {
	if s.operationKey == "" {
		return types.NewError(model.ErrBillingOperationConflict, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	// GAP-P1-11 #2: Enforce positive-balance admission inside the row-locked
	// DB transaction even when quota == 0 (free models / 0-preconsume).
	spec := s.durableSpec()
	// An evaluation failure can retain the reservation. A larger precharge
	// invalidates the proof and must never become the guarantee itself.
	if int64(quota) > spec.SiteInviteQuotaCeiling {
		spec.SiteInviteQuotaCeiling = 0
	}
	row, err := model.ReserveBillingOperationChecked(spec, quota, true)
	if err != nil {
		return wrapDurableReserveError(err)
	}
	if decision := row.SiteInviteFunding.Data; decision != nil && decision.Version == model.SiteInviteFundingV1 && decision.Reason == "" {
		s.inviteCeiling, s.inviteSiteID = decision.QuotaCeiling, row.SiteId
	}
	s.balanceVerified = true
	s.preConsumedQuota, s.tokenConsumed = row.ReservedQuota, row.TokenReservedQuota
	if row.PayerKind != "" {
		s.relayInfo.BillingPayerKind = row.PayerKind
		s.relayInfo.BillingPayerTeamID = row.PayerTeamId
	}
	s.syncRelayInfo()
	c.Set(adtyDurableBillingContextKey, true)
	c.Set(adtyBillingOperationContextKey, s.operationKey)
	c.Set(usageBillingContextKey, row)
	s.mu.Lock()
	activeBillingReservations.Store(s.operationKey, struct{}{})
	if c != nil && c.Request != nil {
		opKey := s.operationKey
		s.heartbeatStop = context.AfterFunc(c.Request.Context(), func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if !s.heartbeatDetached {
				activeBillingReservations.Delete(opKey)
			}
		})
	}
	s.mu.Unlock()
	return nil
}

// syncRelayInfo 将 BillingSession 的状态同步到 RelayInfo 的兼容字段上。
func (s *BillingSession) syncRelayInfo() {
	info := s.relayInfo
	info.FinalPreConsumedQuota = s.preConsumedQuota
	info.BillingSource = BillingSourceWallet
}

// ---------------------------------------------------------------------------
// NewBillingSession 工厂 — 创建钱包计费会话
// ---------------------------------------------------------------------------

// NewBillingSession 创建只用钱包资金源的 BillingSession。
func NewBillingSession(c *gin.Context, relayInfo *relaycommon.RelayInfo, preConsumedQuota int) (*BillingSession, *types.NewAPIError) {
	if relayInfo == nil {
		return nil, types.NewError(fmt.Errorf("relayInfo is nil"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	// 用户 ID 无效时直接报错，结果和删订阅前默认扣费路径的一样（原来在订阅检查里报这个错）
	if relayInfo.UserId <= 0 {
		return nil, types.NewError(errors.New("invalid userId"), types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
	}
	if AdtyTeamPriceBlocked(c) {
		return nil, types.NewErrorWithStatusCode(ErrAdtyTeamInvalid, types.ErrorCodeModelPriceError, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}

	userQuota, err := model.GetUserQuota(relayInfo.UserId, false)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
	}
	// 团队 Key 花的是团队共享余额：准入也看团队余额，而不是成员个人钱包。
	// 否则个人余额为 0 的成员即使团队余额充足也会在预扣前被拒，团队 Key 等于
	// 用不了（`ISS-R4-0017`）。非团队 Key 仍按个人余额判断。
	available := int64(userQuota)
	payerKind := model.BillingPayerPersonal
	if relayInfo.TokenId > 0 && !relayInfo.IsPlayground {
		teamQuota, isTeamKey, teamErr := adtyTeamSharedQuotaForToken(relayInfo.TokenId)
		if teamErr != nil {
			return nil, types.NewError(teamErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if isTeamKey {
			available = teamQuota
			payerKind = model.BillingPayerTeam
		}
	}
	if payerKind == model.BillingPayerPersonal {
		// R3-007: Exclude owner self-use site principal from ordinary personal wallet admission
		// even when preConsumedQuota == 0.
		scoped, scopeErr := model.AdtyOwnerScopedWallet(model.DB, &model.BillingOperation{
			UserId:    relayInfo.UserId,
			PayerKind: model.BillingPayerPersonal,
		}, userQuota)
		if scopeErr != nil {
			return nil, types.NewError(scopeErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		available = int64(scoped)
	}
	remaining := int(min(available, int64(math.MaxInt)))
	if available <= 0 {
		return nil, types.NewErrorWithStatusCode(
			errors.New(i18n.T(c, i18n.MsgQuotaUserInsufficient, map[string]any{"Remaining": logger.FormatQuota(remaining)})),
			types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
			types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	if available-int64(preConsumedQuota) < 0 {
		return nil, types.NewErrorWithStatusCode(
			errors.New(i18n.T(c, i18n.MsgQuotaPreConsumeInsufficient, map[string]any{"Remaining": logger.FormatQuota(remaining), "Required": logger.FormatQuota(preConsumedQuota)})),
			types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
			types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	relayInfo.BillingPayerKind = payerKind
	if payerKind == model.BillingPayerTeam {
		relayInfo.UserQuota = remaining
	} else {
		relayInfo.UserQuota = userQuota
	}
	session, apiErr := newDurableBillingSession(c, relayInfo, preConsumedQuota)
	if apiErr != nil {
		return nil, apiErr
	}
	session.balanceVerified = true
	return session, nil
}

// NewFreeBillingSession creates a zero-reserve durable BillingSession for free
// models so tool/audio surcharges settle through the root request operation and
// failed free requests refund/close the root row immediately instead of leaving
// an orphan reserved operation for RecoverBillingOperations (R10-01).
func NewFreeBillingSession(c *gin.Context, relayInfo *relaycommon.RelayInfo) (*BillingSession, *types.NewAPIError) {
	if relayInfo == nil {
		return nil, types.NewError(model.ErrBillingOperationConflict, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	if relayInfo.UserId <= 0 {
		return nil, types.NewError(model.ErrBillingOperationConflict, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
	}
	if AdtyTeamPriceBlocked(c) {
		return nil, types.NewErrorWithStatusCode(ErrAdtyTeamInvalid, types.ErrorCodeModelPriceError, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	return newDurableBillingSession(c, relayInfo, 0)
}

func newDurableBillingSession(c *gin.Context, relayInfo *relaycommon.RelayInfo, preConsumedQuota int) (*BillingSession, *types.NewAPIError) {
	if relayInfo.RequestId == "" {
		relayInfo.RequestId = common.NewRequestId()
	}
	operationKey := "request:" + relayInfo.RequestId
	session := &BillingSession{
		relayInfo:      relayInfo,
		lang:           i18n.StatedLang(c),
		operationKey:   operationKey,
		requestContext: c,
	}
	if apiErr := session.preConsume(c, preConsumedQuota); apiErr != nil {
		return nil, apiErr
	}
	return session, nil
}

func (s *BillingSession) durableSpec() model.BillingOperation {
	row := model.BillingOperation{OperationKey: s.operationKey, UserId: s.relayInfo.UserId, TokenId: s.relayInfo.TokenId, TokenUnlimited: s.relayInfo.TokenUnlimited, LeaseOwner: billingProcessLeaseOwner}
	row.TaskDeliveryRequired = s.relayInfo.TaskRelayInfo != nil
	if s.relayInfo.IsPlayground {
		row.TokenId = 0
	}
	snap := AdtyFrozenPriceSnapshot(s.requestContext)
	if snap != nil {
		applySnapshotToBillingOperation(&row, snap)
	} else if k, d, ok := AdtySiteMarkupFromContext(s.requestContext); ok {
		row.SiteId, row.SiteMarkup, row.SiteCostFactor = s.requestContext.GetInt(AdtySiteIdContextKey), k, d
	}
	if row.SiteId > 0 {
		row.SiteInviteQuotaCeiling = siteInviteQuotaCeiling(s.requestContext, s.relayInfo, snap)
	}
	return row
}

// A retry may change the plugin, expression or effective price. Do not send a
// more expensive or unbounded attempt against a smaller accepted promise.
// Unfunded decisions remain unfunded, even if a later attempt becomes provable.
func (s *BillingSession) invitePromiseCovers(spec model.BillingOperation) bool {
	return s.inviteCeiling == 0 || spec.FitsSiteInvitePromise(s.inviteSiteID, s.inviteCeiling)
}
