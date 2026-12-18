package service

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var errReferralRefundNeedsReview = errors.New("refund needs reconciliation")

type referralRefundSources struct {
	Sources map[string]int64 `json:"sources"` // original charge -> returned paid quota
}

// Stored on the spend, in the transaction posting the commission. Gross is
// this event's share of the rounded hourly posting, including debt offsets.
type referralSpendBasis struct {
	TradeNo          string          `json:"trade,omitempty"`
	Gross            decimal.Decimal `json:"gross"`
	Quota            int64           `json:"quota"`
	Returned         int64           `json:"returned,omitempty"`
	ExternalReversed int64           `json:"external_reversed,omitempty"`
	ExternalAbsorbed int64           `json:"external_absorbed,omitempty"`
}

type referralConsumeBatch struct {
	ids              []int64
	base             decimal.Decimal
	latest           int64
	latestUnlinkedUS int64
	byTrade          map[string]decimal.Decimal
	tradeNo          string
	existing         bool
	prior, fraction  decimal.Decimal
	scale            int32
}

func (b *referralConsumeBatch) add(e model.AdtyOperatingPrincipalEvent) {
	b.ids = append(b.ids, e.Id)
	b.base = b.base.Add(e.AmountUSD)
	b.latest = max(b.latest, e.CreatedAt)
}

func (b *referralConsumeBatch) commission(prior, fraction decimal.Decimal, scale int32) decimal.Decimal {
	b.prior, b.fraction, b.scale = prior, fraction, scale
	return prior.Add(b.base).Mul(fraction).Round(scale).Sub(prior.Mul(fraction).Round(scale))
}

func saveReferralBasisTx(tx *gorm.DB, id int64, basis referralSpendBasis) error {
	data, err := common.Marshal(basis)
	if err != nil {
		return err
	}
	return tx.Model(&model.AdtyOperatingPrincipalEvent{}).Where("id = ?", id).Update("metadata", string(data)).Error
}

func refundableReferralCommission(row model.ReferralCommission, want decimal.Decimal) (take, remaining decimal.Decimal) {
	allowance := row.RefundableCommissionUSD
	if allowance == nil {
		// Pre-upgrade rows carry only their current economic balance.
		available := row.OffsetAppliedUSD
		if row.Status != model.ReferralCommissionStatusVoid && row.Status != model.ReferralCommissionStatusClawedBack {
			net := row.CommissionAmount
			if row.SiteId != 0 {
				net = net.Sub(row.ClawedUSD)
			}
			available = available.Add(decimal.Max(decimal.Zero, net))
		}
		allowance = &available
	}
	if row.Status == model.ReferralCommissionStatusVoid {
		limit := row.OffsetAppliedUSD
		if row.RefundableCommissionUSD != nil {
			limit = limit.Add(row.ClawedUSD)
		}
		want = decimal.Min(want, limit)
	}
	take = decimal.Max(decimal.Zero, decimal.Min(want, *allowance))
	return take, allowance.Sub(take)
}

// consumeReferralCommissionRefundAllowanceTx reserves part of the original
// commission's remaining liability for one reversal. The row must already be
// locked in the caller's canonical commission order.
func consumeReferralCommissionRefundAllowanceTx(tx *gorm.DB, row *model.ReferralCommission, want decimal.Decimal) (decimal.Decimal, error) {
	if tx == nil || row == nil || row.Id <= 0 || !want.IsPositive() {
		return decimal.Zero, nil
	}
	take, remaining := refundableReferralCommission(*row, want)
	if !take.IsPositive() {
		return decimal.Zero, nil
	}
	if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).
		Update("refundable_commission_usd", remaining).Error; err != nil {
		return decimal.Zero, err
	}
	row.RefundableCommissionUSD = &remaining
	return take, nil
}

// Legacy unlinked refunds spend the relationship's cumulative liability
// rather than a named source allowance. Both limits must still protect a
// provider reversal, including amounts whose paid cash remains in the book.
func consumeProviderReferralAllowanceTx(tx *gorm.DB, row *model.ReferralCommission, want decimal.Decimal) (decimal.Decimal, error) {
	owner := row.AffiliateId
	scope, key := model.AdtyCommissionOffsetScopeMainReferral, fmt.Sprintf("mref:%d:%d", owner, row.InviteeUserId)
	if row.SiteId > 0 {
		owner = row.AffiliateUserId
		scope, key = model.AdtyCommissionOffsetScopeSiteInvite, fmt.Sprintf("sinv:%d:%d:%d", row.SiteId, owner, row.InviteeUserId)
	}
	rows, err := referralRefundHistoryTx(tx, row.SiteId, owner, row.InviteeUserId)
	if err != nil {
		return decimal.Zero, err
	}
	prior, err := readAdtyCommissionOffsetTotalNegativeTx(tx, scope, key, false)
	if err != nil {
		return decimal.Zero, err
	}
	remaining := decimal.Max(referralRefundCap(rows, row.SiteId).Sub(prior), decimal.Zero)
	return consumeReferralCommissionRefundAllowanceTx(tx, row, decimal.Min(want, remaining))
}

