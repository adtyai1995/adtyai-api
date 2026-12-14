package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GetAdtySite 按 id 取站点。
func GetAdtySite(siteId int) (*model.AdtySite, error) {
	var site model.AdtySite
	if err := model.DB.Where("id = ?", siteId).First(&site).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdtySiteNotFound
		}
		return nil, err
	}
	return &site, nil
}

// AdtySiteAdjust 是管理员对单站的调整；字段为 nil 表示不改，Clear* 改回「用全局」。
type AdtySiteAdjust struct {
	MaxMarkup          *decimal.Decimal // Deprecated: ignored for retail pricing.
	ClearMaxMarkup     bool             // Deprecated: ignored for retail pricing.
	CostFactor         *decimal.Decimal
	ClearCostFactor    bool
	Visibility         *string
	AllowedGroups      *string
	ClearAllowedGroups bool
	ContactInfo        *string
	Brand              map[string]string
	ExpectedBrand      map[string]string
	HomePageContent    *string
	SeoIndex           *bool
	Reason             string
}

func (a AdtySiteAdjust) editsSupport() bool {
	for key := range a.Brand {
		switch key {
		case "chat_provider", "salesmartly_project", "tawk_property_id", "tawk_widget_id", "support_contact":
			return true
		}
	}
	return false
}

func (a AdtySiteAdjust) emergencyChatDisable() bool {
	return len(a.Brand) == 1 && a.Brand["chat_provider"] == "off" && strings.TrimSpace(a.Reason) != "" &&
		a.CostFactor == nil && !a.ClearCostFactor && a.Visibility == nil && a.AllowedGroups == nil &&
		!a.ClearAllowedGroups && a.ContactInfo == nil && a.HomePageContent == nil && a.SeoIndex == nil
}

// AdjustAdtySite 改单站 d、k 上限、可见范围。改 d 的通知站长由 11.9 的通知接上（AdtyOnSiteCostFactorChanged）。
// checkAdtySiteTargetActorTx enforces anti-self, role hierarchy, and PAT admin-target
// restrictions against site.OwnerUserId using canonical AdtySite -> User lock order (R13-006).
func checkAdtySiteTargetActorTx(tx *gorm.DB, site *model.AdtySite, actorID, actorRole int, denyAdminTarget bool) error {
	if site == nil || site.OwnerUserId <= 0 || (actorRole <= 0 && !denyAdminTarget) {
		return nil
	}
	var owner model.User
	if err := model.AdtyLockForUpdate(tx).Select("id", "role").First(&owner, site.OwnerUserId).Error; err != nil {
		return err
	}
	if actorID > 0 && actorID == owner.Id {
		return model.ErrUserQuotaPermission
	}
	if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= owner.Role {
		return model.ErrUserQuotaPermission
	}
	if denyAdminTarget && owner.Role >= common.RoleAdminUser {
		return model.ErrAdminTargetSessionRequired
	}
	return nil
}

