package router

import (
	"net/http"
	"os"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

// adtyTelegramRoutesEnabled gates mounting the 16 Telegram routes (A.18.4 / G.10).
// Telegram notification integration is deferred by default and only mounted when
// ADTY_TELEGRAM_ALLOW_NETWORK=1 is explicitly enabled.
func adtyTelegramRoutesEnabled() bool {
	return os.Getenv("ADTY_TELEGRAM_ALLOW_NETWORK") == "1"
}

func rejectSubsitePartnerAPI(c *gin.Context) {
	if service.AdtySiteForRequest(c) != nil {
		c.Header("Cache-Control", "private, no-store")
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Next()
}

// SetAdtyRouter 挂分组路由。令牌规则在注册处理函数前写入，覆盖测试才能看到。
func SetAdtyRouter(apiRouter *gin.RouterGroup) {
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/groups/display", "any", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/groups", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/groups", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/groups/:id", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("DELETE", "/api/adty/admin/groups/:id", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/groups/:id/migrate", "session", "")

	apiRouter.GET("/adty/groups/display", middleware.TryUserAuth(), controller.GetAdtyGroupDisplay)
	apiRouter.GET("/adty/admin/groups", middleware.RootAuth(), controller.GetAdtyGroups)
	apiRouter.POST("/adty/admin/groups", middleware.RootAuth(), controller.PostAdtyGroup)
	apiRouter.PUT("/adty/admin/groups/:id", middleware.RootAuth(), controller.UpdateAdtyGroup)
	apiRouter.DELETE("/adty/admin/groups/:id", middleware.RootAuth(), controller.DeleteAdtyGroup)
	apiRouter.POST("/adty/admin/groups/:id/migrate", middleware.RootAuth(), controller.MigrateAdtyGroup)

	registerAdtyTopUpRoutes(apiRouter)
	registerAdtyFinanceRoutes(apiRouter)
	registerAdtyBEpusdtRoutes(apiRouter)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/internal/flush-batch", "session", "")
	apiRouter.POST("/adty/internal/flush-batch", controller.FlushAdtyBatchUpdates)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/internal/edge/manifest", "session", "")
	apiRouter.GET("/adty/internal/edge/manifest", controller.GetAdtyEdgeManifest)
	registerAdtyEpayRoutes(apiRouter)
	registerAdtyReferralRoutes(apiRouter)
	registerAdtySiteRoutes(apiRouter)
	registerAdtyLegalRoutes(apiRouter)
	registerAdtyResellerRoutes(apiRouter)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/notifications", "scope", "profile:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/notifications/read", "scope", "profile:write")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/notifications/hide", "scope", "profile:write")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/notifications/todo/complete", "scope", "profile:write")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/notifications/todo/in-progress", "scope", "profile:write")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/notifications/todos", "scope", "profile:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/notifications/announcements/:key", "scope", "profile:read")
	notifications := apiRouter.Group("/adty/notifications", middleware.UserAuth())
	notifications.GET("/announcements/:key", controller.GetAdtyAnnouncement)
	notifications.GET("", controller.GetAdtyNotifications)
	notifications.POST("/read", controller.ReadAdtyNotifications)
	notifications.POST("/hide", controller.PostAdtyNotificationHide)
	notifications.POST("/todo/complete", controller.PostAdtyNotificationTodoComplete)
	notifications.POST("/todo/in-progress", controller.PostAdtyNotificationTodoProgress)
	notifications.GET("/todos", controller.GetAdtyNotificationTodos)
	for _, route := range []struct{ method, path, scope string }{
		{http.MethodGet, "", "read"}, {http.MethodPost, "", "write"},
		{http.MethodPut, "/:id", "write"}, {http.MethodDelete, "/:id", "write"},
	} {
		rootPath, ownerPath := "/adty/admin/notifications"+route.path, "/adty/site/notifications"+route.path
		middleware.DeclareAdtyAccessTokenRoute(route.method, "/api"+rootPath, "scope", "option:"+route.scope)
		middleware.DeclareAdtyAccessTokenRoute(route.method, "/api"+ownerPath, "scope", service.AccessTokenResourceSiteOwnerSetting+":"+route.scope)
		handler := controller.WriteAdtyManagedNotification
		if route.method == http.MethodGet {
			handler = controller.GetAdtyManagedNotifications
		}
		apiRouter.Handle(route.method, rootPath, middleware.RootAuth(), func(c *gin.Context) { c.Set("notification_root", true) }, handler)
		apiRouter.Handle(route.method, ownerPath, middleware.UserAuth(), handler)
	}

	// 余额流水（任务 7.2）
	users := apiRouter.Group("/adty/admin/users", middleware.AdminAuth())
	handlePermissionRoute(users, http.MethodGet, "/:id/ledger", authz.AdtyUserRead, controller.GetAdtyUserLedger)
	// 限时赠金已退役（R-32 #10）：挂静态 410 存根防误判或误调。
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/users/:id/expiring-gifts", "session", "")
	apiRouter.POST("/adty/admin/users/:id/expiring-gifts", middleware.RootAuth(), controller.PostAdtyRetiredExpiringGift)
	registerAdtyWorkspaceRoutes(apiRouter)
}

func registerAdtyWorkspaceRoutes(apiRouter *gin.RouterGroup) {
	for _, route := range []struct{ method, path, scope string }{
		// R1-016: High-risk team administration routes require browser session, never personal wallet:write PATs.
		{http.MethodPost, "/api/adty/teams/:id/close", "session"},
		{http.MethodPost, "/api/adty/teams/:id/profile", "session"},
		{http.MethodPost, "/api/adty/teams/:id/topups", "wallet:write"},
		{http.MethodPost, "/api/adty/teams/:id/topups/:trade_no/resume", "wallet:write"},
		{http.MethodGet, "/api/adty/teams/:id/topups", "wallet:read"},
		{http.MethodGet, "/api/adty/teams/:id/ledgers", "wallet:read"},
		{http.MethodPost, "/api/adty/teams/:id/leave", "session"},
		{http.MethodPost, "/api/adty/teams/:id/employees", "session"},
		{http.MethodPost, "/api/adty/teams/:id/members/:userId/enable", "session"},
		{http.MethodPost, "/api/adty/teams/:id/members/:userId/disable", "session"},
		{http.MethodPost, "/api/adty/teams/:id/members/:userId/delete", "session"},
		{http.MethodPost, "/api/adty/teams/:id/members/:userId/password", "session"},
		{http.MethodPost, "/api/adty/teams/:id/keys", "session"},
		{http.MethodPost, "/api/adty/teams/:id/keys/:tokenId/revoke", "session"},
		{http.MethodGet, "/api/adty/badges", "profile:read"},
		{http.MethodPost, "/api/adty/badges/seen", "profile:write"},
		{http.MethodGet, "/api/adty/tickets", "profile:read"},
		{http.MethodGet, "/api/adty/tickets/request-audience", "profile:read"},
		{http.MethodPost, "/api/adty/tickets", "profile:write"},
		{http.MethodGet, "/api/adty/tickets/:id", "profile:read"},
		{http.MethodPost, "/api/adty/tickets/:id/replies", "profile:write"},
		{http.MethodPost, "/api/adty/tickets/:id/notes", "profile:write"},
		{http.MethodPost, "/api/adty/tickets/:id/status", "profile:write"},
		{http.MethodPost, "/api/adty/tickets/:id/images", "profile:write"},
		{http.MethodGet, "/api/adty/tickets/:id/images/:imageId", "profile:read"},
		{http.MethodDelete, "/api/adty/tickets/:id/images/:imageId", "profile:write"},
		{http.MethodPut, "/api/adty/admin/ticket-image-policy", "option:write"},
		{http.MethodGet, "/api/adty/admin/translation", "option:read"},
		{http.MethodPut, "/api/adty/admin/translation", "session"},
		{http.MethodPost, "/api/adty/admin/translation/test", "session"},
		{http.MethodPost, "/api/adty/admin/translation/run", "option:write"},
		{http.MethodGet, "/api/adty/admin/translation/usage", "option:read"},
		{http.MethodGet, "/api/adty/admin/translation/tasks", "option:read"},
		{http.MethodPost, "/api/adty/admin/translation/retry", "option:write"},
		{http.MethodPost, "/api/adty/admin/translation/complete", "option:write"},
		{http.MethodPut, "/api/adty/admin/translation/edit", "option:write"},
		{http.MethodGet, "/api/adty/admin/translation/glossary", "option:read"},
		{http.MethodPost, "/api/adty/admin/translation/glossary", "option:write"},
		{http.MethodPut, "/api/adty/admin/translation/glossary/:id", "option:write"},
		{http.MethodDelete, "/api/adty/admin/translation/glossary/:id", "option:write"},
	} {
		kind := "scope"
		scope := route.scope
		if route.scope == "session" {
			kind, scope = "session", ""
		}
		middleware.DeclareAdtyAccessTokenRoute(route.method, route.path, kind, scope)
	}
	apiRouter.POST("/adty/teams/:id/close", middleware.UserAuth(), controller.PostAdtyTeamClose)
	apiRouter.POST("/adty/teams/:id/profile", middleware.UserAuth(), controller.PostAdtyTeamProfile)
	// 团队充值下单同样是建单入口：每张单都会真实打一次支付网关，且 trade_no 由客户端的
	// Idempotency-Key 决定，换一个 key 就是一张新单。必须和 epay/pay 一样按用户限速
	// （ISS-R4-0127）。
	apiRouter.POST("/adty/teams/:id/topups", middleware.UserAuth(), controller.PostAdtyTeamTopup)
	apiRouter.POST("/adty/teams/:id/topups/:trade_no/resume", middleware.UserAuth(), controller.ResumeAdtyTeamTopup)
	apiRouter.GET("/adty/teams/:id/topups", middleware.UserAuth(), controller.GetAdtyTeamTopups)
	apiRouter.GET("/adty/teams/:id/ledgers", middleware.UserAuth(), controller.GetAdtyTeamLedgers)
	apiRouter.POST("/adty/teams/:id/leave", middleware.UserAuth(), controller.PostAdtyTeamLeave)
	apiRouter.POST("/adty/teams/:id/employees", middleware.UserAuth(), middleware.AnonymousRequestBodyLimit(), controller.PostAdtyTeamEmployee)
	apiRouter.POST("/adty/teams/:id/members/:userId/enable", middleware.UserAuth(), controller.PostAdtyTeamEnableMember)
	apiRouter.POST("/adty/teams/:id/members/:userId/disable", middleware.UserAuth(), controller.PostAdtyTeamDisableMember)
	apiRouter.POST("/adty/teams/:id/members/:userId/delete", middleware.UserAuth(), controller.PostAdtyTeamDeleteMember)
	apiRouter.POST("/adty/teams/:id/members/:userId/password", middleware.UserAuth(), middleware.AnonymousRequestBodyLimit(), controller.PostAdtyTeamEmployeePassword)
	apiRouter.POST("/adty/teams/:id/keys", middleware.UserAuth(), controller.PostAdtyTeamBindKey)
	apiRouter.POST("/adty/teams/:id/keys/:tokenId/revoke", middleware.UserAuth(), controller.PostAdtyTeamRevokeKey)
	root := apiRouter.Group("/adty/admin", middleware.RootAuth())
	root.PUT("/ticket-image-policy", controller.PutAdtyTicketImagePolicy)
	root.GET("/notice-templates", controller.GetAdtyNoticeTemplates)
	root.PUT("/notice-templates/:key", controller.PutAdtyNoticeTemplate)
	if adtyTelegramRoutesEnabled() {
		for _, route := range []struct{ method, path, scope string }{
			{http.MethodGet, "/api/adty/telegram/me", "profile:read"},
			{http.MethodDelete, "/api/adty/telegram/me", "profile:write"},
			{http.MethodPost, "/api/adty/telegram/bind/start", "profile:write"},
			{http.MethodPost, "/api/adty/telegram/bind/confirm", "profile:write"},
			{http.MethodPost, "/api/adty/telegram/unbind", "profile:write"},
			{http.MethodPost, "/api/adty/telegram/bind/unbind", "profile:write"},
			{http.MethodGet, "/api/adty/site/telegram", service.AccessTokenResourceSiteOwnerSetting + ":read"},
			{http.MethodDelete, "/api/adty/site/telegram", service.AccessTokenResourceSiteOwnerSetting + ":write"},
			{http.MethodPost, "/api/adty/site/telegram/bind/start", service.AccessTokenResourceSiteOwnerSetting + ":write"},
			{http.MethodPost, "/api/adty/site/telegram/bind/confirm", service.AccessTokenResourceSiteOwnerSetting + ":write"},
			{http.MethodPost, "/api/adty/site/telegram/unbind", service.AccessTokenResourceSiteOwnerSetting + ":write"},
			{http.MethodPost, "/api/adty/site/telegram/bind/unbind", service.AccessTokenResourceSiteOwnerSetting + ":write"},
			{http.MethodGet, "/api/adty/admin/telegram/bots", "option:read"},
			{http.MethodPut, "/api/adty/admin/telegram/bots/:purpose", "session"},
			{http.MethodPost, "/api/adty/admin/telegram/bots/:purpose/test", "session"},
			{http.MethodPost, "/api/adty/telegram/webhook/:purpose", "session"},
		} {
			kind := "scope"
			scope := route.scope
			if route.scope == "session" {
				kind, scope = "session", ""
			}
			middleware.DeclareAdtyAccessTokenRoute(route.method, route.path, kind, scope)
		}
		apiRouter.GET("/adty/telegram/me", middleware.UserAuth(), controller.GetAdtyTelegramMe)
		apiRouter.DELETE("/adty/telegram/me", middleware.UserAuth(), controller.DeleteAdtyTelegramBinding)
		apiRouter.POST("/adty/telegram/unbind", middleware.UserAuth(), controller.DeleteAdtyTelegramBinding)
		apiRouter.POST("/adty/telegram/bind/unbind", middleware.UserAuth(), controller.DeleteAdtyTelegramBinding)
		apiRouter.POST("/adty/telegram/bind/start", middleware.UserAuth(), controller.PostAdtyTelegramBindStart)
		apiRouter.POST("/adty/telegram/bind/confirm", middleware.UserAuth(), controller.PostAdtyTelegramBindConfirm)
		apiRouter.GET("/adty/site/telegram", middleware.UserAuth(), controller.GetAdtyTelegramMe)
		apiRouter.DELETE("/adty/site/telegram", middleware.UserAuth(), controller.DeleteAdtyTelegramBinding)
		apiRouter.POST("/adty/site/telegram/unbind", middleware.UserAuth(), controller.DeleteAdtyTelegramBinding)
		apiRouter.POST("/adty/site/telegram/bind/unbind", middleware.UserAuth(), controller.DeleteAdtyTelegramBinding)
		apiRouter.POST("/adty/site/telegram/bind/start", middleware.UserAuth(), controller.PostAdtyTelegramBindStart)
		apiRouter.POST("/adty/site/telegram/bind/confirm", middleware.UserAuth(), controller.PostAdtyTelegramBindConfirm)
		apiRouter.POST("/adty/telegram/webhook/:purpose", middleware.AnonymousRequestBodyLimit(), controller.PostAdtyTelegramWebhook)
		root.GET("/telegram/bots", controller.GetAdtyAdminTelegram)
		root.PUT("/telegram/bots/:purpose", controller.PutAdtyAdminTelegram)
		root.POST("/telegram/bots/:purpose/test", controller.PostAdtyAdminTelegramTest)
	}
	root.GET("/translation", controller.GetAdtyTranslation)
	root.PUT("/translation", controller.PutAdtyTranslation)
	root.POST("/translation/test", controller.PostAdtyTranslationTest)
	root.POST("/translation/run", controller.PostAdtyTranslationRun)
	root.GET("/translation/usage", controller.GetAdtyTranslationUsage)
	root.GET("/translation/tasks", controller.GetAdtyTranslationTasks)
	root.POST("/translation/retry", controller.PostAdtyTranslationRetry)
	root.POST("/translation/complete", controller.PostAdtyTranslationComplete)
	root.PUT("/translation/edit", controller.PutAdtyTranslationEdit)
	root.GET("/translation/glossary", controller.GetAdtyTranslationGlossary)
	root.POST("/translation/glossary", controller.PostAdtyTranslationGlossary)
	root.PUT("/translation/glossary/:id", controller.PutAdtyTranslationGlossary)
	root.DELETE("/translation/glossary/:id", controller.DeleteAdtyTranslationGlossary)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/notice-templates", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/notice-templates/:key", "scope", "option:write")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/data-retention", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/data-retention", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/data-retention/runs", "scope", "option:read")
	root.GET("/data-retention", controller.GetAdtyDataRetention)
	root.PUT("/data-retention", controller.PutAdtyDataRetention)
	root.GET("/data-retention/runs", controller.GetAdtyDataRetentionRuns)
	apiRouter.GET("/adty/badges", middleware.UserAuth(), controller.GetAdtySidebarBadges)
	apiRouter.POST("/adty/badges/seen", middleware.UserAuth(), controller.PostAdtySidebarBadgesSeen)
	apiRouter.GET("/adty/tickets", middleware.UserAuth(), controller.GetAdtyTickets)
	apiRouter.GET("/adty/tickets/request-audience", middleware.UserAuth(), controller.GetAdtyTicketRequestAudience)
	apiRouter.POST("/adty/tickets", middleware.UserAuth(), controller.PostAdtyTicket)
	apiRouter.GET("/adty/tickets/:id", middleware.UserAuth(), controller.GetAdtyTicket)
	apiRouter.POST("/adty/tickets/:id/replies", middleware.UserAuth(), controller.PostAdtyTicketReply)
	apiRouter.POST("/adty/tickets/:id/notes", middleware.UserAuth(), controller.PostAdtyTicketNote)
	apiRouter.POST("/adty/tickets/:id/status", middleware.UserAuth(), controller.PostAdtyTicketStatus)
	apiRouter.POST("/adty/tickets/:id/images", middleware.UserAuth(), controller.PostAdtyTicketImage)
	apiRouter.GET("/adty/tickets/:id/images/:imageId", middleware.UserAuth(), controller.GetAdtyTicketImage)
	apiRouter.DELETE("/adty/tickets/:id/images/:imageId", middleware.UserAuth(), controller.DeleteAdtyTicketImage)
}

