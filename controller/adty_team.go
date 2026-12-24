package controller

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type adtyTeamKeyResponse struct {
	service.AdtyTeamKeyView
	Username string `json:"username,omitempty"`
}

type adtyTeamAdminDetailResponse struct {
	service.AdtyTeamAdminRow
	Members []service.AdtyTeamMemberView   `json:"members"`
	Keys    []adtyTeamKeyResponse          `json:"keys"`
	Pricing *service.AdtyTeamPricingResult `json:"pricing"`
}

type adtyTeamMineResponse struct {
	TeamId       int64                        `json:"team_id"`
	Name         string                       `json:"name"`
	SiteId       int                          `json:"site_id"`
	SourceSiteId int                          `json:"source_site_id"`
	Role         string                       `json:"role"`
	Discount     *decimal.Decimal             `json:"discount,omitempty"`
	SharedQuota  int64                        `json:"shared_quota"`
	Status       string                       `json:"status"`
	ClosedAt     int64                        `json:"closed_at,omitempty"`
	Members      []service.AdtyTeamMemberView `json:"members"`
	Keys         []adtyTeamKeyResponse        `json:"keys"`
}

type adtyTeamLedgerResponse struct {
	model.AdtyTeamLedger
	ActorUsername string `json:"actor_username,omitempty"`
}

type adtyTeamTopupResponse struct {
	model.PaymentOrder
	Confirming   bool                `json:"confirming,omitempty"`
	Status       string              `json:"status,omitempty"`
	Amount       int64               `json:"amount,omitempty"`
	Money        float64             `json:"money,omitempty"`
	CreateTime   int64               `json:"create_time,omitempty"`
	CompleteTime int64               `json:"complete_time,omitempty"`
	Username     string              `json:"username,omitempty"`
	Ext          *model.PaymentOrder `json:"ext,omitempty"`
}

type adtyTeamInviteResponse struct {
	service.AdtyTeamInviteView
	CreatedByUsername string `json:"created_by_username,omitempty"`
	UsedByUsername    string `json:"used_by_username,omitempty"`
	RevokedByUsername string `json:"revoked_by_username,omitempty"`
}

type adtyTeamRegistrationResponse struct {
	service.AdtyTeamRegistrationView
	CreatedByUsername string `json:"created_by_username,omitempty"`
	UsedByUsername    string `json:"used_by_username,omitempty"`
	RevokedByUsername string `json:"revoked_by_username,omitempty"`
}

func enrichAdtyTeamKeys(keys []service.AdtyTeamKeyView) []adtyTeamKeyResponse {
	out := make([]adtyTeamKeyResponse, len(keys))
	ids := make([]int, 0, len(keys))
	for _, k := range keys {
		if k.UserId > 0 {
			ids = append(ids, k.UserId)
		}
	}
	names := loadAdtyUserDisplayMap(ids...)
	for i, k := range keys {
		out[i] = adtyTeamKeyResponse{
			AdtyTeamKeyView: k,
			Username:        names[k.UserId],
		}
	}
	return out
}

func enrichAdtyTeamAdminDetail(detail *service.AdtyTeamAdminDetail) *adtyTeamAdminDetailResponse {
	if detail == nil {
		return nil
	}
	return &adtyTeamAdminDetailResponse{
		AdtyTeamAdminRow: detail.AdtyTeamAdminRow,
		Members:          detail.Members,
		Keys:             enrichAdtyTeamKeys(detail.Keys),
		Pricing:          detail.Pricing,
	}
}

func enrichAdtyTeamMine(mine *service.AdtyTeamMine) *adtyTeamMineResponse {
	if mine == nil {
		return nil
	}
	var discount *decimal.Decimal
	if mine.SiteId == 0 {
		d := mine.Discount
		discount = &d
	}
	return &adtyTeamMineResponse{
		TeamId:       mine.TeamId,
		Name:         mine.Name,
		SiteId:       mine.SiteId,
		SourceSiteId: mine.SourceSiteId,
		Role:         mine.Role,
		Discount:     discount,
		SharedQuota:  mine.SharedQuota,
		Status:       mine.Status,
		ClosedAt:     mine.ClosedAt,
		Members:      mine.Members,
		Keys:         enrichAdtyTeamKeys(mine.Keys),
	}
}