func recordProviderReferralReversalTx(tx *gorm.DB, row *model.ReferralCommission, total, debt, bookReduced decimal.Decimal) error {
	if row.ExternalReversal.Data == nil {
		row.ExternalReversal.Data = &model.ReferralCommissionReversalAccounting{}
	}
	facts := row.ExternalReversal.Data
	facts.TotalUSD = facts.TotalUSD.Add(total)
	facts.DebtUSD = facts.DebtUSD.Add(debt)
	facts.BookReducedUSD = facts.BookReducedUSD.Add(bookReduced)
	return tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).
		Update("external_reversal", row.ExternalReversal).Error
}

// Match the original posting within the locked relationship. Administrative
// voids and later refunds cannot consume another order's refund allowance.
func (b *referralConsumeBatch) reversePostedCommissionsTx(tx *gorm.DB, rows []model.ReferralCommission, cap decimal.Decimal) (decimal.Decimal, error) {
	total, _, err := b.reversePostedCommissionsWithTargetsTx(tx, rows, cap)
	return total, err
}

// reversePostedCommissionsWithTargetsTx also returns per-commission target
// amounts so unreleased clawback cancels each refunded source commission before
// borrowing from unrelated newer rows.
func (b *referralConsumeBatch) reversePostedCommissionsWithTargetsTx(tx *gorm.DB, rows []model.ReferralCommission, cap decimal.Decimal) (decimal.Decimal, map[int64]decimal.Decimal, error) {
	var total decimal.Decimal
	var targets map[int64]decimal.Decimal
	for i := range rows {
		row := &rows[i]
		wanted := decimal.Min(b.byTrade[row.SourceTradeNo], decimal.Max(cap.Sub(total), decimal.Zero))
		take, err := consumeReferralCommissionRefundAllowanceTx(tx, row, wanted)
		if err != nil {
			return decimal.Zero, nil, err
		}
		if take.IsPositive() {
			total = total.Add(take)
			if targets == nil {
				targets = make(map[int64]decimal.Decimal)
			}
			targets[int64(row.Id)] = targets[int64(row.Id)].Add(take)
		}
	}
	return total.Neg(), targets, nil
}

type referralPostingEffects struct {
	settled, marginChanged bool
}

type referralBatchPoster func(*gorm.DB, *referralConsumeBatch, *referralPostingEffects) error
type referralSpendPoster func(*gorm.DB, []model.AdtyOperatingPrincipalEvent, *referralPostingEffects) ([]model.AdtyOperatingPrincipalEvent, error)

func markReferralBatchTx(tx *gorm.DB, ids []int64, slot string) error {
	for i := 0; i < len(ids); i += 1000 {
		if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).Where("id IN ?", ids[i:min(i+1000, len(ids))]).
			Updates(map[string]any{"settled": true, "hour_slot": slot}).Error; err != nil {
			return err
		}
	}
	return nil
}

func settleReferralBatchesTx(tx *gorm.DB, delivered []deliveredReferralEvent, slot string, inviterID int, effects *referralPostingEffects, review *error, post referralBatchPoster) error {
	events, err := eligibleTeamReferralEvents(tx, delivered, slot, inviterID)
	if err != nil {
		return err
	}
	return settleEligibleReferralBatchesTx(tx, events, slot, effects, review, post, nil)
}

func prelockLinkedRefundSpendsTx(tx *gorm.DB, events []model.AdtyOperatingPrincipalEvent) error {
	if len(events) == 0 {
		return nil
	}
	keySet := make(map[string]struct{})
	siteID := events[0].SiteId
	userID := events[0].UserId
	for _, e := range events {
		if e.Direction != "refund" {
			continue
		}
		sources, err := referralRefundOriginsTx(tx, e)
		if err != nil || len(sources) == 0 {
			continue
		}
		for key := range sources {
			if key == "" || strings.HasPrefix(key, "violation:") {
				continue
			}
			keySet[key] = struct{}{}
		}
	}
	if len(keySet) == 0 {
		return nil
	}
	keys := slices.Sorted(maps.Keys(keySet))
	var lockedIDs []int64
	return model.AdtyLockForUpdate(tx).Model(&model.AdtyOperatingPrincipalEvent{}).
		Where("event_type = ? AND direction = 'spend' AND user_id = ? AND site_id = ? AND operation_key IN ?",
			model.AdtyPrincipalEventTypeConsume, userID, siteID, keys).
		Order("id ASC").
		Pluck("id", &lockedIDs).Error
}