// registerAdtyTopUpRoutes 挂钱包的充值接口（任务 3.3），令牌规则照上游钱包接口。
func registerAdtyTopUpRoutes(apiRouter *gin.RouterGroup) {
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/payment-scenes", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/payment-scenes", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/fund-anomalies", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/fund-anomalies/dispositions", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/fund-anomalies/dispositions/:id/review", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/gift-fulfillments", "scope", "adty_finance:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/gift-fulfillments/:id/review", "session", "")
	apiRouter.GET("/adty/admin/fund-anomalies/dispositions", middleware.RootAuth(), controller.GetAdtyAnomalyDispositions)
	apiRouter.POST("/adty/admin/fund-anomalies/dispositions/:id/review", middleware.RootAuth(), controller.PostAdtyAnomalyDispositionReview)
	apiRouter.GET("/adty/admin/fund-anomalies", middleware.RootAuth(), controller.GetAdtyFundAnomalies)
	apiRouter.GET("/adty/admin/gift-fulfillments", middleware.RootAuth(), controller.GetAdtyGiftFulfillments)
	apiRouter.POST("/adty/admin/gift-fulfillments/:id/review", middleware.RootAuth(), controller.PostAdtyGiftFulfillmentReview)
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/site-withdrawals/rules", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/site-withdrawals/:id/paying", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/site-withdrawals/:id/recall", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/site-withdrawals/:id/reject", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/site-withdrawals/:id/paid", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/sites/:id/commission-margin", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/sites/:id/commission-margin", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/teams", "scope", "option:read")
	apiRouter.GET("/adty/admin/teams", middleware.RootAuth(), controller.GetAdtyMainTeams)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/teams/:id", "scope", "option:read")
	apiRouter.GET("/adty/admin/teams/:id", middleware.RootAuth(), controller.GetAdtyAdminTeam)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/teams/:id/ledgers", "scope", "option:read")
	apiRouter.GET("/adty/admin/teams/:id/ledgers", middleware.RootAuth(), controller.GetAdtyAdminTeamLedger)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/teams", "session", "")
	apiRouter.POST("/adty/admin/teams", middleware.RootAuth(), controller.PostAdtyMainTeam)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/team-registrations", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/team-registrations", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/team-registrations/:id/revoke", "session", "")
	apiRouter.POST("/adty/admin/team-registrations", middleware.RootAuth(), controller.PostAdtyMainTeamRegistration)
	apiRouter.GET("/adty/admin/team-registrations", middleware.RootAuth(), controller.GetAdtyMainTeamRegistrations)
	apiRouter.POST("/adty/admin/team-registrations/:id/revoke", middleware.RootAuth(), controller.PostAdtyMainTeamRegistrationRevoke)
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/teams/:id/agreement-price", "session", "")
	apiRouter.PUT("/adty/admin/teams/:id/agreement-price", middleware.RootAuth(), controller.PutAdtyMainTeamAgreementPrice)
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/teams/:id/pricing", "session", "")
	apiRouter.PUT("/adty/admin/teams/:id/pricing", middleware.RootAuth(), controller.PutAdtyAdminTeamPricing)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/site-referral/batch-policy", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/site-referral/batch-policy", "session", "")
	apiRouter.GET("/adty/admin/site-referral/batch-policy", middleware.RootAuth(), controller.GetAdtySiteInviteBatchPolicy)
	apiRouter.PUT("/adty/admin/site-referral/batch-policy", middleware.RootAuth(), controller.PutAdtySiteInviteBatchPolicy)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/business-timezone", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/settlement-sheets", "scope", "option:read")
	apiRouter.GET("/adty/admin/business-timezone", middleware.RootAuth(), controller.GetAdtyBusinessTimezone)
	apiRouter.GET("/adty/admin/settlement-sheets", middleware.RootAuth(), controller.GetAdtyAdminSettlementSheets)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/site-withdrawals", "scope", "option:read")
	apiRouter.GET("/adty/admin/site-withdrawals", middleware.RootAuth(), controller.GetAdtyAdminSiteWithdrawals)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/site-withdrawals/rules", "scope", "option:read")
	apiRouter.GET("/adty/admin/site-withdrawals/rules", middleware.RootAuth(), controller.GetAdtyAdminWithdrawRules)
	apiRouter.PUT("/adty/admin/site-withdrawals/rules", middleware.RootAuth(), controller.PutAdtySiteWithdrawRules)
	apiRouter.POST("/adty/admin/site-withdrawals/:id/paying", middleware.RootAuth(), controller.PostAdtySiteWithdrawalPaying)
	apiRouter.POST("/adty/admin/site-withdrawals/:id/recall", middleware.RootAuth(), controller.PostAdtySiteWithdrawalRecall)
	apiRouter.POST("/adty/admin/site-withdrawals/:id/reject", middleware.RootAuth(), controller.PostAdtySiteWithdrawalReject)
	apiRouter.POST("/adty/admin/site-withdrawals/:id/paid", middleware.RootAuth(), controller.PostAdtySiteWithdrawalPaid)
	apiRouter.GET("/adty/admin/payment-scenes", middleware.RootAuth(), controller.GetAdtyPaymentScenes)
	apiRouter.PUT("/adty/admin/payment-scenes", middleware.RootAuth(), controller.PutAdtyPaymentScenes)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/topup/info", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/topup/quote", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/topup/orders/:trade_no", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/topup/orders/:trade_no/cancel", "scope", "wallet:write")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/topup/pending", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/topup/self", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/vouchers/redeem", "scope", "wallet:write")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/teams/mine", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/teams/:id/invites", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/teams/:id/invites", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/teams/:id/invites/:inviteId/revoke", "session", "")

	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/orders", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/orders/:trade_no", "scope", "wallet:read")
	apiRouter.GET("/adty/orders", middleware.UserAuth(), controller.GetAdtySelfOrders)
	apiRouter.GET("/adty/orders/:trade_no", middleware.UserAuth(), controller.GetAdtySelfOrder)
	topup := apiRouter.Group("/adty/topup", middleware.UserAuth())
	topup.GET("/info", controller.GetAdtyTopUpInfo)
	topup.POST("/quote", controller.PostAdtyTopUpQuote)
	topup.GET("/orders/:trade_no", controller.GetAdtyTopUpOrder)
	topup.POST("/orders/:trade_no/cancel", controller.CancelAdtyTopUpOrder)
	topup.GET("/pending", controller.GetAdtyTopUpPending)
	topup.GET("/self", controller.GetAdtyTopUpSelf)
	apiRouter.POST("/adty/vouchers/redeem", middleware.UserAuth(), controller.PostAdtyVoucherRedeem)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/site-referral/click", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/site-referral/profile", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/site-referral/bind", "scope", "wallet:write")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/site-commissions", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/site-commissions/withdrawals/rules", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/site-commissions/withdrawals/quote", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/site-commissions/withdrawals", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/site-commissions/withdrawals", "scope", "wallet:write")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/site-commissions/withdrawals/:id/cancel", "scope", "wallet:write")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/site-commissions/withdrawals/by-key", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/site-commissions/:id/convert/by-key", "scope", "wallet:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/site-commissions/:id/convert", "scope", "wallet:write")
	apiRouter.POST("/adty/site-referral/click", middleware.AnonymousRequestBodyLimit(), middleware.ReferralClickCSRFGuard(), controller.PostAdtySiteReferralClick)
	apiRouter.GET("/adty/site-referral/profile", middleware.UserAuth(), controller.GetAdtySiteCustomerReferralProfile)
	apiRouter.POST("/adty/site-referral/bind", middleware.UserAuth(), controller.PostAdtySiteCustomerReferralBind)
	apiRouter.GET("/adty/site-commissions", middleware.UserAuth(), controller.GetAdtySiteCommissions)
	apiRouter.GET("/adty/site-commissions/withdrawals/rules", middleware.UserAuth(), controller.GetAdtySiteInviteWithdrawRules)
	apiRouter.GET("/adty/site-commissions/withdrawals/quote", middleware.UserAuth(), controller.GetAdtySiteInviteWithdrawalQuote)
	apiRouter.GET("/adty/site-commissions/withdrawals", middleware.UserAuth(), controller.GetAdtySiteInviteWithdrawals)
	apiRouter.POST("/adty/site-commissions/withdrawals", middleware.UserAuth(), controller.PostAdtySiteInviteWithdrawal)
	apiRouter.POST("/adty/site-commissions/withdrawals/:id/cancel", middleware.UserAuth(), controller.PostAdtySiteInviteWithdrawalCancel)
	apiRouter.GET("/adty/site-commissions/withdrawals/by-key", middleware.UserAuth(), controller.GetAdtySiteInviteWithdrawalByKey)
	apiRouter.GET("/adty/site-commissions/:id/convert/by-key", middleware.UserAuth(), controller.GetAdtySiteCommissionConversionByKey)
	apiRouter.POST("/adty/site-commissions/:id/convert", middleware.UserAuth(), controller.PostAdtySiteCommissionConvert)
	apiRouter.GET("/adty/teams/mine", middleware.UserAuth(), controller.GetAdtyTeamMine)
	apiRouter.POST("/adty/teams/:id/invites", middleware.UserAuth(), controller.PostAdtyTeamInvite)
	apiRouter.GET("/adty/teams/:id/invites", middleware.UserAuth(), controller.GetAdtyTeamInvites)
	apiRouter.POST("/adty/teams/:id/invites/:inviteId/revoke", middleware.UserAuth(), controller.PostAdtyTeamRevokeInvite)
	apiRouter.POST("/adty/team-employees/register", middleware.DisableCache(), middleware.AnonymousRequestBodyLimit(), controller.PostAdtyTeamEmployeeRegistration)
	apiRouter.POST("/adty/team-registrations/complete", middleware.DisableCache(), middleware.AnonymousRequestBodyLimit(), controller.PostAdtyTeamRegistrationComplete)
}

