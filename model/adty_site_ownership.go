package model

import "gorm.io/gorm"

// CurrentAdtySiteFinancialOwnerTx freezes new business at its SQL acceptance
// point. A plain read avoids reversing the user -> site lock order in billing.
func CurrentAdtySiteFinancialOwnerTx(tx *gorm.DB, siteID int) (int, error) {
	if siteID <= 0 {
		return 0, nil
	}
	var site AdtySite
	if err := tx.Select("owner_user_id").First(&site, siteID).Error; err != nil {
		return 0, err
	}
	return site.OwnerUserId, nil
}

// ResolveAdtySiteFinancialOwnerTx returns frozenOwnerID when already recorded,
// otherwise resolving the site's owner directly from adty_sites (site handover
// is permanently retired).
func ResolveAdtySiteFinancialOwnerTx(tx *gorm.DB, siteID, frozenOwnerID int) (int, error) {
	if siteID <= 0 || frozenOwnerID > 0 {
		return frozenOwnerID, nil
	}
	return CurrentAdtySiteFinancialOwnerTx(tx, siteID)
}

// AdtyFinancialOwnerScope applies the site financial owner scope in both row and aggregate queries.
func AdtyFinancialOwnerScope(siteID, ownerID int) func(*gorm.DB) *gorm.DB {
	return adtyFinancialOwnerScope("site_owner_user_id", siteID, ownerID)
}

func AdtyWithdrawalOwnerScope(siteID, ownerID int) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		return adtyFinancialOwnerScope("user_id", siteID, ownerID)(q.Where("domain = ?", AdtyWithdrawalDomainSiteOwner))
	}
}

func adtyFinancialOwnerScope(column string, siteID, ownerID int) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		if ownerID <= 0 || siteID <= 0 {
			return q.Where("1 = 0")
		}
		return q.Where("site_id = ? AND ("+column+" = ? OR ("+column+" = 0 AND ? = (SELECT owner_user_id FROM adty_sites WHERE id = ?)))", siteID, ownerID, ownerID, siteID)
	}
}

// freezeBillingSiteOwnerTx binds adjustments to their original operation or
// event. Legacy rows have zero snapshots; only a newly accepted root may use
// current management ownership.
func freezeBillingSiteOwnerTx(tx *gorm.DB, row *BillingOperation, newRoot bool) error {
	if row.SiteId <= 0 {
		return nil
	}
	if row.EarningRootKey != "" && row.EarningRootKey != row.OperationKey {
		var roots []BillingOperation
		if err := tx.Where("operation_key = ? AND user_id = ? AND site_id = ?", row.EarningRootKey, row.UserId, row.SiteId).Limit(1).Find(&roots).Error; err != nil {
			return err
		}
		if len(roots) > 0 {
			owner, err := ResolveAdtySiteFinancialOwnerTx(tx, row.SiteId, roots[0].SiteOwnerUserId)
			row.SiteOwnerUserId = owner
			return err
		}
		var events []AdtySiteEarningEvent
		if err := tx.Where("operation_key = ? AND user_id = ? AND site_id = ?", row.EarningRootKey, row.UserId, row.SiteId).Limit(1).Find(&events).Error; err != nil {
			return err
		}
		if len(events) > 0 {
			owner, err := ResolveAdtySiteFinancialOwnerTx(tx, row.SiteId, events[0].SiteOwnerUserId)
			row.SiteOwnerUserId = owner
			return err
		}
		newRoot = false
	}
	if row.SiteOwnerUserId > 0 {
		return nil
	}
	var err error
	if newRoot {
		row.SiteOwnerUserId, err = CurrentAdtySiteFinancialOwnerTx(tx, row.SiteId)
	} else {
		row.SiteOwnerUserId, err = ResolveAdtySiteFinancialOwnerTx(tx, row.SiteId, 0)
	}
	return err
}
