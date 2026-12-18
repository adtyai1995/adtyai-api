package service

import (
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var (
	ErrAdtySiteCustomerTwoFAProtected         = common.NewMessage("Cannot reset password for a customer with two-factor authentication enabled")
	ErrAdtySiteCustomerTeamLeaderProtected    = common.NewMessage("Cannot reset password for a team leader")
	ErrAdtySiteCustomerTeamMemberProtected    = common.NewMessage("Cannot reset password for an active team member")
	ErrAdtySiteCustomerPasswordReasonRequired = common.NewMessage("Reason is required")
)

const adtySiteCustomerPasswordReasonMaxRunes = 200

func isAllowedAdtyOwnerRandomPasswordLength(length int) bool {
	switch length {
	case 0, 12, 16, 20, 24:
		return true
	default:
		return false
	}
}

// CreateAdtySiteOwnerPasswordResetNoticeTx tells a site owner (archived owners
// included) in the same transaction that Root changed the account password. The
// notice never carries the password or the operator's identity, and it reuses the
// customer password-reset alert business so clients render it the same way.
func CreateAdtySiteOwnerPasswordResetNoticeTx(tx *gorm.DB, ownerUserID, operatorID int) error {
	hasNoticeTable, err := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{})
	if err != nil {
		return err
	}
	if !hasNoticeTable {
		return nil
	}
	// A notice aimed at an open site is also visible from that site's owner
	// workspace; an archived owner only has the main-site inbox (site id 0).
	openSiteIDs, err := adtyUserOwnedOpenSiteIDsWithDB(tx, ownerUserID)
	if err != nil {
		return err
	}
	targetSiteID := 0
	if len(openSiteIDs) > 0 {
		targetSiteID = openSiteIDs[0]
	}
	now := time.Now().Unix()
	notice := model.AdtyNotificationPublication{
		IssuerSiteId:   0,
		PublisherId:    operatorID,
		PublisherName:  "system",
		Title:          "账号密码已被平台重置 / Your password was reset by the platform",
		Content:        "您的站长账号密码已由平台管理员重置，原有登录会话与访问令牌均已失效。如非预期操作，请立即联系平台并开启两步验证。\n\nYour site owner account password was reset by a platform administrator. All previous sessions and access tokens have been revoked. If this was unexpected, contact the platform and enable 2FA immediately.",
		Kind:           "system",
		Audience:       "user",
		TargetSiteId:   targetSiteID,
		TargetSiteName: "user:" + strconv.Itoa(ownerUserID),
		Business:       "security_password_reset",
		Status:         "published",
		Revision:       1,
		PublishedAt:    now,
		UpdatedAt:      now,
		UpdatedBy:      operatorID,
		ReadKey:        adtyNotificationVersion("root-owner-pw-reset:" + strconv.Itoa(ownerUserID) + ":" + common.GetUUID()),
	}
	return tx.Create(&notice).Error
}

