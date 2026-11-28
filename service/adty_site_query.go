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
	HomePageContent    *string
	SeoIndex           *bool
	Reason             string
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
		if err := checkAdtySiteTargetActorTx(tx, &site, adminId, actorRole, denyAdminTarget); err != nil {
			return err
		}
		if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting {
			return ErrAdtySiteStatus
		}
		old := map[string]any{"cost_factor": site.CostFactor, "visibility": site.Visibility}
		updates := map[string]any{}
		var pendingNotice *decimal.Decimal
		var pendingAt int64
		switch {
		case adjust.ClearCostFactor:
			updates["cost_factor"] = nil
			updates["pending_cost_factor"] = gorm.Expr("NULL")
			updates["pending_cost_factor_at"] = 0
		case adjust.CostFactor != nil:
			current, hasCurrent := AdtySiteCostFactor(&site)
			delay := resellerSetting().MarkupIncreaseDelayHours
			if hasCurrent && adjust.CostFactor.GreaterThan(current) && delay > 0 {
				pendingAt = time.Now().Unix() + int64(delay)*3600
				updates["pending_cost_factor"] = *adjust.CostFactor
				updates["pending_cost_factor_at"] = pendingAt
				pendingNotice = adjust.CostFactor
			} else {
				updates["cost_factor"] = *adjust.CostFactor
				updates["pending_cost_factor"] = gorm.Expr("NULL")
				updates["pending_cost_factor_at"] = 0
			}
		}
		if adjust.Visibility != nil {
			updates["visibility"] = strings.TrimSpace(*adjust.Visibility)
		}
		switch {
		case adjust.ClearAllowedGroups:
			updates["allowed_groups"] = ""
		case adjust.AllowedGroups != nil:
			updates["allowed_groups"] = allowedGroupsEncoded
		}
		if adjust.ContactInfo != nil {
			updates["contact_info"] = truncateText(strings.TrimSpace(*adjust.ContactInfo), 500)
		}
		if adjust.SeoIndex != nil {
			updates["seo_index"] = *adjust.SeoIndex
		}
		if adjust.HomePageContent != nil {
			content := strings.TrimSpace(*adjust.HomePageContent)
			if err := validateAdtySiteHomePageContent(content); err != nil {
				return err
			}
			updates["home_page_content"] = content
		}
		if len(adjust.Brand) > 0 {
			var brand AdtySiteBrandInput
			if strings.TrimSpace(site.Brand) != "" {
				_ = common.UnmarshalJsonStr(site.Brand, &brand)
			}
			fields := map[string]*string{
				"name": &brand.Name, "title": &brand.Title, "notice": &brand.Notice,
				"support_contact":  &brand.SupportContact,
				"tawk_property_id": &brand.TawkPropertyID, "tawk_widget_id": &brand.TawkWidgetID,
				"wallet_notice": &brand.WalletNotice, "voucher_purchase_url": &brand.VoucherPurchaseURL,
				"docs_url": &brand.DocsURL,
			}
			for key, val := range adjust.Brand {
				if key == "tagline" || key == "theme_color" {
					continue
				}
				dest, ok := fields[key]
				if !ok {
					return ErrAdtySiteBrandInvalid
				}
				*dest = val
			}
			normalized, normErr := NormalizeAdtySiteBrand(brand)
			if normErr != nil {
				return normErr
			}
			rawBrand, mErr := common.Marshal(normalized)
			if mErr != nil {
				return mErr
			}
			updates["brand"] = string(rawBrand)
		}
		if len(updates) == 0 {
			return nil
		}
		_, costChanged = updates["cost_factor"]
		if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(updates).Error; err != nil {
			return err
		}
		if pendingNotice != nil {
			site.PendingCostFactor = pendingNotice
			site.PendingCostFactorAt = pendingAt
			pendingScheduled = true
		}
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
	updated, err := GetAdtySite(siteId)
	if err == nil && costChanged && AdtyOnSiteCostFactorChanged != nil {
		AdtyOnSiteCostFactorChanged(updated)
	}
	if err == nil && pendingScheduled && updated != nil && updated.PendingCostFactor != nil && updated.PendingCostFactorAt > 0 {
		adtyNotifySiteCostFactorPending(updated)
	}
	return updated, eventID, err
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
		if AdtyOnSiteCostFactorChanged != nil {
			for _, id := range changedSiteIDs {
				if updated, getErr := GetAdtySite(id); getErr == nil && updated != nil {
					AdtyOnSiteCostFactorChanged(updated)
				}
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
		if AdtyOnSiteCostFactorChanged != nil {
			for _, id := range changedSiteIDs {
				if updated, getErr := GetAdtySite(id); getErr == nil && updated != nil {
					AdtyOnSiteCostFactorChanged(updated)
				}
			}
		}
	}
	return applied, nil
}

