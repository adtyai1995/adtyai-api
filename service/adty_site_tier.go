package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AdtySiteTierModeAuto   = "auto"
	AdtySiteTierModeManual = "manual"
)

func ValidateAdtySiteTier(tier model.AdtySiteTier) error {
	if strings.TrimSpace(tier.Code) == "" || utf8.RuneCountInString(strings.TrimSpace(tier.Code)) > 32 || strings.TrimSpace(tier.Name) == "" {
		return ErrAdtySiteTierInvalid
	}
	if tier.SortOrder < 0 || tier.MinEffectiveUsers < 0 {
		return ErrAdtySiteTierInvalid
	}
	for _, amount := range []decimal.Decimal{tier.MinMonthlyUSD, tier.MinPrincipalUSD, tier.MinConsumptionUSD, tier.DepositUSD} {
		if amount.IsNegative() || !amount.Equal(amount.Truncate(8)) || amount.GreaterThanOrEqual(decimal.New(1, 12)) {
			return ErrAdtySiteTierInvalid
		}
	}
	// Supply discount is defined per site level and must be a positive decimal(10,6).
	if tier.CostFactor == nil || !tier.CostFactor.IsPositive() ||
		tier.CostFactor.GreaterThanOrEqual(decimal.New(1, 4)) || !tier.CostFactor.Equal(tier.CostFactor.Truncate(6)) {
		return ErrAdtySiteTierInvalid
	}
	if tier.PartnerReferralRate != nil {
		rate := *tier.PartnerReferralRate
		if rate.IsNegative() || rate.GreaterThan(decimal.NewFromInt(50)) || !rate.Equal(rate.Truncate(6)) {
			return ErrAdtySiteTierInvalid
		}
	}
	return nil
}

// downgradeMarginCycleTierTx atomically lowers cycle_tier_usd on margin wallets
// whose current cycle_tier_usd exceeds newDeposit, while preserving legal pre-downgrade
// cycle usage/holds in cycle_carry_frozen_usd so anomaly detection never flags
// compliant historical usage as margin_anomaly (R3-P1-08). New draws remain capped
// strictly at 0.9 * newDeposit via AdtyMarginNewDraw.
func downgradeMarginCycleTierTx(tx *gorm.DB, siteIDs []int, newDeposit decimal.Decimal) error {
	if tx == nil || len(siteIDs) == 0 {
		return nil
	}
	var wallets []model.AdtySiteWallet
	if err := model.AdtyLockForUpdate(tx).
		Where("domain = ? AND kind = ? AND site_id IN ? AND cycle_tier_usd > ?", model.AdtyAccountDomainSiteOwner, model.AdtySiteWalletMargin, siteIDs, newDeposit).
		Order("site_id ASC").
		Find(&wallets).Error; err != nil {
		return err
	}
	for _, w := range wallets {
		legalBefore := decimal.Max(AdtyMarginCycleLimit(w.CycleTierUSD), w.CycleCarryFrozenUSD)
		legalUsed := decimal.Min(w.CycleUsedUSD.Add(w.FrozenUSD), legalBefore)
		nextCarry := decimal.Max(w.CycleCarryFrozenUSD, legalUsed).Round(8)
		if nextCarry.IsNegative() {
			nextCarry = decimal.Zero
		}
		if err := tx.Model(&model.AdtySiteWallet{}).
			Where("id = ?", w.Id).
			Updates(map[string]any{
				"cycle_tier_usd":         newDeposit,
				"cycle_carry_frozen_usd": nextCarry,
			}).Error; err != nil {
			return err
		}
	}
	return nil
}

// upgradeMarginCycleTierTx synchronizes a margin wallet's cycle_tier_usd upward when
// a site moves to a higher deposit tier (P1-15):
//   - Case A: A never-opened cycle (cycle_tier_usd <= 0 && cycle_number == 0) stays
//     closed. Parked free balance is not a qualified top-up. The cycle opens only in
//     applyAdtySiteWalletChangeTx, when same-cycle qualified credits reach 0.1*T or a
//     stacked qualified credit leaves the post-freeze net balance at or above T.
//   - Case B: If a cycle already exists (cycle_tier_usd > 0 or cycle_number > 0) and
//     newDeposit > cycle_tier_usd, raise cycle_tier_usd to newDeposit while strictly
//     preserving cycle_used_usd and cycle_carry_frozen_usd so tier changes can never
//     bypass the 10% qualified top-up cycle reset guard.
func upgradeMarginCycleTierTx(tx *gorm.DB, siteID int, newDeposit decimal.Decimal, now int64) error {
	if tx == nil || siteID <= 0 || !newDeposit.IsPositive() {
		return nil
	}
	var w model.AdtySiteWallet
	res := model.AdtyLockForUpdate(tx).
		Where("domain = ? AND kind = ? AND site_id = ?", model.AdtyAccountDomainSiteOwner, model.AdtySiteWalletMargin, siteID).
		Limit(1).
		Find(&w)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return nil
	}
	if !w.CycleTierUSD.IsPositive() && w.CycleNumber == 0 {
		return nil
	}
	if (w.CycleTierUSD.IsPositive() || w.CycleNumber > 0) && newDeposit.GreaterThan(w.CycleTierUSD) {
		if w.Balance.GreaterThanOrEqual(newDeposit) {
			return tx.Model(&model.AdtySiteWallet{}).
				Where("id = ?", w.Id).
				Update("cycle_tier_usd", newDeposit).Error
		}
	}
	return nil
}