// CreateAdtySiteOwnerSecurityChangeNoticeTx notifies a site owner (active or archived)
// inside the same transaction when Root disables their 2FA or clears an email/Telegram
// binding. The notice never leaks operator identity or credentials (R18-01).
func CreateAdtySiteOwnerSecurityChangeNoticeTx(tx *gorm.DB, ownerUserID, operatorID int, kind, bindingType string) error {
	hasNoticeTable, err := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{})
	if err != nil {
		return err
	}
	if !hasNoticeTable {
		return nil
	}
	openSiteIDs, err := adtyUserOwnedOpenSiteIDsWithDB(tx, ownerUserID)
	if err != nil {
		return err
	}
	targetSiteID := 0
	if len(openSiteIDs) > 0 {
		targetSiteID = openSiteIDs[0]
	}
	var title, content, business, keyPrefix string
	switch kind {
	case "2fa_disabled":
		title = "两步验证已被平台重置 / Your 2FA was reset by the platform"
		content = "您的站长账号两步验证（2FA）已由平台超级管理员禁用，原有登录会话与访问令牌均已失效。请尽快重新开启两步验证；如非预期操作，请立即联系平台。\n\nTwo-factor authentication (2FA) on your site owner account was disabled by a platform super administrator. All previous sessions and access tokens have been revoked. Please re-enable 2FA promptly; if this was unexpected, contact the platform immediately."
		business = "security_2fa_reset"
		keyPrefix = "root-owner-2fa-reset:"
	default:
		labelZh, labelEn := "账号绑定", "account binding"
		switch strings.ToLower(strings.TrimSpace(bindingType)) {
		case "email":
			labelZh, labelEn = "邮箱绑定", "email binding"
		case "telegram":
			labelZh, labelEn = "Telegram 绑定", "Telegram binding"
		}
		title = labelZh + "已被平台清除 / Your " + labelEn + " was cleared by the platform"
		content = "您的站长账号" + labelZh + "已由平台超级管理员清除。如非预期操作，请立即联系平台并检查账号安全。\n\nThe " + labelEn + " on your site owner account was cleared by a platform super administrator. If this was unexpected, contact the platform immediately and review your account security."
		business = "security_binding_cleared"
		keyPrefix = "root-owner-binding-clear:" + strings.ToLower(strings.TrimSpace(bindingType)) + ":"
	}
	now := time.Now().Unix()
	notice := model.AdtyNotificationPublication{
		IssuerSiteId:   0,
		PublisherId:    operatorID,
		PublisherName:  "system",
		Title:          title,
		Content:        content,
		Kind:           "system",
		Audience:       "user",
		TargetSiteId:   targetSiteID,
		TargetSiteName: "user:" + strconv.Itoa(ownerUserID),
		Business:       business,
		Status:         "published",
		Revision:       1,
		PublishedAt:    now,
		UpdatedAt:      now,
		UpdatedBy:      operatorID,
		ReadKey:        adtyNotificationVersion(keyPrefix + strconv.Itoa(ownerUserID) + ":" + common.GetUUID()),
	}
	return tx.Create(&notice).Error
}

// ResetAdtySiteCustomerPassword retains the legacy signature for internal callers
// using a default audit reason; HTTP handlers must call ResetAdtySiteCustomerPasswordWithAudit.
func ResetAdtySiteCustomerPassword(siteID, ownerUserID, customerID int, manualPassword string, random bool, length int) (targetUsername string, generatedPassword string, err error) {
	return ResetAdtySiteCustomerPasswordWithAudit(siteID, ownerUserID, customerID, manualPassword, random, length, "site_owner_password_reset", "")
}