func isPlatformOperatedTeamLedgerType(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "external_reversal", "manual_refund", "refund_release", "refund_reclaim", "admin_adjust":
		return true
	default:
		return false
	}
}

func redactAdtyTeamLedgerPlatformActors(rows []model.AdtyTeamLedger, callerID int) []model.AdtyTeamLedger {
	if len(rows) == 0 {
		return rows
	}
	redacted := make([]model.AdtyTeamLedger, len(rows))
	copy(redacted, rows)
	candidateIDs := make([]int, 0, len(redacted))
	seen := make(map[int]struct{}, len(redacted))
	for i := range redacted {
		if isPlatformOperatedTeamLedgerType(redacted[i].Type) {
			redacted[i].ActorUserId = 0
			continue
		}
		actorID := redacted[i].ActorUserId
		if actorID <= 0 || actorID == callerID {
			continue
		}
		if _, ok := seen[actorID]; !ok {
			seen[actorID] = struct{}{}
			candidateIDs = append(candidateIDs, actorID)
		}
	}
	if len(candidateIDs) > 0 && model.DB != nil {
		var adminRows []struct {
			Id   int
			Role int
		}
		if err := model.DB.Unscoped().Model(&model.User{}).
			Select("id", "role").
			Where("id IN ? AND role >= ?", candidateIDs, common.RoleAdminUser).
			Find(&adminRows).Error; err == nil && len(adminRows) > 0 {
			adminSet := make(map[int]struct{}, len(adminRows))
			for _, u := range adminRows {
				adminSet[u.Id] = struct{}{}
			}
			for i := range redacted {
				if _, isAdmin := adminSet[redacted[i].ActorUserId]; isAdmin {
					redacted[i].ActorUserId = 0
				}
			}
		}
	}
	return redacted
}

func enrichAdtyTeamLedgers(rows []model.AdtyTeamLedger) []adtyTeamLedgerResponse {
	out := make([]adtyTeamLedgerResponse, len(rows))
	ids := make([]int, 0, len(rows))
	for _, row := range rows {
		if row.ActorUserId > 0 {
			ids = append(ids, row.ActorUserId)
		}
	}
	names := loadAdtyUserDisplayMap(ids...)
	for i, row := range rows {
		out[i] = adtyTeamLedgerResponse{
			AdtyTeamLedger: row,
			ActorUsername:  names[row.ActorUserId],
		}
	}
	return out
}

func enrichAdtyTeamTopupViews(views []model.PaymentOrderView) []adtyTeamTopupResponse {
	out := make([]adtyTeamTopupResponse, len(views))
	ids := make([]int, 0, len(views))
	for _, view := range views {
		uid := view.UserId
		if uid <= 0 && view.Ext != nil {
			uid = view.Ext.UserId
		}
		if uid > 0 {
			ids = append(ids, uid)
		}
	}
	names := loadAdtyUserDisplayMap(ids...)
	for i, view := range views {
		var ext model.PaymentOrder
		var extPtr *model.PaymentOrder
		if view.Ext != nil {
			ext = *view.Ext
			extCopy := *view.Ext
			extPtr = &extCopy
		}
		uid := view.UserId
		if uid <= 0 {
			uid = ext.UserId
		}
		out[i] = adtyTeamTopupResponse{
			PaymentOrder: ext,
			Confirming:   view.Confirming,
			Status:       view.Status,
			Amount:       view.Amount,
			Money:        view.Money,
			CreateTime:   view.CreateTime,
			CompleteTime: view.CompleteTime,
			Username:     names[uid],
			Ext:          extPtr,
		}
	}
	return out
}

func enrichAdtyTeamInvites(rows []service.AdtyTeamInviteView) []adtyTeamInviteResponse {
	out := make([]adtyTeamInviteResponse, len(rows))
	ids := make([]int, 0, len(rows)*3)
	for _, row := range rows {
		if row.CreatedBy > 0 {
			ids = append(ids, row.CreatedBy)
		}
		if row.UsedBy > 0 {
			ids = append(ids, row.UsedBy)
		}
		if row.RevokedBy > 0 {
			ids = append(ids, row.RevokedBy)
		}
	}
	names := loadAdtyUserDisplayMap(ids...)
	for i, row := range rows {
		out[i] = adtyTeamInviteResponse{
			AdtyTeamInviteView: row,
			CreatedByUsername:  names[row.CreatedBy],
			UsedByUsername:     names[row.UsedBy],
			RevokedByUsername:  names[row.RevokedBy],
		}
	}
	return out
}