// AdtyOnSiteCostFactorChanged 在管理员改了单站 d 之后调用（11.9 的站内信和邮件通知挂在这里）。
var AdtyOnSiteCostFactorChanged func(site *model.AdtySite)

// ListLeftoverPausedAdtySites returns leftover status=paused rows for Root review.
// It does not change any site status.
func ListLeftoverPausedAdtySites() ([]model.AdtySite, error) {
	var sites []model.AdtySite
	if err := model.DB.Where("status = ?", model.AdtySiteStatusPaused).Order("id ASC").Find(&sites).Error; err != nil {
		return nil, err
	}
	return sites, nil
}

func RepairLeftoverPausedAdtySiteWithAudit(siteId, adminId int, outcome string, plan AdtySiteClosePlan) (*model.AdtySite, string, bool, error) {
	switch strings.TrimSpace(outcome) {
	case AdtyPausedRepairOutcomeActive:
		site, eventID, err := repairLeftoverPausedAdtySiteToActiveWithAudit(siteId, adminId, plan.Reason)
		return site, eventID, false, err
	case AdtyPausedRepairOutcomeClose:
		plan.TransferTo = 0
		plan.ClawBack = false
		return scheduleAdtySiteCloseWithAudit(siteId, adminId, plan, model.AdtySiteStatusPaused)
	default:
		return nil, "", false, ErrAdtySiteStatus
	}
}

func repairLeftoverPausedAdtySiteToActiveWithAudit(siteId, adminId int, reason string) (*model.AdtySite, string, error) {
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteId).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if site.Status != model.AdtySiteStatusPaused {
			return ErrAdtySitePausedRepair
		}
		updates := map[string]any{"status": model.AdtySiteStatusActive}
		if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(updates).Error; err != nil {
			return err
		}
		var auditErr error
		auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "paused_repair", adminId,
			map[string]any{"status": site.Status},
			map[string]any{"status": model.AdtySiteStatusActive, "outcome": AdtyPausedRepairOutcomeActive},
			reason)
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
	site, err := GetAdtySite(siteId)
	return site, eventID, err
}

// ResolveAdtySiteMarkup 在一个站的定价里按官方「全局 + 单模型独立加价」取存储 k（11.4）。
// 若该模型存在适用的单模型独立加价，取其中最具体的一行（客户+分组 → 客户 → 全站+分组 → 全站）。
// 否则取最具体的空模型/全局行，新模型继承该全局加价。正数 k（含小于 1）都会采用。
// 因此更具体的单模型仍覆盖更不具体的单模型；没有单模型时，更具体的空模型仍覆盖更不具体的空模型；
// 站点级（或更不具体的）单模型不会被更具体但空模型的客户/分组行盖掉。
// modelName 为空时只使用空模型默认行，不计单模型行。
func ResolveAdtySiteMarkup(prices []model.AdtySitePrice, userId int, group, modelName string) decimal.Decimal {
	return resolveAdtySitePrice(prices, userId, group, modelName).Markup
}

func resolveAdtySitePrice(prices []model.AdtySitePrice, userId int, group, modelName string) model.AdtySitePrice {
	modelName = adtyNormalizeSitePriceModel(modelName)
	bestModelRank, bestEmptyRank := 0, 0
	var bestModel, bestEmpty model.AdtySitePrice
	for _, price := range prices {
		if !price.Markup.IsPositive() {
			continue
		}
		rank := 0
		switch {
		case price.UserId == userId && userId != 0 && price.Group == group && group != "":
			rank = 4
		case price.UserId == userId && userId != 0 && price.Group == "":
			rank = 3
		case price.UserId == 0 && price.Group == group && group != "":
			rank = 2
		case price.UserId == 0 && price.Group == "":
			rank = 1
		}
		if rank == 0 {
			continue
		}
		rowModel := adtyNormalizeSitePriceModel(price.Model)
		if rowModel != "" && rowModel != modelName {
			continue
		}
		if rowModel != "" {
			if rank >= bestModelRank {
				bestModelRank = rank
				bestModel = price
			}
			continue
		}
		if rank >= bestEmptyRank {
			bestEmptyRank = rank
			bestEmpty = price
		}
	}
	if bestModelRank > 0 {
		return bestModel
	}
	if bestEmptyRank > 0 {
		return bestEmpty
	}
	return model.AdtySitePrice{Markup: decimal.NewFromInt(1)}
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
