package service

import (
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrAdtyOperatingWalletHidden         = errors.New("operating wallet hidden from site owner")
	ErrAdtySiteWalletInvalidKind         = errors.New("invalid site wallet kind")
	ErrAdtySiteWalletInvalidOperation    = errors.New("invalid site wallet operation")
	ErrAdtySiteWalletInsufficient        = errors.New("insufficient site wallet funds")
	ErrAdtySiteWalletIdempotencyConflict = errors.New("site wallet idempotency key reused for a different operation")
	ErrAdtySiteTierInvalid               = errors.New("invalid site tier")
	ErrAdtySiteTierNotFound              = errors.New("site tier not found")
	ErrAdtySiteTierMode                  = errors.New("invalid site tier mode")
	ErrAdtySiteWalletIdempotencyKey      = errors.New("site wallet idempotency key is required")
)

type AdtySiteWalletChange struct {
	hourlySpread                  *hourlySpreadPosting
	Type                          string
	RefType                       string
	RefID                         string
	Reason                        string
	OperatorID                    int
	AccountID                     int
	IdempotencyKey                string
	AllowOverdraft                bool
	AllowOperatingShortfallReview bool
	OpenMarginCycle               bool
	MarginExcessOnly              bool
	SkipMarginCycleCheck          bool
	CycleTier                     decimal.Decimal
	ReleaseCycleUsed              decimal.Decimal
	HoldDelta                     decimal.Decimal
	GiftOperationID               string
	GiftQuotaDelta                int64
	transferredSpreadDebits       []model.AdtySpreadMaturity
	OnAudit                       func(model.AuditLog)
	AfterWalletUpdateTx           func(*gorm.DB) error
}

// AdtyOwnerFundingSplit records the earnings-first + excess-margin breakdown
// of one site-owner-funded operation.
type AdtyOwnerFundingSplit struct {
	EarningsUSD decimal.Decimal `json:"earnings_usd"`
	MarginUSD   decimal.Decimal `json:"margin_usd"`
	TotalUSD    decimal.Decimal `json:"total_usd"`
}

func (s AdtyOwnerFundingSplit) SourceKind() string {
	switch {
	case s.EarningsUSD.IsPositive() && s.MarginUSD.IsPositive():
		return model.AdtyVoucherSourceMixed
	case s.MarginUSD.IsPositive():
		return model.AdtyVoucherSourceMargin
	default:
		return model.AdtyVoucherSourceEarnings
	}
}

func adtySiteWalletKinds() []string {
	return []string{model.AdtySiteWalletOperating, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin}
}

func validAdtySiteWalletKind(kind string) bool {
	for _, candidate := range adtySiteWalletKinds() {
		if kind == candidate {
			return true
		}
	}
	return false
}

func ensureAdtySiteWalletsTx(tx *gorm.DB, siteID int) error {
	if siteID <= 0 {
		return ErrAdtySiteNotFound
	}
	var count int64
	if err := tx.Model(&model.AdtySite{}).Where("id = ?", siteID).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return ErrAdtySiteNotFound
	}
	rows := make([]model.AdtySiteWallet, 0, len(adtySiteWalletKinds()))
	for _, kind := range adtySiteWalletKinds() {
		rows = append(rows, model.AdtySiteWallet{SiteId: siteID, Kind: kind, Currency: "USD"})
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}

// EnsureAdtySiteWallets creates the three site wallets and is safe to call for
// both newly created sites and sites upgraded from an older schema.
func EnsureAdtySiteWallets(siteID int) error {
	return model.DB.Transaction(func(tx *gorm.DB) error { return ensureAdtySiteWalletsTx(tx, siteID) })
}

// ListAdtySiteWallets returns all three wallets without creating financial
// state during a read. Sites predating the wallet migration show zero balances
// until a real business operation initializes their wallets.
func ListAdtySiteWallets(siteID int) ([]model.AdtySiteWallet, error) {
	if _, err := GetAdtySite(siteID); err != nil {
		return nil, err
	}
	var stored []model.AdtySiteWallet
	if err := model.DB.Where("domain = ? AND site_id = ?", model.AdtyAccountDomainSiteOwner, siteID).Find(&stored).Error; err != nil {
		return nil, err
	}
	byKind := make(map[string]model.AdtySiteWallet, len(stored))
	for _, wallet := range stored {
		byKind[wallet.Kind] = wallet
	}
	wallets := make([]model.AdtySiteWallet, 0, len(adtySiteWalletKinds()))
	for _, kind := range adtySiteWalletKinds() {
		wallet, found := byKind[kind]
		if !found {
			wallet = model.AdtySiteWallet{SiteId: siteID, Kind: kind, Currency: "USD"}
		}
		if kind == model.AdtySiteWalletMargin && !wallet.RequiredBalance.IsPositive() {
			if floor, floorErr := adtyMarginRequiredFloorTx(model.DB, siteID, &wallet); floorErr == nil && floor.IsPositive() {
				wallet.RequiredBalance = floor
			}
		}
		wallets = append(wallets, wallet)
	}
	return wallets, nil
}

// ListAdtySiteWalletLedger always applies the server-selected site boundary,
// including to the total count. An empty kind selects all three wallets.
func ListAdtySiteWalletLedger(siteID int, kind string, offset, limit int) ([]model.AdtySiteWalletLedger, int64, error) {
	return listAdtySiteWalletLedger(siteID, kind, offset, limit, false)
}

// ListAdtyOwnerSiteWalletLedger is the site-owner projection. The operating
// wallet remains in the database and in Root responses.
func ListAdtyOwnerSiteWalletLedger(siteID int, kind string, offset, limit int) ([]model.AdtySiteWalletLedger, int64, error) {
	if kind == model.AdtySiteWalletOperating {
		return nil, 0, ErrAdtyOperatingWalletHidden
	}
	if err := ReviewAdtyPooledSiteFinance(model.DB, siteID); err != nil {
		return nil, 0, err
	}
	return listAdtySiteWalletLedger(siteID, kind, offset, limit, true)
}

