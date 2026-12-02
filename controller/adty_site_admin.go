package controller

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 主站的分站管理（任务 11.9 的后端）。全部用 handlePermissionRoute 按「分站」权限注册（router/adty-router.go）。

// parseOptionalDecimal 把请求里的字符串数字转成 decimal；空串或没给返回 nil。
func parseOptionalDecimal(raw *string) (*decimal.Decimal, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	value, err := common.ParseBoundedDecimalString(*raw, 6, 6)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

// adtySiteAdminView 是后台列表和明细里的一行：站点加站长、客户数、本月数字和生效的 d。
type adtySiteAdminView struct {
	model.AdtySite
	OwnerUsername               string `json:"owner_username"`
	Host                        string `json:"host"`
	ApiHost                     string `json:"api_host,omitempty"`
	Customers                   int64  `json:"customers"`
	EffectiveCostFactor         string `json:"effective_cost_factor"` // 当前生效的 d（单站 > 档位 > 全局，不低于下限）
	EffectiveReferrerRate       string `json:"effective_referrer_rate,omitempty"`
	EffectiveReferrerRateSource string `json:"effective_referrer_rate_source,omitempty"`
	ReferrerSiteSubdomain       string `json:"referrer_site_subdomain,omitempty"`
	service.AdtySiteMonthTotals
}

func buildSiteAdminViews(sites []model.AdtySite) ([]adtySiteAdminView, error) {
	ownerIds := make([]int, 0, len(sites))
	siteIds := make([]int, 0, len(sites))
	referrerIdSet := map[int]struct{}{}
	for _, site := range sites {
		ownerIds = append(ownerIds, site.OwnerUserId)
		siteIds = append(siteIds, site.Id)
		if site.ReferrerSiteId > 0 {
			referrerIdSet[site.ReferrerSiteId] = struct{}{}
		}
	}
	referrerSubdomains := map[int]string{}
	if len(referrerIdSet) > 0 {
		refIds := make([]int, 0, len(referrerIdSet))
		for id := range referrerIdSet {
			refIds = append(refIds, id)
		}
		var refRows []struct {
			Id        int
			Subdomain string
		}
		if err := model.DB.Model(&model.AdtySite{}).Select("id, subdomain").Where("id IN ?", refIds).Scan(&refRows).Error; err != nil {
			return nil, err
		}
		for _, r := range refRows {
			referrerSubdomains[r.Id] = r.Subdomain
		}
	}
	names := loadAdtyUserDisplayMap(ownerIds...)
	counts := map[int]int64{}
	if len(siteIds) > 0 {
		var rows []struct {
			SiteId int
			Total  int64
		}
		if err := model.DB.Model(&model.User{}).Select("site_id, COUNT(*) AS total").Where("site_id IN ? AND staff_site_id = ?", siteIds, 0).Group("site_id").Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			counts[row.SiteId] = row.Total
		}
	}
	apiHosts := map[int]string{}
	apiHostPriority := map[int]int{}
	if len(siteIds) > 0 {
		var apiDomains []model.AdtySiteDomain
		if err := model.DB.Select("site_id", "hostname", "status", "managed_by").
			Where("site_id IN ? AND role = ? AND status <> ?", siteIds, model.AdtySiteDomainRoleBaseURL, model.AdtySiteDomainRemoved).
			Order("id ASC").Find(&apiDomains).Error; err != nil {
			return nil, err
		}
		for _, dom := range apiDomains {
			prio := 1
			if dom.ManagedBy == "platform" {
				if dom.Status == model.AdtySiteDomainActive {
					prio = 3
				} else {
					prio = 2
				}
			} else if dom.Status == model.AdtySiteDomainActive {
				prio = 4
			}
			if prio > apiHostPriority[dom.SiteId] {
				apiHostPriority[dom.SiteId] = prio
				apiHosts[dom.SiteId] = dom.Hostname
			}
		}
	}
	totals, err := service.AdtySitesMonthTotals(siteIds, time.Now())
	if err != nil {
		return nil, err
	}
	tierPartnerRates := map[string]decimal.Decimal{}
	hasTierTable, tblErr := model.AdtyTableExists(model.DB, &model.AdtySiteTier{})
	if tblErr != nil {
		return nil, tblErr
	}
	if hasTierTable {
		tierCodes := make([]string, 0, len(sites))
		tierCodeSeen := map[string]struct{}{}
		for _, s := range sites {
			code := strings.TrimSpace(s.TierCode)
			if code != "" && s.ReferrerSiteId > 0 {
				if _, ok := tierCodeSeen[code]; !ok {
					tierCodeSeen[code] = struct{}{}
					tierCodes = append(tierCodes, code)
				}
			}
		}
		if len(tierCodes) > 0 {
			var tierRows []struct {
				Code                string
				PartnerReferralRate *decimal.Decimal
			}
			if err := model.DB.Model(&model.AdtySiteTier{}).
				Select("code, partner_referral_rate").
				Where("code IN ? AND enabled = ?", tierCodes, true).
				Scan(&tierRows).Error; err != nil {
				return nil, err
			}
			for _, tr := range tierRows {
				if tr.PartnerReferralRate != nil {
					tierPartnerRates[tr.Code] = *tr.PartnerReferralRate
				}
			}
		}
	}
	defaultPartnerRate := decimal.NewFromFloat(service.AdtyPartnerDefaultRateFloat()).Round(6)
	views := make([]adtySiteAdminView, 0, len(sites))
	for _, site := range sites {
		// R2-044: Prefer live active API host from AdtySiteAPIBaseURL first,
		// falling back to pending/failed base_url DB rows only when no live host exists.
		apiHost := ""
		if rawAPI := strings.TrimSpace(service.AdtySiteAPIBaseURL(&site)); rawAPI != "" {
			if parsed, parseErr := url.Parse(rawAPI); parseErr == nil && parsed.Host != "" {
				apiHost = parsed.Host
			}
		}
		if apiHost == "" {
			apiHost = apiHosts[site.Id]
		}
		view := adtySiteAdminView{AdtySite: site, OwnerUsername: names[site.OwnerUserId], Host: service.AdtySiteDisplayHost(&site),
			ApiHost: apiHost, Customers: counts[site.Id], ReferrerSiteSubdomain: referrerSubdomains[site.ReferrerSiteId], AdtySiteMonthTotals: totals[site.Id]}
		if d, ok := service.AdtySiteCostFactor(&site); ok {
			view.EffectiveCostFactor = d.String()
		}
		if site.ReferrerSiteId > 0 {
			if site.ReferrerRate != nil {
				view.EffectiveReferrerRate = site.ReferrerRate.String()
				view.EffectiveReferrerRateSource = "site_override"
			} else if tierRate, ok := tierPartnerRates[strings.TrimSpace(site.TierCode)]; ok {
				view.EffectiveReferrerRate = tierRate.String()
				view.EffectiveReferrerRateSource = "tier"
			} else {
				view.EffectiveReferrerRate = defaultPartnerRate.String()
				view.EffectiveReferrerRateSource = "global_default"
			}
		}
		views = append(views, view)
	}
	return views, nil
}

