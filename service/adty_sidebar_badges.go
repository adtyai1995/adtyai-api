package service

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

var adtySidebarBadgeFlight singleflight.Group

// Confirmed sidebar badge kinds registered in docs/adty/sidebar-badge-inventory.md
// part A. Unconfirmed kinds in part B must not appear in the API.
const (
	AdtyBadgeNotificationUnread                   = "notification_unread"
	AdtyBadgeReferralWithdrawalsPending           = "referral_withdrawals_pending"
	AdtyBadgeReferralWithdrawalsApproved          = "referral_withdrawals_approved"
	AdtyBadgeSiteWithdrawalsPending               = "site_withdrawals_pending"
	AdtyBadgeInviteWithdrawalsPending             = "invite_withdrawals_pending"
	AdtyBadgeSiteInviteCommissionsPendingCoverage = "site_invite_commissions_pending_coverage"
	AdtyBadgeReferralCommissionsFrozen            = "referral_commissions_frozen"
	AdtyBadgeFundAnomaliesOpen                    = "fund_anomalies_open"
	AdtyBadgeTicketsPending                       = "tickets_pending"
	AdtyBadgePlatformTicketsPending               = "platform_tickets_pending"
	AdtyBadgeOwnerTicketsPending                  = "owner_tickets_pending"
	AdtyBadgeTicketsWaitingUser                   = "tickets_waiting_user"
	AdtyBadgePaymentOrphansPendingReview          = "payment_orphans_pending_review"
	AdtyBadgePendingPartnerLeads                  = "pending_partner_leads"
)

// AdtySidebarBadgeConfirmedKinds is the closed set of kinds the badge API may
// return. Tests use it to reject invented or still-unconfirmed counts.
func AdtySidebarBadgeConfirmedKinds() []string {
	return []string{
		AdtyBadgeNotificationUnread,
		AdtyBadgeReferralWithdrawalsPending,
		AdtyBadgeReferralWithdrawalsApproved,
		AdtyBadgeSiteWithdrawalsPending,
		AdtyBadgeInviteWithdrawalsPending,
		AdtyBadgeSiteInviteCommissionsPendingCoverage,
		AdtyBadgeReferralCommissionsFrozen,
		AdtyBadgeFundAnomaliesOpen,
		AdtyBadgeTicketsPending,
		AdtyBadgePlatformTicketsPending,
		AdtyBadgeOwnerTicketsPending,
		AdtyBadgeTicketsWaitingUser,
		AdtyBadgePaymentOrphansPendingReview,
		AdtyBadgePendingPartnerLeads,
	}
}

type AdtyReferralAdminBadges struct {
	Partners            int64
	PendingWithdrawals  int64
	ApprovedWithdrawals int64
	FrozenCommissions   int64
}