func enrichAdtyTeamRegistrations(rows []service.AdtyTeamRegistrationView) []adtyTeamRegistrationResponse {
	out := make([]adtyTeamRegistrationResponse, len(rows))
	ids := make([]int, 0, len(rows)*3)
	for _, row := range rows {
		if row.CreatedBy > 0 {
			ids = append(ids, row.CreatedBy)
		}
		if row.UsedBy > 0 {
			ids = append(ids, row.UsedBy)
		}
		if row.RevokedBy > 0 {
			ids = append(ids, row.RevokedBy)
		}
	}
	names := loadAdtyUserDisplayMap(ids...)
	for i, row := range rows {
		out[i] = adtyTeamRegistrationResponse{
			AdtyTeamRegistrationView: row,
			CreatedByUsername:        names[row.CreatedBy],
			UsedByUsername:           names[row.UsedBy],
			RevokedByUsername:        names[row.RevokedBy],
		}
	}
	return out
}

// GetAdtyMainTeams is Root's team list across every site. site_id narrows it
// to one site (0 is the main site); status is active, closed or empty for all.
func GetAdtyMainTeams(c *gin.Context) {
	page := common.GetPageQuery(c)
	filter := service.AdtyTeamListFilter{Status: c.Query("status"), Query: c.Query("q")}
	if raw := strings.TrimSpace(c.Query("site_id")); raw != "" {
		siteID, err := strconv.Atoi(raw)
		if err != nil || siteID < 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		filter.SiteID = &siteID
	}
	rows, total, err := service.ListAdtyTeamsForAdmin(filter, page.GetStartIdx(), page.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"total": total, "items": rows})
}

// GetAdtyAdminTeam is Root's read-only team detail.
func GetAdtyAdminTeam(c *gin.Context) {
	id, ok := adtyInt64Param(c, "id")
	if !ok {
		return
	}
	detail, err := service.GetAdtyTeamAdminDetail(id, nil)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, enrichAdtyTeamAdminDetail(detail))
}

// GetAdtyAdminTeamLedger is Root's page of one team's shared-balance ledger.
func GetAdtyAdminTeamLedger(c *gin.Context) {
	id, ok := adtyInt64Param(c, "id")
	if !ok {
		return
	}
	page := common.GetPageQuery(c)
	rows, total, err := service.ListAdtyTeamLedgerForAdmin(id, nil, page.GetStartIdx(), page.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"total": total, "items": enrichAdtyTeamLedgers(rows)})
}

// GetAdtyOwnerSiteTeam is the owner's read-only detail of a team on its site.
func GetAdtyOwnerSiteTeam(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	id, ok := adtyInt64Param(c, "id")
	if !ok {
		return
	}
	detail, err := service.GetAdtyTeamAdminDetail(id, &site.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, enrichAdtyTeamAdminDetail(detail))
}

// GetAdtyOwnerSiteTeamLedger is the owner's page of a site team's shared-balance ledger.
func GetAdtyOwnerSiteTeamLedger(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	id, ok := adtyInt64Param(c, "id")
	if !ok {
		return
	}
	page := common.GetPageQuery(c)
	rows, total, err := service.ListAdtyTeamLedgerForAdmin(id, &site.Id, page.GetStartIdx(), page.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"total": total, "items": enrichAdtyTeamLedgers(redactAdtyTeamLedgerPlatformActors(rows, c.GetInt("id")))})
}

