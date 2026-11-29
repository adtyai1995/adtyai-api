package service

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// errSiteInviteNeedsReview refuses the bind. The anomaly row is written after
// this transaction rolls back, so the review fact is not discarded with the invite.
var errSiteInviteNeedsReview = common.NewMessage("This invite needs review")

// BindSiteInviteFromIP records one direct site invite and keeps the client IP hash.
// It serializes on locked inviter/invitee user rows with first-payment completion
// so a concurrent paid order cannot leave a post-payment binding.
func BindSiteInviteFromIP(siteID, inviterID, inviteeID int, ipHash string) error {
	if siteID <= 0 || inviterID <= 0 || inviteeID <= 0 || inviterID == inviteeID {
		return common.NewMessage("Invalid parameters")
	}
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		return bindSiteInviteFromIPTx(tx, siteID, inviterID, inviteeID, ipHash)
	})
	if err == errSiteInviteNeedsReview {
		if writeErr := recordSiteInviteBatchAnomaly(siteID, inviterID); writeErr != nil {
			return writeErr
		}
	}
	return err
}

func bindSiteInviteFromIPTx(tx *gorm.DB, siteID, inviterID, inviteeID int, ipHash string) error {
	if siteID <= 0 || inviterID <= 0 || inviteeID <= 0 || inviterID == inviteeID {
		return common.NewMessage("Invalid parameters")
	}
	firstID, secondID := inviterID, inviteeID
	if secondID < firstID {
		firstID, secondID = secondID, firstID
	}
	var firstUser, secondUser model.User
	if err := model.AdtyLockForUpdate(tx).First(&firstUser, firstID).Error; err != nil {
		return err
	}
	if err := model.AdtyLockForUpdate(tx).First(&secondUser, secondID).Error; err != nil {
		return err
	}
	inviter, invitee := firstUser, secondUser
	if inviterID != firstID {
		inviter, invitee = secondUser, firstUser
	}
	if inviter.SiteId != siteID || invitee.SiteId != siteID ||
		inviter.Status != common.UserStatusEnabled || invitee.Status != common.UserStatusEnabled ||
		inviter.StaffSiteId != 0 || invitee.StaffSiteId != 0 ||
		inviter.Role != common.RoleCommonUser || invitee.Role != common.RoleCommonUser {
		return common.NewMessage("No permission to perform this action")
	}
	if isEmp, empErr := adtyIsIndependentTeamEmployeeTx(tx, inviterID); empErr != nil {
		return empErr
	} else if isEmp {
		return common.NewMessage("No permission to perform this action")
	}
	if isEmp, empErr := adtyIsIndependentTeamEmployeeTx(tx, inviteeID); empErr != nil {
		return empErr
	} else if isEmp {
		return common.NewMessage("No permission to perform this action")
	}
	var site model.AdtySite
	if err := tx.First(&site, siteID).Error; err != nil {
		return err
	}
	if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusClosing || site.Status == model.AdtySiteStatusDeleting {
		return common.NewMessage("Site is not open for registration")
	}
	rate, rateFound, err := model.GetAdtySiteReferralRate(tx, siteID)
	if err != nil {
		return err
	}
	if !rateFound {
		return common.NewMessage("Site invite rate is not configured")
	}
	if !rate.Enabled {
		return common.NewMessage("Site referral is disabled")
	}
	effectiveRate := rate.Rate
	if aff, affFound, affErr := loadSiteReferralAffiliateTx(tx, siteID, inviterID); affErr != nil {
		return affErr
	} else if affFound {
		if aff.Status == model.AdtySiteAffiliateStatusDisabled {
			return common.NewMessage("This affiliate is disabled")
		}
		if aff.RateOverride != nil {
			effectiveRate = *aff.RateOverride
		}
	}
	if !effectiveRate.IsPositive() {
		return common.NewMessage("Site invite rate is not configured")
	}
	var paid int64
	if err := tx.Model(&model.PaymentOrder{}).Where("user_id = ? AND status IN ?", inviteeID, []string{common.TopUpStatusSuccess, model.TopUpStatusRefunded}).Count(&paid).Error; err != nil {
		return err
	}
	if paid > 0 {
		return common.NewMessage("This customer already has a paid order")
	}
	var existingRaw model.ReferralBinding
	lookup := tx.Where("site_id > 0 AND invitee_user_id = ?", inviteeID).Limit(1).Find(&existingRaw)
	if lookup.Error != nil {
		return lookup.Error
	}
	if lookup.RowsAffected > 0 {
		existing := existingRaw.ToAdtySiteInvite()
		if existing.InviterId != inviterID || existing.SiteId != siteID {
			return common.NewMessage("Invitee already has an inviter")
		}
		return nil
	}
	// R14-025: Prevent mutual or cyclic subsite invite chains (matching main-site referral rules).
	ancestorID := inviterID
	visited := map[int]struct{}{inviteeID: {}}
	for hops := 0; hops < 64 && ancestorID > 0; hops++ {
		if _, seen := visited[ancestorID]; seen {
			return common.NewMessage("Cannot create a circular invite relationship")
		}
		visited[ancestorID] = struct{}{}
		var parent model.ReferralBinding
		parentLookup := tx.Select("inviter_user_id").Where("site_id = ? AND invitee_user_id = ?", siteID, ancestorID).Limit(1).Find(&parent)
		if parentLookup.Error != nil {
			return parentLookup.Error
		}
		if parentLookup.RowsAffected == 0 || parent.InviterUserId <= 0 {
			break
		}
		ancestorID = parent.InviterUserId
	}
	callerIP := strings.TrimSpace(ipHash)
	trimmedIP := callerIP
	hasFingerprintTable, fpTableErr := model.AdtyTableExists(tx, &model.AdtyUserFingerprint{})
	if fpTableErr != nil {
		return fpTableErr
	}
	if trimmedIP == "" && hasFingerprintTable {
		var latestFP model.AdtyUserFingerprint
		if err := tx.Select("ip_hash").
			Where("user_id = ? AND ip_hash <> ''", inviteeID).
			Order("id DESC").Limit(1).Find(&latestFP).Error; err != nil {
			return err
		}
		trimmedIP = strings.TrimSpace(latestFP.IpHash)
	}
	// P1-07: Root's global batch-register defense baseline always runs and cannot be
	// disabled by setting a site-level BatchRegisterThreshold to 0 or any other value.
	if err := refuseSiteInviteBatchTx(tx, siteID, inviterID, trimmedIP); err != nil {
		return err
	}
	riskFlag := ""
	selfInviteDays := int64(30)
	if site.MarketingPolicy.SelfInviteWindowDays != nil {
		selfInviteDays = *site.MarketingPolicy.SelfInviteWindowDays
	}
	if selfInviteDays > 0 && hasFingerprintTable {
		since := time.Now().Unix() - selfInviteDays*86400
		ipSet := map[string]struct{}{}
		deviceSet := map[string]struct{}{}
		if callerIP != "" {
			ipSet[callerIP] = struct{}{}
		}
		var inviteeFPs []model.AdtyUserFingerprint
		if err := tx.Where("user_id = ? AND created_at >= ?", inviteeID, since).Order("id DESC").Find(&inviteeFPs).Error; err != nil {
			return err
		}
		for _, fp := range inviteeFPs {
			if v := strings.TrimSpace(fp.IpHash); v != "" {
				ipSet[v] = struct{}{}
				if trimmedIP == "" {
					trimmedIP = v
				}
			}
			if v := strings.TrimSpace(fp.DeviceHash); v != "" {
				deviceSet[v] = struct{}{}
			}
		}
		ips := make([]string, 0, len(ipSet))
		for v := range ipSet {
			ips = append(ips, v)
		}
		devices := make([]string, 0, len(deviceSet))
		for v := range deviceSet {
			devices = append(devices, v)
		}
		if len(ips) > 0 || len(devices) > 0 {
			fpQ := tx.Model(&model.AdtyUserFingerprint{}).Where("user_id = ? AND created_at >= ?", inviterID, since)
			switch {
			case len(ips) > 0 && len(devices) > 0:
				fpQ = fpQ.Where("(ip_hash IN ? OR device_hash IN ?)", ips, devices)
			case len(ips) > 0:
				fpQ = fpQ.Where("ip_hash IN ?", ips)
			default:
				fpQ = fpQ.Where("device_hash IN ?", devices)
			}
			var fpMatches int64
			if err := fpQ.Count(&fpMatches).Error; err != nil {
				return err
			}
			if fpMatches > 0 {
				riskFlag = model.ReferralRiskSelfInvite
				note := "self invite: invitee shares IP or device with the inviter"
				if err := upsertSiteReferralAffiliateRiskTx(tx, siteID, inviterID, false, model.ReferralRiskSelfInvite, note); err != nil {
					return err
				}
				if err := upsertSiteReferralAffiliateRiskTx(tx, siteID, inviteeID, false, model.ReferralRiskSelfInvite, note); err != nil {
					return err
				}
			}
		}
	}
	inviteRow := model.FromAdtySiteInvite(model.AdtySiteInvite{
		SiteId: siteID, InviterId: inviterID, InviteeId: inviteeID, Rate: effectiveRate, IpHash: trimmedIP, RiskFlag: riskFlag, CreatedAt: time.Now().Unix(),
	})
	if err := tx.Create(&inviteRow).Error; err != nil {
		return err
	}
	if site.MarketingPolicy.BatchRegisterThreshold != nil && *site.MarketingPolicy.BatchRegisterThreshold > 0 && trimmedIP != "" {
		hours := int64(24)
		if site.MarketingPolicy.BatchRegisterWindowHours != nil && *site.MarketingPolicy.BatchRegisterWindowHours > 0 {
			hours = *site.MarketingPolicy.BatchRegisterWindowHours
		}
		since := time.Now().Unix() - hours*3600
		var recentCount int64
		if err := tx.Model(&model.ReferralBinding{}).
			Where("site_id = ? AND inviter_user_id = ? AND bind_ip_hash = ? AND created_at >= ?", siteID, inviterID, trimmedIP, since).
			Count(&recentCount).Error; err != nil {
			return err
		}
		if recentCount >= *site.MarketingPolicy.BatchRegisterThreshold {
			if err := upsertSiteReferralAffiliateRiskTx(tx, siteID, inviterID, true, model.ReferralRiskBatchRegister, "settlement frozen: several sign-ups from one IP"); err != nil {
				return err
			}
		}
	}
	return nil
}