func settleEligibleReferralBatchesTx(tx *gorm.DB, events []model.AdtyOperatingPrincipalEvent, slot string, effects *referralPostingEffects, review *error, post referralBatchPoster, postFunded referralSpendPoster) error {
	// Pre-lock all referenced spend rows in canonical id ASC order before
	// iterating refund events in arrival / operation_key order, preventing
	// AB-BA deadlocks with concurrent external reversals locking id ASC.
	if err := prelockLinkedRefundSpendsTx(tx, events); err != nil {
		return err
	}
	var pending []model.AdtyOperatingPrincipalEvent
	hasUnlinked := false
	returned := make(map[string]int64)
	for _, e := range events {
		if e.Direction != "refund" {
			pending = append(pending, e)
			continue
		}
		sources, err := referralRefundOriginsTx(tx, e)
		if err == nil && len(sources) == 0 {
			pending = append(pending, e)
			hasUnlinked = true
			continue
		}
		if err == nil {
			// All original charges of one refund move together. A later
			// reconciliation must not undo another refund already confirmed.
			err = tx.Transaction(func(inner *gorm.DB) error {
				exact := referralConsumeBatch{byTrade: make(map[string]decimal.Decimal)}
				exact.add(e)
				if err := allocateLinkedRefundTx(inner, e, sources, reverseReferralSpendTx, &exact); err != nil {
					return err
				}
				if len(exact.byTrade) > 0 {
					if err := post(inner, &exact, effects); err != nil {
						return err
					}
				}
				return markReferralBatchTx(inner, exact.ids, slot)
			})
		}
		if errors.Is(err, errReferralRefundNeedsReview) {
			*review = err
			continue
		}
		if err != nil {
			return err
		}
		for key, q := range sources {
			returned[key] += q
		}
	}
	if *review != nil {
		return nil
	}
	groups, err := referralTimeline(pending, returned)
	if err != nil {
		return err
	}
	// A positive posting may itself be a source of the unlinked refund.
	// Commit both together only after the historical rate and origin agree.
	postRemaining := func(inner *gorm.DB, result *referralPostingEffects) error {
		for i := range groups {
			group := &groups[i]
			spends := group.spends
			if postFunded != nil {
				var err error
				spends, err = postFunded(inner, spends, result)
				if err != nil {
					return err
				}
			}
			if err := postReferralSpendsTx(inner, spends, slot, result, post); err != nil {
				return err
			}
			if len(group.refunds.ids) == 0 {
				continue
			}
			if err := post(inner, &group.refunds, result); err != nil {
				return err
			}
			if err := markReferralBatchTx(inner, group.refunds.ids, slot); err != nil {
				return err
			}
		}
		return nil
	}
	if !hasUnlinked {
		return postRemaining(tx, effects)
	}
	tentative := *effects
	err = tx.Transaction(func(inner *gorm.DB) error { return postRemaining(inner, &tentative) })
	if errors.Is(err, errReferralRefundNeedsReview) {
		*review = err
		return nil
	}
	*effects = tentative
	return err
}

func postReferralSpendsTx(tx *gorm.DB, spends []model.AdtyOperatingPrincipalEvent, slot string, result *referralPostingEffects, post referralBatchPoster) error {
	if len(spends) == 0 {
		return nil
	}
	var charges referralConsumeBatch
	for _, e := range spends {
		charges.add(e)
	}
	if charges.base.IsPositive() {
		if err := post(tx, &charges, result); err != nil {
			return err
		}
	}
	if err := markReferralBatchTx(tx, charges.ids, slot); err != nil || charges.existing {
		return err
	}
	prior := charges.prior
	for _, e := range spends {
		var previous referralSpendBasis
		if e.Metadata != "" {
			if err := common.UnmarshalJsonStr(e.Metadata, &previous); err != nil {
				return err
			}
		}
		next := prior.Add(e.AmountUSD)
		gross := next.Mul(charges.fraction).Round(charges.scale).Sub(prior.Mul(charges.fraction).Round(charges.scale))
		if err := saveReferralBasisTx(tx, e.Id, referralSpendBasis{TradeNo: charges.tradeNo, Quota: e.Quota, Gross: gross,
			ExternalReversed: previous.ExternalReversed, ExternalAbsorbed: previous.ExternalReversed}); err != nil {
			return err
		}
		prior = next
	}
	return nil
}