// registerAdtyFinanceRoutes 挂充值对账和补单（任务 3.5），按后台权限注册。
func registerAdtyFinanceRoutes(apiRouter *gin.RouterGroup) {
	for _, path := range []string{"/adty/admin/task-billing-reviews", "/adty/admin/task-billing-reviews/detail"} {
		middleware.DeclareAccessTokenPermissionRoute(http.MethodGet, "/api"+path, authz.AdtyFinanceRead)
	}
	middleware.DeclareSessionPermissionRoute(http.MethodPost, "/api/adty/admin/task-billing-reviews/resolve", authz.AdtyFinanceManualCredit)
	apiRouter.GET("/adty/admin/task-billing-reviews", middleware.RootAuth(), controller.GetTaskBillingReviews)
	apiRouter.GET("/adty/admin/task-billing-reviews/detail", middleware.RootAuth(), controller.GetTaskBillingReviewDetail)
	apiRouter.POST("/adty/admin/task-billing-reviews/resolve", middleware.RootAuth(), controller.ResolveTaskBillingReview)
	finance := apiRouter.Group("/user/admin/finance", middleware.AdminAuth())
	handlePermissionRoute(finance, http.MethodGet, "/recharge-audit", authz.AdtyFinanceRead, controller.GetRechargeAudit)
	handlePermissionRoute(finance, http.MethodGet, "/recharge-audit/summary", authz.AdtyFinanceRead, controller.GetRechargeAuditSummary)
	handlePermissionRoute(finance, http.MethodGet, "/recharge-audit/:trade_no", authz.AdtyFinanceRead, controller.GetRechargeAuditOrder)
	handlePermissionRoute(finance, http.MethodGet, "/payment-orphans", authz.AdtyFinanceRead, controller.GetPaymentOrphans)
	handleSessionPermissionRoute(finance, http.MethodPost, "/payment-orphans/:id/credit", authz.AdtyFinanceManualCredit, controller.CreditPaymentOrphan)
	handleSessionPermissionRoute(finance, http.MethodPost, "/payment-orphans/:id/resolve", authz.AdtyFinanceManualCredit, controller.ResolvePaymentOrphan)
	handlePermissionRoute(finance, http.MethodGet, "/site-earning-reviews", authz.AdtyFinanceRead, middleware.RootAuth(), controller.GetAdtySiteEarningReviews)
	handleSessionPermissionRoute(finance, http.MethodPost, "/site-earning-reviews/resolve", authz.AdtyFinanceManualCredit, middleware.RootAuth(), controller.ReviewAdtySiteEarning)

	topup := apiRouter.Group("/adty/admin/topup", middleware.AdminAuth())
	handleSessionPermissionRoute(topup, http.MethodPost, "/:trade_no/query", authz.AdtyFinanceManualCredit, controller.QueryAdtyTopUp)
	handleSessionPermissionRoute(topup, http.MethodPost, "/:trade_no/complete", authz.AdtyFinanceManualCredit, controller.ManualCompleteAdtyTopUp)
}