// HasReadyAdtySiteTier reports whether at least one enabled site level with a
// positive supply discount exists.
func HasReadyAdtySiteTier(db *gorm.DB) (bool, error) {
	if db == nil {
		db = model.DB
	}
	if db == nil {
		return false, nil
	}
	var count int64
	if err := db.Model(&model.AdtySiteTier{}).
		Where("enabled = ? AND cost_factor IS NOT NULL AND cost_factor > 0", true).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func lowestEnabledAdtySiteTier(tiers []model.AdtySiteTier) *model.AdtySiteTier {
	var lowest *model.AdtySiteTier
	for i := range tiers {
		tier := &tiers[i]
		if !tier.Enabled || tier.CostFactor == nil || !tier.CostFactor.IsPositive() {
			continue
		}
		if lowest == nil || adtySiteTierHigher(*lowest, *tier) {
			lowest = tier
		}
	}
	return lowest
}

func defaultAdtySiteTierTx(tx *gorm.DB) (*model.AdtySiteTier, error) {
	var tiers []model.AdtySiteTier
	if err := tx.Where("enabled = ? AND cost_factor IS NOT NULL AND cost_factor > 0", true).Find(&tiers).Error; err != nil {
		return nil, err
	}
	return lowestEnabledAdtySiteTier(tiers), nil
}

// SaveAdtySiteTiers upserts definitions by their stable code. It intentionally
// does not delete omitted rows, so a partial admin update cannot silently
// remove a level that is still assigned to a site.
func SaveAdtySiteTiers(tiers []model.AdtySiteTier) error {
	return saveAdtySiteTiers(tiers, false)
}

func UpdateAdtySiteTiers(tiers []model.AdtySiteTier) error {
	return saveAdtySiteTiers(tiers, true)
}

var ErrAdtySiteTierNonMonotonic = common.NewMessage("Enabled site tiers must have non-decreasing thresholds and non-increasing supply cost factors")

func validateEnabledAdtySiteTiersMonotonicTx(tx *gorm.DB) error {
	var enabled []model.AdtySiteTier
	if err := tx.Where("enabled = ?", true).Find(&enabled).Error; err != nil {
		return err
	}
	if len(enabled) <= 1 {
		return nil
	}
	slices.SortFunc(enabled, func(a, b model.AdtySiteTier) int {
		if a.SortOrder != b.SortOrder {
			if a.SortOrder < b.SortOrder {
				return -1
			}
			return 1
		}
		if cmp := a.MinPrincipalUSD.Cmp(b.MinPrincipalUSD); cmp != 0 {
			return cmp
		}
		if cmp := a.DepositUSD.Cmp(b.DepositUSD); cmp != 0 {
			return cmp
		}
		if a.CostFactor != nil && b.CostFactor != nil {
			// When thresholds and sort order tie, place higher (less favorable) cost factors first
			// so monotonic non-increasing cost_factor verification is order-independent.
			if cmp := b.CostFactor.Cmp(*a.CostFactor); cmp != 0 {
				return cmp
			}
		}
		if a.Id < b.Id {
			return -1
		}
		if a.Id > b.Id {
			return 1
		}
		return strings.Compare(a.Code, b.Code)
	})
	for i := 1; i < len(enabled); i++ {
		prev := enabled[i-1]
		cur := enabled[i]
		if cur.MinPrincipalUSD.LessThan(prev.MinPrincipalUSD) || cur.DepositUSD.LessThan(prev.DepositUSD) {
			return ErrAdtySiteTierNonMonotonic
		}
		if prev.CostFactor == nil || cur.CostFactor == nil || !prev.CostFactor.IsPositive() || !cur.CostFactor.IsPositive() {
			return ErrAdtySiteTierInvalid
		}
		if cur.CostFactor.GreaterThan(*prev.CostFactor) {
			return ErrAdtySiteTierNonMonotonic
		}
	}
	return nil
}

func saveAdtySiteTiers(tiers []model.AdtySiteTier, existingOnly bool) error {
	changedSiteIDs := map[int]struct{}{}
	normalized := make([]model.AdtySiteTier, 0, len(tiers))
	seen := map[string]struct{}{}
	for _, input := range tiers {
		input.Code = strings.TrimSpace(input.Code)
		input.Name = strings.TrimSpace(input.Name)
		input.MinEffectiveUsers = 0
		input.MinConsumptionUSD = decimal.Zero
		if _, ok := seen[input.Code]; ok {
			return ErrAdtySiteTierInvalid
		}
		seen[input.Code] = struct{}{}
		if err := ValidateAdtySiteTier(input); err != nil {
			return err
		}
		normalized = append(normalized, input)
	}
	slices.SortFunc(normalized, func(a, b model.AdtySiteTier) int {
		return strings.Compare(a.Code, b.Code)
	})

	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// Serialize concurrent tier mutations in canonical code ASC lock order so
		// cross-tier monotonicity cannot be violated by concurrent partial updates.
		var lockedAll []model.AdtySiteTier
		if err := model.AdtyLockForUpdate(tx).Order("code ASC").Find(&lockedAll).Error; err != nil {
			return err
		}
		existingByCode := make(map[string]model.AdtySiteTier, len(lockedAll))
		for _, row := range lockedAll {
			existingByCode[row.Code] = row
		}
		updatedByCode := make(map[string]model.AdtySiteTier, len(normalized))
		updatedCodes := make([]string, 0, len(normalized))
		disabledTiers := make(map[string]model.AdtySiteTier)
		for _, input := range normalized {
			current, found := existingByCode[input.Code]
			if !found {
				if existingOnly {
					return ErrAdtySiteTierNotFound
				}
				if err := tx.Create(&input).Error; err != nil {
					return err
				}
				continue
			}
			if current.Enabled && !input.Enabled {
				sameRate := current.PartnerReferralRate == nil && input.PartnerReferralRate == nil
				if current.PartnerReferralRate != nil && input.PartnerReferralRate != nil {
					sameRate = current.PartnerReferralRate.Equal(*input.PartnerReferralRate)
				}
				if !sameRate {
					return ErrAdtySiteTierRateChanged
				}
			}
			if err := tx.Model(&model.AdtySiteTier{}).Where("id = ?", current.Id).Updates(map[string]any{
				"name": input.Name, "min_monthly_usd": input.MinMonthlyUSD,
				"min_effective_users": 0, "min_principal_usd": input.MinPrincipalUSD,
				"min_consumption_usd": decimal.Zero, "cost_factor": input.CostFactor,
				"deposit_usd": input.DepositUSD, "partner_referral_rate": input.PartnerReferralRate,
				"enabled": input.Enabled, "sort_order": input.SortOrder,
			}).Error; err != nil {
				return err
			}
			if current.Enabled && !input.Enabled {
				disabledTiers[input.Code] = current
			}
			updatedByCode[input.Code] = input
			updatedCodes = append(updatedCodes, input.Code)
		}
		if err := validateEnabledAdtySiteTiersMonotonicTx(tx); err != nil {
			return err
		}

		// Canonical lock order: lock all affected adty_sites in ascending id order,
		// then lock their margin wallets in ascending site_id order before updating
		// tier_cost_factor and required_balance.
		if len(updatedCodes) > 0 {
			var affectedBefore []model.AdtySite
			if err := model.AdtyLockForUpdate(tx).
				Where("status <> ? AND (tier_code IN ? OR (referrer_inheritance_basis ->> 'tier_code') IN ?)",
					model.AdtySiteStatusDeleting, updatedCodes, updatedCodes).
				Order("id ASC").
				Find(&affectedBefore).Error; err != nil {
				return err
			}
			if len(affectedBefore) > 0 {
				allSiteIDs := make([]int, 0, len(affectedBefore))
				siteIDsByCode := make(map[string][]int, len(updatedCodes))
				for _, beforeSite := range affectedBefore {
					input, updated := updatedByCode[beforeSite.TierCode]
					if !updated || beforeSite.Status == model.AdtySiteStatusClosed {
						continue
					}
					allSiteIDs = append(allSiteIDs, beforeSite.Id)
					// A mechanical migration applies the replacement tier's money
					// terms once without altering the disabled tier's wallet cycle.
					if _, disabled := disabledTiers[beforeSite.TierCode]; disabled && isAdtySiteActiveOrClosingAuto(&beforeSite) {
						continue
					}
					siteIDsByCode[beforeSite.TierCode] = append(siteIDsByCode[beforeSite.TierCode], beforeSite.Id)
					beforeEff, beforeOK := AdtySiteCostFactor(&beforeSite)
					afterSite := beforeSite
					afterSite.TierCostFactor = input.CostFactor
					afterSite.PendingTierCostFactor = nil
					afterSite.PendingTierCostFactorAt = 0
					afterEff, afterOK := AdtySiteCostFactor(&afterSite)
					if beforeOK != afterOK || !beforeEff.Equal(afterEff) {
						changedSiteIDs[beforeSite.Id] = struct{}{}
					}
				}
				const lockBatchSize = 2000
				for start := 0; start < len(allSiteIDs); start += lockBatchSize {
					end := min(start+lockBatchSize, len(allSiteIDs))
					var lockedMargins []model.AdtySiteWallet
					if err := model.AdtyLockForUpdate(tx).
						Where("kind = ? AND site_id IN ?", model.AdtySiteWalletMargin, allSiteIDs[start:end]).
						Order("site_id ASC").
						Find(&lockedMargins).Error; err != nil {
						return err
					}
				}
				for _, code := range updatedCodes {
					ids := siteIDsByCode[code]
					if len(ids) == 0 {
						continue
					}
					input := updatedByCode[code]
					// Fixed mode fixes the assigned level, not an obsolete copy of
					// that level's Root-managed financial terms.
					for start := 0; start < len(ids); start += lockBatchSize {
						end := min(start+lockBatchSize, len(ids))
						batchIDs := ids[start:end]
						if err := tx.Model(&model.AdtySite{}).Where("id IN ?", batchIDs).Updates(map[string]any{
							"tier_cost_factor":         input.CostFactor,
							"pending_tier_cost_factor": nil, "pending_tier_cost_factor_at": 0,
						}).Error; err != nil {
							return err
						}
						if err := tx.Model(&model.AdtySiteWallet{}).
							Where("kind = ? AND site_id IN ?", model.AdtySiteWalletMargin, batchIDs).
							Update("required_balance", input.DepositUSD).Error; err != nil {
							return err
						}
						// GAP-P1-08 / R3-P1-08: On tier deposit downgrade, immediately lower cycle_tier_usd
						// without resetting cycle_used_usd, preserving legal pre-downgrade occupancy in cycle_carry_frozen_usd.
						if err := downgradeMarginCycleTierTx(tx, batchIDs, input.DepositUSD); err != nil {
							return err
						}
						// NEW-P2-01: On tier deposit increase (including 0-tier -> positive deposit),
						// immediately raise cycle_tier_usd (or open Cycle #1 if netFree >= newDeposit)
						// while strictly preserving existing cycle_used_usd & cycle_carry_frozen_usd.
						if input.DepositUSD.IsPositive() {
							nowTier := time.Now().Unix()
							for _, sid := range batchIDs {
								if err := upgradeMarginCycleTierTx(tx, sid, input.DepositUSD, nowTier); err != nil {
									return err
								}
							}
						}
					}
				}
				if len(disabledTiers) > 0 {
					var eligibleTiers []model.AdtySiteTier
					if err := tx.Where("enabled = ? AND cost_factor IS NOT NULL AND cost_factor > 0", true).
						Order("code ASC").Find(&eligibleTiers).Error; err != nil {
						return err
					}
					now := time.Now().Unix()
					for i := range affectedBefore {
						site := &affectedBefore[i]
						old, disabled := disabledTiers[site.TierCode]
						if !disabled {
							continue
						}
						if site.ReferrerSiteId > 0 && site.ReferrerRate == nil && site.ReferrerInheritanceBasis.Data == nil {
							basis := model.AdtyPartnerInheritanceBasis{
								Source: model.AdtyPartnerRateSourceGlobal,
								Reason: model.AdtyPartnerInheritanceTierDisabled,
							}
							if old.PartnerReferralRate != nil {
								basis.Source = model.AdtyPartnerRateSourceTier
								basis.TierCode = old.Code
							}
							persisted := model.AdtyJSONObject[model.AdtyPartnerInheritanceBasis]{Data: &basis}
							if err := tx.Model(site).UpdateColumn("referrer_inheritance_basis", persisted).Error; err != nil {
								return err
							}
							site.ReferrerInheritanceBasis = persisted
						}
						if isAdtySiteActiveOrClosingAuto(site) {
							_, costChanged, err := refreshAdtySiteAutoTierTx(tx, site, eligibleTiers, now, true)
							if err != nil {
								return err
							}
							if costChanged {
								changedSiteIDs[site.Id] = struct{}{}
							}
						}
					}
				}
			}
		}
		// R3-026: Never allow disabling the last ready site tier while reseller is enabled
		// or non-closed subsites exist, which would wipe tier_cost_factor and brick billing.
		hasReady, err := HasReadyAdtySiteTier(tx)
		if err != nil {
			return err
		}
		if !hasReady {
			var openSites int64
			hasSiteTable, err := model.AdtyTableExists(tx, &model.AdtySite{})
			if err != nil {
				return err
			}
			if hasSiteTable {
				if err := tx.Model(&model.AdtySite{}).
					Where("status NOT IN ?", []string{model.AdtySiteStatusClosed, model.AdtySiteStatusDeleting}).
					Count(&openSites).Error; err != nil {
					return err
				}
			}
			if adty_setting.GetResellerSetting().Enabled || openSites > 0 {
				return common.NewMessage("Keep at least one enabled site level with a positive supply discount while reseller sites are active")
			}
		}
		return nil
	})
	if err == nil {
		InvalidateAdtySiteCache()
		notifiedByRefresh := refreshActiveAutoSitesAfterTierChange(time.Now().Unix())
		if len(changedSiteIDs) > 0 {
			for id := range changedSiteIDs {
				if notifiedByRefresh[id] {
					continue
				}
				if updated, getErr := GetAdtySite(id); getErr == nil && updated != nil {
					adtyNotifySiteCostFactor(updated)
				}
			}
		}
	}
	return err
}