// PutAdtyMainTeamAgreementPrice lets Root customize or re-customize the pricing
// multiplier for any active team (main-site: 0 < d <= 1; subsite: 1 <= d <= 10).
func PutAdtyMainTeamAgreementPrice(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		Discount string `json:"discount"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := service.ValidateAdtyTeamDiscount(id, 0, body.Discount); err != nil {
		common.ApiError(c, err)
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminPricingPolicyOperation("team_agreement_price", id)) == nil {
		return
	}
	eventID, err := service.SaveAdtyMainTeamAgreementPriceWithAudit(id, body.Discount, c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	trimmedDiscount := strings.TrimSpace(body.Discount)
	if parsedDiscount, parseErr := decimal.NewFromString(trimmedDiscount); parseErr == nil {
		trimmedDiscount = parsedDiscount.String()
	}
	common.ApiSuccess(c, gin.H{"updated": true, "discount": trimmedDiscount})
}

func writeAdtyTeamTopupError(c *gin.Context, err error) {
	var message *common.Message
	var bepusdtErr service.BEpusdtGatewayError
	switch {
	case errors.As(err, &message):
		common.ApiError(c, err)
	case errors.Is(err, model.ErrTopUpNotFound):
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Order not found"))
	case errors.Is(err, model.ErrPaymentMethodMismatch):
		common.ApiErrorT(c, "This payment method is not available")
	case errors.Is(err, service.ErrAdtyPaymentDetected) || errors.Is(err, service.ErrAdtyPaymentConfirming):
		common.ApiErrorT(c, "A transfer has been detected. Please wait")
	case errors.As(err, &bepusdtErr) || errors.Is(err, service.ErrAdtyPaymentGatewayUnavailable):
		common.SysLog(common.LogText("adty team topup gateway error: %s", err.Error()))
		common.ApiErrorT(c, "The payment gateway is unavailable. Please try again later")
	default:
		common.SysLog(common.LogText("adty team topup error: %s", err.Error()))
		common.ApiErrorT(c, "The payment gateway is unavailable. Please try again later")
	}
}

func parseAdtyTeamListPage(c *gin.Context, defaultPageSize int) (int, int) {
	page, pageSize, _ := parseAdtyPagination(c, defaultPageSize, 100)
	return page, pageSize
}

func PostAdtyTeamTopup(c *gin.Context) {
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		PaymentScene string `json:"payment_scene"`
		AmountUSD    string `json:"amount_usd"`
		Method       string `json:"method"`
		ChannelId    int    `json:"channel_id"` // 易支付：负责人选的通道，0 表示自动挑
		Device       string `json:"device"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	amount, err := common.ParseBoundedDecimalString(body.AmountUSD, 9, 0)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	device := "pc"
	if strings.TrimSpace(body.Device) == "mobile" {
		device = "mobile"
	}
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	order, err := service.StartAdtyTeamTopupPaymentWithOptions(service.AdtyTeamTopupStartOptions{
		LeaderID:      c.GetInt("id"),
		TeamID:        id,
		RequestSiteID: service.AdtyRequestSiteID(c),
		AmountUSD:     amount,
		Method:        body.Method,
		ChannelID:     body.ChannelId,
		Key:           key,
		ClientIP:      c.ClientIP(),
		PaymentScene:  body.PaymentScene,
		Device:        device,
	})
	if err != nil {
		writeAdtyTeamTopupError(c, err)
		return
	}
	common.ApiSuccess(c, order)
}

func ResumeAdtyTeamTopup(c *gin.Context) {
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	device := strings.TrimSpace(c.Query("device"))
	if device == "" && c.Request.Body != nil {
		raw, readErr := io.ReadAll(io.LimitReader(c.Request.Body, 4096))
		if readErr == nil && len(bytes.TrimSpace(raw)) > 0 {
			var body struct {
				Device string `json:"device"`
			}
			if common.Unmarshal(bytes.TrimSpace(raw), &body) == nil {
				device = strings.TrimSpace(body.Device)
			}
		}
	}
	if device != "mobile" {
		device = "pc"
	}
	order, err := service.ResumeAdtyTeamTopupPayment(c.GetInt("id"), id, c.Param("trade_no"), c.ClientIP(), device)
	if err != nil {
		writeAdtyTeamTopupError(c, err)
		return
	}
	common.ApiSuccess(c, order)
}