func AdjustAdtySiteWithAuditForActor(siteId, adminId, actorRole int, denyAdminTarget bool, adjust AdtySiteAdjust) (*model.AdtySite, string, error) {
	if err := validateSitePreset(adjust.CostFactor); err != nil {
		return nil, "", err
	}
	if adjust.Visibility != nil && strings.TrimSpace(*adjust.Visibility) != "" {
		values := map[string]string{}
		if err := common.UnmarshalJsonStr(*adjust.Visibility, &values); err != nil {
			return nil, "", common.NewMessage("Invalid parameters")
		}
		probe := adty_setting.ResellerSetting{Visibility: values}
		if err := adty_setting.ValidateResellerPatch(&probe, true, map[string]string{"visibility": ""}); err != nil {
			return nil, "", err
		}
	}
	var allowedGroupIDs []string
	var allowedGroupsEncoded string
	if !adjust.ClearAllowedGroups && adjust.AllowedGroups != nil {
		var err error
		allowedGroupIDs, allowedGroupsEncoded, err = parseAdtyAllowedGroupIDs(*adjust.AllowedGroups)
		if err != nil {
			return nil, "", err
		}
	}
	var site model.AdtySite
	var costChanged bool
	var pendingScheduled bool
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if len(allowedGroupIDs) > 0 {
			if missingID, err := model.LockActiveAdtyGroupsTx(tx, allowedGroupIDs); err != nil {
				if errors.Is(err, model.ErrAdtyGroupNotFound) && missingID != "" {
					return common.NewMessage("Unknown group ID {{id}} in {{key}}", map[string]any{"id": missingID, "key": "allowed_groups"})
				}
				return err
			}
		}
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteId).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting {
			return ErrAdtySiteStatus
		}
		emergencyDisable := site.Status == model.AdtySiteStatusClosing && actorRole == common.RoleRootUser && adjust.emergencyChatDisable()
		if site.Status != model.AdtySiteStatusActive && adjust.editsSupport() && !emergencyDisable {
			return ErrAdtySiteStatus
		}
		if err := model.PruneAdtySitePricingTx(tx, site, allowedGroupIDs, adminId); err != nil {
			return err
		}
		if err := checkAdtySiteTargetActorTx(tx, &site, adminId, actorRole, denyAdminTarget); err != nil {
			return err
		}
		old, updates := map[string]any{}, map[string]any{}
		set := func(key string, before, after any) {
			old[key], updates[key] = before, after
		}
		if adjust.ClearCostFactor || adjust.CostFactor != nil {
			current, hasCurrent := AdtySiteCostFactor(&site)
			delay := resellerSetting().MarkupIncreaseDelayHours
			if !adjust.ClearCostFactor && hasCurrent && adjust.CostFactor.GreaterThan(current) && delay > 0 {
				pendingScheduled = true
				set("pending_cost_factor", site.PendingCostFactor, *adjust.CostFactor)
				set("pending_cost_factor_at", site.PendingCostFactorAt, time.Now().Unix()+int64(delay)*3600)
			} else {
				costChanged = true
				if adjust.ClearCostFactor {
					set("cost_factor", site.CostFactor, nil)
				} else {
					set("cost_factor", site.CostFactor, *adjust.CostFactor)
				}
				set("pending_cost_factor", site.PendingCostFactor, nil)
				set("pending_cost_factor_at", site.PendingCostFactorAt, 0)
			}
		}
		if adjust.Visibility != nil {
			set("visibility", site.Visibility, strings.TrimSpace(*adjust.Visibility))
		}
		if adjust.ClearAllowedGroups || adjust.AllowedGroups != nil {
			set("allowed_groups", site.AllowedGroups, allowedGroupsEncoded)
		}
		if adjust.ContactInfo != nil {
			set("contact_info", site.ContactInfo, truncateText(strings.TrimSpace(*adjust.ContactInfo), 500))
		}
		if adjust.SeoIndex != nil {
			set("seo_index", site.SeoIndex, *adjust.SeoIndex)
		}
		if adjust.HomePageContent != nil {
			content := strings.TrimSpace(*adjust.HomePageContent)
			if err := validateAdtySiteHomePageContentTx(tx, content); err != nil {
				return err
			}
			set("home_page_content", site.HomePageContent, content)
		}
		if len(adjust.Brand) > 0 {
			var brand string
			var err error
			if emergencyDisable {
				brand, err = disableAdtySiteChatPreservingBrand(site.Brand, adjust.Brand, adjust.ExpectedBrand)
			} else {
				brand, err = mergeAdtySiteBrand(tx, &site, adjust.Brand, adjust.ExpectedBrand, false)
			}
			if err != nil {
				return err
			}
			set("brand", site.Brand, brand)
		}
		if len(updates) == 0 {
			return nil
		}
		// Capture the same row we audit. A separate read after commit can fail
		// or observe a later writer, including a different chat provider.
		var updated model.AdtySite
		if err := tx.Model(&updated).Clauses(clause.Returning{}).Where("id = ?", site.Id).Updates(updates).Error; err != nil {
			return err
		}
		site = updated
		var auditErr error
		auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "adjust", adminId, old, updates, adjust.Reason)
		return auditErr
	})
	if err != nil {
		return nil, "", err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	InvalidateAdtySiteCache()
	if costChanged {
		adtyNotifySiteCostFactor(&site)
	}
	if pendingScheduled {
		adtyNotifySiteCostFactorPending(&site)
	}
	return &site, eventID, nil
}