// CreateAdtySiteTiers reserves each code atomically before it can be assigned.
func CreateAdtySiteTiers(tiers []model.AdtySiteTier) error {
	normalized := make([]model.AdtySiteTier, 0, len(tiers))
	seen := make(map[string]struct{}, len(tiers))
	for _, tier := range tiers {
		tier.Id = 0
		tier.Name, tier.Code = strings.TrimSpace(tier.Name), strings.TrimSpace(tier.Code)
		tier.MinEffectiveUsers = 0
		tier.MinConsumptionUSD = decimal.Zero
		if _, dup := seen[tier.Code]; dup {
			return ErrAdtySiteTierInvalid
		}
		seen[tier.Code] = struct{}{}
		if err := ValidateAdtySiteTier(tier); err != nil {
			return err
		}
		normalized = append(normalized, tier)
	}
	slices.SortFunc(normalized, func(a, b model.AdtySiteTier) int {
		return strings.Compare(a.Code, b.Code)
	})
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var lockedAll []model.AdtySiteTier
		if err := model.AdtyLockForUpdate(tx).Order("code ASC").Find(&lockedAll).Error; err != nil {
			return err
		}
		for _, tier := range normalized {
			result := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "code"}}, DoNothing: true}).Create(&tier)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return ErrAdtySiteTierConflict
			}
		}
		return validateEnabledAdtySiteTiersMonotonicTx(tx)
	})
	if err == nil {
		InvalidateAdtySiteCache()
		refreshActiveAutoSitesAfterTierChange(time.Now().Unix())
	}
	return err
}

var ErrAdtySiteTierConflict = common.NewMessage("This level code already exists")
var ErrAdtySiteTierRateChanged = common.NewMessage("The referral rate changed. Reload this level and disable it again.")

func ListAdtySiteTiers() ([]model.AdtySiteTier, error) {
	var tiers []model.AdtySiteTier
	err := model.DB.Order("min_principal_usd, deposit_usd, sort_order, cost_factor DESC, id").Find(&tiers).Error
	return tiers, err
}

// AdtySiteTierStats is the lifetime snapshot used to choose a site grade.
// Both cumulative effective customer top-up principal (PrincipalUSD = max(0,
// OnlinePrincipalUSD + AdjustmentUSD)) and current margin balance
// (MarginBalanceUSD) gate upgrade/downgrade.
type AdtySiteTierStats struct {
	EffectiveUsers     int64           `json:"effective_users"`
	OnlinePrincipalUSD decimal.Decimal `json:"online_principal_usd"`
	AdjustmentUSD      decimal.Decimal `json:"adjustment_usd"`
	PrincipalUSD       decimal.Decimal `json:"principal_usd"`
	MarginBalanceUSD   decimal.Decimal `json:"margin_balance_usd"`
	ConsumptionUSD     decimal.Decimal `json:"consumption_usd"`
}

func (stats AdtySiteTierStats) Meets(tier model.AdtySiteTier) bool {
	return !stats.PrincipalUSD.LessThan(tier.MinPrincipalUSD) && !stats.MarginBalanceUSD.LessThan(tier.DepositUSD)
}

func adtySiteTierHigher(a, b model.AdtySiteTier) bool {
	if !a.MinPrincipalUSD.Equal(b.MinPrincipalUSD) {
		return a.MinPrincipalUSD.GreaterThan(b.MinPrincipalUSD)
	}
	if !a.DepositUSD.Equal(b.DepositUSD) {
		return a.DepositUSD.GreaterThan(b.DepositUSD)
	}
	if a.SortOrder != b.SortOrder {
		return a.SortOrder > b.SortOrder
	}
	if a.CostFactor != nil && b.CostFactor != nil && !a.CostFactor.Equal(*b.CostFactor) {
		return a.CostFactor.LessThan(*b.CostFactor)
	}
	if (a.CostFactor != nil) != (b.CostFactor != nil) {
		return a.CostFactor != nil
	}
	return a.Id > b.Id
}

// SelectAdtySiteTier returns the best enabled grade whose dual lifetime thresholds
// are met and whose supply discount is positive. A lower CostFactor (better supply
// discount for the site owner) always takes top priority over raw threshold order.
func SelectAdtySiteTier(tiers []model.AdtySiteTier, stats AdtySiteTierStats) *model.AdtySiteTier {
	var selected *model.AdtySiteTier
	for i := range tiers {
		tier := &tiers[i]
		if !tier.Enabled || tier.CostFactor == nil || !tier.CostFactor.IsPositive() || !stats.Meets(*tier) {
			continue
		}
		if selected == nil {
			selected = tier
			continue
		}
		if !tier.CostFactor.Equal(*selected.CostFactor) {
			if tier.CostFactor.LessThan(*selected.CostFactor) {
				selected = tier
			}
			continue
		}
		if adtySiteTierHigher(*tier, *selected) {
			selected = tier
		}
	}
	return selected
}

