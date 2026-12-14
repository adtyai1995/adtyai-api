package model

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const AdtyAdjustSourceExternalReversal = "external_provider_reversal"

var ErrAdtyExternalReversalInvalid = errors.New("invalid verified external reversal")

// The amount is the verified cumulative net reversal of this original payment.
// Actor is supplied by the authenticated server entry point, never by JSON.
type AdtyExternalReversalInput struct {
	TradeNo                  string          `json:"trade_no"`
	ExternalEventID          string          `json:"external_event_id"`
	CumulativeExternalAmount string          `json:"cumulative_external_amount"`
	ExternalCurrency         string          `json:"external_currency"`
	Proof                    string          `json:"proof"`
	Reason                   string          `json:"reason"`
	IdempotencyKey           string          `json:"idempotency_key"`
	OrphanID                 int64           `json:"orphan_id"`
	Actor                    AdtyRefundActor `json:"-"`
}

func PrepareAdtyExternalReversalTx(tx *gorm.DB, order *PaymentOrder, input AdtyExternalReversalInput) (*AdtyFinancialAdjustment, bool, error) {
	if tx == nil || order == nil {
		return nil, false, ErrAdtyExternalReversalInvalid
	}
	normalized, err := NormalizeAdtyExternalReversalInput(input)
	if err != nil {
		return nil, false, err
	}
	if normalized.TradeNo != order.TradeNo || !strings.EqualFold(normalized.ExternalCurrency, order.PaidCurrency) ||
		normalized.OrphanID != 0 && order.Id <= 0 {
		return nil, false, ErrAdtyExternalReversalInvalid
	}
	amount := decimal.RequireFromString(normalized.CumulativeExternalAmount)
	target, err := AdtyExternalReversalPrincipalTarget(order, amount)
	if err != nil {
		return nil, false, err
	}
	bonus, err := common.WalletQuotaFromDecimalStrict(order.BonusUSD.Mul(common.QuotaPerUnitDecimal()).Floor())
	if err != nil || bonus < 0 || order.IsTeamTopup() && bonus != 0 {
		return nil, false, ErrAdtyExternalReversalInvalid
	}
	bonusTarget := int64(bonus)
	if !amount.Equal(order.PaidAmount) {
		quotient, _ := decimal.NewFromInt(int64(bonus)).Mul(amount).QuoRem(order.PaidAmount, 0)
		value, err := common.WalletQuotaFromDecimalStrict(quotient)
		if err != nil {
			return nil, false, ErrAdtyExternalReversalInvalid
		}
		bonusTarget = int64(value)
	}
	evidence := "provider-reversal:" + common.Sha1([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s",
		strings.ToLower(strings.TrimSpace(order.Provider)), strings.TrimSpace(order.ProviderMerchantId), order.TradeNo, normalized.ExternalEventID)))
	if normalized.Actor.OperatorID <= 0 || normalized.Actor.Role != common.RoleRootUser ||
		normalized.Actor.OwnerSiteID != 0 || normalized.Actor.DenyAdminTarget {
		return nil, false, ErrUserQuotaPermission
	}
	var sameEvidence AdtyFinancialAdjustment
	lookup := tx.Where("external_evidence_key = ?", evidence).Limit(1).Find(&sameEvidence)
	if lookup.Error != nil {
		return nil, false, lookup.Error
	}
	if lookup.RowsAffected > 0 {
		var byKey AdtyFinancialAdjustment
		keyLookup := tx.Where("idempotency_key = ?", normalized.IdempotencyKey).Limit(1).Find(&byKey)
		if keyLookup.Error != nil {
			return nil, false, keyLookup.Error
		}
		if keyLookup.RowsAffected > 0 && byKey.Id != sameEvidence.Id {
			return nil, false, ErrAdtyIdempotencyConflict
		}
		if sameEvidence.OrderRef != order.TradeNo || sameEvidence.FundingSource != AdtyAdjustSourceExternalReversal ||
			sameEvidence.ReversalDetails.Data == nil || !sameEvidence.ReversalDetails.Data.PaidAmount.Equal(order.PaidAmount) ||
			!strings.EqualFold(sameEvidence.ReversalDetails.Data.PaidCurrency, order.PaidCurrency) {
			return nil, false, ErrAdtyIdempotencyConflict
		}
		storedRequest, incomingRequest := sameEvidence.ReversalDetails.Data.Request, normalized
		storedRequest.IdempotencyKey, incomingRequest.IdempotencyKey = "", ""
		storedRequest.Actor, incomingRequest.Actor = AdtyRefundActor{}, AdtyRefundActor{}
		if storedRequest != incomingRequest {
			return nil, false, ErrAdtyIdempotencyConflict
		}
		return &sameEvidence, true, nil
	}
	var byKey AdtyFinancialAdjustment
	lookup = tx.Where("idempotency_key = ?", normalized.IdempotencyKey).Limit(1).Find(&byKey)
	if lookup.Error != nil {
		return nil, false, lookup.Error
	}
	if lookup.RowsAffected > 0 {
		return nil, false, ErrAdtyIdempotencyConflict
	}
	var priorRows []AdtyFinancialAdjustment
	if err := tx.Where("order_ref = ? AND funding_source = ?", order.TradeNo, AdtyAdjustSourceExternalReversal).
		Order("id ASC").Find(&priorRows).Error; err != nil {
		return nil, false, err
	}
	var priorAmount decimal.Decimal
	var priorQuota, priorBonus int64
	var handledPrincipal, handledBonus int64
	for _, row := range priorRows {
		facts := row.ReversalDetails.Data
		if facts == nil || facts.Version != 1 || !facts.PaidAmount.Equal(order.PaidAmount) ||
			!strings.EqualFold(facts.PaidCurrency, order.PaidCurrency) {
			return nil, false, ErrAdtyExternalReversalInvalid
		}
		if row.Id == priorRows[0].Id {
			handledPrincipal, handledBonus = facts.PriorPrincipalQuota, facts.PriorBonusQuota
		}
		principal := facts.ReclaimedPrincipalQuota
		gift := facts.ReclaimedBonusQuota + facts.CanceledPendingBonusQuota
		for _, source := range facts.Sources {
			if source.ExternalAttributedQuota < 0 {
				return nil, false, ErrAdtyExternalReversalInvalid
			}
			switch source.Kind {
			case AdtyFundBatchKindPrincipal, "topup":
				principal += source.ExternalAttributedQuota
			case AdtyFundBatchKindBonus, AdtyFundBatchKindExpiringBonus:
				gift += source.ExternalAttributedQuota
			}
		}
		if principal < 0 || gift < 0 || principal > order.FaceQuota()-handledPrincipal || int64(bonus)-handledBonus < gift {
			return nil, false, ErrAdtyExternalReversalInvalid
		}
		handledPrincipal += principal
		handledBonus += gift
		amount, err := common.ParseBoundedDecimalString(facts.Request.CumulativeExternalAmount, 12, 8)
		if err != nil || !amount.IsPositive() || amount.GreaterThan(order.PaidAmount) {
			return nil, false, ErrAdtyExternalReversalInvalid
		}
		if amount.GreaterThan(priorAmount) {
			priorAmount, priorQuota = amount, facts.CumulativePrincipalQuota
			priorBonus = facts.CumulativeBonusQuota
		} else if !amount.Equal(priorAmount) {
			return nil, false, ErrAdtyExternalReversalInvalid
		}
	}
	if amount.LessThan(priorAmount) {
		return nil, false, ErrAdtyExternalReversalInvalid
	}
	// The order's retired refund balance and provider evidence are cumulative
	// views of the same payment. Only the uncovered portion can be processed.
	priorQuota = max(priorQuota, order.RefundQuota)
	handledPrincipal = max(handledPrincipal, order.RefundQuota)
	if order.RefundQuota > 0 {
		legacy, _ := decimal.NewFromInt(int64(bonus)).Mul(decimal.NewFromInt(order.RefundQuota)).
			QuoRem(decimal.NewFromInt(order.FaceQuota()), 0)
		legacyQuota, err := common.WalletQuotaFromDecimalStrict(legacy)
		if err != nil {
			return nil, false, ErrAdtyExternalReversalInvalid
		}
		priorBonus = max(priorBonus, int64(legacyQuota))
		handledBonus = max(handledBonus, int64(legacyQuota))
	}
	if target < priorQuota {
		return nil, false, ErrAdtyExternalReversalInvalid
	}
	if bonusTarget < priorBonus {
		return nil, false, ErrAdtyExternalReversalInvalid
	}
	delta := target - priorQuota
	evidenceKey := evidence
	details := AdtyExternalReversalDetails{Version: 1, Request: normalized, OriginalOrder: AdtyExternalReversalOrder{
		TradeNo: order.TradeNo, Provider: order.Provider, MerchantID: order.ProviderMerchantId,
		UserID: order.UserId, TeamID: order.TeamId, SiteID: order.SiteId, SiteOwnerUserID: order.SiteOwnerUserId,
		Business: order.Business, FaceQuota: order.FaceQuota(), CreditQuota: order.CreditQuota,
		PaidAmount: order.PaidAmount, PaidCurrency: strings.ToUpper(strings.TrimSpace(order.PaidCurrency)),
	}, PaidAmount: order.PaidAmount,
		PaidCurrency: strings.ToUpper(strings.TrimSpace(order.PaidCurrency)), PriorPrincipalQuota: priorQuota,
		CumulativePrincipalQuota: target, PriorBonusQuota: priorBonus, CumulativeBonusQuota: bonusTarget,
		ProcessingPrincipalQuota: target - handledPrincipal, ProcessingBonusQuota: bonusTarget - handledBonus}
	row := AdtyFinancialAdjustment{UserId: order.UserId, SiteId: order.SiteId, Mode: "subtract", Direction: AdtyAdjustDirectionDecrease,
		RequestedValue: int(delta), DeltaQuota: -delta, OrderRef: order.TradeNo, FundingSource: AdtyAdjustSourceExternalReversal,
		Reason: normalized.Reason, IdempotencyKey: normalized.IdempotencyKey, OperatorRole: normalized.Actor.Role,
		ApproverId: normalized.Actor.OperatorID, ExecutorId: normalized.Actor.OperatorID, ExternalEvidenceKey: &evidenceKey,
		ReversalDetails: AdtyJSONObject[AdtyExternalReversalDetails]{Data: &details}}
	if err := tx.Create(&row).Error; err != nil {
		return nil, false, err
	}
	return &row, false, nil
}