func listAdtySiteWalletLedger(siteID int, kind string, offset, limit int, hideOperating bool) ([]model.AdtySiteWalletLedger, int64, error) {
	if kind != "" && !validAdtySiteWalletKind(kind) {
		return nil, 0, ErrAdtySiteWalletInvalidKind
	}
	if offset < 0 || limit <= 0 {
		return nil, 0, ErrAdtySiteWalletInvalidOperation
	}
	if _, err := GetAdtySite(siteID); err != nil {
		return nil, 0, err
	}
	query := model.DB.Model(&model.AdtySiteWalletLedger{}).Where("domain = ? AND site_id = ?", model.AdtyAccountDomainSiteOwner, siteID)
	if kind != "" {
		query = query.Where("wallet_kind = ?", kind)
	} else if hideOperating {
		query = query.Where("wallet_kind <> ?", model.AdtySiteWalletOperating)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	items := make([]model.AdtySiteWalletLedger, 0)
	err := query.Order("id DESC").Offset(offset).Limit(min(limit, 100)).Find(&items).Error
	return items, total, err
}

func sameAdtySiteWalletOperation(entry *model.AdtySiteWalletLedger, siteID int, kind string, delta decimal.Decimal, change AdtySiteWalletChange) bool {
	return entry.SiteId == siteID && entry.WalletKind == kind && entry.Delta.Equal(delta) && entry.HoldDelta.Equal(change.HoldDelta) && entry.Type == change.Type &&
		entry.RefType == change.RefType && entry.RefId == change.RefID && entry.Reason == change.Reason &&
		entry.OperatorId == change.OperatorID && entry.AllowOverdraft == change.AllowOverdraft
}

// Wallet amounts must be exactly representable by the shared decimal(28,8)
// columns; otherwise some databases silently round and others reject writes.
func validAdtySiteWalletAmount(amount decimal.Decimal) bool {
	return amount.Equal(amount.Truncate(8)) && amount.Abs().LessThan(decimal.New(1, 20))
}

// preLockAdtySiteWalletsTx ensures site wallets exist and locks the requested
// wallet kinds in canonical order (earnings -> margin -> operating) to prevent
// cross-transaction AB-BA deadlocks.
func preLockAdtySiteWalletsTx(tx *gorm.DB, siteID int, kinds ...string) error {
	if tx == nil || siteID <= 0 || len(kinds) == 0 {
		return nil
	}
	hasWalletTable, err := model.AdtyTableExists(tx, &model.AdtySiteWallet{})
	if err != nil {
		return err
	}
	if !hasWalletTable {
		return nil
	}
	if err := ensureAdtySiteWalletsTx(tx, siteID); err != nil {
		return err
	}
	want := make(map[string]struct{}, len(kinds))
	for _, k := range kinds {
		want[k] = struct{}{}
	}
	for _, kind := range []string{model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin, model.AdtySiteWalletOperating} {
		if _, ok := want[kind]; !ok {
			continue
		}
		var w model.AdtySiteWallet
		if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", siteID, kind).First(&w).Error; err != nil {
			return err
		}
	}
	return nil
}