func loadAdtySiteTierStatsTx(tx *gorm.DB, siteID int) (AdtySiteTierStats, error) {
	var stats AdtySiteTierStats
	var site model.AdtySite
	if err := tx.Select("id", "owner_user_id", "tier_principal_adjustment_usd").Where("id = ?", siteID).Limit(1).Find(&site).Error; err != nil {
		return stats, err
	}
	if hasUserTable, tblErr := model.AdtyTableExists(tx, &model.User{}); tblErr != nil {
		return stats, tblErr
	} else if hasUserTable {
		if err := tx.Model(&model.User{}).
			Where("site_id = ? AND status = ? AND staff_site_id = 0", siteID, common.UserStatusEnabled).
			Count(&stats.EffectiveUsers).Error; err != nil {
			return stats, err
		}
	}

	// Aggregate unrefunded customer top-up principal directly in SQL, and cursor-scan
	// only refunded orders (which require exact FaceQuota/RefundRatio rounding).
	principal := decimal.Zero
	if hasOrderTable, tblErr := model.AdtyTableExists(tx, &model.PaymentOrder{}); tblErr != nil {
		return stats, tblErr
	} else if hasOrderTable {
		hasAdjustmentTable, tblErr := model.AdtyTableExists(tx, &model.AdtyFinancialAdjustment{})
		if tblErr != nil {
			return stats, tblErr
		}
		buildEligibleTopupQuery := func() *gorm.DB {
			q := tx.Table("payment_orders AS o").
				Where("o.site_id = ? AND o.status IN ?", siteID, []string{common.TopUpStatusSuccess, model.TopUpStatusRefunded}).
				Where("COALESCE(o.business, '') <> ?", model.AdtyBusinessOwnerMarginTopup).
				Where("((o.provider = ? AND o.method = ?) OR o.provider IN ?)",
					model.AdtyVoucherProvider, model.AdtyVoucherPurposeSiteCustomer,
					[]string{model.PaymentProviderAdtyBEpusdt, model.PaymentProviderAdtyEpay}).
				Where("o.face_usd > 0 AND o.credit_quota > 0")
			if site.OwnerUserId > 0 {
				q = q.Where("o.user_id <> ?", site.OwnerUserId)
			}
			return q
		}
		var unrefundedSum struct {
			Total decimal.Decimal `gorm:"column:total"`
		}
		unrefundedQuery := buildEligibleTopupQuery().Where("o.refund_quota <= 0")
		if hasAdjustmentTable {
			unrefundedQuery = unrefundedQuery.Where(`NOT EXISTS (
				SELECT 1 FROM adty_financial_adjustments AS ext
				WHERE ext.order_ref = o.trade_no AND ext.funding_source = ?
			)`, model.AdtyAdjustSourceExternalReversal)
		}
		if err := unrefundedQuery.
			Select("COALESCE(SUM(o.face_usd), 0) AS total").
			Scan(&unrefundedSum).Error; err != nil {
			return stats, err
		}
		principal = unrefundedSum.Total.Round(8)

		const refundedBatchSize = 1000
		lastOrderID := int64(0)
		for {
			var refundedOrders []model.PaymentOrder
			refundedQuery := buildEligibleTopupQuery().Select("o.id, o.trade_no, o.face_usd, o.credit_quota, o.refund_quota")
			if hasAdjustmentTable {
				refundedQuery = refundedQuery.Where(`(
					o.refund_quota > 0 OR EXISTS (
						SELECT 1 FROM adty_financial_adjustments AS ext
						WHERE ext.order_ref = o.trade_no AND ext.funding_source = ?
					)
				)`, model.AdtyAdjustSourceExternalReversal)
			} else {
				refundedQuery = refundedQuery.Where("o.refund_quota > 0")
			}
			if err := refundedQuery.Where("o.id > ?", lastOrderID).
				Order("o.id ASC").
				Limit(refundedBatchSize).
				Scan(&refundedOrders).Error; err != nil {
				return stats, err
			}
			if len(refundedOrders) == 0 {
				break
			}
			lastOrderID = refundedOrders[len(refundedOrders)-1].Id
			externalReversalQuotas, err := adtyExternalReversalPrincipalQuotasTx(tx, refundedOrders)
			if err != nil {
				return stats, err
			}
			for i := range refundedOrders {
				principal = principal.Add(adtyRetainedTopUpUSD(&refundedOrders[i], externalReversalQuotas[refundedOrders[i].TradeNo]))
			}
			if len(refundedOrders) < refundedBatchSize {
				break
			}
		}
		principal = principal.Round(8)
	}
	stats.OnlinePrincipalUSD = principal
	stats.AdjustmentUSD = site.TierPrincipalAdjustmentUSD
	effective := principal.Add(site.TierPrincipalAdjustmentUSD)
	if effective.IsNegative() {
		effective = decimal.Zero
	}
	stats.PrincipalUSD = effective

	// R10-021: Sum incremental net billed quota across request/direct/task/mj
	// so Realtime WSS (direct:* + request:*) and task:*:adjust are never double-counted
	// and downward task/mj refunds properly reduce net site consumption.
	if hasBillingTable, tblErr := model.AdtyTableExists(tx, &model.BillingOperation{}); tblErr != nil {
		return stats, tblErr
	} else if hasBillingTable {
		var billed int64
		if err := tx.Model(&model.BillingOperation{}).
			Where("site_id = ? AND COALESCE(payer_kind,'') <> ?", siteID, model.BillingPayerOwner).
			Where("(state = ? AND kind IN ?) OR (state = ? AND kind IN ?)",
				model.BillingSettled, []string{"request", "direct", "task", "mj_charge"},
				model.BillingRefunded, []string{"request", "task", "mj_refund"},
			).
			Select(`COALESCE(SUM(CASE
			WHEN state = 'settled' AND kind = 'request' THEN applied_quota - stream_wallet_quota
			WHEN state = 'settled' AND kind = 'direct' THEN applied_quota - reserved_quota
			WHEN state = 'settled' AND kind = 'task' THEN applied_quota - reserved_quota
			WHEN state = 'settled' AND kind = 'mj_charge' THEN applied_quota
			WHEN state = 'refunded' AND kind = 'request' THEN -stream_wallet_quota
			WHEN state = 'refunded' AND kind = 'task' THEN applied_quota - reserved_quota
			WHEN state = 'refunded' AND kind = 'mj_refund' THEN -reserved_quota
			ELSE 0 END), 0)`).
			Scan(&billed).Error; err != nil {
			return stats, err
		}
		if billed < 0 {
			billed = 0
		}
		stats.ConsumptionUSD = QuotaToUSD(billed)
	}
	if hasAccountTable, tblErr := model.AdtyTableExists(tx, &model.AdtySiteWallet{}); tblErr != nil {
		return stats, tblErr
	} else if hasAccountTable {
		var marginWallet model.AdtySiteWallet
		marginRes := tx.Select("balance").
			Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, siteID, model.AdtySiteWalletMargin).
			Limit(1).Find(&marginWallet)
		if marginRes.Error != nil {
			return stats, marginRes.Error
		}
		if marginRes.RowsAffected > 0 {
			stats.MarginBalanceUSD = decimal.Max(decimal.Zero, marginWallet.Balance)
		}
	}
	return stats, nil
}

// ComputeAdtySiteTierStats returns the site's lifetime A.10 totals.
func ComputeAdtySiteTierStats(siteID int) (AdtySiteTierStats, error) {
	if siteID <= 0 {
		return AdtySiteTierStats{}, ErrAdtySiteTierInvalid
	}
	return loadAdtySiteTierStatsTx(model.DB, siteID)
}

// AdtySiteTierPeriodID is the idempotent period for a statistic timestamp (Asia/Shanghai, GAP-P1-09).
func AdtySiteTierPeriodID(now int64) string {
	if now < 0 {
		now = 0
	}
	return time.Unix(now, 0).In(adtyFixedBusinessLocation()).Format("2006-01-02")
}

