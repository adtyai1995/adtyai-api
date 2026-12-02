package service

import (
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// 分站客户的风控（任务 11.5）：客户在分站注册时，复用 6.5 的指纹（adty_user_fingerprints）判断
//   - 疑似自用：和站长本人 fingerprint_window_days 天内的 IP 或设备哈希相同
//   - 疑似主站迁移：和主站某个充过值的用户的设备哈希相同
//   - 跨站套利重叠：和推荐链祖先（最多 5 层）、同级兄弟站或下级子站（最多 5 层）的站长 IP/设备相同，
//     或与这些关联站已有付费客户（在线充值含团队充值，或已核销非零 site_customer 兑换码）设备相同
// 标记仅用于后台复核，不自动取消已经确认的消费价差。判断依据只给后台看。

const (
	adtyPartnerRiskMaxAncestorDepth   = 5
	adtyPartnerRiskMaxDescendantNodes = 500
)

type adtyRelatedPartnerSite struct {
	Id          int
	OwnerUserId int
}

func loadAdtySiteForRiskLookup(siteID int) *model.AdtySite {
	return loadAdtySiteForRiskLookupDB(model.DB, siteID)
}

func loadAdtySiteForRiskLookupDB(db *gorm.DB, siteID int) *model.AdtySite {
	if siteID <= 0 {
		return nil
	}
	if db == nil || db == model.DB {
		if cached := AdtySiteById(siteID); cached != nil {
			return cached
		}
	}
	if db == nil {
		db = model.DB
	}
	if db == nil {
		return nil
	}
	var s model.AdtySite
	res := db.Select("id", "owner_user_id", "referrer_site_id").Where("id = ?", siteID).Limit(1).Find(&s)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil
	}
	return &s
}

func collectAdtyRelatedPartnerSites(site *model.AdtySite) ([]adtyRelatedPartnerSite, int, int) {
	return collectAdtyRelatedPartnerSitesDB(model.DB, site)
}

func collectAdtyRelatedPartnerSitesDB(db *gorm.DB, site *model.AdtySite) ([]adtyRelatedPartnerSite, int, int) {
	if site == nil || site.Id <= 0 {
		return nil, 0, 0
	}
	if db == nil {
		db = model.DB
	}
	visited := map[int]struct{}{site.Id: {}}
	related := make([]adtyRelatedPartnerSite, 0)
	directReferrerID := 0
	directReferrerOwnerID := 0

	addSite := func(id, ownerID int) {
		if id <= 0 {
			return
		}
		if _, seen := visited[id]; seen {
			return
		}
		visited[id] = struct{}{}
		related = append(related, adtyRelatedPartnerSite{Id: id, OwnerUserId: ownerID})
	}

	// 1. Walk up the referrer chain up to 5 ancestors with cycle protection.
	cursor := site.ReferrerSiteId
	for depth := 0; depth < adtyPartnerRiskMaxAncestorDepth && cursor > 0; depth++ {
		if _, seen := visited[cursor]; seen {
			break
		}
		anc := loadAdtySiteForRiskLookupDB(db, cursor)
		if anc == nil {
			break
		}
		if depth == 0 {
			directReferrerID = anc.Id
			directReferrerOwnerID = anc.OwnerUserId
		}
		addSite(anc.Id, anc.OwnerUserId)
		cursor = anc.ReferrerSiteId
	}

	if db != nil {
		// 2. Sibling sites under the same direct referrer.
		if site.ReferrerSiteId > 0 && site.ReferrerSiteId != site.Id {
			var siblings []struct {
				Id          int
				OwnerUserId int
			}
			if err := db.Model(&model.AdtySite{}).
				Select("id, owner_user_id").
				Where("referrer_site_id = ? AND id <> ?", site.ReferrerSiteId, site.Id).
				Scan(&siblings).Error; err != nil {
				common.SysError(common.LogText("site partner sibling lookup failed site=%d: %s", site.Id, err.Error()))
			} else {
				for _, sib := range siblings {
					addSite(sib.Id, sib.OwnerUserId)
				}
			}
		}
		// 3. Descendant sites referred by this site via BFS up to 5 levels (symmetric with payout overlap).
		frontier := []int{site.Id}
		descendantCount := 0
		for depth := 0; depth < adtyPartnerRiskMaxAncestorDepth && len(frontier) > 0 && descendantCount < adtyPartnerRiskMaxDescendantNodes; depth++ {
			remaining := adtyPartnerRiskMaxDescendantNodes - descendantCount
			var children []struct {
				Id          int
				OwnerUserId int
			}
			if err := db.Model(&model.AdtySite{}).
				Select("id, owner_user_id").
				Where("referrer_site_id IN ?", frontier).
				Order("id ASC").
				Limit(remaining).
				Scan(&children).Error; err != nil {
				common.SysError(common.LogText("site partner descendant lookup failed site=%d depth=%d: %s", site.Id, depth+1, err.Error()))
				break
			}
			nextFrontier := make([]int, 0, len(children))
			for _, child := range children {
				if child.Id <= 0 {
					continue
				}
				if _, seen := visited[child.Id]; seen {
					continue
				}
				addSite(child.Id, child.OwnerUserId)
				nextFrontier = append(nextFrontier, child.Id)
				descendantCount++
				if descendantCount >= adtyPartnerRiskMaxDescendantNodes {
					break
				}
			}
			frontier = nextFrontier
		}
	}

	return related, directReferrerID, directReferrerOwnerID
}