type AdtyExternalReversalDetails struct {
	Version                   int                          `json:"version"`
	Request                   AdtyExternalReversalInput    `json:"request"`
	OriginalOrder             AdtyExternalReversalOrder    `json:"original_order"`
	PaidAmount                decimal.Decimal              `json:"paid_amount"`
	PaidCurrency              string                       `json:"paid_currency"`
	PriorPrincipalQuota       int64                        `json:"prior_principal_quota"`
	CumulativePrincipalQuota  int64                        `json:"cumulative_principal_quota"`
	PriorBonusQuota           int64                        `json:"prior_bonus_quota"`
	CumulativeBonusQuota      int64                        `json:"cumulative_bonus_quota"`
	ProcessingPrincipalQuota  int64                        `json:"processing_principal_quota"`
	ProcessingBonusQuota      int64                        `json:"processing_bonus_quota"`
	ReclaimedPrincipalQuota   int64                        `json:"reclaimed_principal_quota"`
	ReclaimedBonusQuota       int64                        `json:"reclaimed_bonus_quota"`
	CanceledPendingBonusQuota int64                        `json:"canceled_pending_bonus_quota"`
	ConsumedQuota             int64                        `json:"consumed_quota"`
	InFlightQuota             int64                        `json:"in_flight_quota"`
	UnattributedQuota         int64                        `json:"unattributed_quota"`
	Sources                   []AdtyExternalReversalSource `json:"sources,omitempty"`
	MainReferral              AdtyExternalReversalTrack    `json:"main_referral"`
	SiteInvite                AdtyExternalReversalTrack    `json:"site_invite"`
	SitePartner               AdtyExternalReversalTrack    `json:"site_partner"`
	SiteSpread                AdtyExternalReversalTrack    `json:"site_spread"`
	UnrecoveredQuota          int64                        `json:"unrecovered_quota"`
	UnrecoveredUSD            decimal.Decimal              `json:"unrecovered_usd"`
	UnrecoveredPrincipalQuota int64                        `json:"unrecovered_principal_quota"`
	UnrecoveredBonusQuota     int64                        `json:"unrecovered_bonus_quota"`
	NeedsReview               bool                         `json:"needs_review"`
	ReviewReason              string                       `json:"review_reason,omitempty"`
}