// CollectAdtySidebarBadges returns confirmed badge counts the caller is
// allowed to see. Unauthorized kinds are omitted (not zero) so a caller
// cannot learn that work exists outside their scope (EMP-017). Individual
// counter query failures are logged and degraded to 0 so one failing subquery
// never takes down the entire sidebar badge response (R-33 #3).
// MarkAdtySidebarBadgesSeen records the current timestamp as seen ONLY for
// reminder-type badge keys; state-driven handler queues (withdrawals, tickets,
// anomalies, orphans, leads) never clear on view (GAP-P2-04).
func MarkAdtySidebarBadgesSeen(userID int, keys []string) error {
	if userID <= 0 || len(keys) == 0 {
		return nil
	}
	allowed := map[string]struct{}{
		AdtyBadgeNotificationUnread: {},
		AdtyBadgeTicketsWaitingUser: {},
	}
	filtered := make([]string, 0, len(keys))
	for _, k := range keys {
		if _, ok := allowed[k]; ok {
			filtered = append(filtered, k)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	return model.MarkAdtyBadgeSeen(userID, filtered, time.Now().Unix())
}

func badgeAfterSeen(query *gorm.DB, col string, seenAt int64) *gorm.DB {
	if seenAt > 0 {
		return query.Where(col+" > ?", seenAt)
	}
	return query
}

func countBadgeOrZero(kind string, query *gorm.DB) int64 {
	n, err := countScoped(query)
	if err != nil {
		common.SysError(common.LogText("sidebar badge %s query failed: %s", kind, err.Error()))
		return 0
	}
	return n
}

func adtySidebarBadgeFlightKey(userID, role int, authVersion int64, requestSite *model.AdtySite, tokenScopes [][]string) string {
	return adtySidebarBadgeFlightKeyWithHost(userID, role, authVersion, requestSite, requestSite == nil, tokenScopes)
}

func adtySidebarBadgeFlightKeyWithHost(userID, role int, authVersion int64, requestSite *model.AdtySite, allowPlatformAdmin bool, tokenScopes [][]string) string {
	siteID := 0
	if requestSite != nil {
		siteID = requestSite.Id
	}
	pa := 0
	if allowPlatformAdmin {
		pa = 1
	}
	if len(tokenScopes) == 0 {
		return fmt.Sprintf("u:%d:r:%d:av:%d:s:%d:pa:%d:sess", userID, role, authVersion, siteID, pa)
	}
	if len(tokenScopes[0]) == 0 {
		return fmt.Sprintf("u:%d:r:%d:av:%d:s:%d:pa:%d:legacy", userID, role, authVersion, siteID, pa)
	}
	sorted := slices.Clone(tokenScopes[0])
	slices.Sort(sorted)
	return fmt.Sprintf("u:%d:r:%d:av:%d:s:%d:pa:%d:tok:%s", userID, role, authVersion, siteID, pa, strings.Join(sorted, ","))
}

func CollectAdtySidebarBadges(userID int, requestSite *model.AdtySite, tokenScopes ...[]string) (map[string]int64, error) {
	return CollectAdtySidebarBadgesWithHost(userID, requestSite, requestSite == nil, tokenScopes...)
}

func CollectAdtySidebarBadgesForRequest(c *gin.Context, userID int, tokenScopes ...[]string) (map[string]int64, error) {
	return CollectAdtySidebarBadgesWithHost(userID, AdtySiteForRequest(c), AdtyPlatformAdminHostAllowed(c), tokenScopes...)
}

func CollectAdtySidebarBadgesWithHost(userID int, requestSite *model.AdtySite, allowPlatformAdmin bool, tokenScopes ...[]string) (map[string]int64, error) {
	if userID <= 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	if requestSite != nil {
		allowPlatformAdmin = false
	}
	actor, err := loadAdtyTicketActor(userID)
	if err != nil {
		return nil, err
	}
	key := adtySidebarBadgeFlightKeyWithHost(userID, actor.User.Role, actor.User.AuthVersion, requestSite, allowPlatformAdmin, tokenScopes)
	res, err, _ := adtySidebarBadgeFlight.Do(key, func() (any, error) {
		return collectAdtySidebarBadgesUncached(actor, requestSite, allowPlatformAdmin, tokenScopes...)
	})
	if err != nil {
		return nil, err
	}
	return maps.Clone(res.(map[string]int64)), nil
}

func collectAdtySidebarBadgesUncached(actor adtyTicketActor, requestSite *model.AdtySite, allowPlatformAdmin bool, tokenScopes ...[]string) (map[string]int64, error) {
	userID := actor.User.Id
	seenMap, err := model.GetAdtyBadgeSeenMap(userID)
	if err != nil {
		common.SysError(common.LogText("sidebar badge seen map load failed (user %d): %s", userID, err.Error()))
		seenMap = map[string]int64{}
	}
	counts := map[string]int64{}
	unread, err := countAdtyNotificationUnreadWithHost(userID, requestSite, allowPlatformAdmin, tokenScopes...)
	if err != nil {
		common.SysError(common.LogText("sidebar badge %s query failed: %s", AdtyBadgeNotificationUnread, err.Error()))
		unread = 0
	}
	counts[AdtyBadgeNotificationUnread] = unread
	isToken := len(tokenScopes) > 0
	tokenAllows := func(scope string) bool {
		return !isToken || AccessTokenScopeGranted(tokenScopes[0], scope)
	}

	if allowPlatformAdmin {
		_ = collectAdtyReferralAdminBadgeCounts(counts, actor, seenMap, true, tokenScopes...)
		if actor.User.Role >= common.RoleRootUser && tokenAllows("option:read") {
			// High-priority financial/risk/compliance pending queues are state-driven
			// (skip badgeAfterSeen so they only clear when the real pending count reaches 0, 10.2 #14).
			counts[AdtyBadgeSiteWithdrawalsPending] = countBadgeOrZero(
				AdtyBadgeSiteWithdrawalsPending,
				model.DB.Model(&model.AdtyWithdrawal{}).Where("domain IN ? AND status = ?",
					[]string{model.AdtyWithdrawalDomainSiteOwner, model.AdtyWithdrawalDomainSiteOwnerMarginRefund},
					model.AdtyWithdrawalStatusPending),
			)
			counts[AdtyBadgeFundAnomaliesOpen] = countBadgeOrZero(
				AdtyBadgeFundAnomaliesOpen,
				model.DB.Model(&model.AdtyAnomalyDisposition{}).Where("status IN ?", []string{"open", "reviewing"}),
			)
			counts[AdtyBadgePendingPartnerLeads] = countBadgeOrZero(
				AdtyBadgePendingPartnerLeads,
				model.DB.Model(&model.AdtyPartnerLead{}).Where("status = ?", model.AdtyPartnerLeadStatusPending),
			)
		}
	}
	// Restrict owner/staff host scope so cross-host requests never expose another site's counts (P2-19).
	ownerHostOK := requestSite == nil || requestSite.Id == actor.OwnerSiteId
	if actor.OwnerSiteId > 0 && ownerHostOK && tokenAllows(AccessTokenResourceSiteOwnerOrder+":read") {
		counts[AdtyBadgeInviteWithdrawalsPending] = countBadgeOrZero(
			AdtyBadgeInviteWithdrawalsPending,
			model.DB.Model(&model.AdtyWithdrawal{}).Where("domain = ? AND site_id = ? AND status = ?", model.AdtyWithdrawalDomainSiteInvite, actor.OwnerSiteId, model.AdtyWithdrawalStatusPending),
		)
		counts[AdtyBadgeSiteInviteCommissionsPendingCoverage] = countBadgeOrZero(
			AdtyBadgeSiteInviteCommissionsPendingCoverage,
			model.DB.Model(&model.ReferralCommission{}).Where("program_kind = ? AND site_id = ? AND status = ?", model.ReferralProgramSiteInvite, actor.OwnerSiteId, model.AdtySiteCommissionPendingCoverage),
		)
	}
	collectAdtyTicketBadgesIntoWithHost(counts, actor, requestSite, allowPlatformAdmin, seenMap, tokenScopes...)
	if allowPlatformAdmin &&
		tokenAllows(AccessTokenScopeOf(authz.AdtyFinanceRead)) &&
		tokenAllows(AccessTokenScopeOf(authz.AdtyFinanceManualCredit)) {
		collectAdtyPaymentOrphanBadge(counts, actor, seenMap)
	}
	return counts, nil
}

// CollectAdtyReferralAdminBadges is the scoped replacement for the previous
// unscoped GetReferralAdminBadges sums. Root sees every site; a non-root
// admin is limited to main-site users. Callers without referral-admin
// standing receive an authorization error rather than a global or leaked
// count.
func CollectAdtyReferralAdminBadges(userID int, tokenScopes ...[]string) (AdtyReferralAdminBadges, error) {
	var out AdtyReferralAdminBadges
	if userID <= 0 {
		return out, common.NewMessage("Invalid parameters")
	}
	actor, err := loadAdtyTicketActor(userID)
	if err != nil {
		return out, err
	}
	_, ok := referralAdminSiteScope(actor)
	if !ok {
		return out, ErrAdtyTicketForbidden
	}
	counts := map[string]int64{}
	if err := collectAdtyReferralAdminBadgeCounts(counts, actor, nil, false, tokenScopes...); err != nil {
		return out, err
	}
	return AdtyReferralAdminBadges{PendingWithdrawals: counts[AdtyBadgeReferralWithdrawalsPending], ApprovedWithdrawals: counts[AdtyBadgeReferralWithdrawalsApproved], FrozenCommissions: counts[AdtyBadgeReferralCommissionsFrozen]}, nil
}

// AdtyReferralOverview is the referral admin overview totals, in the same
// dollar fields GetReferralOverview already returns.
type AdtyReferralOverview struct {
	Affiliates         int64
	Bindings           int64
	Pending            decimal.Decimal
	Available          decimal.Decimal
	PendingNegativeUSD decimal.Decimal
	Frozen             decimal.Decimal
	Withdrawn          decimal.Decimal
}

// CollectAdtyReferralOverview applies the same caller scope as
// CollectAdtyReferralAdminBadges: Root is global; a non-root admin is
// limited to main-site users (users.site_id = 0). The counting formula
// itself is unchanged (affiliate and binding counts plus commission-account
// SUM). Bindings are scoped by inviter_user_id, the affiliate user, matching
// how badge counts and the binding list already identify the partner.
// Callers without referral-admin standing receive an authorization error
// rather than a global or leaked total.
func CollectAdtyReferralOverview(userID int) (AdtyReferralOverview, error) {
	var out AdtyReferralOverview
	if userID <= 0 {
		return out, common.NewMessage("Invalid parameters")
	}
	actor, err := loadAdtyTicketActor(userID)
	if err != nil {
		return out, err
	}
	siteID, ok := referralAdminSiteScope(actor)
	if !ok {
		return out, ErrAdtyTicketForbidden
	}
	return countAdtyReferralOverview(siteID)
}

func countAdtyReferralOverview(siteID *int) (AdtyReferralOverview, error) {
	var out AdtyReferralOverview
	var err error
	out.Affiliates, err = countScoped(scopeReferralUserQuery(model.DB.Model(&model.ReferralAffiliate{}).Where("site_id = 0"), "user_id", siteID))
	if err != nil {
		return out, err
	}
	out.Bindings, err = countScoped(scopeReferralUserQuery(model.DB.Model(&model.ReferralBinding{}).Where("site_id = 0"), "inviter_user_id", siteID))
	if err != nil {
		return out, err
	}
	var sums struct {
		Pending, Available, Frozen, Withdrawn decimal.Decimal
	}
	if err := scopeReferralUserQuery(model.DB.Model(&model.AdtyAccount{}).Where("domain = ?", model.AdtyAccountDomainMainReferral), "user_id", siteID).Select(
		"COALESCE(SUM(pending_usd),0) AS pending, COALESCE(SUM(balance),0) AS available, COALESCE(SUM(frozen_usd),0) AS frozen, COALESCE(SUM(withdrawn_usd),0) AS withdrawn",
	).Scan(&sums).Error; err != nil {
		return out, err
	}
	out.Pending, out.Available, out.Frozen, out.Withdrawn = sums.Pending, sums.Available, sums.Frozen, sums.Withdrawn
	if hasOffset, oErr := model.AdtyTableExists(model.DB, &model.AdtyCommissionOffset{}); oErr != nil {
		return out, oErr
	} else if hasOffset {
		var affRows []struct {
			Id     int
			UserId int
		}
		if err := scopeReferralUserQuery(model.DB.Model(&model.ReferralAffiliate{}).Where("site_id = 0"), "user_id", siteID).
			Select("id", "user_id").Find(&affRows).Error; err != nil {
			return out, err
		}
		affToUser := make(map[int]int, len(affRows))
		for _, a := range affRows {
			affToUser[a.Id] = a.UserId
		}
		var offRows []model.AdtyCommissionOffset
		if err := model.DB.Select("owner_key", "pending_negative_usd").
			Where("scope = ? AND pending_negative_usd > 0", model.AdtyCommissionOffsetScopeMainReferral).
			Find(&offRows).Error; err != nil {
			return out, err
		}
		negByUser := make(map[int]decimal.Decimal)
		negTotal := decimal.Zero
		for _, r := range offRows {
			if !r.PendingNegativeUSD.IsPositive() {
				continue
			}
			parts := strings.Split(r.OwnerKey, ":")
			if len(parts) < 2 || parts[0] != "mref" {
				continue
			}
			aid, convErr := strconv.Atoi(parts[1])
			if convErr != nil || aid <= 0 {
				continue
			}
			uid, ok := affToUser[aid]
			if !ok || uid <= 0 {
				continue
			}
			amt := r.PendingNegativeUSD.Round(8)
			negByUser[uid] = negByUser[uid].Add(amt)
			negTotal = negTotal.Add(amt)
		}
		out.PendingNegativeUSD = negTotal.Round(8)
		if len(negByUser) > 0 {
			var acctRows []struct {
				UserId  int
				Balance decimal.Decimal
			}
			if err := scopeReferralUserQuery(model.DB.Model(&model.AdtyAccount{}).Where("domain = ?", model.AdtyAccountDomainMainReferral), "user_id", siteID).
				Select("user_id", "balance").Find(&acctRows).Error; err != nil {
				return out, err
			}
			netAvail := decimal.Zero
			for _, acct := range acctRows {
				rem := acct.Balance.Sub(negByUser[acct.UserId])
				if rem.IsPositive() {
					netAvail = netAvail.Add(rem)
				}
			}
			out.Available = netAvail
		}
	}
	return out, nil
}

func collectAdtyReferralAdminBadgeCounts(counts map[string]int64, actor adtyTicketActor, seenMap map[string]int64, softFail bool, tokenScopes ...[]string) error {
	siteID, ok := referralAdminSiteScope(actor)
	can := func(p authz.Permission) bool {
		return AdtyAdminRoleCan(actor.User.Id, actor.User.Role, p) && (len(tokenScopes) == 0 || AccessTokenScopeGranted(tokenScopes[0], AccessTokenScopeOf(p)))
	}
	if !ok || !can(authz.AdtyReferralRead) {
		return nil
	}
	runCount := func(kind string, query *gorm.DB) (int64, error) {
		if softFail {
			return countBadgeOrZero(kind, query), nil
		}
		return countScoped(query)
	}
	wantPending := can(authz.AdtyReferralReview)
	wantApproved := can(authz.AdtyReferralPayout)
	if wantPending || wantApproved {
		// Financial withdrawal queues are state-driven and skip badgeAfterSeen (10.2 #14).
		var platformSums struct {
			Pending  int64 `gorm:"column:pending"`
			Approved int64 `gorm:"column:approved"`
		}
		if err := scopeReferralUserQuery(
			model.DB.Model(&model.AdtyWithdrawal{}).
				Where("domain = ? AND status IN ?", model.AdtyWithdrawalDomainMainReferral, []string{model.ReferralWithdrawalStatusPending, model.ReferralWithdrawalStatusApproved}),
			"user_id",
			siteID,
		).Select(
			"COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS pending, "+
				"COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS approved",
			model.ReferralWithdrawalStatusPending,
			model.ReferralWithdrawalStatusApproved,
		).Scan(&platformSums).Error; err != nil {
			if !softFail {
				return err
			}
			common.SysError(common.LogText("sidebar badge referral withdrawals query failed: %s", err.Error()))
		}

		var closedPending, closedApproved int64
		if wantPending {
			closedQ := closedSiteInviteWithdrawalQuery(model.ReferralWithdrawalStatusPending).Where("status = ?", model.ReferralWithdrawalStatusPending)
			var err error
			closedPending, err = runCount(AdtyBadgeReferralWithdrawalsPending, closedQ)
			if err != nil {
				return err
			}
			counts[AdtyBadgeReferralWithdrawalsPending] = platformSums.Pending + closedPending
		}
		if wantApproved {
			closedQ := closedSiteInviteWithdrawalQuery(model.ReferralWithdrawalStatusApproved).Where("status = ?", model.ReferralWithdrawalStatusApproved)
			var err error
			closedApproved, err = runCount(AdtyBadgeReferralWithdrawalsApproved, closedQ)
			if err != nil {
				return err
			}
			counts[AdtyBadgeReferralWithdrawalsApproved] = platformSums.Approved + closedApproved
		}
	}
	// Risk-held referral commissions awaiting review are state-driven and actionable only by AdtyReferralAdjust (R5-P2-09).
	if can(authz.AdtyReferralAdjust) {
		riskHeld, err := runCount(
			AdtyBadgeReferralCommissionsFrozen,
			scopeReferralUserQuery(
				model.DB.Model(&model.ReferralCommission{}).Where("program_kind IN ('', ?) AND status = ?", model.ReferralProgramMain, model.ReferralCommissionStatusRiskHeld),
				"affiliate_user_id",
				siteID,
			),
		)
		if err != nil {
			return err
		}
		counts[AdtyBadgeReferralCommissionsFrozen] = riskHeld
	}
	return nil
}

func referralAdminSiteScope(actor adtyTicketActor) (*int, bool) {
	if actor.User.Role >= common.RoleRootUser {
		return nil, true
	}
	if actor.User.Role >= common.RoleAdminUser {
		mainSite := 0
		return &mainSite, true
	}
	return nil, false
}

// ResolveAdtyReferralAdminScope returns the caller's referral-admin site scope:
// nil for Root (global), &0 for non-root Admin (main site only).
func ResolveAdtyReferralAdminScope(userID int) (*int, bool, error) {
	if userID <= 0 {
		return nil, false, common.NewMessage("Invalid parameters")
	}
	actor, err := loadAdtyTicketActor(userID)
	if err != nil {
		return nil, false, err
	}
	siteID, ok := referralAdminSiteScope(actor)
	if !ok {
		return nil, false, ErrAdtyTicketForbidden
	}
	return siteID, true, nil
}

// ScopeAdtyReferralUsersQuery scopes a query by user column matching siteID (no-op for Root).
func ScopeAdtyReferralUsersQuery(query *gorm.DB, userColumn string, siteID *int) *gorm.DB {
	return scopeReferralUserQuery(query, userColumn, siteID)
}

// ScopeAdtyReferralAffiliateIDsQuery scopes a query referencing affiliate_id by affiliate owner siteID.
func ScopeAdtyReferralAffiliateIDsQuery(query *gorm.DB, affiliateColumn string, siteID *int) *gorm.DB {
	if siteID == nil {
		return query
	}
	return query.Where(
		affiliateColumn+" IN (?)",
		model.DB.Model(&model.ReferralAffiliate{}).
			Select("id").
			Where("site_id = 0 AND user_id IN (?)", model.DB.Model(&model.User{}).Select("id").Where("site_id = ?", *siteID)),
	)
}

// EnsureAdtyReferralTargetUserScope enforces that non-root referral admins only inspect/mutate main-site users.
func EnsureAdtyReferralTargetUserScope(siteID *int, targetUserID int) error {
	if siteID == nil {
		return nil
	}
	if targetUserID <= 0 {
		return common.NewMessage("No permission to perform this action")
	}
	var user model.User
	if err := model.DB.Select("id", "site_id").First(&user, targetUserID).Error; err != nil {
		return err
	}
	if user.SiteId != *siteID {
		return common.NewMessage("No permission to perform this action")
	}
	return nil
}

// EnsureAdtyReferralWithdrawalScope enforces target site scope for a referral withdrawal record.
func EnsureAdtyReferralWithdrawalScope(siteID *int, withdrawalID int) error {
	if siteID == nil {
		return nil
	}
	var w model.AdtyWithdrawal
	if err := model.DB.Select("id", "user_id").Where("id = ? AND domain = ?", withdrawalID, model.AdtyWithdrawalDomainMainReferral).First(&w).Error; err != nil {
		return err
	}
	return EnsureAdtyReferralTargetUserScope(siteID, w.UserId)
}

// EnsureAdtyReferralTradeScope enforces target site scope for a referral order identified by trade_no.
func EnsureAdtyReferralTradeScope(siteID *int, tradeNo string) error {
	if siteID == nil {
		return nil
	}
	var order model.PaymentOrder
	if err := model.DB.Select("id", "user_id").Where("trade_no = ?", tradeNo).First(&order).Error; err != nil {
		return err
	}
	return EnsureAdtyReferralTargetUserScope(siteID, order.UserId)
}

func scopeReferralUserQuery(query *gorm.DB, userColumn string, siteID *int) *gorm.DB {
	if siteID == nil {
		return query
	}
	return query.Where(userColumn+" IN (?)", model.DB.Model(&model.User{}).Select("id").Where("site_id = ?", *siteID))
}

func collectAdtyTicketBadgesInto(counts map[string]int64, actor adtyTicketActor, requestSite *model.AdtySite, seenMap map[string]int64, tokenScopes ...[]string) {
	collectAdtyTicketBadgesIntoWithHost(counts, actor, requestSite, requestSite == nil, seenMap, tokenScopes...)
}

func collectAdtyTicketBadgesIntoWithHost(counts map[string]int64, actor adtyTicketActor, requestSite *model.AdtySite, allowPlatformAdmin bool, seenMap map[string]int64, tokenScopes ...[]string) {
	onMainSite := requestSite == nil
	resolveScope := func(requested string) string {
		if len(tokenScopes) > 0 {
			return AdtyTicketTokenScope(requested, "GET", tokenScopes[0])
		}
		return requested
	}
	countForScope := func(kind, scope string, seenAt int64) AdtyTicketBadges {
		scoped := actor
		scoped.Scope = scope
		badges, err := countAdtyTicketBadges(badgeAfterSeen(scopedAdtyTickets(model.DB, scoped), "updated_at", seenAt))
		if err != nil {
			common.SysError(common.LogText("sidebar badge %s (%s) query failed: %s", kind, scope, err.Error()))
			return AdtyTicketBadges{}
		}
		return badges
	}

	// 1. Customer-side waiting-user badge (personal + shared team tickets for active team members; all team tickets for team leaders).
	if actor.Staff == nil && actor.User.StaffSiteId == 0 {
		customerScope := "personal"
		if actor.TeamId > 0 {
			customerScope = "participant"
		}
		if resolved := resolveScope(customerScope); resolved != "denied" {
			badges := countForScope(AdtyBadgeTicketsWaitingUser, resolved, seenMap[AdtyBadgeTicketsWaitingUser])
			counts[AdtyBadgeTicketsWaitingUser] = badges.WaitingUser
		}
	}

	// 2. Platform handler pending badge (live queue count, skips seen_at, GAP-P2-04).
	if allowPlatformAdmin && actor.PlatformMain {
		if resolved := resolveScope("platform"); resolved != "denied" {
			badges := countForScope(AdtyBadgePlatformTicketsPending, resolved, 0)
			counts[AdtyBadgePlatformTicketsPending] = badges.Pending
			counts[AdtyBadgeTicketsPending] = badges.Pending
		}
	}

	// 3. Site-owner handler pending badge (live queue count, skips seen_at, GAP-P2-04).
	if actor.OwnerTickets && (onMainSite || (requestSite != nil && requestSite.Id == actor.OwnerSiteId)) {
		if resolved := resolveScope("owner"); resolved != "denied" {
			badges := countForScope(AdtyBadgeOwnerTicketsPending, resolved, 0)
			counts[AdtyBadgeOwnerTicketsPending] = badges.Pending
			if _, exists := counts[AdtyBadgeTicketsPending]; !exists {
				counts[AdtyBadgeTicketsPending] = badges.Pending
			}
		}
	}

	// 4. Site-staff handler badges (never cross into another site's host; pending queue skips seen_at, GAP-P2-04).
	staffSiteID := actor.User.StaffSiteId
	if actor.Staff != nil && actor.Staff.SiteId > 0 {
		staffSiteID = actor.Staff.SiteId
	}
	if actor.StaffTickets && (onMainSite || (requestSite != nil && requestSite.Id == staffSiteID)) {
		if resolved := resolveScope("staff"); resolved != "denied" {
			pendingBadges := countForScope(AdtyBadgeTicketsPending, resolved, 0)
			counts[AdtyBadgeTicketsPending] = pendingBadges.Pending
			waitingSeen := seenMap[AdtyBadgeTicketsWaitingUser]
			if waitingSeen == 0 {
				counts[AdtyBadgeTicketsWaitingUser] = pendingBadges.WaitingUser
			} else {
				waitingBadges := countForScope(AdtyBadgeTicketsWaitingUser, resolved, waitingSeen)
				counts[AdtyBadgeTicketsWaitingUser] = waitingBadges.WaitingUser
			}
		}
	}
}

func collectAdtyPaymentOrphanBadge(counts map[string]int64, actor adtyTicketActor, _ map[string]int64) {
	if actor.User.Role < common.RoleAdminUser {
		return
	}
	if AdtyAdminPermissionsEnabled() && actor.User.Role < common.RoleRootUser &&
		(!AdtyAdminRoleCan(actor.User.Id, actor.User.Role, authz.AdtyFinanceRead) ||
			!AdtyAdminRoleCan(actor.User.Id, actor.User.Role, authz.AdtyFinanceManualCredit)) {
		return
	}
	// Payment orphans pending review are state-driven and skip badgeAfterSeen (10.2 #14).
	query := model.DB.Model(&model.PaymentOrphanEvent{}).Where("status = ?", model.PaymentOrphanStatusPendingReview)
	if actor.User.Role < common.RoleRootUser {
		query = query.Where("EXISTS (SELECT 1 FROM payment_orders a WHERE a.trade_no = adty_payment_orphan_events.reference_id AND a.site_id = 0)")
	}
	counts[AdtyBadgePaymentOrphansPendingReview] = countBadgeOrZero(AdtyBadgePaymentOrphansPendingReview, query)
}

func countAdtyNotificationUnread(userID int, site *model.AdtySite, tokenScopes ...[]string) (int64, error) {
	if len(tokenScopes) > 0 && len(tokenScopes[0]) == 0 {
		return countAdtyNotificationUnreadWithScopes(userID, site, tokenScopes...)
	}
	var flatScopes []string
	if len(tokenScopes) > 0 {
		flatScopes = tokenScopes[0]
	}
	n, err := CountAdtyNotificationUnread(userID, site, flatScopes...)
	if err != nil {
		return 0, err
	}
	return int64(n), nil
}

func countScoped(query *gorm.DB) (int64, error) {
	var n int64
	if err := query.Count(&n).Error; err != nil {
		return 0, err
	}
	return n, nil
}