func refuseSiteInviteBatchTx(tx *gorm.DB, siteID, inviterID int, ipHash string) error {
	ipHash = strings.TrimSpace(ipHash)
	if ipHash == "" {
		return nil
	}
	thresholdRaw, thresholdOK, err := model.ReadOptionInTx(tx, adtySiteBatchThresholdKey)
	if err != nil || !thresholdOK {
		return err
	}
	windowRaw, windowOK, err := model.ReadOptionInTx(tx, adtySiteBatchWindowKey)
	if err != nil || !windowOK {
		return err
	}
	threshold, err := strconv.ParseInt(strings.TrimSpace(thresholdRaw), 10, 64)
	if err != nil || threshold <= 0 {
		return nil
	}
	hours, err := strconv.ParseInt(strings.TrimSpace(windowRaw), 10, 64)
	if err != nil || hours <= 0 {
		return nil
	}
	since := time.Now().Unix() - hours*3600
	var count int64
	if err := tx.Model(&model.ReferralBinding{}).
		Where("site_id = ? AND inviter_user_id = ? AND bind_ip_hash = ? AND created_at >= ?", siteID, inviterID, ipHash, since).
		Count(&count).Error; err != nil {
		return err
	}
	if count+1 < threshold {
		return nil
	}
	return errSiteInviteNeedsReview
}