// registerAdtyBEpusdtRoutes 挂 USDT 下单和回调（任务 4.2）。BEpusdt 只发 POST JSON 回调，不注册 GET。
func registerAdtyBEpusdtRoutes(apiRouter *gin.RouterGroup) {
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/user/bepusdt/pay", "scope", "wallet:write")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/user/bepusdt/notify", "session", "")
	apiRouter.POST("/user/bepusdt/pay", middleware.UserAuth(), controller.RequestBEpusdtPay)
	apiRouter.POST("/user/bepusdt/notify", middleware.AnonymousRequestBodyLimit(), controller.BEpusdtTopUpNotify)
}

// registerAdtyEpayRoutes 挂易支付多通道（任务 5.2、5.4）。静态的 /api/user/epay/notify 是上游的，和这里不冲突。
func registerAdtyEpayRoutes(apiRouter *gin.RouterGroup) {
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/epay/pay", "scope", "wallet:write")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/user/epay/notify/:channelId", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/user/epay/notify/:channelId", "session", "")
	apiRouter.POST("/adty/epay/pay", middleware.UserAuth(), controller.RequestAdtyEpayPay)
	apiRouter.GET("/user/epay/notify/:channelId", controller.AdtyEpayNotify)
	apiRouter.POST("/user/epay/notify/:channelId", middleware.AnonymousRequestBodyLimit(), controller.AdtyEpayNotify)

	admin := apiRouter.Group("/adty/admin/epay", middleware.AdminAuth())
	handleAnyPermissionRoute(admin, http.MethodGet, "/channels", authz.AdtyPaymentRead, []authz.Permission{authz.AdtyPaymentOperate}, controller.GetAdtyEpayChannels)
	handleSessionPermissionRoute(admin, http.MethodPost, "/channels/:id/status", authz.AdtyPaymentOperate, controller.SetAdtyEpayChannelStatus)
	handlePermissionRoute(admin, http.MethodPost, "/channels/:id/test", authz.AdtyPaymentOperate, controller.TestAdtyEpayChannel)

	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/epay/channels", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/epay/channels/:id", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("DELETE", "/api/adty/admin/epay/channels/:id", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/epay/channels/:id/replace", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/epay/channels/:id/revoke", "session", "")
	root := apiRouter.Group("/adty/admin/epay", middleware.RootAuth())
	root.POST("/channels", controller.CreateAdtyEpayChannel)
	root.PUT("/channels/:id", controller.UpdateAdtyEpayChannel)
	root.DELETE("/channels/:id", controller.DeleteAdtyEpayChannel)
	root.POST("/channels/:id/replace", controller.ReplaceAdtyEpayChannel)
	root.POST("/channels/:id/revoke", controller.RevokeAdtyEpayChannel)
}