func applyAdtySiteWalletChangeTx(tx *gorm.DB, siteID int, kind string, delta decimal.Decimal, change AdtySiteWalletChange) (*model.AdtySiteWalletLedger, error) {
	if (delta.IsZero() && change.HoldDelta.IsZero() && change.hourlySpread == nil) || (!delta.IsZero() && !validAdtySiteWalletAmount(delta)) || (!change.HoldDelta.IsZero() && !validAdtySiteWalletAmount(change.HoldDelta)) {
		return nil, ErrAdtySiteWalletInvalidOperation
	}
	var existing model.AdtySiteWalletLedger
	lookup := tx.Where("idempotency_key = ?", change.IdempotencyKey).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected > 0 {
		if !sameAdtySiteWalletOperation(&existing, siteID, kind, delta, change) {
			return nil, ErrAdtySiteWalletIdempotencyConflict
		}
		return &existing, nil
	}
	accountID := change.AccountID
	if accountID == 0 && kind != model.AdtySiteWalletOperating && !change.AllowOperatingShortfallReview && siteID > 0 {
		hasSites, tblErr := model.AdtyTableExists(tx, &model.AdtySite{})
		if tblErr != nil {
			return nil, tblErr
		}
		if hasSites {
			var ownerID int
			if err := tx.Model(&model.AdtySite{}).Select("owner_user_id").Where("id = ?", siteID).Limit(1).Scan(&ownerID).Error; err != nil {
				return nil, err
			}
			accountID = ownerID
		}
	}
	if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
		SiteID:                        siteID,
		AccountID:                     accountID,
		OrderRef:                      change.RefID,
		AllowOperatingShortfallReview: change.AllowOperatingShortfallReview,
	}); err != nil {
		return nil, err
	}
	if err := ensureAdtySiteWalletsTx(tx, siteID); err != nil {
		return nil, err
	}
	var wallet model.AdtySiteWallet
	if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", siteID, kind).First(&wallet).Error; err != nil {
		return nil, err
	}
	// Another request may have committed this operation while this one
	// waited for the wallet lock. Recheck before testing the new balance;
	// a successful debit replay must still succeed when funds are now zero.
	// A locking read also sees current committed rows under MySQL's
	// repeatable-read isolation instead of the initial lookup snapshot.
	lookup = model.AdtyLockForUpdate(tx).Where("idempotency_key = ?", change.IdempotencyKey).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected > 0 {
		if !sameAdtySiteWalletOperation(&existing, siteID, kind, delta, change) {
			return nil, ErrAdtySiteWalletIdempotencyConflict
		}
		return &existing, nil
	}
	if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
		SiteID:                        siteID,
		AccountID:                     accountID,
		OrderRef:                      change.RefID,
		AllowOperatingShortfallReview: change.AllowOperatingShortfallReview,
	}); err != nil {
		return nil, err
	}
	// Personal withdrawals and transfers may use only this owner's share
	// of a historical site's earnings. The wallet lock serializes every hold.
	posted := tx.NowFunc()
	if kind == model.AdtySiteWalletEarnings && (change.Type == "earning_withdraw_freeze" || change.Type == ownerTransfer || change.Type == "earning_to_margin" || change.Type == "voucher_freeze" || change.Type == "owner_customer_balance" || change.Type == "owner_team_balance" || change.Type == "staff_balance" || change.Type == "financial_adjustment" || change.Type == "gift_reserve" || change.Type == "commission_freeze") {
		ownerID := change.OperatorID
		if ownerID == 0 && change.Type == "gift_reserve" && strings.TrimSpace(change.RefID) != "" {
			var order model.PaymentOrder
			res := tx.Where("site_id = ? AND trade_no = ?", siteID, change.RefID).Limit(1).Find(&order)
			if res.Error != nil {
				return nil, res.Error
			}
			if res.RowsAffected > 0 {
				var err error
				ownerID, err = model.ResolveAdtySiteFinancialOwnerTx(tx, siteID, order.SiteOwnerUserId)
				if err != nil {
					return nil, err
				}
			}
		}
		if ownerID == 0 {
			var err error
			ownerID, err = model.CurrentAdtySiteFinancialOwnerTx(tx, siteID)
			if err != nil {
				return nil, err
			}
		}
		available, _, err := ownerEarningsWalletTx(tx, siteID, ownerID, &wallet)
		if err != nil {
			return nil, err
		}
		if change.Type == "earning_withdraw_freeze" {
			maturing, _ := siteSpreadMaturity(&wallet, available, posted.Unix())
			available = available.Sub(maturing)
		}
		if available.LessThan(change.HoldDelta.Sub(delta)) {
			return nil, ErrAdtySiteWalletInsufficient
		}
	}
	before := wallet.Balance
	after := before.Add(delta)
	frozenAfter := wallet.FrozenUSD
	excessFrozenAfter := wallet.ExcessFrozenUSD
	if kind == model.AdtySiteWalletMargin && change.MarginExcessOnly {
		excessFrozenAfter = excessFrozenAfter.Add(change.HoldDelta)
	} else {
		frozenAfter = frozenAfter.Add(change.HoldDelta)
	}
	if !validAdtySiteWalletAmount(after) || frozenAfter.IsNegative() || !validAdtySiteWalletAmount(frozenAfter) ||
		excessFrozenAfter.IsNegative() || !validAdtySiteWalletAmount(excessFrozenAfter) {
		return nil, ErrAdtySiteWalletInvalidOperation
	}
	totalFrozenAfter := frozenAfter.Add(excessFrozenAfter)
	cycleUsed := wallet.CycleUsedUSD
	cycleTier := wallet.CycleTierUSD
	cycleCarryFrozen := wallet.CycleCarryFrozenUSD
	if kind == model.AdtySiteWalletMargin && change.SkipMarginCycleCheck {
		// GAP-P1-12 / R7-P1-02: Archived (closed) site one-shot full margin refund and
		// closed-site invite commission coverage are exempt from the 0.1T floor and 0.9T
		// cycle draw cap, while still strictly preventing negative balance, balance < frozen,
		// or bypassing cross-bucket PendingNegativeUSD.
		netNewUse := change.HoldDelta.Sub(delta)
		if netNewUse.IsPositive() {
			if after.IsNegative() || after.Sub(totalFrozenAfter).IsNegative() {
				return nil, ErrAdtySiteWalletInsufficient
			}
			if !change.AllowOverdraft {
				uncoveredNeg, negErr := adtyMarginUncoveredNegativeTx(tx, siteID, true)
				if negErr != nil {
					return nil, negErr
				}
				if after.Sub(totalFrozenAfter).Sub(uncoveredNeg).IsNegative() {
					return nil, ErrAdtySiteWalletInsufficient
				}
			}
		}
		if after.IsNegative() {
			return nil, ErrAdtySiteWalletInsufficient
		}
	} else if kind == model.AdtySiteWalletMargin && change.MarginExcessOnly {
		// Excess-margin funding (owner manual customer/team balance top-up,
		// approved staff balance increase, and site vouchers) preserves 100%
		// of the site level's required margin floor while allowing 100% of
		// excess balance above that floor without consuming the 90% gift/commission cycle.
		netNewUse := change.HoldDelta.Sub(delta)
		if netNewUse.IsPositive() {
			if after.IsNegative() || after.Sub(totalFrozenAfter).IsNegative() {
				return nil, ErrAdtySiteWalletInsufficient
			}
			if !change.AllowOverdraft {
				floor, err := adtyMarginExcessFloorTx(tx, siteID, &wallet)
				if err != nil {
					return nil, err
				}
				uncoveredNeg, err := adtyMarginUncoveredNegativeTx(tx, siteID, true)
				if err != nil {
					return nil, err
				}
				if after.Sub(totalFrozenAfter).Sub(uncoveredNeg).LessThan(floor) {
					return nil, ErrAdtySiteWalletInsufficient
				}
			}
		}
	} else {
		minimum := decimal.Zero
		if kind == model.AdtySiteWalletMargin {
			minimum = wallet.RequiredBalance
			if wallet.CycleTierUSD.IsPositive() {
				minimum = wallet.CycleTierUSD.Sub(AdtyMarginCycleLimit(wallet.CycleTierUSD))
			}
		}
		netNewUse := change.HoldDelta.Sub(delta)
		uncoveredNeg := decimal.Zero
		uncoveredLoaded := false
		loadUncoveredNeg := func() (decimal.Decimal, error) {
			if uncoveredLoaded {
				return uncoveredNeg, nil
			}
			v, err := adtyMarginUncoveredNegativeTx(tx, siteID, true)
			if err != nil {
				return decimal.Zero, err
			}
			uncoveredNeg = v
			uncoveredLoaded = true
			return uncoveredNeg, nil
		}
		if (delta.IsNegative() || change.HoldDelta.IsPositive()) && (kind == model.AdtySiteWalletOperating || !change.AllowOverdraft) {
			// R4-011: For non-operating wallets (earnings/margin), settling an already-reserved
			// hold (delta < 0, HoldDelta <= delta, netNewUse <= 0) does not reduce free balance
			// and must still succeed even when prior AllowOverdraft settlements left Balance < FrozenUSD.
			// Operating wallets remain strictly non-negative per DEC-004.
			if kind == model.AdtySiteWalletOperating || netNewUse.IsPositive() {
				if after.IsNegative() || after.Sub(totalFrozenAfter).IsNegative() {
					return nil, ErrAdtySiteWalletInsufficient
				}
			}
			if netNewUse.IsPositive() {
				effectiveAfter := after.Sub(totalFrozenAfter)
				if kind == model.AdtySiteWalletMargin && !change.AllowOverdraft {
					neg, err := loadUncoveredNeg()
					if err != nil {
						return nil, err
					}
					effectiveAfter = effectiveAfter.Sub(neg)
				}
				if effectiveAfter.LessThan(minimum) {
					return nil, ErrAdtySiteWalletInsufficient
				}
			}
		}
		hasActiveMarginCycle := cycleTier.IsPositive() || wallet.CycleNumber > 0 || wallet.CycleCarryFrozenUSD.IsPositive()
		if kind == model.AdtySiteWalletMargin && delta.IsNegative() && hasActiveMarginCycle && !change.AllowOverdraft {
			newDraw := delta.Abs()
			if change.HoldDelta.IsNegative() {
				consumed := decimal.Min(change.HoldDelta.Abs(), newDraw)
				newDraw = newDraw.Sub(consumed)
			}
			if newDraw.IsPositive() {
				neg, err := loadUncoveredNeg()
				if err != nil {
					return nil, err
				}
				allowed := AdtyMarginNewDraw(AdtyMarginDrawInput{
					TierUSD: cycleTier, Balance: before, Used: cycleUsed, Frozen: wallet.FrozenUSD, ExcessFrozen: wallet.ExcessFrozenUSD, UncoveredNegative: neg,
				})
				if newDraw.GreaterThan(allowed) {
					return nil, ErrAdtySiteWalletInsufficient
				}
			}
			cycleUsed = cycleUsed.Add(delta.Abs())
		}
		if kind == model.AdtySiteWalletMargin && delta.IsZero() && change.HoldDelta.IsPositive() && hasActiveMarginCycle && !change.AllowOverdraft {
			neg, err := loadUncoveredNeg()
			if err != nil {
				return nil, err
			}
			allowed := AdtyMarginNewDraw(AdtyMarginDrawInput{
				TierUSD: cycleTier, Balance: before, Used: cycleUsed, Frozen: wallet.FrozenUSD, ExcessFrozen: wallet.ExcessFrozenUSD, UncoveredNegative: neg,
			})
			if change.HoldDelta.GreaterThan(allowed) {
				return nil, ErrAdtySiteWalletInsufficient
			}
		}
	}
	cycleAccumBefore := wallet.CycleExternalTopupAccumUSD
	cycleAccum := wallet.CycleExternalTopupAccumUSD
	openedNewCycle := false
	targetTierBeforeAfterUpdate := decimal.Zero
	var backfillRequired *decimal.Decimal
	if kind == model.AdtySiteWalletMargin && delta.IsPositive() && change.OpenMarginCycle {
		// RequiredBalance is updated by tier assignment/configuration under
		// this same wallet lock. Never use a controller's earlier tier read.
		// For legacy sites whose wallet row was just created with required_balance=0,
		// backfill from the site's current tier deposit floor so the new cycle tier
		// is never silently opened at $0 (R6-18).
		targetTier := wallet.RequiredBalance
		if change.CycleTier.IsPositive() {
			targetTier = change.CycleTier
		}
		if !targetTier.IsPositive() {
			floor, err := adtyMarginRequiredFloorTx(tx, siteID, &wallet)
			if err != nil {
				return nil, err
			}
			if floor.IsPositive() {
				targetTier = floor
				backfillRequired = &floor
			}
		}
		targetTierBeforeAfterUpdate = targetTier
		resetBasis := adtyMarginCycleResetBasis(wallet, targetTier)
		if wallet.CycleTierUSD.IsPositive() {
			// GAP-P1-08: Accumulate qualified margin top-ups within the cycle and only
			// reset CycleUsedUSD / open a new cycle once cumulative top-ups reach >= 0.1*T.
			cycleAccum = cycleAccum.Add(delta)
			threshold := resetBasis.Mul(decimal.RequireFromString("0.1"))
			if cycleAccum.GreaterThanOrEqual(threshold) {
				openedNewCycle = true
				cycleTier = targetTier
				cycleUsed = decimal.Zero
				cycleAccum = decimal.Zero
			}
		} else if targetTier.IsPositive() {
			// GAP-P1-08: Zero-tier (or initial) upgrade into a positive tier opens a cycle
			// once cumulative qualified top-ups reach >= 0.1*T_current OR (for an initial
			// never-opened cycle) post-topup free net balance reaches >= T_current.
			cycleAccum = cycleAccum.Add(delta)
			threshold := resetBasis.Mul(decimal.RequireFromString("0.1"))
			netFreeAfter := after.Sub(frozenAfter).Sub(excessFrozenAfter)
			if cycleAccum.GreaterThanOrEqual(threshold) || (wallet.CycleNumber == 0 && netFreeAfter.GreaterThanOrEqual(targetTier)) {
				openedNewCycle = true
				cycleTier = targetTier
				cycleUsed = decimal.Zero
				cycleAccum = decimal.Zero
			}
		} else {
			cycleTier = decimal.Zero
			cycleAccum = cycleAccum.Add(delta)
		}
	}
	if kind == model.AdtySiteWalletMargin && !change.MarginExcessOnly && !change.OpenMarginCycle {
		if delta.IsZero() && change.HoldDelta.IsNegative() && cycleCarryFrozen.IsPositive() {
			cycleCarryFrozen = cycleCarryFrozen.Sub(change.HoldDelta.Abs())
			if cycleCarryFrozen.IsNegative() {
				cycleCarryFrozen = decimal.Zero
			}
		}
		if delta.IsPositive() {
			releasedCycleUsed := decimal.Zero
			if change.ReleaseCycleUsed.IsPositive() {
				releasedCycleUsed = decimal.Min(cycleUsed, change.ReleaseCycleUsed)
				cycleUsed = cycleUsed.Sub(releasedCycleUsed)
				if cycleUsed.IsNegative() {
					cycleUsed = decimal.Zero
				}
			}
			if change.HoldDelta.IsZero() && releasedCycleUsed.IsPositive() && cycleCarryFrozen.IsPositive() {
				// Pure cycle-used reversal (e.g. commission_clawback_return) shrinks carried ceiling
				// alongside CycleUsedUSD so no over-cap blind spot remains for the rest of the cycle.
				cycleCarryFrozen = cycleCarryFrozen.Sub(releasedCycleUsed)
				if cycleCarryFrozen.IsNegative() {
					cycleCarryFrozen = decimal.Zero
				}
			} else if change.HoldDelta.IsPositive() {
				// Cross-cycle gift spend refund restores prior-cycle frozen commitment into FrozenUSD
				// beyond any same-cycle ReleaseCycleUsed. Bound by the pre-change legal commitment so
				// a pre-existing over-cap cannot be masked.
				netRestore := change.HoldDelta.Sub(releasedCycleUsed)
				if netRestore.IsPositive() {
					occupiedBefore := wallet.CycleUsedUSD.Add(wallet.FrozenUSD)
					priorCeiling := decimal.Max(AdtyMarginCycleLimit(cycleTier), cycleCarryFrozen)
					legalBefore := decimal.Min(occupiedBefore, priorCeiling)
					cycleCarryFrozen = decimal.Max(cycleCarryFrozen, legalBefore.Add(netRestore))
				}
			}
		}
	}
	updates := map[string]any{
		"balance": after, "frozen_usd": frozenAfter, "excess_frozen_usd": excessFrozenAfter,
		"cycle_tier_usd": cycleTier, "cycle_used_usd": cycleUsed, "cycle_carry_frozen_usd": cycleCarryFrozen,
		"cycle_external_topup_accum_usd": cycleAccum,
	}
	var spreadChanges model.AdtyJSONSlice[model.AdtySpreadMaturity]
	if kind == model.AdtySiteWalletEarnings || kind == model.AdtySiteWalletMargin {
		schedule, moves, err := updateSiteSpreadMaturity(tx, &wallet, delta, change, posted)
		if err != nil {
			return nil, err
		}
		if change.hourlySpread != nil && change.hourlySpread.exactSale == nil && delta.IsZero() && len(moves) == 0 {
			return nil, nil
		}
		if len(wallet.SpreadMaturities) > 0 || len(schedule) > 0 {
			updates["spread_maturities"] = schedule
		}
		spreadChanges = moves
	}
	if backfillRequired != nil {
		updates["required_balance"] = *backfillRequired
	}
	var cycleBefore, cycleAfter *string
	if kind == model.AdtySiteWalletMargin {
		var err error
		cycleBefore, err = snapshotAdtyMarginCycle(wallet)
		if err != nil {
			return nil, err
		}
		current := wallet
		current.Balance, current.FrozenUSD, current.ExcessFrozenUSD = after, frozenAfter, excessFrozenAfter
		current.CycleTierUSD, current.CycleUsedUSD, current.CycleCarryFrozenUSD = cycleTier, cycleUsed, cycleCarryFrozen
		current.CycleExternalTopupAccumUSD = cycleAccum
		if openedNewCycle {
			current.CycleNumber++
			current.CycleStartedAt = time.Now().Unix()
			current.CycleInitialUSD = &after
			current.CycleCarryFrozenUSD = frozenAfter
			updates["cycle_number"] = current.CycleNumber
			updates["cycle_started_at"] = current.CycleStartedAt
			updates["cycle_initial_usd"] = after
			updates["cycle_carry_frozen_usd"] = frozenAfter
		}
		cycleAfter, err = snapshotAdtyMarginCycle(current)
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Model(&model.AdtySiteWallet{}).Where("id = ?", wallet.Id).Updates(updates).Error; err != nil {
		return nil, err
	}
	if change.AfterWalletUpdateTx != nil {
		if err := change.AfterWalletUpdateTx(tx); err != nil {
			return nil, err
		}
		if kind == model.AdtySiteWalletMargin {
			var latest model.AdtySiteWallet
			if err := tx.Where("id = ?", wallet.Id).First(&latest).Error; err != nil {
				return nil, err
			}
			// P1-15: If AfterWalletUpdateTx (e.g. refreshAdtySiteAutoTierTx) upgraded the site
			// to a higher required_balance after this OpenMarginCycle credit, reconcile the
			// margin cycle against the new deposit tier before snapshotting MarginCycleAfter.
			if delta.IsPositive() && change.OpenMarginCycle && latest.RequiredBalance.GreaterThan(targetTierBeforeAfterUpdate) {
				newDeposit := latest.RequiredBalance
				candidateAccum := cycleAccumBefore.Add(delta)
				newThreshold := adtyMarginCycleResetBasis(wallet, newDeposit).Mul(decimal.RequireFromString("0.1"))
				netFreeLatest := latest.Balance.Sub(latest.FrozenUSD).Sub(latest.ExcessFrozenUSD)
				qualifyingMarginLatest := latest.Balance
				qualifiesOpen := candidateAccum.GreaterThanOrEqual(newThreshold) ||
					(!wallet.CycleTierUSD.IsPositive() && wallet.CycleNumber == 0 && netFreeLatest.GreaterThanOrEqual(newDeposit))
				if openedNewCycle {
					if qualifiesOpen {
						if newDeposit.GreaterThan(latest.CycleTierUSD) && qualifyingMarginLatest.GreaterThanOrEqual(newDeposit) {
							if err := tx.Model(&model.AdtySiteWallet{}).Where("id = ?", latest.Id).
								Update("cycle_tier_usd", newDeposit).Error; err != nil {
								return nil, err
							}
							latest.CycleTierUSD = newDeposit
						}
					} else {
						// Do not let a lower-tier >= 0.1*T_low top-up open a freshly reset higher-tier
						// cycle when cumulative top-ups do not satisfy >= 0.1*T_high.
						revertedTier := wallet.CycleTierUSD
						if (wallet.CycleTierUSD.IsPositive() || wallet.CycleNumber > 0) &&
							newDeposit.GreaterThan(revertedTier) &&
							qualifyingMarginLatest.GreaterThanOrEqual(newDeposit) {
							revertedTier = newDeposit
						}
						revertUpdates := map[string]any{
							"cycle_tier_usd":                 revertedTier,
							"cycle_number":                   wallet.CycleNumber,
							"cycle_started_at":               wallet.CycleStartedAt,
							"cycle_initial_usd":              wallet.CycleInitialUSD,
							"cycle_used_usd":                 wallet.CycleUsedUSD,
							"cycle_carry_frozen_usd":         wallet.CycleCarryFrozenUSD,
							"cycle_external_topup_accum_usd": candidateAccum,
						}
						if err := tx.Model(&model.AdtySiteWallet{}).Where("id = ?", latest.Id).Updates(revertUpdates).Error; err != nil {
							return nil, err
						}
						latest.CycleTierUSD = revertedTier
						latest.CycleNumber = wallet.CycleNumber
						latest.CycleStartedAt = wallet.CycleStartedAt
						latest.CycleInitialUSD = wallet.CycleInitialUSD
						latest.CycleUsedUSD = wallet.CycleUsedUSD
						latest.CycleCarryFrozenUSD = wallet.CycleCarryFrozenUSD
						latest.CycleExternalTopupAccumUSD = candidateAccum
					}
				} else {
					alreadyOpenedInAfterUpdate := wallet.CycleNumber == 0 && !wallet.CycleTierUSD.IsPositive() &&
						latest.CycleNumber > 0 && latest.CycleTierUSD.GreaterThanOrEqual(newDeposit)
					if !alreadyOpenedInAfterUpdate {
						if qualifiesOpen {
							nextCycleNum := latest.CycleNumber + 1
							cycleStartedAt := time.Now().Unix()
							initBal := latest.Balance
							if err := tx.Model(&model.AdtySiteWallet{}).Where("id = ?", latest.Id).Updates(map[string]any{
								"cycle_tier_usd":                 newDeposit,
								"cycle_number":                   nextCycleNum,
								"cycle_started_at":               cycleStartedAt,
								"cycle_initial_usd":              initBal,
								"cycle_used_usd":                 decimal.Zero,
								"cycle_carry_frozen_usd":         latest.FrozenUSD,
								"cycle_external_topup_accum_usd": decimal.Zero,
							}).Error; err != nil {
								return nil, err
							}
							latest.CycleTierUSD = newDeposit
							latest.CycleNumber = nextCycleNum
							latest.CycleStartedAt = cycleStartedAt
							latest.CycleInitialUSD = &initBal
							latest.CycleUsedUSD = decimal.Zero
							latest.CycleCarryFrozenUSD = latest.FrozenUSD
							latest.CycleExternalTopupAccumUSD = decimal.Zero
						} else {
							patch := map[string]any{}
							if !latest.CycleExternalTopupAccumUSD.Equal(candidateAccum) {
								patch["cycle_external_topup_accum_usd"] = candidateAccum
								latest.CycleExternalTopupAccumUSD = candidateAccum
							}
							if (latest.CycleTierUSD.IsPositive() || latest.CycleNumber > 0) &&
								newDeposit.GreaterThan(latest.CycleTierUSD) &&
								qualifyingMarginLatest.GreaterThanOrEqual(newDeposit) {
								patch["cycle_tier_usd"] = newDeposit
								latest.CycleTierUSD = newDeposit
							}
							if len(patch) > 0 {
								if err := tx.Model(&model.AdtySiteWallet{}).Where("id = ?", latest.Id).Updates(patch).Error; err != nil {
									return nil, err
								}
							}
						}
					}
				}
			}
			var snapErr error
			cycleAfter, snapErr = snapshotAdtyMarginCycle(latest)
			if snapErr != nil {
				return nil, snapErr
			}
			frozenAfter = latest.FrozenUSD
			cycleUsed = latest.CycleUsedUSD
			cycleTier = latest.CycleTierUSD
		}
	}
	result := &model.AdtySiteWalletLedger{
		SiteId: siteID, WalletId: wallet.Id, WalletKind: kind, Delta: delta, HoldDelta: change.HoldDelta,
		BalanceBefore: before, BalanceAfter: after, Type: change.Type,
		RefType: change.RefType, RefId: change.RefID, Reason: change.Reason,
		OperatorId: change.OperatorID, AllowOverdraft: change.AllowOverdraft, IdempotencyKey: change.IdempotencyKey,
		MarginCycleBefore: cycleBefore, MarginCycleAfter: cycleAfter,
		SpreadMaturities: spreadChanges, CreatedAt: posted.Unix(),
		GiftOperationID: change.GiftOperationID, GiftQuotaDelta: change.GiftQuotaDelta,
	}
	if err := tx.Create(result).Error; err != nil {
		return nil, err
	}
	audit, err := appendAdtyMarginWalletOfficialAuditTx(tx, result, change, wallet.FrozenUSD, frozenAfter, cycleUsed, cycleTier)
	if err != nil {
		return nil, err
	}
	if audit != nil && change.OnAudit != nil {
		change.OnAudit(*audit)
	}
	return result, nil
}