// adtySiteSortKeys 是列表能排序的列：sort=字段，order=asc|desc（默认 desc）。
var adtySiteSortKeys = map[string]func(a, b adtySiteAdminView) int{
	"id":        func(a, b adtySiteAdminView) int { return cmp.Compare(a.Id, b.Id) },
	"customers": func(a, b adtySiteAdminView) int { return cmp.Compare(a.Customers, b.Customers) },
	"topup":     func(a, b adtySiteAdminView) int { return a.TopUpUSD.Cmp(b.TopUpUSD) },
	"revenue":   func(a, b adtySiteAdminView) int { return a.RevenueUSD.Cmp(b.RevenueUSD) },
	"earning":   func(a, b adtySiteAdminView) int { return a.EarningUSD.Cmp(b.EarningUSD) },
	"growth": func(a, b adtySiteAdminView) int {
		// 上月没有消费（没有增长率）的排在最小的一端。
		switch {
		case a.GrowthPct == nil && b.GrowthPct == nil:
			return 0
		case a.GrowthPct == nil:
			return -1
		case b.GrowthPct == nil:
			return 1
		}
		return cmp.Compare(*a.GrowthPct, *b.GrowthPct)
	},
}

// GetAdtyAdminSites 列出分站（分站·查看）：按状态、子域名或站长用户名筛选；带客户数、本月充值、消费、
// 平台收入、站长收益和比上月的增长；sort 可按 id、customers、topup、revenue、earning、growth 排序，order=asc|desc。
// 本月数字要从日汇总算，分站数量有限，所以先取出筛选后的站点，排序后再分页。
func GetAdtyAdminSites(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	query := model.DB.Model(&model.AdtySite{})
	if c.Query("include_archived") != "1" {
		query = query.Where("archived_hidden_at = 0")
	}
	if status := strings.TrimSpace(c.Query("status")); status != "" {
		query = query.Where("status = ?", status)
	}
	if keyword := strings.TrimSpace(c.Query("keyword")); keyword != "" {
		op := "LIKE"
		if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
			op = "ILIKE"
		}
		like := "%" + keyword + "%"
		query = query.Where("subdomain "+op+" ? OR owner_user_id IN (?)", like,
			model.DB.Model(&model.User{}).Select("id").Where("username "+op+" ?", like))
	}
	compare, ok := adtySiteSortKeys[strings.TrimSpace(c.DefaultQuery("sort", "id"))]
	if !ok {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	ascending := c.Query("order") == "asc"
	if c.DefaultQuery("sort", "id") == "id" {
		var count int64
		if err := query.Count(&count).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		order := "id DESC"
		if ascending {
			order = "id ASC"
		}
		var sites []model.AdtySite
		if err := query.Order(order).Offset(pageInfo.GetStartIdx()).Limit(pageInfo.GetPageSize()).Find(&sites).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		views, err := buildSiteAdminViews(sites)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		writeAdtyPageSuccess(c, pageInfo, views, count)
		return
	}
	var views []adtySiteAdminView
	var batch []model.AdtySite
	// Bound each aggregate's IN list even when many sites match the filter.
	err := query.FindInBatches(&batch, 500, func(_ *gorm.DB, _ int) error {
		part, err := buildSiteAdminViews(batch)
		if err == nil {
			views = append(views, part...)
		}
		return err
	}).Error
	if err != nil {
		common.ApiError(c, err)
		return
	}
	slices.SortStableFunc(views, func(a, b adtySiteAdminView) int {
		if compare(a, b) == 0 {
			return cmp.Compare(b.Id, a.Id)
		}
		if ascending {
			return compare(a, b)
		}
		return compare(b, a)
	})
	start := max(0, min(pageInfo.GetStartIdx(), len(views)))
	end := min(start+pageInfo.GetPageSize(), len(views))
	writeAdtyPageSuccess(c, pageInfo, views[start:end], int64(len(views)))
}

