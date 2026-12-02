package service

import (
	"context"
	"errors"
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
		Where("kind = ? AND site_id IN ? AND cycle_tier_usd > ?", model.AdtySiteWalletMargin, siteIDs, newDeposit).
		Order("id ASC").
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
		updatedByCode := make(map[string]model.AdtySiteTier, len(normalized))
		updatedCodes := make([]string, 0, len(normalized))
		for _, input := range normalized {
			var current model.AdtySiteTier
			find := model.AdtyLockForUpdate(tx).Where("code = ?", input.Code).Limit(1).Find(&current)
			if find.Error != nil {
				return find.Error
			}
			if find.RowsAffected == 0 {
				if existingOnly {
					return ErrAdtySiteTierNotFound
				}
				if err := tx.Create(&input).Error; err != nil {
					return err
				}
				continue
			}
			if err := tx.Model(&model.AdtySiteTier{}).Where("id = ?", current.Id).Updates(map[string]any{
				"name": input.Name, "min_monthly_usd": input.MinMonthlyUSD,
				"min_effective_users": 0, "min_principal_usd": input.MinPrincipalUSD,
				"min_consumption_usd": decimal.Zero, "cost_factor": input.CostFactor,
				"deposit_usd": input.DepositUSD, "enabled": input.Enabled,
				"sort_order": input.SortOrder,
			}).Error; err != nil {
				return err
			}
			updatedByCode[input.Code] = input
			updatedCodes = append(updatedCodes, input.Code)
		}

		// Canonical lock order: lock all affected adty_sites in ascending id order,
		// then lock their margin wallets in ascending site_id order before updating
		// tier_cost_factor and required_balance.
		if len(updatedCodes) > 0 {
			var affectedBefore []model.AdtySite
			if err := model.AdtyLockForUpdate(tx).
				Where("tier_code IN ? AND status NOT IN ?", updatedCodes, []string{model.AdtySiteStatusClosed, model.AdtySiteStatusDeleting}).
				Order("id ASC").
				Find(&affectedBefore).Error; err != nil {
				return err
			}
			if len(affectedBefore) > 0 {
				allSiteIDs := make([]int, 0, len(affectedBefore))
				siteIDsByCode := make(map[string][]int, len(updatedCodes))
				for _, beforeSite := range affectedBefore {
					allSiteIDs = append(allSiteIDs, beforeSite.Id)
					siteIDsByCode[beforeSite.TierCode] = append(siteIDsByCode[beforeSite.TierCode], beforeSite.Id)
					input := updatedByCode[beforeSite.TierCode]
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
		if len(changedSiteIDs) > 0 {
			for id := range changedSiteIDs {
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
	return model.DB.Transaction(func(tx *gorm.DB) error {
		for _, tier := range tiers {
			tier.Id = 0
			tier.Name, tier.Code = strings.TrimSpace(tier.Name), strings.TrimSpace(tier.Code)
			tier.MinEffectiveUsers = 0
			tier.MinConsumptionUSD = decimal.Zero
			if err := ValidateAdtySiteTier(tier); err != nil {
				return err
			}
			result := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "code"}}, DoNothing: true}).Create(&tier)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return ErrAdtySiteTierConflict
			}
		}
		return nil
	})
}

var ErrAdtySiteTierConflict = common.NewMessage("This level code already exists")

func ListAdtySiteTiers() ([]model.AdtySiteTier, error) {
	var tiers []model.AdtySiteTier
	err := model.DB.Order("min_principal_usd, sort_order, id").Find(&tiers).Error
	return tiers, err
}

// AdtySiteTierStats is the lifetime snapshot used to choose a site grade.
// Only cumulative effective customer top-up principal (PrincipalUSD = max(0,
// OnlinePrincipalUSD + AdjustmentUSD)) gates upgrade/downgrade.
type AdtySiteTierStats struct {
	EffectiveUsers     int64           `json:"effective_users"`
	OnlinePrincipalUSD decimal.Decimal `json:"online_principal_usd"`
	AdjustmentUSD      decimal.Decimal `json:"adjustment_usd"`
	PrincipalUSD       decimal.Decimal `json:"principal_usd"`
	ConsumptionUSD     decimal.Decimal `json:"consumption_usd"`
}

func (stats AdtySiteTierStats) Meets(tier model.AdtySiteTier) bool {
	return !stats.PrincipalUSD.LessThan(tier.MinPrincipalUSD)
}

func adtySiteTierHigher(a, b model.AdtySiteTier) bool {
	if !a.MinPrincipalUSD.Equal(b.MinPrincipalUSD) {
		return a.MinPrincipalUSD.GreaterThan(b.MinPrincipalUSD)
	}
	if a.SortOrder != b.SortOrder {
		return a.SortOrder > b.SortOrder
	}
	return a.Id > b.Id
}