// TransferAdtyEarningToMargin opens a current-target cycle only after the
// earnings debit and the actual margin credit succeed in the same transaction.
func TransferAdtyEarningToMargin(siteID, operator int, amount decimal.Decimal, key string) error {
	if !amount.IsPositive() || strings.TrimSpace(key) == "" {
		return ErrAdtySiteWalletInvalidOperation
	}
	earnKey, marginKey, err := adtyEarningToMarginKeys(siteID, key)
	if err != nil {
		return err
	}
	var committedAudits []model.AuditLog
	var site model.AdtySite
	var tierChanged bool
	var costFactorChanged bool
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		committedAudits = nil
		site = model.AdtySite{}
		tierChanged = false
		costFactorChanged = false
		// Canonical chain-2 lock order:
		// AdtySiteTier (FOR SHARE, code ASC) -> AdtySite (FOR UPDATE) -> earnings -> margin.
		tiers, tierErr := lockReadyAdtySiteTiersForShareTx(tx)
		if tierErr != nil {
			return tierErr
		}
		if err := model.AdtyLockForUpdate(tx).First(&site, siteID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		var existingEarn model.AdtySiteWalletLedger
		earnLookup := tx.Where("idempotency_key = ?", earnKey).Limit(1).Find(&existingEarn)
		if earnLookup.Error != nil {
			return earnLookup.Error
		}
		if earnLookup.RowsAffected == 0 {
			if site.OwnerUserId != operator || site.Status != model.AdtySiteStatusActive {
				return common.NewMessage("Site is not active")
			}
			if site.HasAdtySettlementHold() {
				return ErrAdtySiteSettlementHeld
			}
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: siteID, AccountID: operator}); err != nil {
				return err
			}
		}
		if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
			return err
		}
		debit, err := applyAdtySiteWalletChangeTx(tx, siteID, model.AdtySiteWalletEarnings, amount.Neg(), AdtySiteWalletChange{
			Type: "earning_to_margin", IdempotencyKey: earnKey, OperatorID: operator,
		})
		if err != nil {
			return err
		}
		// A replay returns the existing pair even if Root has since removed
		// the tier; it never opens another cycle or depends on current funds.
		var existing model.AdtySiteWalletLedger
		lookup := tx.Where("idempotency_key = ?", marginKey).Limit(1).Find(&existing)
		if lookup.Error != nil {
			return lookup.Error
		}
		var afterUpdate func(*gorm.DB) error
		if lookup.RowsAffected == 0 {
			var configured int64
			tierQuery := tx.Model(&model.AdtySiteTier{}).Where("code = ?", site.TierCode)
			if site.TierMode != AdtySiteTierModeManual {
				tierQuery = tierQuery.Where("enabled = ?", true)
			}
			if err := tierQuery.Count(&configured).Error; err != nil {
				return err
			}
			// GAP-P1-08 / F-P2-21: Allow zero-margin tiers (DepositUSD == 0) to transfer earnings
			// into margin whenever the site's tier exists and is enabled, or when assigned manually.
			if configured == 0 {
				return common.NewMessage("Margin tier is not configured")
			}
			now := time.Now().Unix()
			afterUpdate = func(innerTx *gorm.DB) error {
				var refreshErr error
				tierChanged, costFactorChanged, refreshErr = refreshAdtySiteAutoTierTx(innerTx, &site, tiers, now)
				return refreshErr
			}
		}
		_, err = applyAdtySiteWalletChangeTx(tx, siteID, model.AdtySiteWalletMargin, amount, AdtySiteWalletChange{
			Type: "earning_to_margin", IdempotencyKey: marginKey, OperatorID: operator,
			OpenMarginCycle:         true,
			transferredSpreadDebits: debit.SpreadMaturities,
			OnAudit: func(ev model.AuditLog) {
				committedAudits = append(committedAudits, ev)
			},
			AfterWalletUpdateTx: afterUpdate,
		})
		return err
	}); err != nil {
		return err
	}
	if len(committedAudits) > 0 {
		DeliverAdtyCommittedAudits(committedAudits)
	}
	if tierChanged {
		InvalidateAdtySiteCache()
		if costFactorChanged {
			adtyNotifySiteCostFactor(&site)
		}
	}
	// 转账已经提交，兑现失败不回滚它；未兑现的仍是 pending。
	if _, err := ResumePendingAdtyGiftFulfillments(siteID); err != nil {
		common.SysLog(common.LogText("gift fulfillment: resume after margin top-up site %d: %s", siteID, err.Error()))
	}
	if err := ResumeAdtySiteInviteCoverage(siteID, time.Now()); err != nil {
		common.SysLog(common.LogText("site invite coverage: resume after margin top-up site %d: %s", siteID, err.Error()))
	}
	return nil
}