func applyAdtySiteTierAssignmentTx(tx *gorm.DB, siteID int, selected *model.AdtySiteTier, now int64, retainPartnerBasis ...bool) error {
	updates := map[string]any{
		"tier_code": "", "tier_mode": AdtySiteTierModeAuto, "tier_updated_at": now,
		"pending_tier_cost_factor": nil, "pending_tier_cost_factor_at": 0,
	}
	if len(retainPartnerBasis) == 0 || !retainPartnerBasis[0] {
		updates["referrer_inheritance_basis"] = nil
	}
	required := decimal.Zero
	if selected != nil {
		updates["tier_code"] = selected.Code
		updates["tier_cost_factor"] = selected.CostFactor
		required = selected.DepositUSD
	} else {
		updates["tier_cost_factor"] = nil
	}
	if err := ensureAdtySiteWalletsTx(tx, siteID); err != nil {
		return err
	}
	if err := tx.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletMargin).
		Update("required_balance", required).Error; err != nil {
		return err
	}
	if err := downgradeMarginCycleTierTx(tx, []int{siteID}, required); err != nil {
		return err
	}
	if required.IsPositive() {
		if err := upgradeMarginCycleTierTx(tx, siteID, required, now); err != nil {
			return err
		}
	}
	return tx.Model(&model.AdtySite{}).Where("id = ?", siteID).Updates(updates).Error
}

func siteHasTierEvalPeriod(site model.AdtySite, periodID string) bool {
	for _, p := range site.TierEvalPeriods {
		if p == periodID {
			return true
		}
	}
	return false
}

func recordAdtySiteTierEvaluationTx(tx *gorm.DB, site *model.AdtySite, periodID string, now int64, stats AdtySiteTierStats, code, previous string, warned bool) error {
	periods := append([]string(nil), site.TierEvalPeriods...)
	periods = append(periods, periodID)
	if len(periods) > 36 {
		periods = periods[len(periods)-36:]
	}
	if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).
		Update("tier_eval_periods", model.AdtyJSONSlice[string](periods)).Error; err != nil {
		return err
	}
	site.TierEvalPeriods = periods
	if hasIntent, _ := model.AdtyTableExists(tx, &model.AuditIntent{}); hasIntent {
		return model.RecordAdtySiteTierEvaluationAuditTx(tx, model.AdtySiteTierEvaluation{
			SiteId: site.Id, PeriodId: periodID, StatAt: now,
			EffectiveUsers: stats.EffectiveUsers, PrincipalUSD: stats.PrincipalUSD, ConsumptionUSD: stats.ConsumptionUSD,
			TierCode: code, PreviousTierCode: previous, Warned: warned,
		})
	}
	return nil
}

// EvaluateAdtySiteTierAt is the same evaluation keyed by an explicit period ID.
// Re-running the same site and period does not repeat the grade write, margin
// mutation, or lowest-grade warning.
func EvaluateAdtySiteTierAt(siteID int, now int64, periodID string) (*model.AdtySite, error) {
	periodID = strings.TrimSpace(periodID)
	if siteID <= 0 || periodID == "" || len(periodID) > 32 {
		return nil, ErrAdtySiteTierInvalid
	}
	// S05-P2-03: Pre-check eligibility and compute cumulative tier stats outside
	// the exclusive adty_sites row lock to avoid blocking concurrent requests.
	var peekSite model.AdtySite
	if err := model.DB.Where("id = ?", siteID).First(&peekSite).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdtySiteNotFound
		}
		return nil, err
	}
	if peekSite.Status == model.AdtySiteStatusClosed || peekSite.Status == model.AdtySiteStatusDeleting {
		return nil, ErrAdtySiteStatus
	}
	if peekSite.TierMode == AdtySiteTierModeManual {
		return &peekSite, nil
	}
	if siteHasTierEvalPeriod(peekSite, periodID) {
		return &peekSite, nil
	}
	var site model.AdtySite
	var warn bool
	var costFactorChanged bool
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// Canonical lock order: AdtySiteTier(FOR SHARE, code ASC) -> AdtySite -> AdtySiteWallet(margin).
		var tiers []model.AdtySiteTier
		if err := model.AdtyLockForShare(tx).
			Where("enabled = ? AND cost_factor IS NOT NULL AND cost_factor > 0", true).
			Order("code ASC").
			Find(&tiers).Error; err != nil {
			return err
		}
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteID).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting {
			return ErrAdtySiteStatus
		}
		beforeEff, beforeOK := AdtySiteCostFactor(&site)
		if err := ensureAdtySiteWalletsTx(tx, siteID); err != nil {
			return err
		}
		if site.TierMode == AdtySiteTierModeManual {
			return nil
		}
		if siteHasTierEvalPeriod(site, periodID) {
			return nil
		}
		// R3-026 / R3-22: Bail out without wiping existing site tier assignment if no ready enabled tiers exist.
		if len(tiers) == 0 {
			return nil
		}
		if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletMargin); err != nil {
			return err
		}
		// R3-P2-06: Compute tier stats inside the transaction AFTER locking AdtySite so
		// concurrent top-ups or Root tier-principal adjustments are never overwritten by stale snapshots.
		stats, statErr := loadAdtySiteTierStatsTx(tx, siteID)
		if statErr != nil {
			return statErr
		}
		selected := SelectAdtySiteTier(tiers, stats)
		warn = selected == nil && len(tiers) > 0
		if selected == nil {
			selected = lowestEnabledAdtySiteTier(tiers)
		}
		if selected == nil {
			return nil
		}
		previous := site.TierCode
		next := ""
		if selected != nil {
			next = selected.Code
		}
		changed := previous != next
		if changed {
			if err := applyAdtySiteTierAssignmentTx(tx, siteID, selected, now); err != nil {
				return err
			}
		}
		if err := recordAdtySiteTierEvaluationTx(tx, &site, periodID, now, stats, next, previous, warn); err != nil {
			return err
		}
		if !changed && !warn {
			return nil
		}
		site = model.AdtySite{}
		if err := tx.Where("id = ?", siteID).First(&site).Error; err != nil {
			return err
		}
		afterEff, afterOK := AdtySiteCostFactor(&site)
		costFactorChanged = beforeOK != afterOK || !beforeEff.Equal(afterEff)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if warn {
		notifyAdtySiteTierBelowMinimum(siteID, periodID)
	}
	InvalidateAdtySiteCache()
	if costFactorChanged {
		adtyNotifySiteCostFactor(&site)
	}
	return &site, nil
}

func notifyAdtySiteTierBelowMinimum(siteID int, periodID string) {
	adtyNotifyRootAdmins(func(lang string) (string, string) {
		if strings.HasPrefix(strings.ToLower(lang), "zh") {
			return "分站等级未达最低档", "分站 #" + strconv.Itoa(siteID) + " 开站以来客户累计净充值本金未达到任一已启用等级的门槛，仅预警，未关站。周期 " + periodID + "。"
		}
		return "Site grade below the lowest configured level", "Site #" + strconv.Itoa(siteID) + " does not meet the cumulative net customer top-up principal threshold of any enabled grade. The site was not closed. Period " + periodID + "."
	})
}