// ResetAdtySiteCustomerPasswordWithAudit lets an active site owner change or
// randomly reset (12/16/20/24 chars, default 16) the password of a common
// customer belonging strictly to their site. Blocks staff, 2FA-enabled accounts,
// site owners, and active team leaders/members. Revokes sessions & PATs, never
// sets must_change_password, writes an immutable audit log with reason & IP,
// sends an in-site security alert, and sends email only via the site's own mail config.
func ResetAdtySiteCustomerPasswordWithAudit(siteID, ownerUserID, customerID int, manualPassword string, random bool, length int, reason, clientIP string) (targetUsername string, generatedPassword string, err error) {
	if siteID <= 0 || ownerUserID <= 0 || customerID <= 0 {
		return "", "", common.NewMessage("Invalid parameters")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", "", ErrAdtySiteCustomerPasswordReasonRequired
	}
	if utf8.RuneCountInString(reason) > adtySiteCustomerPasswordReasonMaxRunes {
		return "", "", common.NewMessage("Reason is too long")
	}
	if customerID == ownerUserID {
		return "", "", ErrAdtySiteCustomerNotFound
	}
	var newPassword string
	if random {
		if !isAllowedAdtyOwnerRandomPasswordLength(length) {
			return "", "", common.ErrRandomAccountPasswordLength
		}
		if length == 0 {
			length = 16
		}
		newPassword, err = common.GenerateRandomAccountPassword(length)
		if err != nil {
			return "", "", err
		}
		generatedPassword = newPassword
	} else {
		if err := common.ValidateNewAccountPassword(manualPassword); err != nil {
			return "", "", err
		}
		newPassword = manualPassword
	}
	hash, err := common.HashAccountPassword(newPassword)
	if err != nil {
		return "", "", err
	}

	var targetEmail string
	var targetUser model.User
	var lockedSite model.AdtySite
	var auditEvent *model.AuditLog
	clientIP = strings.TrimSpace(clientIP)
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		// Canonical lock order: AdtySite -> User.
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).First(&site, siteID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotOwner
			}
			return err
		}
		if site.OwnerUserId != ownerUserID {
			return ErrAdtySiteNotOwner
		}
		switch site.Status {
		case model.AdtySiteStatusActive:
		case model.AdtySiteStatusClosing:
			return ErrAdtySiteClosing
		default:
			return ErrAdtySiteNotOwner
		}

		var customer model.User
		if err := model.AdtyLockForUpdate(tx).First(&customer, customerID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteCustomerNotFound
			}
			return err
		}
		if customer.SiteId != siteID ||
			customer.Role != common.RoleCommonUser ||
			customer.Id == ownerUserID ||
			customer.StaffSiteId != 0 ||
			!customer.DeletedAt.Time.IsZero() ||
			customer.DeletedAt.Valid {
			return ErrAdtySiteCustomerNotFound
		}
		if isEmp, empErr := adtyIsIndependentTeamEmployeeTx(tx, customerID); empErr != nil {
			return empErr
		} else if isEmp {
			return ErrAdtySiteCustomerNotFound
		}
		// A.12.4 #2: Hard-forbid resetting passwords for site owners, active team
		// leaders, active team members, or customers with 2FA enabled.
		var ownedSites int64
		if err := tx.Model(&model.AdtySite{}).Where("owner_user_id = ? AND status <> ?", customer.Id, model.AdtySiteStatusClosed).Count(&ownedSites).Error; err != nil {
			return err
		}
		if ownedSites > 0 {
			return ErrAdtySiteCustomerNotFound
		}
		hasTeamTable, err := model.AdtyTableExists(tx, &model.AdtyTeam{})
		if err != nil {
			return err
		}
		if hasTeamTable {
			var leaderTeams int64
			if err := tx.Model(&model.AdtyTeam{}).Where("leader_user_id = ? AND status = ?", customer.Id, model.AdtyTeamStatusActive).Count(&leaderTeams).Error; err != nil {
				return err
			}
			if leaderTeams > 0 {
				return ErrAdtySiteCustomerTeamLeaderProtected
			}
			hasMemberTable, mErr := model.AdtyTableExists(tx, &model.AdtyTeamMember{})
			if mErr != nil {
				return mErr
			}
			if hasMemberTable {
				var memberTeams int64
				if err := tx.Table("adty_team_members").
					Joins("JOIN adty_teams ON adty_teams.id = adty_team_members.team_id").
					Where("adty_team_members.user_id = ? AND adty_team_members.status = ? AND adty_teams.status = ?",
						customer.Id, model.AdtyTeamMemberActive, model.AdtyTeamStatusActive).
					Count(&memberTeams).Error; err != nil {
					return err
				}
				if memberTeams > 0 {
					return ErrAdtySiteCustomerTeamMemberProtected
				}
			}
		}
		hasTwoFATable, err := model.AdtyTableExists(tx, &model.TwoFA{})
		if err != nil {
			return err
		}
		if hasTwoFATable {
			var twoFACount int64
			if err := tx.Model(&model.TwoFA{}).Where("user_id = ? AND is_enabled = ?", customer.Id, true).Count(&twoFACount).Error; err != nil {
				return err
			}
			if twoFACount > 0 {
				return ErrAdtySiteCustomerTwoFAProtected
			}
		}

		if _, err := model.IncrementUserAuthVersionWithTx(tx, customer.Id); err != nil {
			return err
		}
		if _, err := model.DeleteUserAccessTokensWithTx(tx, customer.Id); err != nil {
			return err
		}
		// Never set must_change_password per A.12.4 #2.
		if err := tx.Model(&model.User{}).
			Where("id = ? AND site_id = ? AND staff_site_id = 0 AND role = ?", customer.Id, siteID, common.RoleCommonUser).
			Updates(map[string]any{
				"password": hash,
			}).Error; err != nil {
			return err
		}

		// Record in-site security alert notification for the customer.
		if hasNoticeTable, nErr := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{}); nErr == nil && hasNoticeTable {
			now := time.Now().Unix()
			notice := model.AdtyNotificationPublication{
				IssuerSiteId:   siteID,
				PublisherId:    ownerUserID,
				PublisherName:  "site_owner",
				Title:          "账号密码已由站点管理员重置 / Your password was reset by the site administrator",
				Content:        "您的账号密码已由本站管理员重置，原有登录会话与访问令牌均已失效。如非本人申请，请立即修改密码并开启两步验证。\n\nYour account password was reset by the site administrator. All previous sessions and access tokens have been revoked. If you did not request this, change your password and enable 2FA immediately.",
				Kind:           "system",
				Audience:       "user",
				TargetSiteId:   siteID,
				TargetSiteName: "user:" + strconv.Itoa(customer.Id),
				Business:       "security_password_reset",
				Status:         "published",
				Revision:       1,
				PublishedAt:    now,
				UpdatedAt:      now,
				UpdatedBy:      ownerUserID,
				ReadKey:        adtyNotificationVersion("owner-pw-reset:" + strconv.Itoa(customer.Id) + ":" + common.GetUUID()),
			}
			if err := tx.Create(&notice).Error; err != nil {
				return err
			}
		}

		targetUsername = customer.Username
		targetEmail = customer.Email
		targetUser = customer
		lockedSite = site
		auditBefore := map[string]any{
			"site_id":     siteID,
			"customer_id": customer.Id,
		}
		auditAfter := map[string]any{
			"site_id":          siteID,
			"customer_id":      customer.Id,
			"username":         customer.Username,
			"random":           random,
			"length":           length,
			"sessions_revoked": true,
			"ip":               clientIP,
		}
		if err := recordSiteCompatibilityAuditTx(tx, siteID, "customer.password_reset", ownerUserID, auditBefore, auditAfter, reason); err != nil {
			return err
		}
		auditEvent, err = appendAdtyOfficialAuditWithIPTx(tx, ownerUserID, siteID, "site_customer", strconv.Itoa(customer.Id),
			"adty.site.customer.password_reset", reason, "", clientIP, auditBefore, auditAfter, model.AuditResultSuccess)
		return err
	})
	if err != nil {
		return "", "", err
	}

	if err := model.PublishUserAuthCache(customerID); err != nil {
		common.SysError(common.LogText("failed to publish customer auth cache after password reset: user=%d err=%v", customerID, err))
	}
	if _, err := model.RevokeAllUserSessions(customerID, "site_owner_customer_password_reset"); err != nil {
		common.SysError(common.LogText("failed to revoke customer sessions after password reset: user=%d err=%v", customerID, err))
	}
	common.ClearAccountLoginFailures(customerID, targetUsername, targetEmail, siteID)
	if auditEvent != nil && auditEvent.EventId != "" {
		deliverAdtyCommittedAudit(*auditEvent)
	}
	// Send security alert email ONLY when the subsite has its own mail configured
	// (never borrow main-site mail, never fail the completed reset on mail error).
	if strings.TrimSpace(targetEmail) != "" && AdtySendSiteEmailAsync != nil {
		if EnsureAdtySiteMailConfigured(&lockedSite) == nil {
			brandName := AdtyBrandFor(&lockedSite).Name
			var subject string
			var msg AdtyMailMessage
			if AccountMailLanguageForUser(&targetUser) == i18n.LangZhCN {
				subject = brandName + " 安全提醒：账号密码已被重置"
				msg = AdtyMailMessage{
					Title:    "您的账号密码已被站点管理员重置",
					Intro:    "您的账号密码已由站点管理员重置，原有登录会话与访问令牌均已失效。",
					Footnote: "如果并非您本人申请此操作，请立即重新设置强密码并开启两步验证（2FA）。",
				}
			} else {
				subject = brandName + " Security alert: your password was reset"
				msg = AdtyMailMessage{
					Title:    "Your account password was reset by the site administrator",
					Intro:    "All previous login sessions and personal access tokens have been revoked.",
					Footnote: "If you did not request this change, update your password and enable two-factor authentication immediately.",
				}
			}
			AdtySendSiteEmailAsync(&lockedSite, subject, targetEmail, AdtyRenderMail(&lockedSite, msg))
		}
	}
	return targetUsername, generatedPassword, nil
}