func GetAdtyTeamTopups(c *gin.Context) {
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	page, pageSize := parseAdtyTeamListPage(c, 20)
	views, total, err := service.ListAdtyTeamTopupsPage(c.GetInt("id"), id, c.Query("status"), page, pageSize)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	for i := range views {
		sanitizePendingAdtyTopUpView(c, &views[i], false)
	}
	common.ApiSuccess(c, gin.H{
		"items":     enrichAdtyTeamTopupViews(views),
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// GetAdtyTeamLedgers returns paginated shared-balance ledger records for the team leader.
func GetAdtyTeamLedgers(c *gin.Context) {
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	page, pageSize := parseAdtyTeamListPage(c, 20)
	callerID := c.GetInt("id")
	rows, total, err := service.ListAdtyTeamLedgersForLeader(callerID, id, page, pageSize)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"items":     enrichAdtyTeamLedgers(redactAdtyTeamLedgerPlatformActors(rows, callerID)),
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func PostAdtyMainTeam(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	var body struct {
		Name     string `json:"name"`
		LeaderId int    `json:"leader_id"`
		SiteId   int    `json:"site_id"`
		Discount string `json:"discount"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := service.ValidateAdtyTeamCreate(body.SiteId, body.LeaderId, body.Name, body.Discount, c.GetHeader("Idempotency-Key")); err != nil {
		common.ApiError(c, err)
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminPricingPolicyOperation("team_create", 0)) == nil {
		return
	}
	created, eventID, replayed, err := service.CreateAdtySiteTeamByRootWithAudit(c.GetInt("id"), body.SiteId, body.LeaderId, body.Name, body.Discount, c.GetHeader("Idempotency-Key"))
	if err != nil {
		writeAdtyConflictOrError(c, err)
		return
	}
	recordAdtyPreparedAudit(c, eventID, replayed)
	common.ApiSuccess(c, created)
}

func PostAdtyOwnerSiteTeam(c *gin.Context) {
	site, ok := adtyActiveOwnerSite(c)
	if !ok {
		return
	}
	var body struct {
		Name     string `json:"name"`
		LeaderId int    `json:"leader_id"`
		Discount string `json:"discount"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := service.ValidateAdtyTeamCreate(site.Id, body.LeaderId, body.Name, body.Discount, c.GetHeader("Idempotency-Key")); err != nil {
		common.ApiError(c, err)
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionTeamManage, site.Id) {
		return
	}
	created, eventID, replayed, err := service.CreateAdtyOwnerSiteTeamWithAudit(c.GetInt("id"), site.Id, body.LeaderId, body.Name, body.Discount, c.GetHeader("Idempotency-Key"))
	if err != nil {
		writeAdtyConflictOrError(c, err)
		return
	}
	recordAdtyPreparedAudit(c, eventID, replayed)
	common.ApiSuccess(c, created)
}

func GetAdtyTeamMine(c *gin.Context) {
	mine, err := service.GetAdtyTeamMine(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"team": enrichAdtyTeamMine(mine)})
}

func parseAdtyTeamInviteTTL(c *gin.Context) (time.Duration, bool) {
	ttl := service.AdtyTeamInviteDefaultTTL
	if c.Request.Body == nil {
		return ttl, true
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 4096))
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return 0, false
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ttl, true
	}
	var body struct {
		TTLSeconds *int64 `json:"ttl_seconds"`
	}
	if err := common.Unmarshal(raw, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return 0, false
	}
	if body.TTLSeconds == nil {
		return ttl, true
	}
	if *body.TTLSeconds <= 0 || *body.TTLSeconds > int64(service.AdtyTeamInviteMaxTTL/time.Second) {
		common.ApiErrorT(c, "Invalid parameters")
		return 0, false
	}
	return time.Duration(*body.TTLSeconds) * time.Second, true
}

func PostAdtyTeamInvite(c *gin.Context) {
	id, ok := adtyPathId(c)
	if !ok {
		return
	}
	ttl, ok := parseAdtyTeamInviteTTL(c)
	if !ok {
		return
	}
	issued, err := service.CreateAdtyTeamInvite(c.GetInt("id"), int64(id), ttl)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, issued)
}

func GetAdtyTeamInvites(c *gin.Context) {
	id, ok := adtyPathId(c)
	if !ok {
		return
	}
	rows, err := service.ListAdtyTeamInvites(c.GetInt("id"), int64(id))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": enrichAdtyTeamInvites(rows)})
}

func PostAdtyTeamRevokeInvite(c *gin.Context) {
	id, ok := adtyPathId(c)
	if !ok {
		return
	}
	inviteId, ok := parseAdtyPositiveInt64Param(c, "inviteId")
	if !ok {
		return
	}
	view, err := service.RevokeAdtyTeamInvite(c.GetInt("id"), int64(id), inviteId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func extractAdtyTeamClientMeta(c *gin.Context) service.AdtyTeamClientMeta {
	if c == nil {
		return service.AdtyTeamClientMeta{}
	}
	ua := ""
	if c.Request != nil {
		ua = c.Request.UserAgent()
	}
	deviceRaw := ""
	if did, err := c.Cookie(service.AdtyDeviceCookie); err == nil && strings.TrimSpace(did) != "" {
		deviceRaw = strings.TrimSpace(did)
	} else if fp := strings.TrimSpace(c.GetHeader("X-Device-Fingerprint")); fp != "" {
		deviceRaw = fp
	}
	return service.AdtyTeamClientMeta{
		IP:         c.ClientIP(),
		UserAgent:  ua,
		DeviceHash: deviceRaw,
	}
}

func PostAdtyTeamEmployeeRegistration(c *gin.Context) {
	var body struct {
		Code              string `json:"code"`
		Username          string `json:"username"`
		Password          string `json:"password"`
		DisplayName       string `json:"display_name"`
		AgreementAccepted bool   `json:"agreement_accepted"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if service.AdtyLegalConsentRequiredForRequest(c) && !body.AgreementAccepted {
		common.ApiErrorT(c, "Accept the current terms first")
		return
	}
	reqSite := service.AdtySiteForRequest(c)
	siteID := 0
	if reqSite != nil {
		if reqSite.Status != model.AdtySiteStatusActive {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Site is not open for registration"))
			return
		}
		siteID = reqSite.Id
	}
	meta := extractAdtyTeamClientMeta(c)
	meta.AgreementAccepted = body.AgreementAccepted
	meta.RequestSite = reqSite
	member, err := service.RegisterAdtyTeamEmployee(body.Code, body.Username, body.Password, body.DisplayName, siteID, meta)
	if err != nil {
		if errors.Is(err, model.ErrSiteRegistrationUnavailable) {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Site is not open for registration"))
			return
		}
		common.ApiError(c, err)
		return
	}
	if body.AgreementAccepted && member != nil && member.UserId > 0 {
		model.RecordLog(member.UserId, model.LogTypeSystem, common.NewMessage("Accepted the current user agreement and privacy policy"))
	}
	common.ApiSuccess(c, member)
}

func PostAdtyTeamEmployee(c *gin.Context) {
	id, ok := adtyInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	member, err := service.CreateAdtyTeamEmployee(c.GetInt("id"), id, body.Username, body.Password, body.DisplayName, extractAdtyTeamClientMeta(c))
	if err != nil {
		if errors.Is(err, model.ErrSiteRegistrationUnavailable) {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Site is not open for registration"))
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, member)
}

func PostAdtyTeamEnableMember(c *gin.Context) {
	id, ok := adtyInt64Param(c, "id")
	if !ok {
		return
	}
	memberID, ok := parseAdtyPositiveIDParam(c, "userId")
	if !ok {
		return
	}
	if err := service.EnableAdtyTeamMember(c.GetInt("id"), id, memberID); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"enabled": true})
}

func PostAdtyTeamDeleteMember(c *gin.Context) {
	id, ok := adtyInt64Param(c, "id")
	if !ok {
		return
	}
	memberID, ok := parseAdtyPositiveIDParam(c, "userId")
	if !ok {
		return
	}
	if err := service.DeleteAdtyTeamMember(c.GetInt("id"), id, memberID); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"deleted": true})
}

func PostAdtyTeamEmployeePassword(c *gin.Context) {
	id, ok := adtyInt64Param(c, "id")
	if !ok {
		return
	}
	memberID, ok := parseAdtyPositiveIDParam(c, "userId")
	if !ok {
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := service.ResetAdtyTeamEmployeePassword(c.GetInt("id"), id, memberID, body.Password); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"updated": true})
}

func PostAdtyMainTeamRegistration(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	ttl, ok := parseAdtyTeamInviteTTL(c)
	if !ok {
		return
	}
	if len(strings.TrimSpace(c.GetHeader("Idempotency-Key"))) > 64 {
		common.ApiError(c, service.ErrAdtyTeamIdempotencyKey)
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminPricingPolicyOperation("team_registration_create", 0)) == nil {
		return
	}
	issued, eventID, err := service.CreateAdtyMainTeamRegistrationWithAudit(c.GetInt("id"), ttl, c.GetHeader("Idempotency-Key"))
	if err != nil {
		writeAdtyConflictOrError(c, err)
		return
	}
	recordAdtyPreparedAudit(c, eventID, issued != nil && issued.Replayed)
	common.ApiSuccess(c, issued)
}

func GetAdtyMainTeamRegistrations(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	rows, err := service.ListAdtyMainTeamRegistrations(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": enrichAdtyTeamRegistrations(rows)})
}

func PostAdtyMainTeamRegistrationRevoke(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	id, ok := adtyPathId(c)
	if !ok {
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminPricingPolicyOperation("team_registration_revoke", int64(id))) == nil {
		return
	}
	view, eventID, err := service.RevokeAdtyMainTeamRegistrationWithAudit(c.GetInt("id"), int64(id))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	common.ApiSuccess(c, view)
}

func PostAdtyOwnerSiteTeamRegistration(c *gin.Context) {
	site, ok := adtyActiveOwnerSite(c)
	if !ok {
		return
	}
	ttl, ok := parseAdtyTeamInviteTTL(c)
	if !ok {
		return
	}
	if len(strings.TrimSpace(c.GetHeader("Idempotency-Key"))) > 64 {
		common.ApiError(c, service.ErrAdtyTeamIdempotencyKey)
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionTeamManage, site.Id) {
		return
	}
	issued, eventID, err := service.CreateAdtyOwnerSiteTeamRegistrationWithAudit(c.GetInt("id"), site.Id, ttl, c.GetHeader("Idempotency-Key"))
	if err != nil {
		writeAdtyConflictOrError(c, err)
		return
	}
	recordAdtyPreparedAudit(c, eventID, issued != nil && issued.Replayed)
	common.ApiSuccess(c, issued)
}

func GetAdtyOwnerSiteTeamRegistrations(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	rows, err := service.ListAdtyOwnerSiteTeamRegistrations(c.GetInt("id"), site.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": enrichAdtyTeamRegistrations(rows)})
}

func PostAdtyOwnerSiteTeamRegistrationRevoke(c *gin.Context) {
	site, ok := adtyActiveOwnerSite(c)
	if !ok {
		return
	}
	id, ok := adtyPathId(c)
	if !ok {
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionTeamManage, site.Id) {
		return
	}
	view, err := service.RevokeAdtyOwnerSiteTeamRegistration(c.GetInt("id"), site.Id, int64(id))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func PostAdtyTeamRegistrationComplete(c *gin.Context) {
	var body struct {
		Code              string `json:"code"`
		Username          string `json:"username"`
		Password          string `json:"password"`
		Name              string `json:"name"`
		AgreementAccepted bool   `json:"agreement_accepted"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if service.AdtyLegalConsentRequiredForRequest(c) && !body.AgreementAccepted {
		common.ApiErrorT(c, "Accept the current terms first")
		return
	}
	// R1-021: Never trust a client-supplied site_id; derive from trusted request Host.
	reqSite := service.AdtySiteForRequest(c)
	trustedSiteID := 0
	if reqSite != nil {
		if reqSite.Status != model.AdtySiteStatusActive {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Site is not open for registration"))
			return
		}
		trustedSiteID = reqSite.Id
	}
	meta := extractAdtyTeamClientMeta(c)
	meta.AgreementAccepted = body.AgreementAccepted
	meta.RequestSite = reqSite
	created, err := service.CompleteAdtyTeamRegistration(body.Code, body.Username, body.Password, body.Name, &trustedSiteID, meta)
	if err != nil {
		if errors.Is(err, model.ErrSiteRegistrationUnavailable) || err.Error() == "Site is not open for registration" {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Site is not open for registration"))
			return
		}
		common.ApiError(c, err)
		return
	}
	if body.AgreementAccepted && created != nil && created.Team.LeaderUserId > 0 {
		model.RecordLog(created.Team.LeaderUserId, model.LogTypeSystem, common.NewMessage("Accepted the current user agreement and privacy policy"))
	}
	common.ApiSuccess(c, created)
}
