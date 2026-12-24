package controller

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

func adtyAdminSiteResponse(site *model.AdtySite) any {
	return struct {
		*model.AdtySite
		SettleHolds map[string]string `json:"settle_holds"`
	}{site, site.AdtySettlementHolds()}
}

// CreateAdtyAdminSite 是管理员直接开站（仅 Root）：按 R-32 (#25) 同步创建独立纯管理端站长账号。
func CreateAdtyAdminSite(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	var body struct {
		UserId           int               `json:"user_id"`
		OwnerUsername    string            `json:"owner_username"`
		OwnerPassword    string            `json:"owner_password"`
		OwnerEmail       string            `json:"owner_email"`
		OwnerDisplayName string            `json:"owner_display_name"`
		Subdomain        string            `json:"subdomain"`
		RootDomain       string            `json:"root_domain"`
		CostFactor       *string           `json:"cost_factor"`
		TierCode         string            `json:"tier_code"`
		TierMode         string            `json:"tier_mode"`
		ContactInfo      string            `json:"contact_info"`
		IdempotencyKey   string            `json:"idempotency_key"`
		PartnerLeadId    int64             `json:"partner_lead_id"`
		ReferrerSiteId   int               `json:"referrer_site_id"`
		ReferrerCode     string            `json:"referrer_code"`
		ReferrerRate     common.RawMessage `json:"referrer_rate"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if body.UserId != 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Designating an existing user as site owner is disabled; provide owner_username and owner_password to create a dedicated owner account."))
		return
	}
	if strings.TrimSpace(body.OwnerUsername) == "" || body.OwnerPassword == "" {
		common.ApiErrorT(c, "Owner username and password are required")
		return
	}
	newOwner := &service.AdtyNewOwnerInput{
		Username:    body.OwnerUsername,
		Password:    body.OwnerPassword,
		Email:       body.OwnerEmail,
		DisplayName: body.OwnerDisplayName,
	}
	costFactor, err := parseOptionalDecimal(body.CostFactor)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	referrerRate, err := parseOptionalFlexibleDecimal(body.ReferrerRate)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" {
		key = strings.TrimSpace(body.IdempotencyKey)
	}
	costFactorStr := ""
	if costFactor != nil {
		costFactorStr = costFactor.String()
	}
	referrerRateStr := ""
	if referrerRate != nil {
		referrerRateStr = referrerRate.String()
	}
	if err := service.ValidateAdtyAdminSiteRequest(newOwner, body.Subdomain, body.TierMode, key, costFactor, referrerRate); err != nil {
		common.ApiError(c, err)
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminSiteCreateOperation(service.AdtyAdminSiteCreateContext{
		OwnerUsername:    body.OwnerUsername,
		OwnerEmail:       body.OwnerEmail,
		OwnerDisplayName: body.OwnerDisplayName,
		Subdomain:        body.Subdomain,
		RootDomain:       body.RootDomain,
		CostFactor:       costFactorStr,
		TierCode:         body.TierCode,
		TierMode:         body.TierMode,
		ContactInfo:      body.ContactInfo,
		PartnerLeadID:    body.PartnerLeadId,
		ReferrerSiteID:   body.ReferrerSiteId,
		ReferrerCode:     body.ReferrerCode,
		ReferrerRate:     referrerRateStr,
		IdempotencyKey:   key,
	})) == nil {
		return
	}
	site, eventID, replayed, err := service.OpenAdtySiteWithAudit(body.UserId, body.Subdomain, model.AdtySiteOpenedByAdmin, service.AdtySitePreset{
		CostFactor: costFactor, TierCode: body.TierCode, TierMode: body.TierMode,
		ContactInfo: body.ContactInfo, OperatorId: c.GetInt("id"),
		ExplicitRoot: strings.ToLower(strings.TrimSpace(body.RootDomain)), IdempotencyKey: key,
		NewOwner: newOwner, PartnerLeadID: body.PartnerLeadId,
		ReferrerSiteId: body.ReferrerSiteId, ReferrerCode: body.ReferrerCode, ReferrerRate: referrerRate,
	}, c.ClientIP())
	if err != nil {
		if errors.Is(err, service.ErrAdtySiteTierNotFound) {
			common.ApiErrorT(c, "This level does not exist or is disabled")
			return
		}
		if errors.Is(err, service.ErrAdtySiteTierInvalid) || errors.Is(err, service.ErrAdtySiteTierMode) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		writeAdtyConflictOrError(c, err)
		return
	}
	recordAdtyPreparedAudit(c, eventID, replayed)
	views, err := buildSiteAdminViews([]model.AdtySite{*site})
	if err != nil || len(views) == 0 {
		common.ApiSuccess(c, adtyAdminSiteResponse(site))
		return
	}
	common.ApiSuccess(c, views[0])
}

// ReviewAdtyAdminSite 通过或驳回开站申请（分站·审核）：{approve, cost_factor?, note}。
func ReviewAdtyAdminSite(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var body struct {
		Approve    bool    `json:"approve"`
		CostFactor *string `json:"cost_factor"`
		Note       string  `json:"note"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var costFactor *decimal.Decimal
	if body.Approve {
		var err error
		costFactor, err = parseOptionalDecimal(body.CostFactor)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminSiteLifecycleOperation(id, "review")) == nil {
		return
	}
	site, eventID, err := service.ReviewAdtySiteApplicationWithAudit(id, c.GetInt("id"), body.Approve, costFactor, nil, body.Note)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	common.ApiSuccess(c, adtyAdminSiteResponse(site))
}

// AdjustAdtyAdminSite 改单站 d、可见范围与基础资料（分站·调整）。clear 列出要改回「用全局」的项：cost_factor。
func AdjustAdtyAdminSite(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var body struct {
		CostFactor      *string           `json:"cost_factor"`
		Visibility      *string           `json:"visibility"`
		AllowedGroups   *string           `json:"allowed_groups"`
		ContactInfo     *string           `json:"contact_info"`
		Brand           map[string]string `json:"brand"`
		ExpectedBrand   map[string]string `json:"expected_brand"`
		HomePageContent *string           `json:"home_page_content"`
		SeoIndex        *bool             `json:"seo_index"`
		Clear           []string          `json:"clear"`
		Reason          string            `json:"reason"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	costFactor, err := parseOptionalDecimal(body.CostFactor)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	for _, key := range body.Clear {
		if key != "cost_factor" && key != "allowed_groups" {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	clearCostFactor := slices.Contains(body.Clear, "cost_factor")
	if (body.CostFactor != nil || clearCostFactor) && c.GetInt("role") < common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminSiteAdjustOperation(id, "adjust")) == nil {
		return
	}
	site, eventID, err := service.AdjustAdtySiteWithAuditForActor(id, c.GetInt("id"), c.GetInt("role"), isAccessTokenRequest(c), service.AdtySiteAdjust{
		CostFactor: costFactor, ClearCostFactor: clearCostFactor,
		Visibility: body.Visibility, AllowedGroups: body.AllowedGroups,
		ClearAllowedGroups: slices.Contains(body.Clear, "allowed_groups"),
		ContactInfo:        body.ContactInfo,
		Brand:              body.Brand,
		ExpectedBrand:      body.ExpectedBrand,
		HomePageContent:    body.HomePageContent,
		SeoIndex:           body.SeoIndex,
		Reason:             body.Reason,
	})
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	if eventID != "" {
		recordAdtyPreparedEvent(c, eventID)
	} else {
		markIdempotentReplayNoAudit(c)
	}
	common.ApiSuccess(c, adtyAdminSiteResponse(site))
}

// DeleteAdtyAdminSite deletes a zero-data site or archives/hides a closed site (Root only, R-32 #1).
func DeleteAdtyAdminSite(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if !decodeOptionalJSONBody(c, &body) {
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminSiteLifecycleOperation(id, "delete")) == nil {
		return
	}
	mode, eventID, err := service.DeleteAdtySiteWithAudit(id, c.GetInt("id"), body.Reason)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	common.ApiSuccess(c, gin.H{"deleted": true, "mode": mode})
}

// SetAdtyAdminSiteStatus 关站（仅Root）。独立暂停/恢复已退役：
// status=paused 或把 status=active 当作从暂停恢复，都会被拒绝，站点状态不变。
// {status: closed, transfer_to?, claw_back?, immediate?, reason}。
// 关站不必也不允许指定其他分站：省略 transfer_to 或传 0 表示由主站继承，非 0 为错误。
func SetAdtyAdminSiteStatus(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var body struct {
		ExecuteAt         int64  `json:"execute_at"`
		ExpectedExecuteAt int64  `json:"expected_execute_at"`
		Status            string `json:"status"`
		TransferTo        *int   `json:"transfer_to"`
		ClawBack          bool   `json:"claw_back"`
		Immediate         bool   `json:"immediate"`
		Reason            string `json:"reason"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var site *model.AdtySite
	var eventID string
	var replayed bool
	var err error
	switch body.Status {
	case model.AdtySiteStatusActive:
		common.ApiError(c, service.ErrAdtySitePauseRetired)
		return
	case model.AdtySiteStatusClosed:
		if c.GetInt("role") < common.RoleRootUser {
			denyAdtyAdminAction(c)
			return
		}
		transferTo := 0
		if body.TransferTo != nil {
			if *body.TransferTo != 0 {
				common.ApiError(c, service.ErrAdtySiteTransfer)
				return
			}
			transferTo = *body.TransferTo
		}
		plan := service.AdtySiteClosePlan{
			ExecuteAt: body.ExecuteAt, ExpectedExecuteAt: body.ExpectedExecuteAt, TransferTo: transferTo, ClawBack: body.ClawBack, Immediate: body.Immediate, Reason: body.Reason,
		}
		if err := service.CheckAdtyClosePlan(id, plan); err != nil {
			common.ApiError(c, err)
			return
		}
		if middleware.RequireSecurityProof(c, service.AdtyAdminSiteLifecycleOperation(id, "close")) == nil {
			return
		}
		site, eventID, replayed, err = service.ScheduleAdtySiteCloseWithAudit(id, c.GetInt("id"), plan)
	default:
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	recordAdtyPreparedAudit(c, eventID, replayed)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, adtyAdminSiteResponse(site))
}

// ResumeAdtySiteSettlement 清掉对账暂停并立刻再结一次（仅限 Root 会话 + 生命周期 Step-Up）。
func ResumeAdtySiteSettlement(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var body service.AdtySettlementHoldRelease
	if err := common.DecodeJson(c.Request.Body, &body); err != nil || strings.TrimSpace(body.HoldCode) == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminSettlementHoldOperation(id, body)) == nil {
		return
	}
	site, eventID, err := service.ResumeAdtySiteSettlementWithAuditForActor(id, c.GetInt("id"), c.GetInt("role"), isAccessTokenRequest(c), time.Now(), body)
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	common.ApiSuccess(c, struct {
		*model.AdtySite
		SettleHolds map[string]string `json:"settle_holds"`
	}{site, site.AdtySettlementHolds()})
}

// ClearAdtyAdminSiteNotice 一键下线分站公告（分站·调整）：DELETE /api/adty/admin/sites/:id/notice {reason?}。
func ClearAdtyAdminSiteNotice(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if c.Request.ContentLength > 0 {
		if err := common.DecodeJson(c.Request.Body, &body); err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminSiteRemoveOperation("notice_clear", int64(id), body.Reason)) == nil {
		return
	}
	old, eventID, err := service.ClearAdtySiteNoticeWithAuditForActor(id, c.GetInt("id"), c.GetInt("role"), isAccessTokenRequest(c), body.Reason)
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	if eventID != "" {
		recordAdtyPreparedEvent(c, eventID)
	} else {
		markIdempotentReplayNoAudit(c)
	}
	common.ApiSuccess(c, gin.H{"site_id": id, "cleared": old != ""})
}
