package model

import (
	"math"
	"strings"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func backfillAdtySiteMarketingPolicies(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		const needsPolicy = "marketing_policy_initialized IS NULL OR marketing_policy_initialized = ?"
		var count int64
		if err := tx.Model(&AdtySite{}).Where(needsPolicy, false).Count(&count).Error; err != nil || count == 0 {
			return err
		}
		fields := map[string]string{
			"adty_site_referral.pending_coverage_cap":     "pending_coverage_cap",
			"adty_site_referral.observation_days":         "observation_days",
			"adty_site_invite_withdraw.min_usd":           "invite_withdraw_min",
			"adty_site_invite_withdraw.fee_usd":           "invite_withdraw_fee",
			"adty_site_invite_withdraw.cny_rate":          "invite_withdraw_cny_rate",
			"adty_reseller_setting.trial_grant_max_usd":   "trial_grant_max_usd",
			"adty_reseller_setting.trial_grant_daily_usd": "trial_grant_daily_usd",
		}
		keys := make([]string, 0, len(fields))
		for key := range fields {
			keys = append(keys, key)
		}
		updates := map[string]any{"marketing_policy_initialized": true}
		var options []Option
		hasOptionTable, err := AdtyTableExists(tx, &Option{})
		if err != nil {
			return err
		}
		if hasOptionTable {
			if err := tx.Where(map[string]any{"key": keys}).Find(&options).Error; err != nil {
				return err
			}
		}
		for _, op := range options {
			value, err := decimal.NewFromString(strings.TrimSpace(op.Value))
			if err != nil || value.IsNegative() {
				continue
			}
			column := fields[op.Key]
			if column == "observation_days" {
				if value.IsInteger() && value.IsPositive() && value.LessThanOrEqual(decimal.NewFromInt(math.MaxInt32)) {
					updates[column] = value.IntPart()
				}
				continue
			}
			if !value.LessThan(decimal.New(1, 12)) {
				continue
			}
			if value.IsZero() && (column == "pending_coverage_cap" || column == "invite_withdraw_min" || column == "invite_withdraw_cny_rate") {
				continue
			}
			updates[column] = value
		}
		// Older orders without a referral snapshot used the enabled flag and bind-time rate.
		var legacySiteRows []AdtySite
		if err := tx.Select("id", "referral_rate_config").Where(needsPolicy, false).Find(&legacySiteRows).Error; err != nil {
			return err
		}
		disableLegacy := updates["pending_coverage_cap"] == nil || updates["observation_days"] == nil
		for _, ls := range legacySiteRows {
			if ls.ReferralRateConfig.Data == nil || ls.ReferralRateConfig.Data.LegacyEnabled != nil {
				continue
			}
			stored := *ls.ReferralRateConfig.Data
			prev := stored.Enabled
			stored.LegacyEnabled = &prev
			if disableLegacy {
				stored.Enabled = false
			}
			if err := tx.Model(&AdtySite{}).Where("id = ?", ls.Id).
				Update("referral_rate_config", AdtyJSONObject[AdtySiteReferralRateStored]{Data: &stored}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&AdtySite{}).Where(needsPolicy, false).UpdateColumns(updates).Error
	})
}