type AdtyExternalReversalOrder struct {
	TradeNo         string          `json:"trade_no"`
	Provider        string          `json:"provider"`
	MerchantID      string          `json:"merchant_id"`
	UserID          int             `json:"user_id"`
	TeamID          int64           `json:"team_id"`
	SiteID          int             `json:"site_id"`
	SiteOwnerUserID int             `json:"site_owner_user_id"`
	Business        string          `json:"business"`
	FaceQuota       int64           `json:"face_quota"`
	CreditQuota     int64           `json:"credit_quota"`
	PaidAmount      decimal.Decimal `json:"paid_amount"`
	PaidCurrency    string          `json:"paid_currency"`
}

type AdtyExternalReversalSource struct {
	AllocationID            int64  `json:"allocation_id"`
	BatchID                 int64  `json:"batch_id"`
	OperationID             string `json:"operation_id"`
	OwnerType               string `json:"owner_type"`
	OwnerID                 int64  `json:"owner_id"`
	Kind                    string `json:"kind"`
	Source                  string `json:"source"`
	Quota                   int64  `json:"quota"`
	ReclaimedQuota          int64  `json:"reclaimed_quota"`
	ConsumedQuota           int64  `json:"consumed_quota"`
	InFlightQuota           int64  `json:"in_flight_quota"`
	ReversalQuota           int64  `json:"reversal_quota"`
	ExternalAttributedQuota int64  `json:"external_attributed_quota"`
	ReviewReason            string `json:"review_reason,omitempty"`
}