// creditAdtySiteMarginByRootInternalTx credits a site's margin wallet inside a
// caller-managed transaction where site is already locked or newly created with
// wallets initialized. It locks wallets in canonical earnings -> margin order,
// enforces idempotency, applies the margin credit, and records the
// margin.root_credit audit intent without opening an outer transaction or
// acquiring out-of-order tier locks.
func creditAdtySiteMarginByRootInternalTx(
	tx *gorm.DB,
	site *model.AdtySite,
	rootUserID int,
	amount decimal.Decimal,
	reason string,
	idempotencyKey string,
	onAudit func(model.AuditLog),
	afterWalletUpdateTx func(*gorm.DB) error,
	clientIP ...string,
) (*model.AdtySiteWalletLedger, *model.AuditLog, bool, error) {
	reason = strings.TrimSpace(reason)
	key := strings.TrimSpace(idempotencyKey)
	if tx == nil || site == nil || site.Id <= 0 || rootUserID <= 0 || !amount.IsPositive() || !validAdtySiteWalletAmount(amount) ||
		reason == "" || utf8.RuneCountInString(reason) > 200 || key == "" || len(key) > 64 {
		return nil, nil, false, ErrAdtySiteWalletInvalidOperation
	}
	siteID := site.Id
	scopedKey := "site:" + strconv.Itoa(siteID) + ":margin-root:" + key
	if len(scopedKey) > 128 {
		return nil, nil, false, ErrAdtySiteWalletIdempotencyKey
	}
	var existing model.AdtySiteWalletLedger
	lookup := tx.Where("idempotency_key = ?", scopedKey).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return nil, nil, false, lookup.Error
	}
	if lookup.RowsAffected > 0 {
		if existing.SiteId != siteID || existing.WalletKind != model.AdtySiteWalletMargin ||
			existing.Type != "margin_root_credit" || !existing.Delta.Equal(amount) || existing.Reason != reason {
			return nil, nil, false, model.ErrAdtyIdempotencyConflict
		}
		return &existing, nil, true, nil
	}
	if site.Status != model.AdtySiteStatusActive {
		return nil, nil, false, common.NewMessage("Site is not active")
	}
	if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
		return nil, nil, false, err
	}
	lookup = model.AdtyLockForUpdate(tx).Where("idempotency_key = ?", scopedKey).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return nil, nil, false, lookup.Error
	}
	if lookup.RowsAffected > 0 {
		if existing.SiteId != siteID || existing.WalletKind != model.AdtySiteWalletMargin ||
			existing.Type != "margin_root_credit" || !existing.Delta.Equal(amount) || existing.Reason != reason {
			return nil, nil, false, model.ErrAdtyIdempotencyConflict
		}
		return &existing, nil, true, nil
	}
	var margin model.AdtySiteWallet
	if err := tx.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, siteID, model.AdtySiteWalletMargin).First(&margin).Error; err != nil {
		return nil, nil, false, err
	}
	if !margin.RequiredBalance.IsPositive() && strings.TrimSpace(site.TierCode) != "" {
		var tier model.AdtySiteTier
		if err := tx.Where("code = ? AND enabled = ?", site.TierCode, true).First(&tier).Error; err == nil && tier.DepositUSD.IsPositive() {
			if err := tx.Model(&margin).Update("required_balance", tier.DepositUSD).Error; err != nil {
				return nil, nil, false, err
			}
			margin.RequiredBalance = tier.DepositUSD
		}
	}
	ledger, err := applyAdtySiteWalletChangeTx(tx, siteID, model.AdtySiteWalletMargin, amount, AdtySiteWalletChange{
		Type:                "margin_root_credit",
		RefType:             "root_margin",
		RefID:               key,
		Reason:              reason,
		OperatorID:          rootUserID,
		AccountID:           site.OwnerUserId,
		IdempotencyKey:      scopedKey,
		OpenMarginCycle:     true,
		OnAudit:             onAudit,
		AfterWalletUpdateTx: afterWalletUpdateTx,
	})
	if err != nil {
		return nil, nil, false, err
	}
	auditEvent, err := recordSiteAuditWithIntentTx(tx, siteID, "margin.root_credit", rootUserID,
		map[string]any{"margin_balance": ledger.BalanceBefore.String()},
		map[string]any{"margin_balance": ledger.BalanceAfter.String(), "amount_usd": amount.String(), "owner_user_id": site.OwnerUserId, "reason": reason, "ledger_id": ledger.Id},
		reason, clientIP...)
	if err != nil {
		return nil, nil, false, err
	}
	return ledger, auditEvent, false, nil
}

