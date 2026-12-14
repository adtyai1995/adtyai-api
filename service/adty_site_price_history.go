package service

import (
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// LoadAdtySitePricing reads prices and their version within a read-only snapshot transaction
// without acquiring an exclusive row lock on adty_sites.
func LoadAdtySitePricing(siteID, userID int) ([]model.AdtySitePrice, int64, error) {
	prices := []model.AdtySitePrice{}
	var version int64
	err := readPricingSnapshot(func(tx *gorm.DB) error {
		var site model.AdtySite
		if err := tx.Select("id").First(&site, siteID).Error; err != nil {
			return err
		}
		if err := tx.Where("site_id = ? AND user_id = ?", siteID, userID).Order("id").Find(&prices).Error; err != nil {
			return err
		}
		var err error
		version, err = adtySitePricingVersionTx(tx, siteID, userID)
		return err
	})
	return prices, version, err
}

// Return the same site's allowed groups, rows and optimistic lock token from
// a single MVCC snapshot, including when there are no overrides left.
func LoadAdtyOwnerPricing(site *model.AdtySite) ([]model.AdtySitePrice, int64, []AdtyPricingGroup, error) {
	prices := []model.AdtySitePrice{}
	var version int64
	var groups []AdtyPricingGroup
	var fresh model.AdtySite
	err := readPricingSnapshot(func(tx *gorm.DB) error {
		if err := tx.Where("id = ? AND owner_user_id = ?", site.Id, site.OwnerUserId).First(&fresh).Error; err != nil {
			return err
		}
		if err := tx.Where(`site_id = ? AND user_id = 0 AND model = '' AND ("group" = '' OR group_enabled)`, site.Id).Order("id").Find(&prices).Error; err != nil {
			return err
		}
		var err error
		version, err = adtySitePricingVersionTx(tx, site.Id, 0)
		if err != nil {
			return err
		}
		groups, err = pricingGroupsTx(tx, &fresh)
		return err
	})
	if err == nil {
		*site = fresh
	}
	return prices, version, groups, err
}

func ListAdtySitePricingHistory(siteID, userID, offset, limit int) ([]model.AdtyPriceRevision, int64, error) {
	if siteID <= 0 || userID < 0 {
		return nil, 0, ErrAdtySiteNotFound
	}
	return model.ListAdtyPriceRevisions(siteID, userID, offset, limit)
}