// EvaluateDueAdtySiteTiers runs one auto-evaluation period for sites that are
// not manually pinned. Normal unchanged sites are idempotently skipped within
// the same period, while auto sites whose current dual-condition match has
// drifted from site.TierCode are reconciled immediately without waiting for
// the next business day.
func EvaluateDueAdtySiteTiers(now int64) error {
	periodID := AdtySiteTierPeriodID(now)
	var sites []model.AdtySite
	if err := model.DB.Select("id", "tier_code", "tier_eval_periods").
		Where("status IN ?", []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).
		Where("tier_mode IS NULL OR tier_mode = ? OR tier_mode = ?", "", AdtySiteTierModeAuto).
		Order("id ASC").
		Find(&sites).Error; err != nil {
		return err
	}
	var enabledTiers []model.AdtySiteTier
	if hasTierTable, tErr := model.AdtyTableExists(model.DB, &model.AdtySiteTier{}); tErr != nil {
		return tErr
	} else if hasTierTable {
		if err := model.DB.Where("enabled = ? AND cost_factor IS NOT NULL AND cost_factor > 0", true).
			Order("code ASC").
			Find(&enabledTiers).Error; err != nil {
			return err
		}
	}
	var first error
	for _, s := range sites {
		if !siteHasTierEvalPeriod(s, periodID) {
			if _, err := EvaluateAdtySiteTierAt(s.Id, now, periodID); err != nil && first == nil {
				first = err
			}
			continue
		}
		if len(enabledTiers) == 0 {
			continue
		}
		stats, statErr := loadAdtySiteTierStatsTx(model.DB, s.Id)
		if statErr != nil {
			if first == nil {
				first = statErr
			}
			continue
		}
		expected := SelectAdtySiteTier(enabledTiers, stats)
		if expected == nil {
			expected = lowestEnabledAdtySiteTier(enabledTiers)
		}
		if expected == nil || expected.Code == s.TierCode {
			continue
		}
		if _, err := RefreshAdtySiteAutoTier(s.Id, now); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func startAdtySiteTierEvaluationTask() {
	runAdtyTickerTaskWithOptions("site_tier_evaluation", 0, time.Hour, true, func(ctx context.Context) {
		if ctx.Err() != nil {
			return
		}
		if err := EvaluateDueAdtySiteTiers(time.Now().Unix()); err != nil && ctx.Err() == nil {
			common.SysError(common.LogText("evaluate site tiers: %s", err.Error()))
		}
	})
}

// Only previously announced, still-live retail changes are scheduled. A
// manual edit clears pending_at under the same site lock and takes precedence.
func ApplyDueAdtyRetailPrices(now int64) (int64, error) {
	const due = `user_id = 0 AND model = '' AND ("group" = '' OR group_enabled) AND pending_at > 0 AND pending_at <= ?`
	var ids []int
	if err := model.DB.Model(&model.AdtySitePrice{}).Distinct("site_id").Where(due, now).Order("site_id").Pluck("site_id", &ids).Error; err != nil {
		return 0, err
	}
	var applied int64
	var failures []error
	for _, id := range ids {
		var changed int64
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).First(&site, id).Error; err != nil {
				return err
			}
			if site.Status != model.AdtySiteStatusActive {
				return nil
			}
			var rows []model.AdtySitePrice
			if err := model.AdtyLockForUpdate(tx).Where("site_id = ?", id).Where(due, now).Order("id").Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) == 0 {
				return nil
			}
			version, err := adtySitePricingVersionTx(tx, id, 0)
			if err != nil {
				return err
			}
			next := version + 1
			for _, before := range rows {
				if !validRetailMarkup(before.PendingMarkup) || !adtySiteRowAllowsGroup(&site, before.Group) {
					return ErrAdtySiteSingleMultiplierOnly
				}
				after := before
				after.Markup, after.PendingMarkup, after.PendingAt, after.Version, after.UpdatedAt = before.PendingMarkup, decimal.Zero, 0, next, now
				if err := tx.Model(&model.AdtySitePrice{}).Where("id = ?", before.Id).Updates(map[string]any{"markup": after.Markup, "pending_markup": decimal.Zero, "pending_at": 0, "version": next, "updated_at": now}).Error; err != nil {
					return err
				}
				kind := "group"
				if before.Group == "" {
					kind = "default"
				}
				if err := recordRetailRevisionTx(tx, id, 0, next, now, before, after, true, true, before.Group, kind, "activated"); err != nil {
					return err
				}
				changed++
			}
			return model.UpsertAdtySitePriceScopeVersionTx(tx, id, 0, next, true)
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("site %d: %w", id, err))
			continue
		}
		applied += changed
	}
	return applied, errors.Join(failures...)
}

func startAdtySiteCostFactorTask() {
	runAdtyTickerTaskWithOptions("site_cost_factor_due", 15*time.Second, 5*time.Minute, true, func(ctx context.Context) {
		if ctx.Err() != nil {
			return
		}
		now := time.Now().Unix()
		if _, err := ApplyDueAdtyRetailPrices(now); err != nil && ctx.Err() == nil {
			common.SysError(common.LogText("apply due site retail prices: %s", err.Error()))
		}
		if _, err := ApplyDueAdtySiteCostFactors(now); err != nil && ctx.Err() == nil {
			common.SysError(common.LogText("apply due site cost factors: %s", err.Error()))
		}
		if _, err := ApplyDueAdtySiteTierCostFactors(now); err != nil && ctx.Err() == nil {
			common.SysError(common.LogText("apply due site tier cost factors: %s", err.Error()))
		}
	})
}

func SetAdtySiteTier(siteID int, code, mode string, now int64) (*model.AdtySite, error) {
	mode = strings.TrimSpace(mode)
	code = strings.TrimSpace(code)
	if mode != AdtySiteTierModeAuto && mode != AdtySiteTierModeManual {
		return nil, ErrAdtySiteTierMode
	}
	if mode == AdtySiteTierModeManual && code == "" {
		return nil, ErrAdtySiteTierNotFound
	}
	if mode == AdtySiteTierModeAuto {
		// Always ignore any caller-provided tier code in auto mode and recalculate
		// from the site's live principal + margin dual conditions.
		code = ""
	}
	var site model.AdtySite
	costChanged := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// P1-06: Match saveAdtySiteTiers canonical lock order:
		// AdtySiteTier (FOR SHARE, code ASC) -> AdtySite -> AdtySiteWallet(margin),
		// preventing lost updates and AB-BA deadlocks with concurrent Root tier edits.
		var selected *model.AdtySiteTier
		var lockedTiers []model.AdtySiteTier
		if mode == AdtySiteTierModeManual {
			selected = &model.AdtySiteTier{}
			if err := model.AdtyLockForShare(tx).Where("code = ? AND enabled = ?", code, true).First(selected).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtySiteTierNotFound
				}
				return err
			}
			if selected.CostFactor == nil || !selected.CostFactor.IsPositive() {
				return ErrAdtySiteTierInvalid
			}
		} else {
			var lockErr error
			lockedTiers, lockErr = lockReadyAdtySiteTiersForShareTx(tx)
			if lockErr != nil {
				return lockErr
			}
		}
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteID).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting {
			return ErrAdtySiteStatus
		}
		oldFactor, oldHasFactor := AdtySiteCostFactor(&site)
		if selected == nil && mode == AdtySiteTierModeAuto {
			if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletMargin); err != nil {
				return err
			}
			// R3-P2-06: Always read cumulative tier stats inside the AdtySite row lock.
			stats, statErr := loadAdtySiteTierStatsTx(tx, siteID)
			if statErr != nil {
				return statErr
			}
			selected = SelectAdtySiteTier(lockedTiers, stats)
			if selected == nil {
				selected = lowestEnabledAdtySiteTier(lockedTiers)
			}
			if selected != nil {
				code = selected.Code
			}
		}
		if selected == nil || selected.CostFactor == nil || !selected.CostFactor.IsPositive() {
			return common.NewMessage("Keep at least one enabled site level with a positive supply discount while reseller sites are active")
		}
		if err := ensureAdtySiteWalletsTx(tx, siteID); err != nil {
			return err
		}
		if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletMargin); err != nil {
			return err
		}
		updates := map[string]any{
			"tier_code": code, "tier_mode": mode, "tier_updated_at": now,
			"referrer_inheritance_basis": nil,
			"tier_cost_factor":           selected.CostFactor,
			"pending_tier_cost_factor":   nil, "pending_tier_cost_factor_at": 0,
		}
		if err := tx.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletMargin).
			Update("required_balance", selected.DepositUSD).Error; err != nil {
			return err
		}
		if err := downgradeMarginCycleTierTx(tx, []int{siteID}, selected.DepositUSD); err != nil {
			return err
		}
		if selected.DepositUSD.IsPositive() {
			if err := upgradeMarginCycleTierTx(tx, siteID, selected.DepositUSD, now); err != nil {
				return err
			}
		}
		if err := tx.Model(&model.AdtySite{}).Where("id = ?", siteID).Updates(updates).Error; err != nil {
			return err
		}
		site = model.AdtySite{}
		if err := tx.Where("id = ?", siteID).First(&site).Error; err != nil {
			return err
		}
		newFactor, newHasFactor := AdtySiteCostFactor(&site)
		costChanged = oldHasFactor != newHasFactor || !newFactor.Equal(oldFactor)
		return nil
	})
	if err != nil {
		return nil, err
	}
	InvalidateAdtySiteCache()
	if costChanged {
		adtyNotifySiteCostFactor(&site)
	}
	return &site, nil
}