type AdtyExternalReversalTrack struct {
	ResponsibleUSD decimal.Decimal `json:"responsible_usd"`
	RecoveredUSD   decimal.Decimal `json:"recovered_usd"`
	CarryUSD       decimal.Decimal `json:"carry_usd"`
	NeedsReview    bool            `json:"needs_review"`
	ReviewReason   string          `json:"review_reason,omitempty"`
}

func NormalizeAdtyExternalReversalInput(input AdtyExternalReversalInput) (AdtyExternalReversalInput, error) {
	input.TradeNo, input.ExternalEventID = strings.TrimSpace(input.TradeNo), strings.TrimSpace(input.ExternalEventID)
	input.ExternalCurrency = strings.ToUpper(strings.TrimSpace(input.ExternalCurrency))
	input.Proof, input.Reason = strings.TrimSpace(input.Proof), strings.TrimSpace(input.Reason)
	input.IdempotencyKey = strings.TrimSpace(input.IdempotencyKey)
	amount, err := common.ParseBoundedDecimalString(input.CumulativeExternalAmount, 12, 8)
	if err != nil || !amount.IsPositive() || input.TradeNo == "" || len(input.TradeNo) > 64 ||
		input.ExternalEventID == "" || len(input.ExternalEventID) > 128 || input.Proof == "" || len(input.Proof) > 1024 ||
		input.Reason == "" || utf8.RuneCountInString(input.Reason) > 200 || input.IdempotencyKey == "" || len(input.IdempotencyKey) > 64 ||
		len(input.ExternalCurrency) < 2 || len(input.ExternalCurrency) > 16 || input.OrphanID < 0 {
		return input, ErrAdtyExternalReversalInvalid
	}
	for _, char := range input.ExternalCurrency {
		if char < 'A' || char > 'Z' {
			return input, ErrAdtyExternalReversalInvalid
		}
	}
	input.CumulativeExternalAmount = amount.String()
	return input, nil
}

func AdtyExternalReversalPrincipalTarget(order *PaymentOrder, cumulativeAmount decimal.Decimal) (int64, error) {
	if order == nil || !IsAdtyPaymentProvider(order.Provider) || order.IsOwnerBusiness() ||
		(order.Status != common.TopUpStatusSuccess && order.Status != TopUpStatusRefunded) ||
		!order.PaidAmount.IsPositive() || strings.TrimSpace(order.PaidCurrency) == "" ||
		!cumulativeAmount.IsPositive() || cumulativeAmount.GreaterThan(order.PaidAmount) {
		return 0, ErrAdtyExternalReversalInvalid
	}
	face := order.FaceQuota()
	if face <= 0 || face > int64(common.MaxWalletQuota) || order.RefundQuota < 0 || order.RefundQuota > face ||
		order.Status == TopUpStatusRefunded && order.RefundQuota == 0 {
		return 0, ErrAdtyExternalReversalInvalid
	}
	if cumulativeAmount.Equal(order.PaidAmount) {
		return face, nil
	}
	// Exact quotient/remainder avoids rounding a repeating ratio up at an
	// integer boundary. Full reversals take the original face exactly.
	integer, _ := decimal.NewFromInt(face).Mul(cumulativeAmount).QuoRem(order.PaidAmount, 0)
	target, err := common.WalletQuotaFromDecimalStrict(integer)
	if err != nil {
		return 0, ErrAdtyExternalReversalInvalid
	}
	return int64(target), nil
}