// registerAdtyReferralRoutes 挂推广返佣（P6）。用户侧接口读 wallet:read、写 wallet:write；后台按权限注册。
func registerAdtyReferralRoutes(apiRouter *gin.RouterGroup) {
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/referral/click", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/referral/public-settings", "any", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/referral-assets/*path", "session", "")
	apiRouter.POST("/adty/referral/click", middleware.AnonymousRequestBodyLimit(), middleware.ReferralClickCSRFGuard(), controller.PostAdtyReferralClick)
	apiRouter.GET("/adty/referral/public-settings", controller.GetAdtyReferralPublicSettings)
	apiRouter.GET("/referral-assets/*path", controller.GetReferralAsset)

	user := apiRouter.Group("/user/referral", middleware.UserAuth(), controller.RejectAdminUserReferral)
	for _, route := range []struct {
		method, path, scope string
		handlers            []gin.HandlerFunc
	}{
		{http.MethodGet, "/profile", "wallet:read", []gin.HandlerFunc{controller.GetReferralProfile}},
		{http.MethodGet, "/history/profile", "wallet:read", []gin.HandlerFunc{controller.GetHistoricalReferralProfile}},
		{http.MethodGet, "/commissions", "wallet:read", []gin.HandlerFunc{controller.GetReferralCommissions}},
		{http.MethodGet, "/withdrawals", "wallet:read", []gin.HandlerFunc{controller.GetReferralWithdrawals}},
		{http.MethodGet, "/withdrawals/by-key", "wallet:read", []gin.HandlerFunc{controller.GetMainReferralWithdrawalByKey}},
		{http.MethodPost, "/withdrawals", "wallet:write", []gin.HandlerFunc{controller.CreateReferralWithdrawal}},
		{http.MethodPost, "/withdrawals/:id/cancel", "wallet:write", []gin.HandlerFunc{controller.CancelReferralWithdrawal}},
		{http.MethodPost, "/upload", "wallet:write", []gin.HandlerFunc{controller.UploadReferralAsset}},
	} {
		middleware.DeclareAdtyAccessTokenRoute(route.method, "/api/user/referral"+route.path, "scope", route.scope)
		user.Handle(route.method, route.path, route.handlers...)
	}

	admin := apiRouter.Group("/user/admin/referral", middleware.AdminAuth())
	for _, route := range []struct {
		method, path string
		permission   authz.Permission
		sessionOnly  bool
		handlers     []gin.HandlerFunc
	}{
		{http.MethodGet, "/overview", authz.AdtyReferralRead, false, []gin.HandlerFunc{controller.GetReferralOverview}},
		{http.MethodGet, "/badges", authz.AdtyReferralRead, false, []gin.HandlerFunc{controller.GetReferralAdminBadges}},
		{http.MethodGet, "/affiliates", authz.AdtyReferralRead, false, []gin.HandlerFunc{controller.GetReferralAffiliates}},
		{http.MethodGet, "/affiliates/:user_id/bindings", authz.AdtyReferralRead, false, []gin.HandlerFunc{controller.GetReferralBindings}},
		{http.MethodGet, "/commissions", authz.AdtyReferralRead, false, []gin.HandlerFunc{controller.GetAdminReferralCommissions}},
		{http.MethodGet, "/commission-jobs", authz.AdtyReferralRead, false, []gin.HandlerFunc{controller.GetReferralCommissionJobs}},
		{http.MethodGet, "/ledgers", authz.AdtyReferralRead, false, []gin.HandlerFunc{controller.GetReferralLedgers}},
		{http.MethodGet, "/audit-logs", authz.AdtyReferralRead, false, []gin.HandlerFunc{controller.GetReferralAdminAuditLogs}},
		{http.MethodGet, "/withdrawals", authz.AdtyReferralRead, false, []gin.HandlerFunc{controller.GetAdminReferralWithdrawals}},
		{http.MethodGet, "/closed-site-withdrawals", authz.AdtyReferralRead, false, []gin.HandlerFunc{controller.GetClosedSiteInviteWithdrawals}},
		{http.MethodPost, "/closed-site-withdrawals/:id/review", authz.AdtyReferralReview, true, []gin.HandlerFunc{controller.PostClosedSiteInviteWithdrawalReview}},
		{http.MethodPost, "/closed-site-withdrawals/:id/failed", authz.AdtyReferralPayout, true, []gin.HandlerFunc{controller.PostClosedSiteInviteWithdrawalFailed}},
		{http.MethodPost, "/closed-site-withdrawals/:id/paid", authz.AdtyReferralPayout, true, []gin.HandlerFunc{controller.PostClosedSiteInviteWithdrawalPaid}},
		{http.MethodPost, "/withdrawals/:id/review", authz.AdtyReferralReview, true, []gin.HandlerFunc{controller.ReviewReferralWithdrawal}},
		{http.MethodPost, "/withdrawals/:id/pay", authz.AdtyReferralPayout, true, []gin.HandlerFunc{controller.PayReferralWithdrawal}},
		{http.MethodPost, "/upload", authz.AdtyReferralPayout, false, []gin.HandlerFunc{controller.UploadReferralAsset}},
		{http.MethodPost, "/affiliates/:user_id/update", authz.AdtyReferralAdjust, true, []gin.HandlerFunc{controller.UpdateReferralAffiliate}},
		{http.MethodPost, "/commissions/:id/release", authz.AdtyReferralAdjust, true, []gin.HandlerFunc{controller.PostAdminReferralCommissionRelease}},
		{http.MethodPost, "/commissions/:id/void", authz.AdtyReferralAdjust, true, []gin.HandlerFunc{controller.PostAdminReferralCommissionVoid}},
		{http.MethodPost, "/commission-jobs/retry", authz.AdtyReferralAdjust, false, []gin.HandlerFunc{controller.RetryReferralCommissionJob}},
		{http.MethodPost, "/settlements/run", authz.AdtyReferralAdjust, true, []gin.HandlerFunc{controller.RunReferralSettlement}},
		{http.MethodGet, "/settings", authz.AdtyReferralSettingsRead, false, []gin.HandlerFunc{controller.GetReferralSettings}},
		{http.MethodPut, "/settings", authz.AdtyReferralSettings, true, []gin.HandlerFunc{controller.UpdateReferralSettings}},
	} {
		if route.sessionOnly {
			handleSessionPermissionRoute(admin, route.method, route.path, route.permission, route.handlers...)
		} else {
			handlePermissionRoute(admin, route.method, route.path, route.permission, route.handlers...)
		}
	}
}

// registerAdtySiteRoutes 挂站点公开配置（任务 8.3）。
func registerAdtySiteRoutes(apiRouter *gin.RouterGroup) {
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/site", "any", "")
	apiRouter.GET("/adty/site", controller.GetAdtySite)
}

// registerAdtyLegalRoutes 挂多语言条款（任务 8.6），和上游 /api/user-agreement 一样公开。
func registerAdtyLegalRoutes(apiRouter *gin.RouterGroup) {
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/legal/:doc", "any", "")
	apiRouter.GET("/adty/legal/:doc", controller.GetAdtyLegal)
}

// registerAdtyResellerRoutes 挂站长分站（P11）。后台接口按「分站」权限注册（任务 11.9）；
// 站长侧接口按专属 site_owner_* scope 隔离，严禁与个人 wallet:* 混用（R1-016）。
func registerAdtyResellerRoutes(apiRouter *gin.RouterGroup) {
	const (
		ownerCustRead  = service.AccessTokenResourceSiteOwnerCustomer + ":read"
		ownerCustWrite = service.AccessTokenResourceSiteOwnerCustomer + ":write"
		ownerOrdRead   = service.AccessTokenResourceSiteOwnerOrder + ":read"
		ownerOrdWrite  = service.AccessTokenResourceSiteOwnerOrder + ":write"
		ownerLogRead   = service.AccessTokenResourceSiteOwnerLog + ":read"
		ownerSetRead   = service.AccessTokenResourceSiteOwnerSetting + ":read"
		ownerSetWrite  = service.AccessTokenResourceSiteOwnerSetting + ":write"
	)
	owner := apiRouter.Group("/adty/site", middleware.UserAuth())
	for _, route := range []struct {
		method, path, scope string
		handlers            []gin.HandlerFunc
	}{
		{http.MethodPost, "/close", "session", []gin.HandlerFunc{controller.RequestAdtySiteClose}},
		// 改价、改加赠、删域名等敏感操作需二次验证（任务 11.6）
		{http.MethodPut, "/pricing", "session", []gin.HandlerFunc{controller.PutAdtySitePricingWithProof}},
		{http.MethodGet, "/pricing/history", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerPricingHistory}},
		{http.MethodGet, "/customers/:id/pricing/history", ownerCustRead, []gin.HandlerFunc{controller.GetAdtyOwnerPricingHistory}},
		// 自定义域名（任务 11.8）
		{http.MethodGet, "/domains", ownerSetRead, []gin.HandlerFunc{controller.GetAdtySiteDomains}},
		{http.MethodPost, "/domains", ownerSetWrite, []gin.HandlerFunc{controller.AddAdtySiteDomain}},
		{http.MethodPost, "/domains/pair", ownerSetWrite, []gin.HandlerFunc{controller.AddAdtySiteDomainPair}},
		{http.MethodPost, "/domains/:id/check", ownerSetWrite, []gin.HandlerFunc{controller.CheckAdtySiteDomainNow}},
		{http.MethodDelete, "/domains/:id", "session", []gin.HandlerFunc{controller.RemoveAdtySiteDomainWithProof}},
		// 站长中心（任务 11.6、11.7）。接受协议不走站长中心的协议门。
		{http.MethodPost, "/terms/accept", "profile:write", []gin.HandlerFunc{controller.AcceptAdtySiteTerms}},
		{http.MethodGet, "/self", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSite}},
		{http.MethodGet, "/tier-progress", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteTierProgress}},
		{http.MethodGet, "/archived-sites/:site_id/domains", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyArchivedWebsiteDomains}},
		{http.MethodDelete, "/archived-sites/:site_id/domains/:id", "session", []gin.HandlerFunc{controller.DeleteAdtyArchivedWebsiteDomain}},
		{http.MethodGet, "/archived-sites", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyArchivedOwnerSites}},
		{http.MethodPut, "/self", ownerSetWrite, []gin.HandlerFunc{controller.PutAdtyOwnerSite}},
		{http.MethodGet, "/stats", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtyOwnerStats}},
		{http.MethodGet, "/earnings", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtyOwnerEarnings}},
		{http.MethodGet, "/settlement-sheets", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtyOwnerSettlementSheets}},
		{http.MethodGet, "/earnings/lines", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtyOwnerEarningLines}},
		{http.MethodGet, "/vouchers", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtySiteVouchers}},
		{http.MethodPost, "/vouchers", "session", []gin.HandlerFunc{controller.PostAdtySiteVoucher}},
		{http.MethodPost, "/vouchers/:id/cancel", "session", []gin.HandlerFunc{controller.PostAdtyVoucherCancel}},
		{http.MethodPost, "/vouchers/:id/freeze", "session", []gin.HandlerFunc{controller.PostAdtyVoucherFreeze}},
		{http.MethodPut, "/bonus-methods", "session", []gin.HandlerFunc{controller.PutAdtySiteMethodBonus}},
		{http.MethodGet, "/wallets", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtyOwnerWallets}},
		{http.MethodPost, "/wallets/earning-to-margin", "session", []gin.HandlerFunc{controller.PostAdtyEarningToMargin}},
		{http.MethodPost, "/margin/vouchers/redeem", ownerOrdWrite, []gin.HandlerFunc{controller.PostAdtySiteMarginVoucherRedeem}},
		{http.MethodGet, "/withdrawals/rules", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtySiteWithdrawRules}},
		{http.MethodGet, "/withdrawals/by-key", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtySiteWithdrawalByKey}},
		{http.MethodGet, "/withdrawals", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtySiteWithdrawals}},
		{http.MethodPost, "/withdrawals", "session", []gin.HandlerFunc{controller.PostAdtySiteWithdrawal}},
		{http.MethodPost, "/withdrawals/qr", ownerOrdWrite, []gin.HandlerFunc{controller.PostAdtySiteWithdrawalQR}},
		{http.MethodPost, "/withdrawals/:id/cancel", "session", []gin.HandlerFunc{controller.PostAdtySiteWithdrawalCancel}},
		{http.MethodGet, "/margin-refunds", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtySiteMarginRefunds}},
		{http.MethodPost, "/margin-refunds", "session", []gin.HandlerFunc{controller.PostAdtySiteMarginRefund}},
		{http.MethodPost, "/margin-refunds/:id/cancel", "session", []gin.HandlerFunc{controller.PostAdtySiteMarginRefundCancel}},
		{http.MethodGet, "/wallet-ledgers", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtyOwnerWalletLedger}},
		{http.MethodGet, "/orders", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtyOwnerOrders}},
		{http.MethodGet, "/orders/:trade_no", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtyOwnerOrder}},
		{http.MethodGet, "/teams", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteTeams}},
		{http.MethodGet, "/teams/:id", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteTeam}},
		{http.MethodGet, "/teams/:id/ledgers", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteTeamLedger}},
		{http.MethodPost, "/teams", "session", []gin.HandlerFunc{controller.PostAdtyOwnerSiteTeam}},
		{http.MethodPost, "/team-registrations", "session", []gin.HandlerFunc{controller.PostAdtyOwnerSiteTeamRegistration}},
		{http.MethodGet, "/team-registrations", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteTeamRegistrations}},
		{http.MethodPost, "/team-registrations/:id/revoke", "session", []gin.HandlerFunc{controller.PostAdtyOwnerSiteTeamRegistrationRevoke}},
		{http.MethodPut, "/teams/:id/discount", "session", []gin.HandlerFunc{controller.PutAdtyOwnerSiteTeamDiscount}},
		{http.MethodPut, "/teams/:id/pricing", "session", []gin.HandlerFunc{controller.PutAdtyOwnerSiteTeamPricing}},
		{http.MethodGet, "/referral", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteReferral}},
		{http.MethodPut, "/referral", "session", []gin.HandlerFunc{controller.PutAdtyOwnerSiteReferral}},
		{http.MethodPut, "/referral/enabled", "session", []gin.HandlerFunc{controller.PutAdtyOwnerSiteReferralEnabled}},
		{http.MethodGet, "/referral/overview", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteReferralOverview}},
		{http.MethodGet, "/referral/affiliates", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteReferralAffiliates}},
		{http.MethodPost, "/referral/affiliates/:user_id/update", "session", []gin.HandlerFunc{controller.PostAdtyOwnerSiteReferralAffiliateUpdate}},
		{http.MethodGet, "/referral/commissions", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteReferralCommissions}},
		{http.MethodPost, "/referral/commissions/:id/release", "session", []gin.HandlerFunc{controller.PostAdtyOwnerSiteCommissionRelease}},
		{http.MethodPost, "/referral/commissions/:id/void", "session", []gin.HandlerFunc{controller.PostAdtyOwnerSiteCommissionVoid}},
		{http.MethodGet, "/referral/audit-logs", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteReferralAuditLogs}},
		// R-49: 老站长推荐开新分站（仅站长管理端可见）
		{http.MethodGet, "/partner/overview", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerPartnerOverview}},
		{http.MethodGet, "/partner/sites", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtyOwnerPartnerSites}},
		{http.MethodGet, "/partner/earnings", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtyOwnerPartnerEarnings}},
		{http.MethodGet, "/referral/invites", ownerSetRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteInvites}},
		{http.MethodPost, "/referral/invites", "session", []gin.HandlerFunc{controller.PostAdtyOwnerSiteInvite}},
		{http.MethodPost, "/referral/cover-pending", "session", []gin.HandlerFunc{controller.PostAdtyOwnerSiteCoverageResume}},
		{http.MethodGet, "/commission-withdrawals", ownerOrdRead, []gin.HandlerFunc{controller.GetAdtyOwnerSiteInviteWithdrawals}},
		{http.MethodPost, "/commission-withdrawals/:id/review", "session", []gin.HandlerFunc{controller.PostAdtyOwnerSiteInviteWithdrawalReview}},
		{http.MethodPost, "/commission-withdrawals/:id/paid", "session", []gin.HandlerFunc{controller.PostAdtyOwnerSiteInviteWithdrawalPaid}},
		{http.MethodGet, "/customers", ownerCustRead, []gin.HandlerFunc{controller.GetAdtyOwnerCustomers}},
		{http.MethodGet, "/customers/lookup", ownerCustRead, []gin.HandlerFunc{controller.LookupAdtyOwnerCustomer}},
		{http.MethodGet, "/customers/:id", ownerCustRead, []gin.HandlerFunc{controller.GetAdtyOwnerCustomer}},
		{http.MethodGet, "/customers/:id/logs", ownerCustRead, []gin.HandlerFunc{controller.GetAdtyOwnerCustomerLogs}},
		{http.MethodGet, "/customers/:id/topups", ownerCustRead, []gin.HandlerFunc{controller.GetAdtyOwnerCustomerTopUps}},
		{http.MethodPost, "/customers/:id/password", "session", []gin.HandlerFunc{middleware.DisableCache(), controller.PostAdtyOwnerCustomerPassword}},
		{http.MethodPost, "/report", ownerCustWrite, []gin.HandlerFunc{controller.PostAdtyOwnerReport}},
		{http.MethodGet, "/export", ownerLogRead, []gin.HandlerFunc{middleware.DisableCache(), controller.GetAdtyOwnerExport}},
		{http.MethodPost, "/logo", ownerSetWrite, []gin.HandlerFunc{controller.UploadAdtySiteLogo}},
		// 分站独立邮件配置（R-37）
		{http.MethodGet, "/mail-config", ownerSetRead, []gin.HandlerFunc{controller.GetAdtySiteMailConfig}},
		{http.MethodPut, "/mail-config", "session", []gin.HandlerFunc{controller.PutAdtySiteMailConfig}},
		{http.MethodPost, "/mail-config/test", ownerSetWrite, []gin.HandlerFunc{controller.PostAdtySiteMailConfigTest}},
		{http.MethodGet, "/auth-config", ownerSetRead, []gin.HandlerFunc{controller.GetAdtySiteAuthConfig}},
		{http.MethodPut, "/auth-config", "session", []gin.HandlerFunc{controller.PutAdtySiteAuthConfig}},
	} {
		kind, scope := "scope", route.scope
		if route.scope == "session" {
			kind, scope = "session", ""
		}
		middleware.DeclareAdtyAccessTokenRoute(route.method, "/api/adty/site"+route.path, kind, scope)
		owner.Handle(route.method, route.path, route.handlers...)
	}

	// Employee administration and workspace require live browser sessions.
	for _, route := range []struct {
		method, path string
		handler      gin.HandlerFunc
	}{
		{http.MethodGet, "/adty/site/staff", controller.GetAdtyOwnerStaff},
		{http.MethodGet, "/adty/site/staff/audits", controller.GetAdtyOwnerStaffAudits},
		{http.MethodPost, "/adty/site/staff", controller.PostAdtyOwnerStaff},
		{http.MethodPut, "/adty/site/staff/:id", controller.PutAdtyOwnerStaff},
		{http.MethodPut, "/adty/site/staff/:id/password", controller.PutAdtyOwnerStaffPassword},
		{http.MethodDelete, "/adty/site/staff/:id", controller.DeleteAdtyOwnerStaff},
		{http.MethodGet, "/adty/staff/self", controller.GetAdtyStaffSelf},
		{http.MethodGet, "/adty/staff/customers", controller.GetAdtyStaffCustomers},
		{http.MethodGet, "/adty/staff/customers/:id", controller.GetAdtyStaffCustomer},
		{http.MethodGet, "/adty/staff/customers/:id/topups", controller.GetAdtyStaffCustomerTopUps},
		{http.MethodGet, "/adty/staff/customers/:id/orders", controller.GetAdtyStaffCustomerOrders},
		{http.MethodGet, "/adty/staff/customers/:id/orders/:trade_no", controller.GetAdtyStaffCustomerOrders},
		{http.MethodGet, "/adty/staff/customers/:id/logs", controller.GetAdtyStaffCustomerLogs},
		{http.MethodPost, "/adty/staff/customers/:id/disable", controller.PostAdtyStaffCustomerDisable},
	} {
		middleware.DeclareAdtyAccessTokenRoute(route.method, "/api"+route.path, "session", "")
		apiRouter.Handle(route.method, route.path, middleware.UserAuth(), middleware.DisableCache(), route.handler)
	}

	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/reseller/tiers", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/reseller/tiers", "session", "")
	root := apiRouter.Group("/adty/admin/reseller", middleware.RootAuth())
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/reseller/tiers", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("PATCH", "/api/adty/admin/reseller/tiers", "session", "")
	root.PATCH("/tiers", controller.PutAdtySiteTiers)
	root.POST("/tiers", controller.PutAdtySiteTiers)
	root.GET("/tiers", controller.GetAdtySiteTiers)
	root.PUT("/tiers", controller.PutAdtySiteTiers)
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/reseller/settings", "session", "")
	root.PUT("/settings", controller.UpdateAdtyResellerSettings)
	// Root-only domain provider check & edge node operations (R1-P1-17)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/reseller/domains/check/:provider", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/reseller/edge/failover", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/reseller/edge/sync-dns", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/reseller/edge/probe", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/reseller/edge/cert/retry", "session", "")
	root.POST("/domains/check/:provider", controller.CheckAdtyDomainProvider)
	root.POST("/edge/failover", controller.PostAdtyAdminEdgeFailover)
	root.POST("/edge/sync-dns", controller.PostAdtyAdminEdgeSyncDNS)
	root.POST("/edge/probe", controller.PostAdtyAdminEdgeProbe)
	root.POST("/edge/cert/retry", controller.PostAdtyAdminEdgeCertRetry)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/bonus-methods", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/bonus-methods", "session", "")
	apiRouter.GET("/adty/admin/bonus-methods", middleware.RootAuth(), controller.GetAdtyMainMethodBonus)
	apiRouter.PUT("/adty/admin/bonus-methods", middleware.RootAuth(), controller.PutAdtyMainMethodBonus)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/sites/:id/wallets", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/sites/:id/wallet-ledgers", "scope", "option:read")
	rootWallets := apiRouter.Group("/adty/admin/sites", middleware.RootAuth())
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/sites/domains/:id/retry", "session", "")
	rootWallets.POST("/domains/:id/retry", controller.RetryAdtyDomainAutomation)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/sites/:id/bonus-margin-fill", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/sites/:id/bonus-margin-fill", "session", "")
	rootWallets.GET("/:id/bonus-margin-fill", controller.GetAdtySiteBonusMarginFill)
	rootWallets.PUT("/:id/bonus-margin-fill", controller.PutAdtySiteBonusMarginFill)
	rootWallets.GET("/:id/commission-margin", controller.GetAdtySiteCommissionMargin)
	rootWallets.PUT("/:id/commission-margin", controller.PutAdtySiteCommissionMargin)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/sites/:id/close-mail", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/sites/:id/close-mail", "session", "")
	rootWallets.GET("/:id/close-mail", controller.GetAdtyAdminCloseMail)
	rootWallets.POST("/:id/close-mail", controller.ResolveAdtyAdminCloseMail)
	rootWallets.GET("/:id/wallets", controller.GetAdtyAdminSiteWallets)
	rootWallets.GET("/:id/wallet-ledgers", controller.GetAdtyAdminSiteWalletLedger)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/sites/:id/debt-repayments", "session", "")
	rootWallets.GET("/:id/debt-repayments", controller.GetAdtyAdminSiteDebtRepayments)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/sites/:id/debt-repayments", "session", "")
	rootWallets.POST("/:id/debt-repayments", controller.PostAdtyAdminSiteDebtRepayment)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/sites/:id/margin", "session", "")
	rootWallets.POST("/:id/margin", controller.PostAdtyAdminSiteMargin)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/sites/:id/margin/debit", "session", "")
	rootWallets.POST("/:id/margin/debit", controller.PostAdtyAdminSiteMarginDebit)
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/sites/:id/status", "session", "")
	rootWallets.PUT("/:id/status", controller.SetAdtyAdminSiteStatus)
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/sites/:id/tier", "session", "")
	rootWallets.PUT("/:id/tier", controller.PutAdtySiteTierAssignment)
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/sites/:id/tier-principal", "scope", "option:read")
	rootWallets.GET("/:id/tier-principal", controller.GetAdtyAdminSiteTierPrincipal)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/sites/:id/tier-principal", "session", "")
	rootWallets.POST("/:id/tier-principal", controller.PostAdtyAdminSiteTierPrincipal)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/sites", "session", "")
	rootWallets.POST("", controller.CreateAdtyAdminSite)
	middleware.DeclareAdtyAccessTokenRoute("DELETE", "/api/adty/admin/sites/:id", "session", "")
	rootWallets.DELETE("/:id", controller.DeleteAdtyAdminSite)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/sites/:id/review", "session", "")
	rootWallets.POST("/:id/review", controller.ReviewAdtyAdminSite)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/sites/:id/settlement/resume", "session", "")
	rootWallets.POST("/:id/settlement/resume", controller.ResumeAdtySiteSettlement)
	// R-49 / NEW-P2-10: 主站公开分站合作入口（在防刷/CSRF/Turnstile 中间件之前先拦截分站请求，统一返回 404）
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/partner/public", "any", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/partner/click", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/partner/send-email-code", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/partner/apply", "session", "")
	apiRouter.GET("/adty/partner/public", rejectSubsitePartnerAPI, controller.GetAdtyPartnerPublic)
	apiRouter.POST("/adty/partner/click", rejectSubsitePartnerAPI, middleware.AnonymousRequestBodyLimit(), middleware.ReferralClickCSRFGuard(), controller.PostAdtyPartnerClick)
	apiRouter.POST("/adty/partner/send-email-code", rejectSubsitePartnerAPI, middleware.AnonymousRequestBodyLimit(), middleware.TurnstileCheck(), controller.PostAdtyPartnerSendEmailVerification)
	apiRouter.POST("/adty/partner/apply", rejectSubsitePartnerAPI, middleware.AnonymousRequestBodyLimit(), middleware.TurnstileCheck(), controller.PostAdtyPartnerApply)

	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/partner-leads", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/partner-leads/:id/approve", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/partner-leads/:id/reject", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/sites/:id/partner-referral", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/sites/:id/partner-earnings", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/partner-commissions/:id/void", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/hourly-settlement/run", "session", "")
	apiRouter.GET("/adty/admin/partner-leads", middleware.RootAuth(), controller.GetAdtyAdminPartnerLeads)
	apiRouter.POST("/adty/admin/partner-leads/:id/approve", middleware.RootAuth(), controller.PostAdtyAdminPartnerLeadApprove)
	apiRouter.POST("/adty/admin/partner-leads/:id/reject", middleware.RootAuth(), controller.PostAdtyAdminPartnerLeadReject)
	rootWallets.PUT("/:id/partner-referral", controller.PutAdtyAdminSitePartnerReferral)
	rootWallets.GET("/:id/partner-earnings", controller.GetAdtyAdminSitePartnerEarnings)
	apiRouter.POST("/adty/admin/partner-commissions/:id/void", middleware.RootAuth(), controller.PostAdtyAdminPartnerCommissionVoid)
	apiRouter.POST("/adty/admin/hourly-settlement/run", middleware.RootAuth(), controller.PostAdtyAdminHourlySettlementRun)
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/vouchers", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("PUT", "/api/adty/admin/vouchers/limit", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/vouchers/:id/freeze", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("POST", "/api/adty/admin/vouchers/:id/cancel", "session", "")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/vouchers", "scope", "option:read")
	middleware.DeclareAdtyAccessTokenRoute("GET", "/api/adty/admin/vouchers/limit", "scope", "option:read")
	rootVouchers := apiRouter.Group("/adty/admin/vouchers", middleware.RootAuth())
	rootVouchers.GET("", controller.GetAdtyAdminVouchers)
	rootVouchers.POST("", controller.PostAdtyAdminVoucher)
	rootVouchers.GET("/limit", controller.GetAdtyVoucherIssuanceLimit)
	rootVouchers.PUT("/limit", controller.PutAdtyVoucherIssuanceLimit)
	rootVouchers.POST("/:id/freeze", controller.PostAdtyAdminVoucherFreeze)
	rootVouchers.POST("/:id/cancel", controller.PostAdtyAdminVoucherCancel)

	admin := apiRouter.Group("/adty/admin", middleware.AdminAuth())
	for _, route := range []struct {
		method, path string
		permission   authz.Permission
		extraPerms   []authz.Permission
		sessionOnly  bool
		handler      gin.HandlerFunc
	}{
		{http.MethodGet, "/sites", authz.AdtySiteRead, nil, false, controller.GetAdtyAdminSites},
		// 静态路径写在 /sites/:id 前面，gin 静态段优先。
		{http.MethodGet, "/sites/overview", authz.AdtySiteRead, nil, false, controller.GetAdtyAdminSitesOverview},
		{http.MethodGet, "/sites/flagged-customers", authz.AdtySiteRead, []authz.Permission{authz.AdtySiteReview}, false, controller.GetAdtyAdminFlaggedCustomers},
		{http.MethodGet, "/sites/reports", authz.AdtySiteRead, []authz.Permission{authz.AdtySiteReview}, false, controller.GetAdtyAdminSiteReports},
		{http.MethodPost, "/sites/reports/:id/handle", authz.AdtySiteReview, nil, false, controller.HandleAdtyAdminSiteReport},
		{http.MethodGet, "/sites/:id/stats", authz.AdtySiteRead, nil, false, controller.GetAdtyAdminSiteStats},
		{http.MethodGet, "/sites/:id", authz.AdtySiteRead, nil, false, controller.GetAdtyAdminSite},
		{http.MethodGet, "/sites/:id/customers", authz.AdtySiteRead, nil, false, controller.GetAdtyAdminSiteCustomers},
		{http.MethodPost, "/sites/customers/:id/review", authz.AdtySiteReview, nil, false, controller.ReviewAdtySiteCustomer},
		{http.MethodPut, "/sites/:id", authz.AdtySiteAdjust, nil, true, controller.AdjustAdtyAdminSite},
		{http.MethodDelete, "/sites/domains/:id", authz.AdtySiteDelete, nil, true, controller.DisableAdtyAdminSiteDomain},
		{http.MethodDelete, "/sites/:id/notice", authz.AdtySiteDelete, nil, true, controller.ClearAdtyAdminSiteNotice},
		{http.MethodGet, "/reseller/usage", authz.AdtySiteRead, nil, false, controller.GetAdtyResellerUsage},
		{http.MethodGet, "/reseller/settings", authz.AdtySiteSettingsRead, nil, false, controller.GetAdtyResellerSettings},
		{http.MethodGet, "/reseller/edge/status", authz.AdtySiteSettingsRead, nil, false, controller.GetAdtyAdminEdgeStatus},
	} {
		if route.sessionOnly {
			handleSessionPermissionRoute(admin, route.method, route.path, route.permission, route.handler)
		} else if len(route.extraPerms) > 0 {
			handleAnyPermissionRoute(admin, route.method, route.path, route.permission, route.extraPerms, route.handler)
		} else {
			handlePermissionRoute(admin, route.method, route.path, route.permission, route.handler)
		}
	}
}

// SetAdtyWebRoutes 挂 /api 以外的二开页面（任务 11.3）：易支付付完跳回的 /pay/result/:token、按站点返回的 /robots.txt
// 和站长 Logo。
// 在 SetWebRouter 的 NoRoute 之前注册，所以它们不经过前端静态文件。
func SetAdtyWebRoutes(router *gin.Engine) {
	router.GET("/pay/result", controller.AdtyPayResult) // 不带签名的一律跳主站钱包
	router.GET("/pay/result/:token", controller.AdtyPayResult)
	router.GET("/robots.txt", AdtyRobotsTxt())
	router.GET("/sitemap.xml", AdtySitemap())
	// 站长上传的 Logo（任务 11.3）：公开读取，文件名是随机的。
	router.GET("/uploads/site-assets/:name", controller.GetAdtySiteAsset)
}