type allocatedReferralBatches struct {
	exact, charges *referralConsumeBatch
	timeline       []referralTimelineGroup
}

// Each group's charges were already reserved when its unlinked refunds arrived.
// When legacy timestamps tie, include the spend as a possible source.
type referralTimelineGroup struct {
	spends  []model.AdtyOperatingPrincipalEvent
	refunds referralConsumeBatch
}

func referralTimeline(events []model.AdtyOperatingPrincipalEvent, returned map[string]int64) ([]referralTimelineGroup, error) {
	slices.SortStableFunc(events, func(a, b model.AdtyOperatingPrincipalEvent) int {
		if order := cmp.Compare(principalEventClock(a), principalEventClock(b)); order != 0 {
			return order
		}
		if a.Direction != b.Direction {
			if a.Direction == "refund" {
				return 1
			}
			return -1
		}
		return cmp.Compare(a.Id, b.Id)
	})
	var groups []referralTimelineGroup
	for _, e := range events {
		if len(groups) == 0 || e.Direction != "refund" && len(groups[len(groups)-1].refunds.ids) > 0 {
			groups = append(groups, referralTimelineGroup{})
		}
		group := &groups[len(groups)-1]
		if e.Direction == "refund" {
			group.refunds.addUnlinked(e)
			continue
		}
		if err := netPendingReferralSpend(&e, returned[e.OperationKey]); err != nil {
			return nil, err
		}
		group.spends = append(group.spends, e)
	}
	return groups, nil
}

func (b *referralConsumeBatch) addUnlinked(e model.AdtyOperatingPrincipalEvent) {
	b.add(e)
	b.latestUnlinkedUS = max(b.latestUnlinkedUS, principalEventClock(e))
}

func principalEventClock(e model.AdtyOperatingPrincipalEvent) int64 {
	if e.ReferralClockUS > 0 {
		return e.ReferralClockUS
	}
	return e.CreatedAt * 1_000_000
}

// Before posting, the metadata records confirmed principal already returned.
// A held charge keeps its original audit amounts until its net basis is posted.
func netPendingReferralSpend(e *model.AdtyOperatingPrincipalEvent, extra int64) error {
	if extra < 0 || extra > e.Quota {
		return fmt.Errorf("refund exceeds outstanding principal of charge %d", e.Id)
	}
	if e.Metadata != "" {
		var basis referralSpendBasis
		if err := common.UnmarshalJsonStr(e.Metadata, &basis); err != nil {
			return err
		}
		if basis.Returned < 0 || basis.Returned > e.Quota-extra || basis.ExternalReversed < 0 || basis.ExternalAbsorbed < 0 || basis.ExternalAbsorbed > basis.ExternalReversed {
			return fmt.Errorf("refund exceeds outstanding principal of charge %d", e.Id)
		}
		extra += basis.Returned
		if basis.ExternalReversed > e.Quota-extra {
			return fmt.Errorf("external reversal exceeds outstanding principal of charge %d", e.Id)
		}
		extra += basis.ExternalReversed
	}
	if extra == 0 {
		return nil
	}
	if extra < 0 || extra > e.Quota {
		return fmt.Errorf("refund exceeds outstanding principal of charge %d", e.Id)
	}
	e.AmountUSD = e.AmountUSD.Mul(decimal.NewFromInt(e.Quota-extra)).DivRound(decimal.NewFromInt(e.Quota), 8)
	e.Quota -= extra
	return nil
}

// Estimate and settlement both net unposted charges first. Posted charges are
// reversed using their own commission basis, regardless of the current rate.
func allocateReferralBatchesTx(tx *gorm.DB, events []model.AdtyOperatingPrincipalEvent,
	reverse func(*gorm.DB, model.AdtyOperatingPrincipalEvent, string, int64) (string, decimal.Decimal, error),
) (*allocatedReferralBatches, error) {
	pendingReturns := make(map[string]int64)
	for _, e := range events {
		if e.Direction == "spend" {
			pendingReturns[e.OperationKey] = 0
		}
	}
	estimateReturn := func(tx *gorm.DB, e model.AdtyOperatingPrincipalEvent, key string, q int64) (string, decimal.Decimal, error) {
		if _, pending := pendingReturns[key]; pending {
			pendingReturns[key] += q
			return "", decimal.Zero, nil
		}
		return reverse(tx, e, key, q)
	}
	exact := referralConsumeBatch{byTrade: make(map[string]decimal.Decimal)}
	var pending []model.AdtyOperatingPrincipalEvent
	for _, e := range events {
		if e.Direction != "refund" {
			pending = append(pending, e)
			continue
		}
		sources, err := referralRefundOriginsTx(tx, e)
		if err != nil {
			return nil, err
		}
		if len(sources) == 0 {
			pending = append(pending, e)
			continue
		}
		if err := allocateLinkedRefundTx(tx, e, sources, estimateReturn, &exact); err != nil {
			return nil, err
		}
		exact.add(e)
	}
	timeline, err := referralTimeline(pending, pendingReturns)
	if err != nil {
		return nil, err
	}
	var charges referralConsumeBatch
	for _, group := range timeline {
		for _, e := range group.spends {
			charges.add(e)
		}
	}
	return &allocatedReferralBatches{exact: &exact, charges: &charges, timeline: timeline}, nil
}