// recordSiteInviteBatchAnomaly commits the review fact after the refused bind rolls back.
func recordSiteInviteBatchAnomaly(siteID, inviterID int) error {
	const kind = "batch_register"
	ref := fmt.Sprintf("site:%d:inviter:%d", siteID, inviterID)
	note := fmt.Sprintf("inviter %d", inviterID)
	evidence := mustAnomalyEvidence(map[string]any{
		"site_id":    siteID,
		"inviter_id": inviterID,
	})
	return model.DB.Transaction(func(tx *gorm.DB) error {
		if err := lockAdtyOpenAnomalyDisposition(tx, kind, ref); err != nil {
			return err
		}
		var existing int64
		if err := tx.Model(&model.AdtyAnomalyDisposition{}).
			Where("kind = ? AND status IN ? AND ((site_id = ? AND account_id = ?) OR ref = ? OR (ref = ? AND note = ?))",
				kind, []string{"open", "reviewing"}, siteID, inviterID, ref, strconv.Itoa(siteID), note).
			Count(&existing).Error; err != nil {
			return err
		}
		if existing > 0 {
			return nil
		}
		return tx.Create(&model.AdtyAnomalyDisposition{
			Kind:      kind,
			Ref:       ref,
			SiteId:    siteID,
			AccountId: inviterID,
			Evidence:  evidence,
			Status:    "open",
			Note:      note,
		}).Error
	})
}
