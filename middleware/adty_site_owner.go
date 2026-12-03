package middleware

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// adtyOwnerDashboardAllowed enforces R-32 / A.16.6 permanent pure-admin
// isolation for all subsite owner accounts (active, closing, deleting, AND
// closed/archived): non-admin site owners can never create/use personal API
// keys, access consumer referral/voucher/team/top-up/usage flows, or invoke
// retired self-use APIs.
//
// For archived-only site owners (owning only closed site(s)), enforces the
// strict 5-item backend whitelist:
//  1. Archived historical accounting/orders/site info (read-only);
//  2. Account security (password, 2FA, sessions, email, self-deletion);
//  3. Remaining earnings USDT withdrawal;
//  4. Full one-shot USDT margin refund;
//  5. Unbind custom domains.
func adtyOwnerDashboardAllowed(c *gin.Context, user *model.UserBase) bool {
	if user == nil || user.Role >= common.RoleAdminUser || user.StaffSiteId > 0 {
		return true
	}
	isAnyOwner, err := service.AdtyIsAnySiteOwnerStrict(user.Id)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service temporarily unavailable"))
		c.Abort()
		return false
	}
	if !isAnyOwner {
		return true
	}
	fullPath := c.FullPath()
	rawPath := c.Request.URL.Path
	method := c.Request.Method
	isPrefix := func(prefix string) bool {
		return rawPath == prefix || strings.HasPrefix(rawPath, prefix+"/") ||
			fullPath == prefix || strings.HasPrefix(fullPath, prefix+"/")
	}

	// Permanent pure-admin isolation for ALL site owners (active, closing, closed, deleting).
	if isPrefix("/api/token") ||
		isPrefix("/api/user/referral") ||
		isPrefix("/api/adty/site-referral") ||
		isPrefix("/api/adty/site-commissions") ||
		isPrefix("/api/log/self") ||
		isPrefix("/api/mj/self") ||
		isPrefix("/api/task") ||
		isPrefix("/api/data/self") ||
		isPrefix("/api/adty/orders") ||
		isPrefix("/api/adty/teams") ||
		isPrefix("/api/adty/vouchers/redeem") ||
		isPrefix("/api/user/pay") ||
		rawPath == "/api/adty/site/wallets/earning-to-personal" ||
		rawPath == "/api/adty/site/wallets/self-use" ||
		isPrefix("/api/adty/site/self-use") {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Site owner accounts are management-only and cannot access consumer or API features"))
		c.Abort()
		return false
	}

	archivedOnly, archErr := service.AdtyIsArchivedSiteOwnerOnlyStrict(user.Id)
	if archErr != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service temporarily unavailable"))
		c.Abort()
		return false
	}

	if archivedOnly {
		if c.GetBool("use_access_token") {
			abortWithWebMessage(c, http.StatusForbidden, "AUTH_SESSION_REQUIRED", common.NewMessage(accessTokenSessionRequiredMsg))
			return false
		}
		if !adtyArchivedOwnerPathAllowed(method, rawPath, fullPath) {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Archived site owner accounts are restricted to historical billing, security, withdrawals, margin refund, and domain unbinding"))
			c.Abort()
			return false
		}
		return true
	}

	// Active/closing site owners: block personal top-up queries; allow margin top-up.
	if (rawPath == "/api/adty/topup/info" || rawPath == "/api/adty/topup/pending" || rawPath == "/api/adty/topup/self") &&
		strings.TrimSpace(c.Query("business")) != model.AdtyBusinessOwnerMarginTopup {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Site owner accounts are management-only and cannot access consumer or API features"))
		c.Abort()
		return false
	}
	return true
}

func adtyArchivedOwnerPathAllowed(method, rawPath, fullPath string) bool {
	matchPrefix := func(prefix string) bool {
		return rawPath == prefix || strings.HasPrefix(rawPath, prefix+"/") ||
			fullPath == prefix || strings.HasPrefix(fullPath, prefix+"/")
	}
	// Item 2: Account security, auth, step-up verification, and self-deletion.
	if matchPrefix("/api/user/self") ||
		matchPrefix("/api/user/2fa") ||
		matchPrefix("/api/user/sessions") ||
		matchPrefix("/api/user/auth") ||
		matchPrefix("/api/oauth/email/bind") ||
		matchPrefix("/api/security") ||
		matchPrefix("/api/verify") ||
		rawPath == "/api/status" ||
		rawPath == "/api/adty/site" ||
		rawPath == "/api/notice" {
		return true
	}
	// Inbox, badges, and workspace stay readable. Mark-read, hide, todo,
	// badge-seen, and notification-setting writes are outside the five-item list.
	if method == http.MethodGet && (matchPrefix("/api/adty/notifications") ||
		matchPrefix("/api/adty/badges") ||
		matchPrefix("/api/adty/workspace")) {
		return true
	}
	// Item 1: Read-only archived site accounting, wallets, ledgers, earnings, orders, settlement sheets.
	if method == http.MethodGet {
		if matchPrefix("/api/adty/site/archived-sites") ||
			rawPath == "/api/adty/site/wallets" ||
			rawPath == "/api/adty/site/wallet-ledgers" ||
			matchPrefix("/api/adty/site/earnings") ||
			rawPath == "/api/adty/site/settlement-sheets" ||
			rawPath == "/api/adty/site/stats" ||
			matchPrefix("/api/adty/site/orders") ||
			matchPrefix("/api/adty/site/withdrawals") ||
			matchPrefix("/api/adty/site/margin-refunds") ||
			rawPath == "/api/adty/site/export" ||
			rawPath == "/api/adty/site/self" {
			return true
		}
	}
	// Item 3: Remaining earnings USDT withdrawal (create & cancel).
	if method == http.MethodPost && (rawPath == "/api/adty/site/withdrawals" ||
		(strings.HasPrefix(rawPath, "/api/adty/site/withdrawals/") && strings.HasSuffix(rawPath, "/cancel"))) {
		return true
	}
	// Item 4: Full one-shot USDT margin refund (create & cancel).
	if method == http.MethodPost && (rawPath == "/api/adty/site/margin-refunds" ||
		(strings.HasPrefix(rawPath, "/api/adty/site/margin-refunds/") && strings.HasSuffix(rawPath, "/cancel"))) {
		return true
	}
	// Item 5: Unbind custom domains on archived site.
	if method == http.MethodDelete && (matchPrefix("/api/adty/site/archived-sites") || matchPrefix("/api/adty/site/domains")) {
		return true
	}
	return false
}