// adtyRecordSiteCustomerWithRiskLookupTx runs site customer risk checks on tx
// (avoiding single-connection SQLite deadlocks) before persisting AdtySiteCustomer.
func adtyRecordSiteCustomerWithRiskLookupTx(tx *gorm.DB, userId, siteId int, ipHash, deviceHash, termsVersion string) error {
	var riskFlag, riskReason string
	if ipHash != "" || deviceHash != "" {
		riskFlag, riskReason = adtyCheckSiteCustomerRiskDB(tx, siteId, userId, ipHash, deviceHash)
	}
	return adtyRecordSiteCustomerWithRiskTx(tx, userId, siteId, termsVersion, riskFlag, riskReason)
}

// adtyCheckSiteCustomerRisk 在 AdtyRecordSiteCustomer 里调用（11.2 的注册钩子）。
func adtyCheckSiteCustomerRisk(siteId, userId int, ipHash, deviceHash string) (flag, reason string) {
	return adtyCheckSiteCustomerRiskDB(model.DB, siteId, userId, ipHash, deviceHash)
}

func adtyCheckSiteCustomerRiskDB(db *gorm.DB, siteId, userId int, ipHash, deviceHash string) (flag, reason string) {
	if db == nil {
		db = model.DB
	}
	cfg := resellerSetting()
	if db == nil || (ipHash == "" && deviceHash == "") {
		return "", ""
	}
	if hasFP, fpErr := model.AdtyTableExists(db, &model.AdtyUserFingerprint{}); fpErr != nil || !hasFP {
		return "", ""
	}
	site := loadAdtySiteForRiskLookupDB(db, siteId)
	if site == nil {
		return "", ""
	}
	since := time.Now().Unix() - int64(max(cfg.FingerprintWindowDays, 1))*86400
	if cfg.SelfUseCheckEnabled {
		query := db.Model(&model.AdtyUserFingerprint{}).Where("user_id = ? AND created_at >= ?", site.OwnerUserId, since)
		switch {
		case ipHash != "" && deviceHash != "":
			query = query.Where("(ip_hash = ? OR device_hash = ?)", ipHash, deviceHash)
		case ipHash != "":
			query = query.Where("ip_hash = ?", ipHash)
		default:
			query = query.Where("device_hash = ?", deviceHash)
		}
		var matches int64
		if err := query.Count(&matches).Error; err != nil {
			common.SysError(common.LogText("site self-use check failed user=%d: %s", userId, err.Error()))
		} else if matches > 0 {
			return model.AdtySiteRiskSelfUse, "shares an IP or device with the site owner"
		}
	}
	hasPaymentOrder, poErr := model.AdtyTableExists(db, &model.PaymentOrder{})
	if poErr != nil {
		common.SysError(common.LogText("site risk payment_orders table check failed user=%d: %s", userId, poErr.Error()))
	}
	if cfg.MigrationCheckEnabled && deviceHash != "" && hasPaymentOrder {
		// 主站用户：site_id = 0，并且有成功的充值（含个人与团队充值）。
		paid := db.Model(&model.PaymentOrder{}).Select("user_id").Where("status = ?", common.TopUpStatusSuccess)
		mainUsers := db.Model(&model.User{}).Select("id").Where("site_id = 0 AND id <> ? AND id IN (?)", userId, paid)
		var matches int64
		if err := db.Model(&model.AdtyUserFingerprint{}).
			Where("device_hash = ? AND created_at >= ? AND user_id IN (?)", deviceHash, since, mainUsers).
			Count(&matches).Error; err != nil {
			common.SysError(common.LogText("site migration check failed user=%d: %s", userId, err.Error()))
		} else if matches > 0 {
			return model.AdtySiteRiskMigration, "shares a device with a paying main-site customer"
		}
	}

	relatedSites, directReferrerID, directReferrerOwnerID := collectAdtyRelatedPartnerSitesDB(db, site)
	if len(relatedSites) == 0 {
		return "", ""
	}
	relatedSiteIDs := make([]int, 0, len(relatedSites))
	relatedOwnerIDs := make([]int, 0, len(relatedSites))
	ownerSeen := make(map[int]struct{}, len(relatedSites))
	for _, rs := range relatedSites {
		relatedSiteIDs = append(relatedSiteIDs, rs.Id)
		if rs.OwnerUserId > 0 && rs.OwnerUserId != site.OwnerUserId {
			if _, ok := ownerSeen[rs.OwnerUserId]; !ok {
				ownerSeen[rs.OwnerUserId] = struct{}{}
				relatedOwnerIDs = append(relatedOwnerIDs, rs.OwnerUserId)
			}
		}
	}

	if cfg.SelfUseCheckEnabled && len(relatedOwnerIDs) > 0 {
		query := db.Model(&model.AdtyUserFingerprint{}).
			Distinct("user_id").
			Where("user_id IN ? AND created_at >= ?", relatedOwnerIDs, since)
		switch {
		case ipHash != "" && deviceHash != "":
			query = query.Where("(ip_hash = ? OR device_hash = ?)", ipHash, deviceHash)
		case ipHash != "":
			query = query.Where("ip_hash = ?", ipHash)
		default:
			query = query.Where("device_hash = ?", deviceHash)
		}
		var matchedOwners []int
		if err := query.Pluck("user_id", &matchedOwners).Error; err != nil {
			common.SysError(common.LogText("site partner owner overlap check failed user=%d: %s", userId, err.Error()))
		} else if len(matchedOwners) > 0 {
			if directReferrerOwnerID > 0 && slices.Contains(matchedOwners, directReferrerOwnerID) {
				return model.AdtySiteRiskPartnerOverlap, "shares an IP or device with the referrer site owner"
			}
			return model.AdtySiteRiskPartnerOverlap, "shares an IP or device with a related partner site owner"
		}
	}

	if cfg.MigrationCheckEnabled && deviceHash != "" && len(relatedSiteIDs) > 0 {
		fpUsers := db.Model(&model.AdtyUserFingerprint{}).
			Select("user_id").
			Where("device_hash = ? AND created_at >= ?", deviceHash, since)
		if hasPaymentOrder {
			// 1. Paying customers via successful PaymentOrder (individual or team top-up) on related partner sites.
			paid := db.Model(&model.PaymentOrder{}).Select("user_id").Where("status = ?", common.TopUpStatusSuccess)
			var matchedOrderSites []int
			if err := db.Model(&model.User{}).
				Distinct("site_id").
				Where("site_id IN ? AND id <> ? AND id IN (?) AND id IN (?)", relatedSiteIDs, userId, paid, fpUsers).
				Pluck("site_id", &matchedOrderSites).Error; err != nil {
				common.SysError(common.LogText("site partner customer overlap check failed user=%d: %s", userId, err.Error()))
			} else if len(matchedOrderSites) > 0 {
				if directReferrerID > 0 && slices.Contains(matchedOrderSites, directReferrerID) {
					return model.AdtySiteRiskPartnerOverlap, "shares a device with a paying customer of the referrer site"
				}
				return model.AdtySiteRiskPartnerOverlap, "shares a device with a paying customer of a related partner site"
			}

			// 1b. Members of teams that have successful team PaymentOrders on related partner sites.
			if hasTM, tmErr := model.AdtyTableExists(db, &model.AdtyTeamMember{}); tmErr == nil && hasTM {
				paidTeams := db.Model(&model.PaymentOrder{}).
					Select("team_id").
					Where("status = ? AND team_id > 0 AND site_id IN ?", common.TopUpStatusSuccess, relatedSiteIDs)
				paidTeamMembers := db.Model(&model.AdtyTeamMember{}).
					Select("user_id").
					Where("team_id IN (?)", paidTeams)
				var matchedTeamSites []int
				if err := db.Model(&model.User{}).
					Distinct("site_id").
					Where("site_id IN ? AND id <> ? AND id IN (?) AND id IN (?)", relatedSiteIDs, userId, paidTeamMembers, fpUsers).
					Pluck("site_id", &matchedTeamSites).Error; err != nil {
					common.SysError(common.LogText("site partner team customer overlap check failed user=%d: %s", userId, err.Error()))
				} else if len(matchedTeamSites) > 0 {
					if directReferrerID > 0 && slices.Contains(matchedTeamSites, directReferrerID) {
						return model.AdtySiteRiskPartnerOverlap, "shares a device with a paying customer of the referrer site"
					}
					return model.AdtySiteRiskPartnerOverlap, "shares a device with a paying customer of a related partner site"
				}
			}
		}

		// 2. Paying customers who redeemed a non-zero site_customer voucher on related partner sites.
		if hasVoucherTable, vTblErr := model.AdtyTableExists(db, &model.AdtyVoucher{}); vTblErr != nil {
			common.SysError(common.LogText("site partner voucher table check failed user=%d: %s", userId, vTblErr.Error()))
		} else if hasVoucherTable {
			var matchedVouchers []struct {
				TargetSiteId int
				SourceSiteId int
			}
			if err := db.Model(&model.AdtyVoucher{}).
				Select("target_site_id, source_site_id").
				Where("purpose = ? AND status = ? AND redeemer_id > 0 AND redeemer_id <> ? AND (amount_usd > 0 OR quota > 0) AND (target_site_id IN ? OR (target_site_id = 0 AND source_site_id IN ?)) AND redeemer_id IN (?)",
					model.AdtyVoucherPurposeSiteCustomer, model.AdtyVoucherStatusRedeemed, userId, relatedSiteIDs, relatedSiteIDs, fpUsers).
				Scan(&matchedVouchers).Error; err != nil {
				common.SysError(common.LogText("site partner voucher customer overlap check failed user=%d: %s", userId, err.Error()))
			} else if len(matchedVouchers) > 0 {
				for _, mv := range matchedVouchers {
					vSiteID := mv.TargetSiteId
					if vSiteID == 0 {
						vSiteID = mv.SourceSiteId
					}
					if directReferrerID > 0 && vSiteID == directReferrerID {
						return model.AdtySiteRiskPartnerOverlap, "shares a device with a paying customer of the referrer site"
					}
				}
				return model.AdtySiteRiskPartnerOverlap, "shares a device with a paying customer of a related partner site"
			}
		}
	}
	return "", ""
}