func lockReadyAdtySiteTiersForShareTx(tx *gorm.DB) ([]model.AdtySiteTier, error) {
	return model.LockReadyAdtySiteTiersForShareTx(tx)
}

// refreshAdtySiteAutoTierTx re-evaluates an already-locked auto-mode site in-place
// inside the caller's transaction. Callers MUST already hold locks in canonical order:
// AdtySiteTier (FOR SHARE, code ASC) -> AdtySite (FOR UPDATE) -> AdtySiteWallet (margin).
func isAdtySiteActiveOrClosingAuto(site *model.AdtySite) bool {
	mode := strings.TrimSpace(site.TierMode)
	return (site.Status == model.AdtySiteStatusActive || site.Status == model.AdtySiteStatusClosing) &&
		(mode == "" || mode == AdtySiteTierModeAuto)
}

func refreshAdtySiteAutoTierTx(tx *gorm.DB, site *model.AdtySite, tiers []model.AdtySiteTier, now int64, retainPartnerBasis ...bool) (bool, bool, error) {
	if tx == nil || site == nil || site.Id <= 0 {
		return false, false, nil
	}
	if !isAdtySiteActiveOrClosingAuto(site) {
		return false, false, nil
	}
	if len(tiers) == 0 {
		return false, false, nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	beforeEff, beforeOK := AdtySiteCostFactor(site)
	stats, err := loadAdtySiteTierStatsTx(tx, site.Id)
	if err != nil {
		return false, false, err
	}
	selected := SelectAdtySiteTier(tiers, stats)
	if selected == nil {
		selected = lowestEnabledAdtySiteTier(tiers)
	}
	if selected == nil || site.TierCode == selected.Code {
		return false, false, nil
	}
	retain := len(retainPartnerBasis) > 0 && retainPartnerBasis[0]
	if err := applyAdtySiteTierAssignmentTx(tx, site.Id, selected, now, retain); err != nil {
		return false, false, err
	}
	var reloaded model.AdtySite
	if err := tx.Where("id = ?", site.Id).First(&reloaded).Error; err != nil {
		return false, false, err
	}
	*site = reloaded
	afterEff, afterOK := AdtySiteCostFactor(site)
	costFactorChanged := beforeOK != afterOK || !beforeEff.Equal(afterEff)
	return true, costFactorChanged, nil
}

func refreshAdtySiteAutoTierWithResult(siteID int, now int64) (*model.AdtySite, bool, bool, error) {
	if siteID <= 0 {
		return nil, false, false, ErrAdtySiteTierInvalid
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	var site model.AdtySite
	var changed bool
	var costFactorChanged bool
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		changed = false
		costFactorChanged = false
		// Canonical lock order: AdtySiteTier(FOR SHARE, code ASC) -> AdtySite -> AdtySiteWallet(margin).
		tiers, err := lockReadyAdtySiteTiersForShareTx(tx)
		if err != nil {
			return err
		}
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteID).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if site.Status != model.AdtySiteStatusActive && site.Status != model.AdtySiteStatusClosing {
			return nil
		}
		tierMode := strings.TrimSpace(site.TierMode)
		if tierMode != "" && tierMode != AdtySiteTierModeAuto {
			return nil
		}
		if len(tiers) == 0 {
			return nil
		}
		if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletMargin); err != nil {
			return err
		}
		changed, costFactorChanged, err = refreshAdtySiteAutoTierTx(tx, &site, tiers, now)
		return err
	})
	if err != nil {
		return nil, false, false, err
	}
	if changed {
		InvalidateAdtySiteCache()
		if costFactorChanged {
			adtyNotifySiteCostFactor(&site)
		}
	}
	return &site, changed, costFactorChanged, nil
}

// RefreshAdtySiteAutoTier immediately re-evaluates an active/closing site in auto mode
// against the latest principal + margin dual conditions without daily period skipping.
func RefreshAdtySiteAutoTier(siteID int, now int64) (*model.AdtySite, error) {
	site, _, _, err := refreshAdtySiteAutoTierWithResult(siteID, now)
	return site, err
}

func refreshActiveAutoSitesAfterTierChange(now int64) map[int]bool {
	notified := make(map[int]bool)
	hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
	if err != nil || !hasSiteTable {
		return notified
	}
	var siteIDs []int
	if err := model.DB.Model(&model.AdtySite{}).
		Where("status IN ?", []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).
		Where("tier_mode IS NULL OR tier_mode = ? OR tier_mode = ?", "", AdtySiteTierModeAuto).
		Order("id ASC").
		Pluck("id", &siteIDs).Error; err != nil {
		common.SysLog(common.LogText("site tier: list active auto sites after tier change failed: %s", err.Error()))
		return notified
	}
	for _, id := range siteIDs {
		_, _, costFactorChanged, err := refreshAdtySiteAutoTierWithResult(id, now)
		if err != nil {
			common.SysLog(common.LogText("site tier: refresh site %d after tier change failed: %s", id, err.Error()))
			continue
		}
		if costFactorChanged {
			notified[id] = true
		}
	}
	return notified
}

// scheduleAdtySiteAutoTierRefreshAfterTx records siteID into the enclosing
// transaction's post-commit collector (model.WithAdtyPostCommitTierRefresh) so
// auto-tier evaluation runs synchronously and deduplicated after commit, and never
// on rollback. Outside a transaction it refreshes synchronously; inside an unmanaged
// transaction without a collector it logs without mutating GORM ConnPool or spawning
// timed goroutines (P1-14).
func scheduleAdtySiteAutoTierRefreshAfterTx(tx *gorm.DB, siteID int) {
	if siteID <= 0 {
		return
	}
	if model.RecordAdtyPostCommitTierRefreshTx(tx, siteID) {
		return
	}
	if tx != nil && tx.Statement != nil && tx.Statement.ConnPool != nil {
		if _, isPreparedTx := tx.Statement.ConnPool.(*gorm.PreparedStmtTX); isPreparedTx {
			common.SysLog(common.LogText("site tier: skipped post-commit auto tier refresh inside unmanaged prepared tx for site %d", siteID))
			return
		}
		if _, inTx := tx.Statement.ConnPool.(gorm.Tx); inTx {
			common.SysLog(common.LogText("site tier: skipped post-commit auto tier refresh inside unmanaged tx for site %d", siteID))
			return
		}
		if _, isCommitter := tx.Statement.ConnPool.(gorm.TxCommitter); isCommitter {
			common.SysLog(common.LogText("site tier: skipped post-commit auto tier refresh inside unmanaged tx for site %d", siteID))
			return
		}
	}
	if _, err := RefreshAdtySiteAutoTier(siteID, time.Now().Unix()); err != nil {
		common.SysLog(common.LogText("site tier: auto tier refresh failed for site %d: %s", siteID, err.Error()))
	}
}

type AdtyOwnerSiteTierItem struct {
	Code                string          `json:"code"`
	Name                string          `json:"name"`
	MinPrincipalUSD     decimal.Decimal `json:"min_principal_usd"`
	DepositUSD          decimal.Decimal `json:"deposit_usd"`
	CostFactor          decimal.Decimal `json:"cost_factor"`
	PartnerReferralRate decimal.Decimal `json:"partner_referral_rate"`
	IsDefault           bool            `json:"is_default"`
	IsCurrent           bool            `json:"is_current"`
	PrincipalMet        bool            `json:"principal_met"`
	DepositMet          bool            `json:"deposit_met"`
	Qualified           bool            `json:"qualified"`
}