// SelectAdtySiteTier returns the highest enabled grade whose three lifetime
// thresholds are all met and whose supply discount is positive. Monthly spend is not a criterion.
func SelectAdtySiteTier(tiers []model.AdtySiteTier, stats AdtySiteTierStats) *model.AdtySiteTier {
	var selected *model.AdtySiteTier
	for i := range tiers {
		tier := &tiers[i]
		if !tier.Enabled || tier.CostFactor == nil || !tier.CostFactor.IsPositive() || !stats.Meets(*tier) {
			continue
		}
		if selected == nil || adtySiteTierHigher(*tier, *selected) {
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
	if err := tx.Model(&model.User{}).
		Where("site_id = ? AND status = ? AND staff_site_id = 0", siteID, common.UserStatusEnabled).
		Count(&stats.EffectiveUsers).Error; err != nil {
		return stats, err
	}

	// Aggregate unrefunded customer top-up principal directly in SQL, and cursor-scan
	// only refunded orders (which require exact FaceQuota/RefundRatio rounding).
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
	if err := buildEligibleTopupQuery().
		Where("o.refund_quota <= 0").
		Select("COALESCE(SUM(o.face_usd), 0) AS total").
		Scan(&unrefundedSum).Error; err != nil {
		return stats, err
	}
	principal := unrefundedSum.Total.Round(8)

	const refundedBatchSize = 1000
	lastOrderID := int64(0)
	for {
		var refundedOrders []model.PaymentOrder
		if err := buildEligibleTopupQuery().
			Select("o.id, o.face_usd, o.credit_quota, o.refund_quota").
			Where("o.refund_quota > 0 AND o.id > ?", lastOrderID).
			Order("o.id ASC").
			Limit(refundedBatchSize).
			Scan(&refundedOrders).Error; err != nil {
			return stats, err
		}
		if len(refundedOrders) == 0 {
			break
		}
		lastOrderID = refundedOrders[len(refundedOrders)-1].Id
		for i := range refundedOrders {
			principal = principal.Add(adtyRetainedTopUpUSD(&refundedOrders[i]))
		}
		if len(refundedOrders) < refundedBatchSize {
			break
		}
	}
	principal = principal.Round(8)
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

func applyAdtySiteTierAssignmentTx(tx *gorm.DB, siteID int, selected *model.AdtySiteTier, now int64) error {
	updates := map[string]any{
		"tier_code": "", "tier_mode": AdtySiteTierModeAuto, "tier_updated_at": now,
		"pending_tier_cost_factor": nil, "pending_tier_cost_factor_at": 0,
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
// not manually pinned. Re-runs of the same period are idempotent.
func EvaluateDueAdtySiteTiers(now int64) error {
	periodID := AdtySiteTierPeriodID(now)
	var ids []int
	if err := model.DB.Model(&model.AdtySite{}).
		Where("status IN ?", []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).
		Where("tier_mode IS NULL OR tier_mode = ? OR tier_mode = ?", "", AdtySiteTierModeAuto).
		Pluck("id", &ids).Error; err != nil {
		return err
	}
	var first error
	for _, id := range ids {
		if _, err := EvaluateAdtySiteTierAt(id, now, periodID); err != nil && first == nil {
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

func startAdtySiteCostFactorTask() {
	runAdtyTickerTaskWithOptions("site_cost_factor_due", 15*time.Second, 5*time.Minute, true, func(ctx context.Context) {
		if ctx.Err() != nil {
			return
		}
		now := time.Now().Unix()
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
	var site model.AdtySite
	costChanged := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// P1-06: Match saveAdtySiteTiers canonical lock order:
		// AdtySiteTier (code ASC) -> AdtySite -> AdtySiteWallet(margin),
		// preventing lost updates and AB-BA deadlocks with concurrent Root tier edits.
		var selected *model.AdtySiteTier
		var lockedTiers []model.AdtySiteTier
		if code != "" {
			selected = &model.AdtySiteTier{}
			if err := model.AdtyLockForUpdate(tx).Where("code = ? AND enabled = ?", code, true).First(selected).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtySiteTierNotFound
				}
				return err
			}
			if selected.CostFactor == nil || !selected.CostFactor.IsPositive() {
				return ErrAdtySiteTierInvalid
			}
		} else if mode == AdtySiteTierModeAuto {
			if err := model.AdtyLockForUpdate(tx).Where("enabled = ?", true).Order("code ASC").Find(&lockedTiers).Error; err != nil {
				return err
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
			"tier_cost_factor":         selected.CostFactor,
			"pending_tier_cost_factor": nil, "pending_tier_cost_factor_at": 0,
		}
		if err := tx.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletMargin).
			Update("required_balance", selected.DepositUSD).Error; err != nil {
			return err
		}
		if err := downgradeMarginCycleTierTx(tx, []int{siteID}, selected.DepositUSD); err != nil {
			return err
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