// ApplyDueAdtySiteCostFactors writes pending higher cost factors whose time has
// arrived. A later decrease clears the pending columns, so a due row is still
// an increase that was announced in advance.
func ApplyDueAdtySiteCostFactors(now int64) (int64, error) {
	var dueIDs []int
	if err := model.DB.Model(&model.AdtySite{}).
		Where("pending_cost_factor_at > 0 AND pending_cost_factor_at <= ? AND status NOT IN ?", now, []string{model.AdtySiteStatusClosed, model.AdtySiteStatusDeleting}).
		Order("id ASC").
		Pluck("id", &dueIDs).Error; err != nil {
		return 0, err
	}
	var applied int64
	changedSiteIDs := make([]int, 0, len(dueIDs))
	for _, siteID := range dueIDs {
		var rowApplied int64
		var effectiveChanged bool
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteID).First(&site).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting || site.PendingCostFactor == nil || site.PendingCostFactorAt <= 0 || site.PendingCostFactorAt > now {
				return nil
			}
			beforeEff, beforeOK := AdtySiteCostFactor(&site)
			res := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(map[string]any{
				"cost_factor":            *site.PendingCostFactor,
				"pending_cost_factor":    gorm.Expr("NULL"),
				"pending_cost_factor_at": 0,
			})
			if res.Error != nil {
				return res.Error
			}
			rowApplied = res.RowsAffected
			if rowApplied > 0 {
				afterSite := site
				val := *site.PendingCostFactor
				afterSite.CostFactor = &val
				afterSite.PendingCostFactor = nil
				afterSite.PendingCostFactorAt = 0
				afterEff, afterOK := AdtySiteCostFactor(&afterSite)
				effectiveChanged = beforeOK != afterOK || !beforeEff.Equal(afterEff)
			}
			return nil
		})
		if err != nil {
			return applied, err
		}
		applied += rowApplied
		if effectiveChanged {
			changedSiteIDs = append(changedSiteIDs, siteID)
		}
	}
	if applied > 0 {
		InvalidateAdtySiteCache()
		for _, id := range changedSiteIDs {
			if updated, getErr := GetAdtySite(id); getErr == nil && updated != nil {
				adtyNotifySiteCostFactor(updated)
			}
		}
	}
	return applied, nil
}

// ApplyDueAdtySiteTierCostFactors writes a scheduled higher performance-tier d.
func ApplyDueAdtySiteTierCostFactors(now int64) (int64, error) {
	var dueIDs []int
	if err := model.DB.Model(&model.AdtySite{}).
		Where("pending_tier_cost_factor_at > 0 AND pending_tier_cost_factor_at <= ? AND status NOT IN ?", now, []string{model.AdtySiteStatusClosed, model.AdtySiteStatusDeleting}).
		Where("(tier_mode = ? OR tier_mode IS NULL) AND (tier_code = ? OR tier_code IS NULL)", "", "").
		Order("id ASC").
		Pluck("id", &dueIDs).Error; err != nil {
		return 0, err
	}
	var applied int64
	changedSiteIDs := make([]int, 0, len(dueIDs))
	for _, siteID := range dueIDs {
		var rowApplied int64
		var effectiveChanged bool
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteID).First(&site).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting || site.PendingTierCostFactor == nil || site.PendingTierCostFactorAt <= 0 || site.PendingTierCostFactorAt > now || site.TierMode != "" || site.TierCode != "" {
				return nil
			}
			beforeEff, beforeOK := AdtySiteCostFactor(&site)
			res := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(map[string]any{
				"tier_cost_factor":            *site.PendingTierCostFactor,
				"pending_tier_cost_factor":    gorm.Expr("NULL"),
				"pending_tier_cost_factor_at": 0,
			})
			if res.Error != nil {
				return res.Error
			}
			rowApplied = res.RowsAffected
			if rowApplied > 0 {
				afterSite := site
				val := *site.PendingTierCostFactor
				afterSite.TierCostFactor = &val
				afterSite.PendingTierCostFactor = nil
				afterSite.PendingTierCostFactorAt = 0
				afterEff, afterOK := AdtySiteCostFactor(&afterSite)
				effectiveChanged = beforeOK != afterOK || !beforeEff.Equal(afterEff)
			}
			return nil
		})
		if err != nil {
			return applied, err
		}
		applied += rowApplied
		if effectiveChanged {
			changedSiteIDs = append(changedSiteIDs, siteID)
		}
	}
	if applied > 0 {
		InvalidateAdtySiteCache()
		for _, id := range changedSiteIDs {
			if updated, getErr := GetAdtySite(id); getErr == nil && updated != nil {
				adtyNotifySiteCostFactor(updated)
			}
		}
	}
	return applied, nil
}