type AdtyOwnerSiteNextTier struct {
	Code                  string          `json:"code"`
	Name                  string          `json:"name"`
	CostFactor            decimal.Decimal `json:"cost_factor"`
	MinPrincipalUSD       decimal.Decimal `json:"min_principal_usd"`
	DepositUSD            decimal.Decimal `json:"deposit_usd"`
	PrincipalRemainingUSD decimal.Decimal `json:"principal_remaining_usd"`
	DepositRemainingUSD   decimal.Decimal `json:"deposit_remaining_usd"`
}

type AdtyOwnerSiteTierProgress struct {
	TierCode                    string                  `json:"tier_code"`
	TierName                    string                  `json:"tier_name"`
	TierMode                    string                  `json:"tier_mode"`
	CostFactor                  decimal.Decimal         `json:"cost_factor"`
	DepositRequiredUSD          decimal.Decimal         `json:"deposit_required_usd"`
	PartnerReferralRate         decimal.Decimal         `json:"partner_referral_rate"`
	EffectiveReferrerRate       *decimal.Decimal        `json:"effective_referrer_rate,omitempty"`
	EffectiveReferrerRateSource string                  `json:"effective_referrer_rate_source,omitempty"`
	EffectivePrincipalUSD       decimal.Decimal         `json:"effective_principal_usd"`
	MarginBalanceUSD            decimal.Decimal         `json:"margin_balance_usd"`
	Tiers                       []AdtyOwnerSiteTierItem `json:"tiers"`
	NextTier                    *AdtyOwnerSiteNextTier  `json:"next_tier"`
}

func GetAdtyOwnerSiteTierProgress(siteID int) (*AdtyOwnerSiteTierProgress, error) {
	if siteID <= 0 {
		return nil, ErrAdtySiteTierInvalid
	}
	var site model.AdtySite
	if err := model.DB.Where("id = ?", siteID).First(&site).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdtySiteNotFound
		}
		return nil, err
	}
	stats, err := loadAdtySiteTierStatsTx(model.DB, siteID)
	if err != nil {
		return nil, err
	}
	var enabledTiers []model.AdtySiteTier
	if err := model.DB.Where("enabled = ? AND cost_factor IS NOT NULL AND cost_factor > 0", true).Find(&enabledTiers).Error; err != nil {
		return nil, err
	}
	slices.SortFunc(enabledTiers, func(a, b model.AdtySiteTier) int {
		if adtySiteTierHigher(a, b) {
			return 1
		}
		if adtySiteTierHigher(b, a) {
			return -1
		}
		return 0
	})

	defaultPartnerRate := adtyPartnerDefaultRatePercent()
	var currentTier *model.AdtySiteTier
	for i := range enabledTiers {
		if site.TierCode != "" && enabledTiers[i].Code == site.TierCode {
			currentTier = &enabledTiers[i]
			break
		}
	}
	if currentTier == nil && strings.TrimSpace(site.TierCode) != "" {
		var assigned model.AdtySiteTier
		res := model.DB.Where("code = ?", site.TierCode).Limit(1).Find(&assigned)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected > 0 {
			currentTier = &assigned
		}
	}

	depositRequired := decimal.Zero
	if hasAccountTable, tblErr := model.AdtyTableExists(model.DB, &model.AdtySiteWallet{}); tblErr != nil {
		return nil, tblErr
	} else if hasAccountTable {
		var marginWallet model.AdtySiteWallet
		res := model.DB.Select("required_balance").
			Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, siteID, model.AdtySiteWalletMargin).
			Limit(1).Find(&marginWallet)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected > 0 && marginWallet.RequiredBalance.IsPositive() {
			depositRequired = marginWallet.RequiredBalance
		}
	}
	if !depositRequired.IsPositive() && currentTier != nil && currentTier.DepositUSD.IsPositive() {
		depositRequired = currentTier.DepositUSD
	}

	tierName := site.TierCode
	partnerRate := defaultPartnerRate
	if currentTier != nil {
		tierName = currentTier.Name
		if currentTier.PartnerReferralRate != nil {
			partnerRate = *currentTier.PartnerReferralRate
		}
	}
	tierMode := strings.TrimSpace(site.TierMode)
	if tierMode == "" {
		tierMode = AdtySiteTierModeAuto
	}
	costFactor, _ := AdtySiteCostFactor(&site)

	defaultTier := lowestEnabledAdtySiteTier(enabledTiers)
	items := make([]AdtyOwnerSiteTierItem, 0, len(enabledTiers))
	for i := range enabledTiers {
		tier := enabledTiers[i]
		tierPartnerRate := defaultPartnerRate
		if tier.PartnerReferralRate != nil {
			tierPartnerRate = *tier.PartnerReferralRate
		}
		tierCostFactor := decimal.Zero
		if tier.CostFactor != nil {
			tierCostFactor = *tier.CostFactor
		}
		principalMet := !stats.PrincipalUSD.LessThan(tier.MinPrincipalUSD)
		depositMet := !stats.MarginBalanceUSD.LessThan(tier.DepositUSD)
		items = append(items, AdtyOwnerSiteTierItem{
			Code:                tier.Code,
			Name:                tier.Name,
			MinPrincipalUSD:     tier.MinPrincipalUSD,
			DepositUSD:          tier.DepositUSD,
			CostFactor:          tierCostFactor,
			PartnerReferralRate: tierPartnerRate,
			IsDefault:           defaultTier != nil && tier.Code == defaultTier.Code,
			IsCurrent:           site.TierCode != "" && tier.Code == site.TierCode,
			PrincipalMet:        principalMet,
			DepositMet:          depositMet,
			Qualified:           principalMet && depositMet,
		})
	}

	var nextTier *AdtyOwnerSiteNextTier
	if tierMode != AdtySiteTierModeManual && (site.Status == model.AdtySiteStatusActive || site.Status == model.AdtySiteStatusClosing) {
		for i := range enabledTiers {
			candidate := enabledTiers[i]
			isHigher := false
			if currentTier != nil {
				isHigher = adtySiteTierHigher(candidate, *currentTier)
			} else {
				isHigher = !stats.Meets(candidate)
			}
			if !isHigher {
				continue
			}
			principalRemaining := candidate.MinPrincipalUSD.Sub(stats.PrincipalUSD)
			if principalRemaining.IsNegative() {
				principalRemaining = decimal.Zero
			}
			depositRemaining := candidate.DepositUSD.Sub(stats.MarginBalanceUSD)
			if depositRemaining.IsNegative() {
				depositRemaining = decimal.Zero
			}
			candidateCostFactor := decimal.Zero
			if candidate.CostFactor != nil {
				candidateCostFactor = *candidate.CostFactor
			}
			nextTier = &AdtyOwnerSiteNextTier{
				Code:                  candidate.Code,
				Name:                  candidate.Name,
				CostFactor:            candidateCostFactor,
				MinPrincipalUSD:       candidate.MinPrincipalUSD,
				DepositUSD:            candidate.DepositUSD,
				PrincipalRemainingUSD: principalRemaining,
				DepositRemainingUSD:   depositRemaining,
			}
			break
		}
	}

	var effectiveReferrerRate *decimal.Decimal
	var effectiveReferrerRateSource string
	if site.ReferrerSiteId > 0 {
		rate, source, err := resolveAdtyPartnerRatePercentTx(model.DB, &site)
		if err != nil {
			return nil, err
		}
		effectiveReferrerRate = &rate
		effectiveReferrerRateSource = source
	}
	return &AdtyOwnerSiteTierProgress{
		TierCode:                    site.TierCode,
		TierName:                    tierName,
		TierMode:                    tierMode,
		CostFactor:                  costFactor,
		DepositRequiredUSD:          depositRequired,
		PartnerReferralRate:         partnerRate,
		EffectiveReferrerRate:       effectiveReferrerRate,
		EffectiveReferrerRateSource: effectiveReferrerRateSource,
		EffectivePrincipalUSD:       stats.PrincipalUSD,
		MarginBalanceUSD:            stats.MarginBalanceUSD,
		Tiers:                       items,
		NextTier:                    nextTier,
	}, nil
}