func allocateLinkedRefundTx(tx *gorm.DB, e model.AdtyOperatingPrincipalEvent, sources map[string]int64, reverse func(*gorm.DB, model.AdtyOperatingPrincipalEvent, string, int64) (string, decimal.Decimal, error), exact *referralConsumeBatch) error {
	remaining := -e.Quota
	for _, key := range slices.Sorted(maps.Keys(sources)) {
		q := sources[key]
		if q <= 0 || q > remaining {
			return fmt.Errorf("refund event %d has inconsistent allocation quantities", e.Id)
		}
		remaining -= q
		trade, delta, err := reverse(tx, e, key, q)
		if err != nil {
			return err
		}
		if delta.IsPositive() {
			exact.byTrade[trade] = exact.byTrade[trade].Add(delta)
		}
	}
	if remaining != 0 {
		return fmt.Errorf("%w: event %d is missing %d quota of allocation history", errReferralRefundNeedsReview, e.Id, remaining)
	}
	return nil
}

func referralRefundOriginsTx(tx *gorm.DB, e model.AdtyOperatingPrincipalEvent) (map[string]int64, error) {
	if e.Metadata != "" {
		var details referralRefundSources
		if err := common.UnmarshalJsonStr(e.Metadata, &details); err != nil {
			return nil, err
		}
		if len(details.Sources) > 0 {
			return details.Sources, nil
		}
	}
	// Pre-upgrade task or stream. Recover a unique paid charge in the same
	// billing family; a shared top-up alone does not identify the charge.
	hasOps, err := model.AdtyTableExists(tx, &model.BillingOperation{})
	if err != nil || !hasOps || e.Quota >= 0 {
		return nil, err
	}
	var keys []string
	err = tx.Table("adty_operating_principal_events AS s").
		Joins("JOIN billing_operations AS a ON a.operation_key = s.operation_key AND a.user_id = s.user_id").
		Joins("JOIN billing_operations AS r ON r.user_id = a.user_id AND r.operation_key = ?", e.OperationKey).
		Where("s.event_type = ? AND s.direction = 'spend' AND s.user_id = ? AND s.site_id = ?", model.AdtyPrincipalEventTypeConsume, e.UserId, e.SiteId).
		Where("(r.reference_id > 0 AND r.reference_id = a.reference_id) OR a.operation_key = r.earning_root_key OR (a.earning_root_key <> '' AND (a.earning_root_key = r.operation_key OR a.earning_root_key = r.earning_root_key))").
		Limit(2).Pluck("s.operation_key", &keys).Error
	if err != nil || len(keys) == 0 {
		return nil, err
	}
	if len(keys) != 1 {
		return nil, fmt.Errorf("%w: refund event %d has multiple possible original charges", errReferralRefundNeedsReview, e.Id)
	}
	return map[string]int64{keys[0]: -e.Quota}, nil
}

func reverseReferralSpendTx(tx *gorm.DB, refund model.AdtyOperatingPrincipalEvent, key string, quota int64) (string, decimal.Decimal, error) {
	spend, err := referralRefundSpendTx(model.AdtyLockForUpdate(tx), refund, key)
	if err != nil || spend == nil {
		return "", decimal.Zero, err
	}
	return reverseReferralSpendAccountingTx(tx, *spend, model.ReferralReversalSettledConsumeRefund, quota)
}