// ResolveAdtySiteMarkup preserves the former entry point without re-enabling
// retired per-customer or per-model retail rules.
func ResolveAdtySiteMarkup(prices []model.AdtySitePrice, _ int, group, _ string) decimal.Decimal {
	return ResolveAdtySiteMarkupForGroup(prices, group)
}

// ResolveAdtySitePriceForGroup resolves the active site-wide retail rule for a
// billing group. New group pricing deliberately has a narrow scope: only
// user_id=0 and model="" rows participate. Legacy customer/model rows remain
// auditable but cannot silently become active again.
func ResolveAdtySitePriceForGroup(prices []model.AdtySitePrice, group string) model.AdtySitePrice {
	group = strings.TrimSpace(group)
	var groupRow, defaultRow model.AdtySitePrice
	groupFound, defaultFound := false, false
	for _, price := range prices {
		if price.UserId != 0 || adtyNormalizeSitePriceModel(price.Model) != "" || !price.Markup.IsPositive() {
			continue
		}
		switch {
		case group != "" && price.GroupEnabled && price.Group == group:
			if !groupFound || price.Id > groupRow.Id {
				groupRow = price
				groupFound = true
			}
		case strings.TrimSpace(price.Group) == "":
			if !defaultFound || price.Id > defaultRow.Id {
				defaultRow = price
				defaultFound = true
			}
		}
	}
	if groupFound {
		return groupRow
	}
	if defaultFound {
		return defaultRow
	}
	return model.AdtySitePrice{Markup: decimal.NewFromInt(1)}
}

// ResolveAdtySiteMarkupForGroup returns the site default multiplier or its
// active billing-group override.
func ResolveAdtySiteMarkupForGroup(prices []model.AdtySitePrice, group string) decimal.Decimal {
	return ResolveAdtySitePriceForGroup(prices, group).Markup
}

// AdtySiteDisplayHost 是站点的平台子域名主机名。
func AdtySiteDisplayHost(site *model.AdtySite) string {
	if site == nil {
		return ""
	}
	return fmt.Sprintf("%s.%s", site.Subdomain, site.RootDomain)
}

func ClearAdtySiteNoticeWithAuditForActor(siteId, adminId, actorRole int, denyAdminTarget bool, reason string) (string, string, error) {
	var old string
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteId).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if err := checkAdtySiteTargetActorTx(tx, &site, adminId, actorRole, denyAdminTarget); err != nil {
			return err
		}
		if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting {
			return ErrAdtySiteStatus
		}
		brand := map[string]any{}
		if strings.TrimSpace(site.Brand) != "" {
			if err := common.UnmarshalJsonStr(site.Brand, &brand); err != nil {
				return err
			}
		}
		old, _ = brand["notice"].(string)
		if old == "" {
			return nil
		}
		brand["notice"] = ""
		encoded, err := common.Marshal(brand)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Update("brand", string(encoded)).Error; err != nil {
			return err
		}
		var auditErr error
		auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "notice_takedown", adminId, map[string]any{"notice": old}, map[string]any{"notice": ""}, reason)
		return auditErr
	})
	if err != nil {
		return "", "", err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	InvalidateAdtySiteCache()
	return old, eventID, nil
}