func CreditAdtySiteMarginByRootWithAudit(siteID, rootUserID int, amount decimal.Decimal, reason, key string, clientIP ...string) (*model.AdtySiteWalletLedger, string, bool, error) {
	reason = strings.TrimSpace(reason)
	key = strings.TrimSpace(key)
	if siteID <= 0 || rootUserID <= 0 || !amount.IsPositive() || !validAdtySiteWalletAmount(amount) ||
		reason == "" || utf8.RuneCountInString(reason) > 200 || key == "" || len(key) > 64 {
		return nil, "", false, ErrAdtySiteWalletInvalidOperation
	}
	scopedKey := "site:" + strconv.Itoa(siteID) + ":margin-root:" + key
	if len(scopedKey) > 128 {
		return nil, "", false, ErrAdtySiteWalletIdempotencyKey
	}
	var ledger *model.AdtySiteWalletLedger
	var auditEvent *model.AuditLog
	var site model.AdtySite
	var replayed bool
	var tierChanged bool
	var costFactorChanged bool
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		ledger = nil
		auditEvent = nil
		site = model.AdtySite{}
		replayed = false
		tierChanged = false
		costFactorChanged = false
		// Canonical chain-2 lock order:
		// AdtySiteTier (FOR SHARE, code ASC) -> AdtySite (FOR UPDATE) -> earnings -> margin.
		tiers, tierErr := lockReadyAdtySiteTiersForShareTx(tx)
		if tierErr != nil {
			return tierErr
		}
		if err := model.AdtyLockForUpdate(tx).First(&site, siteID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		now := time.Now().Unix()
		var err error
		ledger, auditEvent, replayed, err = creditAdtySiteMarginByRootInternalTx(
			tx, &site, rootUserID, amount, reason, key, nil,
			func(innerTx *gorm.DB) error {
				var refreshErr error
				tierChanged, costFactorChanged, refreshErr = refreshAdtySiteAutoTierTx(innerTx, &site, tiers, now)
				return refreshErr
			},
			clientIP...,
		)
		return err
	}); err != nil {
		return nil, "", false, err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if tierChanged {
		InvalidateAdtySiteCache()
		if costFactorChanged {
			adtyNotifySiteCostFactor(&site)
		}
	}
	if !replayed {
		if _, err := ResumePendingAdtyGiftFulfillments(siteID); err != nil {
			common.SysLog(common.LogText("gift fulfillment: resume after root margin credit site %d: %s", siteID, err.Error()))
		}
		if err := ResumeAdtySiteInviteCoverage(siteID, time.Now()); err != nil {
			common.SysLog(common.LogText("site invite coverage: resume after root margin credit site %d: %s", siteID, err.Error()))
		}
	}
	return ledger, eventID, replayed, nil
}