// The caller holds the original spend lock and supplies only the new,
// source-matched quota. Posting later absorbs unposted reversals; this helper
// never restores customer funds or consumes the commission row's allowance.
func reverseReferralSpendAccountingTx(tx *gorm.DB, spend model.AdtyOperatingPrincipalEvent, cause model.ReferralReversalCause, quota int64) (string, decimal.Decimal, error) {
	var basis referralSpendBasis
	var err error
	if spend.Settled {
		basis, err = loadReferralSpendBasisTx(tx, spend)
	} else {
		if spend.Metadata != "" {
			err = common.UnmarshalJsonStr(spend.Metadata, &basis)
		}
		basis.Quota = spend.Quota
	}
	if err != nil {
		return "", decimal.Zero, err
	}
	delta, err := basis.reverse(spend, cause, quota)
	if err != nil {
		return "", decimal.Zero, err
	}
	return basis.TradeNo, delta, saveReferralBasisTx(tx, spend.Id, basis)
}

func referralRefundSpendTx(tx *gorm.DB, refund model.AdtyOperatingPrincipalEvent, key string) (*model.AdtyOperatingPrincipalEvent, error) {
	if strings.HasPrefix(key, "violation:") {
		return nil, nil // moderation fees never earned commission
	}
	var spend model.AdtyOperatingPrincipalEvent
	res := tx.Where("event_type = ? AND operation_key = ? AND direction = 'spend' AND user_id = ? AND site_id = ?", model.AdtyPrincipalEventTypeConsume, key, refund.UserId, refund.SiteId).Take(&spend)
	if errors.Is(res.Error, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("%w: refund event %d original charge %s: %w", errReferralRefundNeedsReview, refund.Id, key, res.Error)
	}
	if res.Error != nil {
		return nil, fmt.Errorf("refund event %d original charge %s: %w", refund.Id, key, res.Error)
	}
	return &spend, nil
}

func loadReferralSpendBasisTx(tx *gorm.DB, spend model.AdtyOperatingPrincipalEvent) (referralSpendBasis, error) {
	if spend.Metadata == "" {
		return historicalReferralBasisTx(tx, spend)
	}
	var basis referralSpendBasis
	err := common.UnmarshalJsonStr(spend.Metadata, &basis)
	// Older zero-rate and team-excluded postings stored only {"gross":"0"}.
	// The immutable consumption still proves their finite refund basis.
	if err == nil && basis.Quota == 0 && basis.Gross.IsZero() && basis.ExternalReversed == 0 && basis.ExternalAbsorbed == 0 {
		basis.Quota = spend.Quota
	}
	return basis, err
}

func (basis *referralSpendBasis) reverse(spend model.AdtyOperatingPrincipalEvent, cause model.ReferralReversalCause, quota int64) (decimal.Decimal, error) {
	if cause != model.ReferralReversalSettledConsumeRefund && cause != model.ReferralReversalVerifiedProvider {
		return decimal.Zero, fmt.Errorf("unsupported referral reversal cause %q", cause)
	}
	if basis.Quota <= 0 || basis.Returned < 0 || basis.Returned > basis.Quota || basis.ExternalAbsorbed < 0 ||
		basis.ExternalReversed < basis.ExternalAbsorbed || basis.ExternalReversed-basis.ExternalAbsorbed > basis.Quota-basis.Returned || quota <= 0 {
		return decimal.Zero, fmt.Errorf("refund exceeds commission basis of charge %d", spend.Id)
	}
	alreadyReversed := basis.Returned + basis.ExternalReversed - basis.ExternalAbsorbed
	if quota > basis.Quota-alreadyReversed {
		return decimal.Zero, fmt.Errorf("refund exceeds commission basis of charge %d", spend.Id)
	}
	var delta decimal.Decimal
	if spend.Settled {
		scale := int32(8)
		if spend.SiteId == 0 {
			scale = 6
		}
		total := func(q int64) decimal.Decimal {
			return basis.Gross.Mul(decimal.NewFromInt(q)).DivRound(decimal.NewFromInt(basis.Quota), scale)
		}
		delta = total(alreadyReversed + quota).Sub(total(alreadyReversed))
	}
	if cause == model.ReferralReversalVerifiedProvider {
		basis.ExternalReversed += quota
	} else {
		basis.Returned += quota
	}
	return delta, nil
}