// GetAdtyAdminSiteStats 是一个站的经营数据（分站·查看）：GET /api/adty/admin/sites/:id/stats?from&to。
// 和站长中心同一份按天的数据，另外带按模型、分组的消费和按月的序列。
func GetAdtyAdminSiteStats(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	site, err := service.GetAdtySite(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	stats, err := service.GetAdtySiteStats(id, c.Query("from"), c.Query("to"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	breakdown, err := service.GetAdtySiteUsageBreakdown(id, stats.From, stats.To)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	body := gin.H{"stats": stats, "breakdown": breakdown, "monthly": service.AdtyMonthlySeries(stats.Series)}
	// 提现属于推广账户：要推广·查看，并且当前访问令牌要有 adty_referral:read scope（方案 11.9）。
	if adtyAdminFieldVisible(c, authz.AdtyReferralRead) {
		balances, err := service.GetAdtySiteBalances(site)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		body["withdrawn_usd"] = balances.WithdrawnUSD
	}
	common.ApiSuccess(c, body)
}

// GetAdtyAdminSitesOverview 是全部分站的汇总，和主站直客对比（分站·查看）：GET /api/adty/admin/sites/overview?from&to。
func GetAdtyAdminSitesOverview(c *gin.Context) {
	overview, err := service.GetAdtySitesOverview(c.Query("from"), c.Query("to"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, overview)
}

// GetAdtyAdminFlaggedCustomers 列出风控客户（分站·查看）：GET /api/adty/admin/sites/flagged-customers?all=1。
// 默认只列没复核的；后台能看到判断依据（risk_reason），站长看不到。
func GetAdtyAdminFlaggedCustomers(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	query := model.AdtyLiveSiteCustomer(model.DB.Model(&model.AdtySiteCustomer{})).Where("risk_flag <> ''")
	if c.Query("all") != "1" {
		query = query.Where("reviewed = ?", false)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	var rows []model.AdtySiteCustomer
	if err := query.Order("joined_at DESC").Offset(pageInfo.GetStartIdx()).Limit(pageInfo.GetPageSize()).Find(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	userIds := make([]int, 0, len(rows))
	for _, row := range rows {
		userIds = append(userIds, row.UserId)
	}
	skipped := map[int]decimal.Decimal{}
	if len(userIds) > 0 {
		var sums []struct {
			UserId int
			Total  decimal.Decimal
		}
		if err := model.DB.Model(&model.AdtySiteEarningDaily{}).Select("user_id, COALESCE(SUM(earning),0) AS total").
			Where("user_id IN ? AND kind = ? AND status = ?", userIds, model.AdtySiteEarningSkipped, model.AdtySiteEarningPending).
			Group("user_id").Scan(&sums).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		for _, sum := range sums {
			skipped[sum.UserId] = sum.Total
		}
	}
	usernames := loadAdtyUserDisplayMap(userIds...)
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		items = append(items, gin.H{"user_id": row.UserId, "username": usernames[row.UserId], "site_id": row.SiteId, "risk_flag": row.RiskFlag, "risk_reason": row.RiskReason,
			"reviewed": row.Reviewed, "joined_at": row.JoinedAt, "skipped_usd": skipped[row.UserId].StringFixed(2)})
	}
	writeAdtyPageSuccess(c, pageInfo, items, total)
}

type adtySiteReportAdminItem struct {
	model.AdtySiteReport
	Username          string `json:"username"`
	ReporterUsername  string `json:"reporter_username,omitempty"`
	HandledByUsername string `json:"handled_by_username,omitempty"`
}

// GetAdtyAdminSiteReports 列出站长的举报（分站·查看）：GET /api/adty/admin/sites/reports?status=pending|resolved|dismissed|all。
func GetAdtyAdminSiteReports(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	query := model.DB.Model(&model.AdtyTicket{}).Where("kind = ?", model.AdtyTicketKindSiteReport)
	if status := strings.TrimSpace(c.DefaultQuery("status", model.AdtySiteReportPending)); status != "all" {
		query = query.Where("status = ?", status)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	var rows []model.AdtyTicket
	if err := query.Order("id DESC").Offset(pageInfo.GetStartIdx()).Limit(pageInfo.GetPageSize()).Find(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	reports := make([]model.AdtySiteReport, len(rows))
	ids := make([]int, 0, len(rows)*3)
	for i, row := range rows {
		report := row.ToAdtySiteReport()
		reports[i] = report
		ids = append(ids, report.UserId, report.ReporterId, report.HandledBy)
	}
	usernames := loadAdtyUserDisplayMap(ids...)
	items := make([]adtySiteReportAdminItem, len(reports))
	for i, report := range reports {
		items[i] = adtySiteReportAdminItem{
			AdtySiteReport:    report,
			Username:          usernames[report.UserId],
			ReporterUsername:  usernames[report.ReporterId],
			HandledByUsername: usernames[report.HandledBy],
		}
	}
	writeAdtyPageSuccess(c, pageInfo, items, total)
}

// HandleAdtyAdminSiteReport 处理举报（分站·审核）：POST /api/adty/admin/sites/reports/:id/handle {status: resolved|dismissed, note}。
func HandleAdtyAdminSiteReport(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var body struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	report, eventID, err := service.HandleAdtySiteReportWithAuditForActor(id, c.GetInt("id"), c.GetInt("role"), isAccessTokenRequest(c), body.Status, body.Note)
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	common.ApiSuccess(c, report)
}

type adtySiteAuditAdminItem struct {
	model.AdtySiteAudit
	OperatorUsername string `json:"operator_username,omitempty"`
}

// GetAdtyAdminSite 是一个分站的明细（分站·查看），带最近的操作记录。
func GetAdtyAdminSite(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	site, err := service.GetAdtySite(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	views, err := buildSiteAdminViews([]model.AdtySite{*site})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	audits, _, err := model.ListAdtySiteAudits(model.DB, id, "", 0, 50)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	auditOpIDs := make([]int, 0, len(audits))
	for _, a := range audits {
		auditOpIDs = append(auditOpIDs, a.OperatorId)
	}
	opNames := loadAdtyUserDisplayMap(auditOpIDs...)
	auditItems := make([]adtySiteAuditAdminItem, len(audits))
	for i, a := range audits {
		auditItems[i] = adtySiteAuditAdminItem{
			AdtySiteAudit:    a,
			OperatorUsername: opNames[a.OperatorId],
		}
	}
	var domains []model.AdtySiteDomain
	if err := model.DB.Where("site_id = ?", id).Order("id DESC").Find(&domains).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	resellerCfg := adty_setting.GetResellerSetting()
	var wildcardCerts map[string]model.AdtyEdgeCert
	if resellerCfg.EdgeMainlandEnabled {
		var rows []model.AdtyEdgeCert
		if err := model.DB.Where("kind = ?", model.AdtyEdgeCertKindWildcard).Find(&rows).Error; err == nil {
			wildcardCerts = make(map[string]model.AdtyEdgeCert, len(rows))
			for _, cert := range rows {
				wildcardCerts[strings.ToLower(strings.TrimSpace(cert.CertName))] = cert
			}
		}
	}
	for i := range domains {
		domains[i].CloseAction = service.AdtyDomainCloseAction(domains[i])
		if domains[i].ManagedBy == "platform" && domains[i].Role == model.AdtySiteDomainRoleSite && len(wildcardCerts) > 0 {
			if _, rest, ok := strings.Cut(strings.ToLower(strings.TrimSpace(domains[i].Hostname)), "."); ok {
				if cert, exists := wildcardCerts["*."+rest]; exists {
					domains[i].EdgeCertStatus = cert.Status
					domains[i].EdgeCertError = cert.LastError
					domains[i].EdgeCertNotAfter = cert.NotAfter
				}
			}
		}
	}
	common.ApiSuccess(c, gin.H{"site": views[0], "audits": auditItems, "domains": domains, "sender_domains": []any{}})
}

// GetAdtyAdminSiteCustomers 列出一个分站的客户（分站·查看）。没有用户查看权限时邮箱打码。
func GetAdtyAdminSiteCustomers(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	pageInfo := common.GetPageQuery(c)
	query := model.DB.Model(&model.User{}).Where("site_id = ? AND staff_site_id = ?", id, 0)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	var users []model.User
	if err := query.Select("id", "username", "email", "quota", "quota_pending", "used_quota", "status", "group", "created_at").
		Order("id DESC").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&users).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	userIds := make([]int, 0, len(users))
	for _, user := range users {
		userIds = append(userIds, user.Id)
	}
	risks := map[int]model.AdtySiteCustomer{}
	if len(userIds) > 0 {
		var rows []model.AdtySiteCustomer
		if err := model.DB.Where("user_id IN ?", userIds).Find(&rows).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		for _, row := range rows {
			risks[row.UserId] = row
		}
	}
	// 邮箱属于用户资料：要用户·查看，并且当前访问令牌要有 adty_user:read scope。
	showEmail := adtyAdminFieldVisible(c, authz.AdtyUserRead)
	items := make([]gin.H, 0, len(users))
	for _, user := range users {
		risk := risks[user.Id]
		email := service.AdtyMaskEmail(user.Email)
		if showEmail {
			email = user.Email
		}
		items = append(items, gin.H{
			"id": user.Id, "username": user.Username, "email": email, "quota": user.ToBaseUser().Quota, "used_quota": user.UsedQuota,
			"status": user.Status, "group": user.Group, "created_at": user.CreatedAt,
			"risk_flag": risk.RiskFlag, "risk_reason": risk.RiskReason, "reviewed": risk.Reviewed, "joined_at": risk.JoinedAt,
		})
	}
	writeAdtyPageSuccess(c, pageInfo, items, total)
}

// ReviewAdtySiteCustomer 复核风控客户（分站·审核）：POST /api/adty/admin/sites/customers/:id/review {convert_skipped}。
// 认可后之后的消费正常计收益；convert_skipped 时还没结算的 skipped 收益改成 usage。
func ReviewAdtySiteCustomer(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var body struct {
		ConvertSkipped bool `json:"convert_skipped"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	eventID, err := service.ReviewAdtySiteCustomerWithAuditForActor(id, c.GetInt("id"), c.GetInt("role"), isAccessTokenRequest(c), body.ConvertSkipped)
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	common.ApiSuccess(c, gin.H{"user_id": id, "reviewed": true})
}

func GetAdtyAdminCloseMail(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var rawBatches []model.AdtyOutboxDelivery
	if err := model.DB.Where("channel = ? AND site_id = ?", model.AdtyOutboxChannelSiteCloseBatch, id).Order("revision DESC").Find(&rawBatches).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	batches := make([]model.AdtySiteCloseMailBatch, 0, len(rawBatches))
	for _, b := range rawBatches {
		batches = append(batches, b.ToAdtySiteCloseMailBatch())
	}
	var batchID int64
	if len(batches) > 0 {
		batchID = batches[0].Id
	}
	if raw := c.Query("batch"); raw != "" {
		var err error
		batchID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	page := common.GetPageQuery(c)
	var rawRows []model.AdtyOutboxDelivery
	var total int64
	q := model.DB.Model(&model.AdtyOutboxDelivery{}).Where("channel = ? AND site_id = ? AND batch_id = ?", model.AdtyOutboxChannelSiteCloseRecipient, id, batchID)
	if err := q.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if err := q.Order("CASE status WHEN 'review' THEN 0 WHEN 'failed' THEN 1 WHEN 'sending' THEN 2 WHEN 'pending' THEN 3 ELSE 4 END,id").Offset(page.GetStartIdx()).Limit(page.GetPageSize()).Find(&rawRows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	rows := make([]model.AdtySiteCloseMailRecipient, 0, len(rawRows))
	for _, r := range rawRows {
		rows = append(rows, r.ToAdtySiteCloseMailRecipient())
	}
	showEmail := adtyAdminFieldVisible(c, authz.AdtyUserRead)
	if len(rows) > 0 {
		missingNameIDs := make([]int, 0)
		for i := range rows {
			if !showEmail {
				rows[i].Email = service.AdtyMaskEmail(rows[i].Email)
			}
			if strings.TrimSpace(rows[i].Username) == "" && rows[i].UserId > 0 {
				missingNameIDs = append(missingNameIDs, rows[i].UserId)
			}
		}
		if len(missingNameIDs) > 0 {
			names := loadAdtyUserDisplayMap(missingNameIDs...)
			for i := range rows {
				if strings.TrimSpace(rows[i].Username) == "" && rows[i].UserId > 0 {
					rows[i].Username = names[rows[i].UserId]
				}
			}
		}
	}
	common.ApiSuccess(c, gin.H{"batches": batches, "batch_id": batchID, "recipients": rows, "total": total})
}

func ResolveAdtyAdminCloseMail(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var req struct {
		RecipientID int64  `json:"recipient_id"`
		Attempt     int    `json:"attempt"`
		Decision    string `json:"decision"`
		Reason      string `json:"reason"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminSiteLifecycleOperation(id, "close_mail_resolve")) == nil {
		return
	}
	eventID, err := service.ResolveAdtyCloseMailRecipientWithAudit(id, c.GetInt("id"), req.RecipientID, req.Attempt, req.Decision, req.Reason)
	recordAdtyPreparedEvent(c, eventID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}