func DebitAdtySiteMarginByRootWithAudit(siteID, rootUserID int, amount decimal.Decimal, reason, key string, clientIP ...string) (*model.AdtySiteWalletLedger, string, bool, error) {
	reason = strings.TrimSpace(reason)
	key = strings.TrimSpace(key)
	if siteID <= 0 || rootUserID <= 0 || !amount.IsPositive() || !validAdtySiteWalletAmount(amount) ||
		reason == "" || utf8.RuneCountInString(reason) > 200 || key == "" || len(key) > 64 {
		return nil, "", false, ErrAdtySiteWalletInvalidOperation
	}
	scopedKey := "site:" + strconv.Itoa(siteID) + ":margin-root-debit:" + key
	if len(scopedKey) > 128 {
		return nil, "", false, ErrAdtySiteWalletIdempotencyKey
	}
	var ledger *model.AdtySiteWalletLedger
	var auditEvent *model.AuditLog
	var committedAudits []model.AuditLog
	var site model.AdtySite
	var replayed bool
	var tierChanged bool
	var costFactorChanged bool
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		ledger = nil
		auditEvent = nil
		committedAudits = nil
		site = model.AdtySite{}
		replayed = false
		tierChanged = false
		costFactorChanged = false

		// Canonical chain-2 lock order:
		// AdtySiteTier (FOR SHARE, code ASC) -> AdtySite (FOR UPDATE) -> earnings -> margin.
		tiers, tierErr := lockReadyAdtySiteTiersForShareTx(tx)
		if tierErr != nil {
			return tierErr
		}
		if err := model.AdtyLockForUpdate(tx).First(&site, siteID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		var existing model.AdtySiteWalletLedger
		lookup := tx.Where("idempotency_key = ?", scopedKey).Limit(1).Find(&existing)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected > 0 {
			if existing.SiteId != siteID || existing.WalletKind != model.AdtySiteWalletMargin ||
				existing.Type != "margin_root_debit" || !existing.Delta.Equal(amount.Neg()) || existing.Reason != reason {
				return model.ErrAdtyIdempotencyConflict
			}
			ledger = &existing
			replayed = true
			return nil
		}
		if site.Status != model.AdtySiteStatusActive &&
			site.Status != "paused" &&
			site.Status != model.AdtySiteStatusClosing {
			return common.NewMessage("Site is not active")
		}
		if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
			return err
		}
		lookup = model.AdtyLockForUpdate(tx).Where("idempotency_key = ?", scopedKey).Limit(1).Find(&existing)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected > 0 {
			if existing.SiteId != siteID || existing.WalletKind != model.AdtySiteWalletMargin ||
				existing.Type != "margin_root_debit" || !existing.Delta.Equal(amount.Neg()) || existing.Reason != reason {
				return model.ErrAdtyIdempotencyConflict
			}
			ledger = &existing
			replayed = true
			return nil
		}
		var margin model.AdtySiteWallet
		if err := tx.
			Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, siteID, model.AdtySiteWalletMargin).
			First(&margin).Error; err != nil {
			return err
		}
		// Reserve the same uncovered cross-bucket negative balance that the ledger
		// write below reserves (earnings and margin are already locked above), so
		// any amount that passes this pre-check can also be booked.
		uncoveredNeg, negErr := adtyMarginUncoveredNegativeTx(tx, siteID, true)
		if negErr != nil {
			return negErr
		}
		avail := margin.Balance.Sub(margin.FrozenUSD).Sub(margin.ExcessFrozenUSD).Sub(uncoveredNeg).Round(8)
		if amount.GreaterThan(avail) {
			return ErrAdtySiteWalletInsufficient
		}
		now := time.Now().Unix()
		var err error
		ledger, err = applyAdtySiteWalletChangeTx(tx, siteID, model.AdtySiteWalletMargin, amount.Neg(), AdtySiteWalletChange{
			Type:                 "margin_root_debit",
			RefType:              "root_margin_debit",
			RefID:                key,
			Reason:               reason,
			OperatorID:           rootUserID,
			AccountID:            site.OwnerUserId,
			IdempotencyKey:       scopedKey,
			SkipMarginCycleCheck: true,
			OnAudit: func(ev model.AuditLog) {
				committedAudits = append(committedAudits, ev)
			},
			// A root debit that leaves the balance under the current cycle tier must
			// converge cycle_tier_usd to that balance in the same transaction.
			// downgradeMarginCycleTierTx also raises cycle_carry_frozen_usd so the
			// already-legal occupancy does not become a false margin anomaly.
			AfterWalletUpdateTx: func(innerTx *gorm.DB) error {
				var marginAfter model.AdtySiteWallet
				if err := innerTx.Where(
					"domain = ? AND site_id = ? AND kind = ?",
					model.AdtyAccountDomainSiteOwner, siteID, model.AdtySiteWalletMargin,
				).First(&marginAfter).Error; err != nil {
					return err
				}
				if marginAfter.Balance.LessThan(marginAfter.CycleTierUSD) {
					if err := downgradeMarginCycleTierTx(innerTx, []int{siteID}, marginAfter.Balance); err != nil {
						return err
					}
				}
				var refreshErr error
				tierChanged, costFactorChanged, refreshErr = refreshAdtySiteAutoTierTx(innerTx, &site, tiers, now)
				return refreshErr
			},
		})
		if err != nil {
			return err
		}
		auditEvent, err = recordSiteAuditWithIntentTx(tx, siteID, "margin.root_debit", rootUserID,
			map[string]any{"margin_balance": ledger.BalanceBefore.String()},
			map[string]any{"margin_balance": ledger.BalanceAfter.String(), "amount_usd": amount.String(), "owner_user_id": site.OwnerUserId, "reason": reason, "ledger_id": ledger.Id},
			reason, clientIP...)
		if err != nil {
			return err
		}
		if site.OwnerUserId > 0 {
			hasNoticeTable, tblErr := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{})
			if tblErr != nil {
				return tblErr
			}
			if hasNoticeTable {
				amountText := amount.StringFixed(2)
				if !amount.Equal(amount.Round(2)) {
					amountText = amount.String()
				}
				balanceText := ledger.BalanceAfter.StringFixed(2)
				if !ledger.BalanceAfter.Equal(ledger.BalanceAfter.Round(2)) {
					balanceText = ledger.BalanceAfter.String()
				}
				zhLine := "平台已从您的分站保证金中扣减 $" + amountText + "。理由：" + reason + "。当前保证金余额：$" + balanceText + "。"
				enLine := "The platform deducted $" + amountText + " from your site margin wallet. Reason: " + reason + ". Current margin balance: $" + balanceText + "."
				content := zhLine + "\n\n" + enLine
				telegramEnabled := adtyTelegramNetworkEnabled()
				telegramChannel := ""
				if telegramEnabled {
					telegramChannel = adtyPrivateTelegramMarker
				}
				notice := model.AdtyNotificationPublication{
					IssuerSiteId:    0,
					PublisherId:     rootUserID,
					PublisherName:   "system",
					Title:           "保证金扣减通知 / Margin deduction notice",
					Content:         content,
					Kind:            "system",
					Audience:        "user",
					TargetSiteId:    siteID,
					TargetSiteName:  "user:" + strconv.Itoa(site.OwnerUserId),
					Business:        "margin_root_debit",
					TelegramChannel: telegramChannel,
					Status:          "published",
					Revision:        1,
					PublishedAt:     now,
					UpdatedAt:       now,
					UpdatedBy:       rootUserID,
					ReadKey:         adtyNotificationVersion("margin-root-debit:" + strconv.Itoa(siteID) + ":" + strconv.FormatInt(ledger.Id, 10) + ":user:" + strconv.Itoa(site.OwnerUserId)),
				}
				if err := tx.Create(&notice).Error; err != nil {
					return err
				}
				if telegramEnabled {
					hasTgDelivery, tgErr := model.AdtyTableExists(tx, &model.AdtyOutboxDelivery{})
					if tgErr != nil {
						return tgErr
					}
					hasTgBinding, tgErr := model.AdtyTableExists(tx, &model.AdtyTelegramBinding{})
					if tgErr != nil {
						return tgErr
					}
					if hasTgDelivery && hasTgBinding {
						if err := queueAdtyPrivatePublicationTelegramTx(tx, &notice); err != nil {
							return err
						}
					}
				}
			}
		}
		return nil
	}); err != nil {
		return nil, "", false, err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if len(committedAudits) > 0 {
		DeliverAdtyCommittedAudits(committedAudits)
	}
	if tierChanged {
		InvalidateAdtySiteCache()
		if costFactorChanged {
			adtyNotifySiteCostFactor(&site)
		}
	}
	return ledger, eventID, replayed, nil
}