// Old postings encode their sorted event IDs in the trade number. Accept an
// exact batch match and leave ambiguous split batches pending for review.
func historicalReferralBasisTx(tx *gorm.DB, spend model.AdtyOperatingPrincipalEvent) (referralSpendBasis, error) {
	basis := referralSpendBasis{Quota: spend.Quota}
	scope := tx.Model(&model.ReferralCommission{}).Where("site_id = ? AND invitee_user_id = ? AND hour_slot = ?", spend.SiteId, spend.UserId, spend.HourSlot)
	if spend.SiteId == 0 {
		scope = scope.Where("program_kind IN ('', ?) AND source_type = ?", model.ReferralProgramMain, model.ReferralSourceConsume)
	} else {
		scope = scope.Where("program_kind = ?", model.ReferralProgramSiteInvite)
	}
	var rows []model.ReferralCommission
	if err := scope.Order("id ASC").Find(&rows).Error; err != nil || len(rows) == 0 {
		return basis, err
	}
	var group []model.AdtyOperatingPrincipalEvent
	if err := tx.Where("event_type = ? AND site_id = ? AND user_id = ? AND settled = ? AND hour_slot = ?", model.AdtyPrincipalEventTypeConsume, spend.SiteId, spend.UserId, true, spend.HourSlot).Order("id ASC").Find(&group).Error; err != nil {
		return basis, err
	}
	for _, candidates := range [][]model.AdtyOperatingPrincipalEvent{{spend}, group} {
		var batch referralConsumeBatch
		before := decimal.Zero
		mixed := false
		for _, e := range candidates {
			batch.add(e)
			mixed = mixed || e.AmountUSD.IsNegative()
			if e.Id < spend.Id {
				before = before.Add(e.AmountUSD)
			}
		}
		hash := adtyHourlyInt64BatchHash(batch.ids)
		trade := fmt.Sprintf("consume:%s:u%d:%s", spend.HourSlot, spend.UserId, hash)
		if spend.SiteId > 0 {
			trade = adtySiteInviteConsumeTradeNo(spend.HourSlot, spend.SiteId, spend.UserId, hash)
		}
		for _, row := range rows {
			if row.SourceTradeNo != trade || !row.BaseAmount.Equal(batch.base) {
				continue
			}
			if mixed {
				return basis, fmt.Errorf("%w: original charge %d historical posting includes unallocated refunds", errReferralRefundNeedsReview, spend.Id)
			}
			basis.TradeNo = trade
			if row.Status == model.ReferralCommissionStatusVoid && !row.OffsetAppliedUSD.IsPositive() {
				return basis, nil
			}
			fraction, scale := row.Rate, int32(8)
			if spend.SiteId == 0 {
				fraction, scale = fraction.Shift(-2), 6
			}
			for _, prior := range rows {
				if prior.Id >= row.Id {
					break
				}
				if prior.Rate.Equal(row.Rate) {
					before = before.Add(prior.BaseAmount)
				}
			}
			basis.Gross = before.Add(spend.AmountUSD).Mul(fraction).Round(scale).Sub(before.Mul(fraction).Round(scale))
			return basis, nil
		}
	}
	return basis, fmt.Errorf("%w: original charge %d has no matching commission batch", errReferralRefundNeedsReview, spend.Id)
}

// owner is the main affiliate ID or the subsite inviter user ID.
func referralRefundHistoryTx(tx *gorm.DB, siteID, owner, invitee int) ([]model.ReferralCommission, error) {
	q := tx.Where("invitee_user_id = ? AND (status <> ? OR offset_applied_usd > 0)", invitee, model.ReferralCommissionStatusVoid)
	if siteID == 0 {
		q = q.Where("program_kind IN ('', ?) AND source_type = ? AND affiliate_id = ?", model.ReferralProgramMain, model.ReferralSourceConsume, owner)
	} else {
		q = q.Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ?", model.ReferralProgramSiteInvite, siteID, owner)
	}
	var rows []model.ReferralCommission
	err := q.Order("id ASC").Find(&rows).Error
	return rows, err
}

func referralRefundCap(rows []model.ReferralCommission, siteID int) decimal.Decimal {
	var cap decimal.Decimal
	for _, row := range rows {
		var available decimal.Decimal
		if row.Status != model.ReferralCommissionStatusVoid && row.Status != model.ReferralCommissionStatusClawedBack {
			net := row.CommissionAmount
			if siteID != 0 {
				net = net.Sub(row.ClawedUSD)
			}
			available = decimal.Max(decimal.Zero, net)
		}
		available = available.Add(decimal.Max(decimal.Zero, row.OffsetAppliedUSD))
		if external := row.ExternalReversal.Data; external != nil {
			// Book reductions and restored debt already reduce this cap through
			// the cash balance and TotalNegativeUSD respectively.
			unreflected := external.TotalUSD.Sub(external.BookReducedUSD).Sub(external.DebtUSD)
			available = available.Sub(decimal.Max(decimal.Zero, unreflected))
		}
		cap = cap.Add(decimal.Max(decimal.Zero, available))
	}
	return cap
}