// A transfer can still be replayed after closing, but not initiated.
func CheckAdtyEarningTransfer(site *model.AdtySite, key string) error {
	earnKey, _, err := adtyEarningToMarginKeys(site.Id, key)
	if err != nil {
		return err
	}
	if site.Status == model.AdtySiteStatusActive && !site.HasAdtySettlementHold() {
		return nil
	}
	var row model.AdtySiteWalletLedger
	result := model.DB.Select("id").Where("site_id = ? AND idempotency_key = ?", site.Id, earnKey).Limit(1).Find(&row)
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}
	if site.Status != model.AdtySiteStatusActive {
		return ErrAdtySiteClosing
	}
	return ErrAdtySiteSettlementHeld
}

// adtyEarningToMarginKeys scopes the client idempotency key to one site. The
// ledger has a single global unique index on idempotency_key, so an unscoped
// client string would let one site fail, pre-empt, or probe another site's
// transfers. The 128 limit is the column width.
func adtyEarningToMarginKeys(siteID int, key string) (string, string, error) {
	scoped := "site:" + strconv.Itoa(siteID) + ":" + strings.TrimSpace(key)
	earn, margin := scoped+":earn", scoped+":margin"
	if len(earn) > 128 || len(margin) > 128 {
		return "", "", ErrAdtySiteWalletIdempotencyKey
	}
	return earn, margin, nil
}

func ApplyAdtySiteWalletChange(siteID int, kind string, delta decimal.Decimal, change AdtySiteWalletChange) (*model.AdtySiteWalletLedger, error) {
	if !validAdtySiteWalletKind(kind) {
		return nil, ErrAdtySiteWalletInvalidKind
	}
	if siteID <= 0 || delta.IsZero() || !validAdtySiteWalletAmount(delta) || strings.TrimSpace(change.Type) == "" {
		return nil, ErrAdtySiteWalletInvalidOperation
	}
	change.IdempotencyKey = strings.TrimSpace(change.IdempotencyKey)
	if change.IdempotencyKey == "" || len(change.IdempotencyKey) > 128 {
		return nil, ErrAdtySiteWalletIdempotencyKey
	}
	change.RefType = strings.TrimSpace(change.RefType)
	change.RefID = strings.TrimSpace(change.RefID)

	var result *model.AdtySiteWalletLedger
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = applyAdtySiteWalletChangeTx(tx, siteID, kind, delta, change)
		return err
	})
	if err != nil {
		if adtyUniqueViolation(err) {
			var existing model.AdtySiteWalletLedger
			lookup := model.DB.Where("idempotency_key = ?", change.IdempotencyKey).Limit(1).Find(&existing)
			if lookup.Error == nil && lookup.RowsAffected > 0 {
				if sameAdtySiteWalletOperation(&existing, siteID, kind, delta, change) {
					return &existing, nil
				}
				return nil, ErrAdtySiteWalletIdempotencyConflict
			}
		}
		return nil, err
	}
	return result, nil
}