// Resolve an unlinked refund's rate only after prior and precisely attributable
// returns have been deducted. A fully exhausted relationship needs no rate.
func unlinkedReferralRefundRate(rows []model.ReferralCommission, rate decimal.Decimal, ids []int64) (decimal.Decimal, error) {
	for _, row := range rows {
		if row.Rate.IsPositive() {
			if rate.IsPositive() && !rate.Equal(row.Rate) {
				return decimal.Zero, fmt.Errorf("%w: refund batch %v has multiple historical commission rates and no allocation evidence", errReferralRefundNeedsReview, ids)
			}
			rate = row.Rate
		}
	}
	if !rate.IsPositive() {
		return decimal.Zero, fmt.Errorf("%w: refund batch %v missing historical commission rate", errReferralRefundNeedsReview, ids)
	}
	return rate, nil
}

// Collect only fully accounted source allocations. Zero-commission spends may
// have no stored return counter, including those settled before this upgrade.
func returnedTeamReferralQuotaTx(tx *gorm.DB, siteID, userID int, allocated []int64) (map[string]decimal.Decimal, error) {
	query := tx.Where("event_type = ? AND site_id = ? AND user_id = ? AND direction = 'refund' AND quota < 0",
		model.AdtyPrincipalEventTypeConsume, siteID, userID)
	pending := make(map[int64]bool, len(allocated))
	for _, id := range allocated {
		pending[id] = true
	}
	if len(pending) == 0 {
		query = query.Where("settled = ?", true)
	}
	returned := make(map[string]decimal.Decimal)
	var refunds []model.AdtyOperatingPrincipalEvent
	err := query.FindInBatches(&refunds, 100, func(_ *gorm.DB, _ int) error {
		for _, refund := range refunds {
			if !refund.Settled && !pending[refund.Id] {
				continue
			}
			sources, err := referralRefundOriginsTx(tx, refund)
			if errors.Is(err, errReferralRefundNeedsReview) {
				continue // An ambiguous historical refund proves no charge was returned.
			}
			if err != nil {
				return err
			}
			unallocated := refund.Quota
			for _, quota := range sources {
				if quota <= 0 || unallocated > -quota {
					return fmt.Errorf("%w: inconsistent source quantities for refund %d", errReferralRefundNeedsReview, refund.Id)
				}
				unallocated += quota
			}
			if unallocated != 0 {
				continue
			}
			for key, quota := range sources {
				returned[key] = returned[key].Add(decimal.NewFromInt(quota))
			}
		}
		return nil
	}).Error
	return returned, err
}

// An unlinked refund may use the historical rate only if none of its possible
// original charges lost commission eligibility at team entry.
func checkTeamRefundOriginsTx(tx *gorm.DB, siteID, inviterID, inviteeID int, batch *referralConsumeBatch, allocated ...int64) error {
	if batch.latestUnlinkedUS == 0 {
		return nil
	}
	cutoff, err := teamReferralCutoff(tx, inviterID, inviteeID)
	if err != nil || cutoff == 0 || batch.latestUnlinkedUS < cutoff {
		return err
	}
	delivery, err := referralDeliveryTimeTx(tx)
	if err != nil {
		return err
	}
	// A later reservation cannot be the original charge. An earlier reservation
	// that had no successful delivery before entry can be, even for async work.
	candidates := tx.Table("adty_operating_principal_events AS e").
		Where("e.event_type = ? AND e.site_id = ? AND e.user_id = ? AND e.direction = 'spend' AND e.quota > 0", model.AdtyPrincipalEventTypeConsume, siteID, inviteeID).
		Where(referralPrincipalClock+" <= ?", batch.latestUnlinkedUS).
		Where("? NOT BETWEEN 1 AND ?", delivery, cutoff-1)
	var spends []model.AdtyOperatingPrincipalEvent
	var returned map[string]decimal.Decimal
	return candidates.FindInBatches(&spends, 100, func(_ *gorm.DB, _ int) error {
		if returned == nil {
			returned, err = returnedTeamReferralQuotaTx(tx, siteID, inviteeID, allocated)
			if err != nil {
				return err
			}
		}
		for _, spend := range spends {
			if returned[spend.OperationKey].Equal(decimal.NewFromInt(spend.Quota)) {
				continue
			}
			if spend.Settled {
				// A legacy posting may prove that this charge actually earned
				// the same historical rate despite its effective delivery date.
				basis, err := loadReferralSpendBasisTx(tx, spend)
				if err != nil {
					return err
				}
				if basis.Gross.IsPositive() {
					continue
				}
			}
			return fmt.Errorf("%w: refund batch %v may return charge %d excluded by team entry", errReferralRefundNeedsReview, batch.ids, spend.Id)
		}
		return nil
	}).Error
}
