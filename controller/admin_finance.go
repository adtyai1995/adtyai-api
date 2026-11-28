package controller

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	OrderTypeTopup           = "topup"
	OrderTypeConsumption     = "consumption"
	OrderTypeVoucher         = "voucher"
	OrderTypeRefund          = "refund"
	OrderTypeWithdrawal      = "withdrawal"
	OrderTypeCommission      = "commission"
	OrderTypeStaffAdjustment = "staff_adjustment"
)

var unifiedOrderTypeOptions = []string{
	OrderTypeTopup,
	OrderTypeConsumption,
	OrderTypeVoucher,
	OrderTypeRefund,
	OrderTypeWithdrawal,
	OrderTypeCommission,
	OrderTypeStaffAdjustment,
	"other",
}

func normalizeUnifiedOrderType(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return "", true
	case OrderTypeTopup, "recharge":
		return OrderTypeTopup, true
	case OrderTypeConsumption, "api_consumption", "usage":
		return OrderTypeConsumption, true
	case OrderTypeVoucher:
		return OrderTypeVoucher, true
	case OrderTypeRefund:
		return OrderTypeRefund, true
	case OrderTypeWithdrawal:
		return OrderTypeWithdrawal, true
	case OrderTypeCommission:
		return OrderTypeCommission, true
	case OrderTypeStaffAdjustment, "adjustment", "staff_balance":
		return OrderTypeStaffAdjustment, true
	case "other":
		return "other", true
	default:
		return "", false
	}
}

// Each source projects committed financial facts. UNION ALL stays inside SQL,
// so filters, exact totals, detail lookups, and pagination share one scope.
type adtyUnifiedSource struct {
	from, where string
	columns     map[string]string
}

func escapeAdtyLikePattern(raw string) string {
	r := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
	return r.Replace(raw)
}

func adtyUnifiedOrdersQuery(c *gin.Context, ownerSiteID *int, selfUserID *int) (*gorm.DB, bool) {
	kind, valid := normalizeUnifiedOrderType(c.Query("order_type"))
	if !valid {
		common.ApiErrorT(c, "Invalid parameters")
		return nil, false
	}
	sourceTypeFilter := strings.TrimSpace(c.Query("source_type"))
	var startTS, endTS int64
	if raw := strings.TrimSpace(c.Query("start_timestamp")); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return nil, false
		}
		startTS = value
	}
	if raw := strings.TrimSpace(c.Query("end_timestamp")); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return nil, false
		}
		endTS = value
	}
	columns := []string{"id", "user_id", "site_id", "order_type", "source_type", "reference", "original_trade_no", "team_id", "trade_no", "payment_method", "payment_provider", "status", "create_time", "complete_time", "amount", "face_usd", "credit_quota", "paid_amount", "paid_currency", "channel_id", "owner_private"}
	billingNetQuota := "(CASE WHEN x.kind = 'request' THEN x.applied_quota - x.stream_wallet_quota WHEN x.kind IN ('task', 'direct') THEN x.applied_quota - x.reserved_quota ELSE x.applied_quota END)"
	castIDText := func(col string) string {
		return "CAST(" + col + " AS TEXT)"
	}
	prefixID := func(prefix, col string) string {
		return "'" + prefix + "' || CAST(" + col + " AS TEXT)"
	}
	castNumeric := func(expr string) string {
		return "CAST(" + expr + " AS NUMERIC)"
	}
	type unifiedSourceSpec struct {
		adtyUnifiedSource
		orderTypes []string
		sourceType string
		userExpr   string
		siteExpr   string
		timeExpr   string
	}
	sources := []unifiedSourceSpec{
		{
			orderTypes: []string{"topup", "voucher"},
			sourceType: "topup",
			userExpr:   "x.user_id",
			siteExpr:   "x.site_id",
			timeExpr:   "x.create_time",
			adtyUnifiedSource: adtyUnifiedSource{from: "payment_orders x", columns: map[string]string{
				"id": "x.id", "user_id": "x.user_id", "site_id": "x.site_id", "team_id": "COALESCE(x.team_id, 0)", "order_type": "CASE WHEN x.provider = '" + model.AdtyVoucherProvider + "' THEN 'voucher' ELSE 'topup' END",
				"source_type": "'topup'", "reference": "x.trade_no", "trade_no": "x.trade_no", "original_trade_no": "x.trade_no",
				"payment_method": "x.method", "payment_provider": "x.provider", "status": "x.status", "create_time": "x.create_time", "complete_time": "x.complete_time",
				"amount": "x.amount", "face_usd": "COALESCE(x.face_usd, x.amount)", "credit_quota": "COALESCE(x.credit_quota, 0)", "paid_amount": "COALESCE(x.paid_amount, 0)", "paid_currency": "COALESCE(x.paid_currency, '')", "channel_id": "COALESCE(x.channel_id, 0)",
				"owner_private": "CASE WHEN COALESCE(x.business, '') = '" + model.AdtyBusinessOwnerMarginTopup + "' OR (x.provider = '" + model.AdtyVoucherProvider + "' AND x.method IN ('" + model.AdtyVoucherPurposeSiteOwner + "', '" + model.AdtyVoucherPurposeSiteMargin + "')) THEN 1 ELSE 0 END",
			}},
		},
		{
			orderTypes: []string{"consumption"},
			sourceType: "billing",
			userExpr:   "x.user_id",
			siteExpr:   "x.site_id",
			timeExpr:   "x.created_at",
			adtyUnifiedSource: adtyUnifiedSource{from: "billing_operations x", where: "x.state = 'settled' AND " + billingNetQuota + " > 0", columns: map[string]string{
				"id": "x.reference_id", "user_id": "x.user_id", "site_id": "x.site_id", "order_type": "'consumption'", "source_type": "'billing'",
				"reference": "x.operation_key", "trade_no": "x.operation_key", "team_id": "x.payer_team_id", "payment_method": "'api'", "payment_provider": "'wallet'", "status": "x.state", "create_time": "x.created_at", "complete_time": "x.updated_at",
				"amount": billingNetQuota, "face_usd": billingNetQuota + " / 500000.0", "credit_quota": billingNetQuota, "paid_amount": billingNetQuota + " / 500000.0", "paid_currency": "'USD'",
				"owner_private": "CASE WHEN COALESCE(x.payer_kind, '') = '" + model.BillingPayerOwner + "' THEN 1 ELSE 0 END",
			}},
		},
		{
			orderTypes: []string{"refund"},
			sourceType: "manual_refund",
			userExpr:   "x.user_id",
			siteExpr:   "x.site_id",
			timeExpr:   "x.created_at",
			adtyUnifiedSource: adtyUnifiedSource{from: "adty_manual_refunds x LEFT JOIN payment_orders e ON e.trade_no = x.trade_no", columns: map[string]string{
				"id": "x.id", "user_id": "x.user_id", "site_id": "x.site_id", "team_id": "COALESCE(e.team_id, 0)", "order_type": "'refund'", "source_type": "'manual_refund'", "reference": "x.refund_id", "trade_no": "x.refund_id", "original_trade_no": "x.trade_no",
				"payment_method": "'manual'", "payment_provider": "'manual_refund'", "status": "x.status", "create_time": "x.created_at", "complete_time": "x.completed_at", "amount": "x.request_quota", "face_usd": "x.request_usd", "credit_quota": "x.request_quota", "paid_amount": "x.payout_amount", "paid_currency": "x.payout_currency",
				"owner_private": "CASE WHEN COALESCE(e.business, '') = '" + model.AdtyBusinessOwnerMarginTopup + "' THEN 1 ELSE 0 END",
			}},
		},
		{
			orderTypes: []string{"refund"},
			sourceType: "legacy_refund",
			userExpr:   "x.user_id",
			siteExpr:   "x.site_id",
			timeExpr:   "x.refunded_at",
			adtyUnifiedSource: adtyUnifiedSource{from: "payment_orders x", where: "x.refunded_at > 0 AND NOT EXISTS (SELECT 1 FROM adty_manual_refunds r WHERE r.trade_no = x.trade_no)", columns: map[string]string{
				"id": "x.id", "user_id": "x.user_id", "site_id": "x.site_id", "team_id": "COALESCE(x.team_id, 0)", "order_type": "'refund'", "source_type": "'legacy_refund'", "reference": "x.trade_no", "trade_no": "x.trade_no", "original_trade_no": "x.trade_no",
				"payment_method": "'manual'", "payment_provider": "'manual_refund'", "status": "'completed'", "create_time": "x.refunded_at", "complete_time": "x.refunded_at", "amount": "x.refund_quota", "face_usd": "x.refund_quota / 500000.0", "credit_quota": "x.refund_quota", "paid_amount": "x.refund_amount", "paid_currency": "COALESCE(NULLIF(x.paid_currency, ''), x.pay_currency)",
				"owner_private": "CASE WHEN COALESCE(x.business, '') = '" + model.AdtyBusinessOwnerMarginTopup + "' THEN 1 ELSE 0 END",
			}},
		},
		{
			orderTypes: []string{"withdrawal"},
			sourceType: "site_withdrawal",
			userExpr:   "x.owner_user_id",
			siteExpr:   "x.site_id",
			timeExpr:   "x.created_at",
			adtyUnifiedSource: adtyUnifiedSource{from: "adty_site_withdrawals x", columns: map[string]string{
				"id": "x.id", "user_id": "x.owner_user_id", "site_id": "x.site_id", "order_type": "'withdrawal'", "source_type": "'site_withdrawal'", "reference": castIDText("x.id"), "trade_no": prefixID("WD-SITE-", "x.id"),
				"payment_method": "x.method", "payment_provider": "'withdrawal'", "status": "x.status", "create_time": "x.created_at", "complete_time": "x.paid_at", "face_usd": "x.amount_usd", "paid_amount": castNumeric("COALESCE(NULLIF(x.payout_amount, ''), '0')"), "paid_currency": "COALESCE(x.payout_currency, '')",
			}},
		},
		{
			orderTypes: []string{"withdrawal"},
			sourceType: "site_invite_withdrawal",
			userExpr:   "x.user_id",
			siteExpr:   "x.site_id",
			timeExpr:   "x.created_at",
			adtyUnifiedSource: adtyUnifiedSource{from: "adty_site_invite_withdrawals x", columns: map[string]string{
				"id": "x.id", "user_id": "x.user_id", "site_id": "x.site_id", "order_type": "'withdrawal'", "source_type": "'site_invite_withdrawal'", "reference": castIDText("x.id"), "trade_no": prefixID("WD-INV-", "x.id"),
				"payment_method": "x.method", "payment_provider": "'withdrawal'", "status": "x.status", "create_time": "x.created_at", "complete_time": "x.paid_at", "face_usd": "x.amount_usd", "paid_amount": "CASE WHEN x.method = 'balance' THEN x.net_usd ELSE " + castNumeric("COALESCE(NULLIF(x.payout_amount, ''), '0')") + " END", "paid_currency": "CASE WHEN x.method = 'balance' THEN 'USD' ELSE COALESCE(x.payout_currency, '') END",
			}},
		},
		{
			orderTypes: []string{"withdrawal"},
			sourceType: "main_withdrawal",
			userExpr:   "x.user_id",
			siteExpr:   "0",
			timeExpr:   "x.submitted_at",
			adtyUnifiedSource: adtyUnifiedSource{from: "referral_withdrawals x", columns: map[string]string{
				"id": "x.id", "user_id": "x.user_id", "site_id": "0", "order_type": "'withdrawal'", "source_type": "'main_withdrawal'", "reference": castIDText("x.id"), "trade_no": prefixID("WD-MAIN-", "x.id"),
				"payment_method": "x.account_type", "payment_provider": "'withdrawal'", "status": "x.status", "create_time": "x.submitted_at", "complete_time": "x.paid_at", "face_usd": "x.amount", "paid_amount": "CASE WHEN x.account_type = 'usdt' THEN x.net_amount WHEN x.account_type IN ('alipay', 'wechat') THEN " + castNumeric("COALESCE(NULLIF(x.cny_amount, ''), '0')") + " WHEN x.account_type = 'balance' THEN x.net_amount ELSE 0 END", "paid_currency": "CASE WHEN x.account_type = 'usdt' THEN 'USDT' WHEN x.account_type IN ('alipay', 'wechat') THEN 'CNY' WHEN x.account_type = 'balance' THEN COALESCE(NULLIF(x.settlement_currency, ''), 'USD') ELSE '' END",
			}},
		},
		{
			orderTypes: []string{"commission"},
			sourceType: "site_commission",
			userExpr:   "x.inviter_id",
			siteExpr:   "x.site_id",
			timeExpr:   "x.created_at",
			adtyUnifiedSource: adtyUnifiedSource{from: "adty_site_invite_commissions x", columns: map[string]string{
				"id": "x.id", "user_id": "x.inviter_id", "site_id": "x.site_id", "order_type": "'commission'", "source_type": "'site_commission'", "reference": castIDText("x.id"), "trade_no": prefixID("COM-SITE-", "x.id"), "original_trade_no": "x.trade_no",
				"payment_method": "'site_invite'", "payment_provider": "'commission'", "status": "x.status", "create_time": "x.created_at", "complete_time": "x.available_at", "face_usd": "x.amount_usd", "paid_amount": "x.covered_usd", "paid_currency": "'USD'",
			}},
		},
		{
			orderTypes: []string{"commission"},
			sourceType: "main_commission",
			userExpr:   "x.affiliate_user_id",
			siteExpr:   "0",
			timeExpr:   "x.created_at",
			adtyUnifiedSource: adtyUnifiedSource{from: "referral_commissions x", columns: map[string]string{
				"id": "x.id", "user_id": "x.affiliate_user_id", "site_id": "0", "order_type": "'commission'", "source_type": "'main_commission'", "reference": castIDText("x.id"), "trade_no": prefixID("COM-MAIN-", "x.id"), "original_trade_no": "x.source_trade_no",
				"payment_method": "x.source_type", "payment_provider": "'commission'", "status": "x.status", "create_time": "x.created_at", "complete_time": "x.available_at", "face_usd": "x.commission_amount", "paid_amount": "x.commission_amount", "paid_currency": "x.settlement_currency",
			}},
		},
		{
			orderTypes: []string{"staff_adjustment"},
			sourceType: "staff_adjustment",
			userExpr:   "x.customer_user_id",
			siteExpr:   "x.site_id",
			timeExpr:   "x.created_at",
			adtyUnifiedSource: adtyUnifiedSource{from: "adty_staff_balance_requests x", columns: map[string]string{
				"id": "x.id", "user_id": "x.customer_user_id", "site_id": "x.site_id", "order_type": "'staff_adjustment'", "source_type": "'staff_adjustment'", "reference": castIDText("x.id"), "trade_no": prefixID("STAFF-ADJ-", "x.id"),
				"payment_method": "x.direction", "payment_provider": "'staff_balance'", "status": "x.status", "create_time": "x.created_at", "complete_time": "x.reviewed_at", "face_usd": "x.amount_usd", "paid_currency": "'USD'",
			}},
		},
		{
			orderTypes: []string{"other"},
			sourceType: "balance_ledger",
			userExpr:   "x.user_id",
			siteExpr:   "NULL",
			timeExpr:   "x.created_at",
			adtyUnifiedSource: adtyUnifiedSource{from: "adty_balance_ledgers x", where: "x.type NOT IN ('topup', 'refund', 'voucher') AND COALESCE(x.ref_type, '') NOT IN ('staff_balance', 'staff_balance_request', 'site_invite_withdrawal', 'referral_withdrawal')", columns: map[string]string{
				"id": "x.id", "user_id": "x.user_id", "site_id": "NULL", "order_type": "'other'", "source_type": "'balance_ledger'", "reference": castIDText("x.id"), "trade_no": prefixID("LEDGER-", "x.id"),
				"payment_method": "x.type", "payment_provider": "'wallet'", "status": "'completed'", "create_time": "x.created_at", "complete_time": "x.created_at", "amount": "x.delta_quota", "face_usd": "x.delta_quota / 500000.0", "credit_quota": "x.delta_quota", "paid_currency": "'USD'",
			}},
		},
	}

	// Prune irrelevant UNION ALL branches and push user/site/time predicates into
	// each selected branch so PG can use per-table indexes instead of scanning all 11 tables.
	var parts []string
	var unionArgs []any
	for _, source := range sources {
		if kind != "" && !slices.Contains(source.orderTypes, kind) {
			continue
		}
		if sourceTypeFilter != "" && source.sourceType != sourceTypeFilter {
			continue
		}
		if ownerSiteID != nil && (source.siteExpr == "0" || source.siteExpr == "NULL") {
			continue
		}
		projection := make([]string, 0, len(columns))
		for _, column := range columns {
			expression, exists := source.columns[column]
			if !exists {
				switch column {
				case "order_type", "source_type", "reference", "original_trade_no", "trade_no", "payment_method", "payment_provider", "status", "paid_currency":
					expression = "''"
				default:
					expression = "0"
				}
			}
			projection = append(projection, expression+" AS "+column)
		}
		var branchConds []string
		if source.where != "" {
			branchConds = append(branchConds, "("+source.where+")")
		}
		if selfUserID != nil && source.userExpr != "" {
			branchConds = append(branchConds, source.userExpr+" = ?")
			unionArgs = append(unionArgs, *selfUserID)
		}
		if ownerSiteID != nil && source.siteExpr != "" && source.siteExpr != "0" && source.siteExpr != "NULL" {
			branchConds = append(branchConds, source.siteExpr+" = ?")
			unionArgs = append(unionArgs, *ownerSiteID)
		}
		if startTS > 0 && source.timeExpr != "" {
			branchConds = append(branchConds, source.timeExpr+" >= ?")
			unionArgs = append(unionArgs, startTS)
		}
		if endTS > 0 && source.timeExpr != "" {
			branchConds = append(branchConds, source.timeExpr+" <= ?")
			unionArgs = append(unionArgs, endTS)
		}
		part := "SELECT " + strings.Join(projection, ", ") + " FROM " + source.from
		if len(branchConds) > 0 {
			part += " WHERE " + strings.Join(branchConds, " AND ")
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		// Preserve valid empty-result query when source_type/order_type combination matches no branch.
		emptyProjection := make([]string, 0, len(columns))
		for _, column := range columns {
			switch column {
			case "order_type", "source_type", "reference", "original_trade_no", "trade_no", "payment_method", "payment_provider", "status", "paid_currency":
				emptyProjection = append(emptyProjection, "'' AS "+column)
			default:
				emptyProjection = append(emptyProjection, "0 AS "+column)
			}
		}
		parts = append(parts, "SELECT "+strings.Join(emptyProjection, ", ")+" WHERE 1 = 0")
	}
	query := model.DB.Table("("+strings.Join(parts, " UNION ALL ")+") AS o", unionArgs...).
		Joins("LEFT JOIN users u ON u.id = o.user_id").
		Joins("LEFT JOIN payment_orders a ON o.source_type = 'topup' AND a.trade_no = o.reference")
	if ownerSiteID != nil {
		callerID := c.GetInt("id")
		ownWithdrawals := model.DB.Model(&model.AdtySiteWithdrawal{}).Select("id").Scopes(model.AdtyWithdrawalOwnerScope(*ownerSiteID, callerID))
		query = query.Where("o.site_id = ?", *ownerSiteID).
			Where("(o.source_type <> 'site_withdrawal' OR o.id IN (?))", ownWithdrawals).
			Where("(o.owner_private = 0 OR o.user_id = ?)", callerID)
	}
	if selfUserID != nil {
		query = query.Where("o.user_id = ?", *selfUserID)
	}
	if kind != "" {
		query = query.Where("o.order_type = ?", kind)
	}
	if sourceTypeFilter != "" {
		query = query.Where("o.source_type = ?", sourceTypeFilter)
	}
	filterCols := map[string]string{"site_id": "o.site_id", "user_id": "o.user_id", "team_id": "o.team_id"}
	if ownerSiteID == nil && selfUserID == nil {
		filterCols["channel_id"] = "o.channel_id"
	}
	for parameter, column := range filterCols {
		if raw := strings.TrimSpace(c.Query(parameter)); raw != "" {
			value, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || value < 0 {
				common.ApiErrorT(c, "Invalid parameters")
				return nil, false
			}
			query = query.Where(column+" = ?", value)
		}
	}
	for parameter, column := range map[string]string{"status": "o.status", "provider": "o.payment_provider", "method": "o.payment_method"} {
		if value := strings.TrimSpace(c.Query(parameter)); value != "" && value != "all" {
			query = query.Where(column+" = ?", value)
		}
	}
	if startTS > 0 {
		query = query.Where("o.create_time >= ?", startTS)
	}
	if endTS > 0 {
		query = query.Where("o.create_time <= ?", endTS)
	}
	if keyword := strings.TrimSpace(c.Query("keyword")); keyword != "" {
		like := "%" + escapeAdtyLikePattern(keyword) + "%"
		where := "o.trade_no LIKE ? ESCAPE '!' OR COALESCE(u.username, '') LIKE ? ESCAPE '!' OR o.original_trade_no LIKE ? ESCAPE '!'"
		args := []any{like, like, like}
		if ownerSiteID == nil && selfUserID == nil {
			where += " OR a.paid_tx_hash LIKE ? ESCAPE '!' OR a.gateway_trade_id LIKE ? ESCAPE '!'"
			args = append(args, like, like)
		}
		query = query.Where("("+where+")", args...)
	}
	return query, true
}

const adtyUnifiedOrderSelect = `o.*, COALESCE(u.username, '') AS username,
	COALESCE(a.business, 'wallet_topup') AS business,
	COALESCE(a.payment_scene, '') AS payment_scene, COALESCE(a.payment_scene_name, '') AS payment_scene_name,
	COALESCE(a.payment_scene_version, 0) AS payment_scene_version, (a.id IS NOT NULL) AS has_ext,
	COALESCE(a.expire_at, 0) AS expire_at,
	COALESCE(a.bonus_usd, 0) AS bonus_usd, COALESCE(a.pay_amount, 0) AS pay_amount, COALESCE(a.pay_currency, '') AS pay_currency,
	COALESCE(a.money, o.face_usd) AS money, COALESCE(a.paid_tx_hash, '') AS paid_tx_hash,
	COALESCE(a.paid_source, '') AS paid_source, COALESCE(a.method_label, '') AS method_label,
	COALESCE(a.channel_name, '') AS channel_name`

func getAdtyUnifiedOrders(c *gin.Context, ownerSiteID *int, selfUserID *int) {
	query, ok := adtyUnifiedOrdersQuery(c, ownerSiteID, selfUserID)
	if !ok {
		return
	}
	page := common.GetPageQuery(c)
	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	orders := []rechargeAuditOrder{}
	if err := query.Select(adtyUnifiedOrderSelect).Order("o.create_time DESC, o.source_type DESC, o.reference DESC").
		Limit(page.GetPageSize()).Offset(page.GetStartIdx()).Scan(&orders).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	var ids []int
	for _, order := range orders {
		if order.SiteId != nil {
			ids = append(ids, *order.SiteId)
		}
	}
	names, err := service.AdtySiteNames(ids)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	isRootViewer := c.GetInt("role") == common.RoleRootUser
	nowUnix := common.GetTimestamp()
	subsiteOrphanRefs := map[string]bool{}
	if ownerSiteID == nil && selfUserID == nil && !isRootViewer {
		hasOrphanTable, tblErr := model.AdtyTableExists(model.DB, &model.PaymentOrphanEvent{})
		if tblErr != nil {
			common.ApiError(c, tblErr)
			return
		}
		if hasOrphanTable {
			var subsiteTradeNos []string
			for i := range orders {
				o := &orders[i]
				if o.SourceType == "topup" && o.HasExt && o.SiteId != nil && *o.SiteId > 0 && o.TradeNo != "" && o.Status != common.TopUpStatusSuccess {
					subsiteTradeNos = append(subsiteTradeNos, o.TradeNo)
				}
			}
			if len(subsiteTradeNos) > 0 {
				var refs []string
				if err := model.DB.Model(&model.PaymentOrphanEvent{}).
					Where("reference_id IN ? AND status <> ?", subsiteTradeNos, model.PaymentOrphanStatusDismissed).
					Distinct("reference_id").Pluck("reference_id", &refs).Error; err != nil {
					common.ApiError(c, err)
					return
				}
				for _, ref := range refs {
					subsiteOrphanRefs[ref] = true
				}
			}
		}
	}
	var channelNames map[int]string
	if ownerSiteID == nil && selfUserID == nil {
		channelNames = adtyEpayChannelNames()
	}
	capabilitiesByProvider := map[string]service.AdtyPaymentCapability{}
	if selfUserID == nil {
		for _, capItem := range service.AdtyPaymentCapabilities() {
			capabilitiesByProvider[capItem.Provider] = capItem
		}
	}
	for i := range orders {
		order := &orders[i]
		if order.SiteId != nil {
			order.SiteName = names[*order.SiteId]
		}
		if order.SourceType == "topup" {
			order.Anomaly = rechargeAuditAnomaly(*order)
			if ownerSiteID == nil && selfUserID == nil {
				if order.ChannelName == "" && order.ChannelId > 0 {
					order.ChannelName = channelNames[order.ChannelId]
				}
			} else {
				order.ChannelId = 0
				order.ChannelName = ""
			}
			if selfUserID == nil && order.HasExt {
				isExpired := order.Status == common.TopUpStatusExpired || (order.ExpireAt > 0 && nowUnix >= order.ExpireAt)
				blockedByRootRule := !isRootViewer && (isExpired || subsiteOrphanRefs[order.TradeNo])
				if capability, ok := capabilitiesByProvider[order.PaymentProvider]; ok {
					switch order.Status {
					case common.TopUpStatusSuccess:
						order.Actions.Refund = capability.Refund && order.Business != model.AdtyBusinessOwnerMarginTopup
					case common.TopUpStatusPending, common.TopUpStatusExpired, common.TopUpStatusFailed, model.TopUpStatusCanceled:
						if ownerSiteID == nil {
							order.Actions.Complete, order.Actions.Query = capability.Complete && !blockedByRootRule, capability.Query
						}
					case model.TopUpStatusReplaced:
						if ownerSiteID == nil {
							order.Actions.Complete = capability.Complete && !blockedByRootRule
						}
					}
				}
			}
		}
		if (ownerSiteID != nil || selfUserID != nil) && order.PaidSource == model.AdtyPaymentSourceManual {
			order.PaidTxHash = ""
		}
	}
	page.SetTotal(int(total))
	page.SetItems(orders)
	common.ApiSuccess(c, page)
}

func GetAdtySelfOrders(c *gin.Context) {
	userID := c.GetInt("id")
	getAdtyUnifiedOrders(c, nil, &userID)
}

// 充值对账（任务 3.5）：直接基于统一权威表 payment_orders，金额一律美元。

type rechargeAuditOrder struct {
	Business            string               `json:"business"`
	Id                  int                  `json:"id"`
	UserId              int                  `json:"user_id"`
	Username            string               `json:"username"`
	SiteId              *int                 `json:"site_id"`
	SiteName            string               `json:"site_name" gorm:"-"`
	OrderType           string               `json:"order_type"`
	SourceType          string               `json:"source_type"`
	Reference           string               `json:"reference"`
	OriginalTradeNo     string               `json:"original_trade_no"`
	TeamId              int64                `json:"team_id"`
	TradeNo             string               `json:"trade_no"`
	PaymentMethod       string               `json:"payment_method"`
	PaymentProvider     string               `json:"payment_provider"`
	PaymentScene        string               `json:"payment_scene"`
	PaymentSceneName    string               `json:"payment_scene_name"`
	PaymentSceneVersion int64                `json:"payment_scene_version"`
	Status              string               `json:"status"`
	CreateTime          int64                `json:"create_time"`
	CompleteTime        int64                `json:"complete_time"`
	ExpireAt            int64                `json:"expire_at,omitempty"`
	Amount              int64                `json:"amount"`
	Money               float64              `json:"money"`
	HasExt              bool                 `json:"has_ext"`
	FaceUSD             decimal.Decimal      `json:"face_usd"`
	BonusUSD            decimal.Decimal      `json:"bonus_usd"`
	CreditQuota         int64                `json:"credit_quota"`
	PayAmount           decimal.Decimal      `json:"pay_amount"`
	PayCurrency         string               `json:"pay_currency"`
	PaidAmount          decimal.Decimal      `json:"paid_amount"`
	PaidCurrency        string               `json:"paid_currency"`
	PaidTxHash          string               `json:"paid_tx_hash"`
	PaidSource          string               `json:"paid_source"`
	ChannelId           int                  `json:"channel_id"`
	MethodLabel         string               `json:"method_label"`
	ChannelName         string               `json:"channel_name"`
	Anomaly             string               `json:"anomaly"`
	Actions             rechargeAuditActions `json:"actions" gorm:"-"`
}

type rechargeAuditActions struct {
	Complete bool `json:"complete"`
	Refund   bool `json:"refund"`
	Query    bool `json:"query"`
}

var rechargeAuditStatuses = []string{
	common.TopUpStatusPending, common.TopUpStatusSuccess, common.TopUpStatusExpired,
	common.TopUpStatusFailed, model.TopUpStatusCanceled, model.TopUpStatusReplaced, model.TopUpStatusRefunded,
}

// rechargeAuditQuery 建对账查询，筛选条件都来自查询参数。
func rechargeAuditQuery(c *gin.Context, ownerSiteID *int) (*gorm.DB, bool) {
	orderType, validType := normalizeUnifiedOrderType(c.Query("order_type"))
	if !validType {
		common.ApiErrorT(c, "Invalid parameters")
		return nil, false
	}
	query := model.DB.Table("payment_orders AS a").
		Joins("LEFT JOIN users u ON u.id = a.user_id")
	if ownerSiteID != nil {
		query = query.Where("a.site_id = ?", *ownerSiteID)
	}
	if raw := strings.TrimSpace(c.Query("site_id")); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil || id < 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return nil, false
		}
		query = query.Where("a.site_id = ?", id)
	}
	if orderType == OrderTypeTopup {
		query = query.Where("COALESCE(a.provider, '') <> ?", model.AdtyVoucherProvider)
	} else if orderType != "" {
		if orderType == OrderTypeVoucher {
			query = query.Where("a.provider = ?", model.AdtyVoucherProvider)
		} else {
			query = query.Where("1 = 0")
		}
	}
	if keyword := strings.TrimSpace(c.Query("keyword")); keyword != "" {
		like := "%" + keyword + "%"
		// 只筛「这个视图真的会返回」的列：站长视图里 manual 来源的 paid_tx_hash 会被清空
		// （见 getRechargeAudit），gateway_trade_id 从不返回。这两列若能筛，空/非空就是一个
		// 逐字符的盲注 oracle，绕过同一文件里已经写下的遮蔽。
		conds := "a.trade_no LIKE ? OR u.username LIKE ?"
		args := []any{like, like}
		if ownerSiteID == nil {
			conds += " OR a.paid_tx_hash LIKE ? OR a.gateway_trade_id LIKE ?"
			args = append(args, like, like)
		}
		query = query.Where("("+conds+")", args...)
	}
	if status := strings.TrimSpace(c.Query("status")); status != "" && status != "all" {
		query = query.Where("a.status = ?", status)
	}
	if provider := strings.TrimSpace(c.Query("provider")); provider != "" {
		query = query.Where("a.provider = ?", provider)
	}
	if method := strings.TrimSpace(c.Query("method")); method != "" {
		query = query.Where("a.method = ?", method)
	}
	if raw := strings.TrimSpace(c.Query("channel_id")); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return nil, false
		}
		query = query.Where("a.channel_id = ?", id)
	}
	if raw := strings.TrimSpace(c.Query("user_id")); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return nil, false
		}
		query = query.Where("a.user_id = ?", id)
	}
	if start, err := strconv.ParseInt(c.Query("start_timestamp"), 10, 64); err == nil && start > 0 {
		query = query.Where("a.create_time >= ?", start)
	}
	if end, err := strconv.ParseInt(c.Query("end_timestamp"), 10, 64); err == nil && end > 0 {
		query = query.Where("a.create_time <= ?", end)
	}
	return query, true
}

const rechargeAuditSelect = `a.id, a.user_id, COALESCE(u.username, '') AS username, a.site_id, a.trade_no, a.method AS payment_method, a.provider AS payment_provider,
	COALESCE(a.business, 'wallet_topup') AS business,
	COALESCE(a.payment_scene, '') AS payment_scene, COALESCE(a.payment_scene_name, '') AS payment_scene_name, COALESCE(a.payment_scene_version, 0) AS payment_scene_version,
	a.status, a.create_time, a.complete_time, a.amount, a.money,
	(a.id IS NOT NULL) AS has_ext, COALESCE(a.expire_at, 0) AS expire_at,
	COALESCE(a.face_usd, 0) AS face_usd, COALESCE(a.bonus_usd, 0) AS bonus_usd, COALESCE(a.credit_quota, 0) AS credit_quota,
	COALESCE(a.pay_amount, 0) AS pay_amount, COALESCE(a.pay_currency, '') AS pay_currency,
	COALESCE(a.paid_amount, 0) AS paid_amount, COALESCE(a.paid_currency, '') AS paid_currency,
	COALESCE(a.paid_tx_hash, '') AS paid_tx_hash, COALESCE(a.paid_source, '') AS paid_source,
	COALESCE(a.channel_id, 0) AS channel_id, COALESCE(a.channel_name, '') AS channel_name, COALESCE(a.method_label, '') AS method_label`

// GetRechargeAudit 分页列出统一财务订单（含充值、API消费、兑换码、退款、提现、佣金及员工调额）。
func GetRechargeAudit(c *gin.Context) {
	getRechargeAudit(c, nil)
}

// GetAdtyOwnerOrders uses the order's frozen site, even after a customer moves.
func GetAdtyOwnerOrders(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if ok {
		getRechargeAudit(c, &site.Id)
	}
}

func getRechargeAudit(c *gin.Context, ownerSiteID *int) {
	getAdtyUnifiedOrders(c, ownerSiteID, nil)
}

// adtyEpayChannelNames 由 P5 换成通道表的名字；没有通道时是空表。
var adtyEpayChannelNames = func() map[int]string { return map[int]string{} }

// rechargeAuditAnomaly 标出两类异常：成功订单缺扩展记录，实付和应付对不上。
func rechargeAuditAnomaly(order rechargeAuditOrder) string {
	ours := model.IsAdtyPaymentProvider(order.PaymentProvider)
	if !ours {
		return ""
	}
	if !order.HasExt {
		return "missing_ext"
	}
	if order.Status != common.TopUpStatusSuccess && order.Status != model.TopUpStatusRefunded {
		return ""
	}
	if order.PaidSource == model.AdtyPaymentSourceManual {
		return ""
	}
	if order.PaymentProvider == model.PaymentProviderAdtyEpay && !order.PaidAmount.Round(2).Equal(order.PayAmount.Round(2)) {
		return "paid_mismatch"
	}
	if order.PaymentProvider == model.PaymentProviderAdtyBEpusdt && order.PaidAmount.LessThan(order.PayAmount) {
		return "paid_mismatch"
	}
	return ""
}

type rechargeAuditSummaryRow struct {
	Status   string          `json:"status"`
	Provider string          `json:"provider"`
	Count    int64           `json:"count"`
	FaceUSD  decimal.Decimal `json:"face_usd"`
	BonusUSD decimal.Decimal `json:"bonus_usd"`
}

// GetRechargeAuditSummary 按状态和支付商汇总，金额都是美元。
func GetRechargeAuditSummary(c *gin.Context) {
	getRechargeAuditSummary(c, nil)
}

func GetAdtyOwnerOrderSummary(c *gin.Context) {
	if _, ok := adtyOwnerSiteOr403(c); !ok {
		return
	}
	common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Site owners cannot view recharge summaries"))
}

func getRechargeAuditSummary(c *gin.Context, ownerSiteID *int) {
	query, ok := rechargeAuditQuery(c, ownerSiteID)
	if !ok {
		return
	}
	var rows []rechargeAuditSummaryRow
	if err := query.Select(`a.status AS status, a.provider AS provider, COUNT(*) AS count,
		COALESCE(SUM(COALESCE(a.face_usd, a.amount)), 0) AS face_usd, COALESCE(SUM(COALESCE(a.bonus_usd, 0)), 0) AS bonus_usd`).
		Group("a.status, a.provider").Scan(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	credited := decimal.Zero
	bonus := decimal.Zero
	var orders int64
	for _, row := range rows {
		orders += row.Count
		if row.Status == common.TopUpStatusSuccess {
			credited = credited.Add(row.FaceUSD)
			bonus = bonus.Add(row.BonusUSD)
		}
	}
	capabilities := service.AdtyPaymentCapabilities()
	providers := make([]string, 0, len(capabilities))
	for _, capability := range capabilities {
		providers = append(providers, capability.Provider)
	}
	// Keep choices independent of active filters and within the caller's scope.
	sitesQuery := model.DB.Table("payment_orders AS a")
	if ownerSiteID != nil {
		sitesQuery = sitesQuery.Where("a.site_id = ?", *ownerSiteID)
	}
	var siteIDs []int
	if err := sitesQuery.Distinct("a.site_id").Order("a.site_id").Pluck("a.site_id", &siteIDs).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	siteNames, err := service.AdtySiteNames(siteIDs)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	type siteOption struct {
		SiteId   int    `json:"site_id"`
		SiteName string `json:"site_name"`
	}
	siteOptions := make([]siteOption, 0, len(siteIDs))
	for _, id := range siteIDs {
		siteOptions = append(siteOptions, siteOption{SiteId: id, SiteName: siteNames[id]})
	}
	common.ApiSuccess(c, gin.H{
		"rows":                  rows,
		"orders":                orders,
		"credited_usd":          credited,
		"bonus_usd":             bonus,
		"currency":              "USD",
		"order_type_options":    unifiedOrderTypeOptions,
		"status_options":        rechargeAuditStatuses,
		"provider_option":       providers,
		"provider_capabilities": capabilities,
		"site_options":          siteOptions,
	})
}

// adtyOwnerOrderForRefundOrError verifies that the caller is the authenticated
// owner of an active site and that trade_no is an original order frozen under
// that exact site (A.8 / G.9 / ISS-R1-0081).
func adtyOwnerOrderForRefundOrError(c *gin.Context) (*model.AdtySite, string, *model.PaymentOrder, bool) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return nil, "", nil, false
	}
	tradeNo := strings.TrimSpace(c.Param("trade_no"))
	if tradeNo == "" || len(tradeNo) > 255 {
		common.ApiErrorT(c, "Invalid parameters")
		return nil, "", nil, false
	}
	ext, err := model.GetPaymentOrderByTradeNo(tradeNo)
	if err != nil {
		writeAdtyFinanceError(c, err)
		return nil, "", nil, false
	}
	if ext == nil || ext.SiteId != site.Id {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Order not found"))
		return nil, "", nil, false
	}
	if ext.IsOwnerBusiness() {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("This operation requires main-site finance permission"))
		return nil, "", nil, false
	}
	return site, tradeNo, ext, true
}

// PreviewAdtyOwnerOrderRefund lets an authorized site owner preview a partial
// or full manual refund for an order belonging to their site (ISS-R1-0081).
func PreviewAdtyOwnerOrderRefund(c *gin.Context) {
	_, tradeNo, _, ok := adtyOwnerOrderForRefundOrError(c)
	if !ok {
		return
	}
	result, err := model.PreviewAdtyTopUpRefund(tradeNo)
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	if raw := strings.TrimSpace(c.Query("refund_usd")); raw != "" {
		amount, parseErr := common.ParseBoundedDecimalString(raw, 12, 8)
		if parseErr != nil || !amount.IsPositive() {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		result.Facts, err = model.LoadAdtyRefundPageFacts(tradeNo, amount)
		if err != nil {
			writeAdtyFinanceError(c, err)
			return
		}
		if result.Facts != nil && result.Facts.Commission != nil {
			result.Commission = result.Facts.Commission
			result.CommissionIssuedUSD = result.Facts.Commission.IssuedUSD
			result.CommissionWithdrawnUSD = result.Facts.Commission.WithdrawnUSD
			result.CommissionClawbackUSD = result.Facts.Commission.ExpectedClawbackUSD
		}
	}
	result.Ledger = nil
	adtyOwnerRefundFacts(result.Facts, c.GetInt("id"))
	common.ApiSuccess(c, presentAdtyTopUpRefundResult(result))
}

type adtyRefundPageFactsView struct {
	*model.AdtyRefundPageFacts
	Username string `json:"username,omitempty"`
}

type adtyTopUpRefundResultView struct {
	*model.AdtyTopUpRefundResult
	Facts *adtyRefundPageFactsView `json:"facts,omitempty"`
}

type adtyManualRefundResultView struct {
	*model.AdtyManualRefundResult
	Facts *adtyRefundPageFactsView `json:"facts,omitempty"`
}

func presentAdtyRefundPageFacts(facts *model.AdtyRefundPageFacts) *adtyRefundPageFactsView {
	if facts == nil {
		return nil
	}
	username := ""
	if facts.UserId > 0 {
		username = model.LookupUsernamesByIDs(model.DB, []int{facts.UserId})[facts.UserId]
	}
	return &adtyRefundPageFactsView{
		AdtyRefundPageFacts: facts,
		Username:            username,
	}
}

func presentAdtyTopUpRefundResult(result *model.AdtyTopUpRefundResult) any {
	if result == nil || result.Facts == nil {
		return result
	}
	return adtyTopUpRefundResultView{
		AdtyTopUpRefundResult: result,
		Facts:                 presentAdtyRefundPageFacts(result.Facts),
	}
}

func presentAdtyManualRefundResult(result *model.AdtyManualRefundResult) any {
	if result == nil || result.Facts == nil {
		return result
	}
	return adtyManualRefundResultView{
		AdtyManualRefundResult: result,
		Facts:                  presentAdtyRefundPageFacts(result.Facts),
	}
}

// Preserve original-order amounts and state, exposing private handling evidence
// only to the owner who recorded it. Global customer balances are never returned.
func adtyOwnerRefundRow(row *model.AdtyManualRefund, ownerID int) {
	if row == nil {
		return
	}
	if row.ApplyOperatorId != ownerID {
		row.Reason = ""
	}
	if row.ApproveOperatorId != ownerID {
		row.ApproveNote = ""
	}
	if row.TerminateOperatorId != ownerID {
		row.TerminateNote = ""
	}
	if row.PayoutOperatorId != ownerID {
		row.PayoutVoucher = ""
	}
	row.ApplyOperatorId, row.ApproveOperatorId, row.ReclaimOperatorId = 0, 0, 0
	row.BonusOperatorId, row.CommissionOperatorId, row.PayoutOperatorId = 0, 0, 0
	row.CompleteOperatorId, row.TerminateOperatorId, row.ReconcileOrphanId = 0, 0, 0
	row.ApplyIdemKey, row.ApproveIdemKey, row.ReclaimIdemKey = "", "", ""
	row.BonusIdemKey, row.CommissionIdemKey, row.PayoutIdemKey = "", "", ""
	row.CompleteIdemKey, row.TerminateIdemKey, row.CommissionSnapshot = "", "", ""
}

func adtyOwnerRefundFacts(facts *model.AdtyRefundPageFacts, ownerID int) {
	if facts == nil {
		return
	}
	facts.RefundProof = ""
	for i := range facts.ManualRefunds {
		adtyOwnerRefundRow(&facts.ManualRefunds[i], ownerID)
	}
}

func adtyOwnerRefundResult(result *model.AdtyManualRefundResult, ownerID int) {
	if result == nil {
		return
	}
	result.Ledger = nil
	adtyOwnerRefundRow(result.Refund, ownerID)
	adtyOwnerRefundFacts(result.Facts, ownerID)
}

// ListAdtyOwnerOrderManualRefunds lists manual refund records for an order
// belonging to the caller's site.
func ListAdtyOwnerOrderManualRefunds(c *gin.Context) {
	if _, tradeNo, _, ok := adtyOwnerOrderForRefundOrError(c); !ok {
		return
	} else {
		result, err := model.ListAdtyTopUpManualRefunds(tradeNo)
		if err != nil {
			writeAdtyFinanceError(c, err)
			return
		}
		adtyOwnerRefundResult(result, c.GetInt("id"))
		common.ApiSuccess(c, presentAdtyManualRefundResult(result))
	}
}

// GetAdtyOwnerOrderManualRefund returns one manual refund record for an order
// belonging to the caller's site.
func GetAdtyOwnerOrderManualRefund(c *gin.Context) {
	if _, tradeNo, _, ok := adtyOwnerOrderForRefundOrError(c); !ok {
		return
	} else {
		result, err := model.GetAdtyTopUpManualRefund(tradeNo, c.Param("refund_id"))
		if err != nil {
			writeAdtyFinanceError(c, err)
			return
		}
		adtyOwnerRefundResult(result, c.GetInt("id"))
		common.ApiSuccess(c, presentAdtyManualRefundResult(result))
	}
}

// RefundAdtyOwnerOrder lets an authorized site owner submit a manual partial
// or full refund for an original order belonging to their site under required
// server scope and single-use security proof (A.8:1184 / G.9 / ISS-R1-0081).
func RefundAdtyOwnerOrder(c *gin.Context) {
	site, tradeNo, _, ok := adtyOwnerOrderForRefundOrError(c)
	if !ok {
		return
	}
	var body struct {
		Reason         string `json:"reason"`
		IdempotencyKey string `json:"idempotency_key"`
		RefundQuota    *int64 `json:"refund_quota"`
		RefundUSD      string `json:"refund_usd"`
		Proof          string `json:"proof"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	refundUSD := strings.TrimSpace(body.RefundUSD)
	var refundQuota *int64
	if refundUSD != "" {
		if _, parseErr := common.ParseBoundedDecimalString(refundUSD, 12, 8); parseErr != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	} else if body.RefundQuota != nil {
		refundQuota = body.RefundQuota
	} else {
		common.ApiErrorT(c, "Enter the refund amount in USD")
		return
	}
	primaryOp := service.AdtyOwnerOrderRefundOperation(tradeNo, body.Reason, refundUSD, refundQuota)
	if middleware.RequireSecurityProof(c, primaryOp) == nil {
		return
	}
	var amount decimal.Decimal
	var parseErr error
	if refundUSD != "" {
		amount, parseErr = common.ParseBoundedDecimalString(refundUSD, 12, 8)
		if parseErr != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	} else {
		amount, parseErr = model.RefundQuotaToUSD(*refundQuota)
		if parseErr != nil {
			writeAdtyFinanceError(c, parseErr)
			return
		}
	}
	applied, applyErr := model.ApplyAdtyTopUpManualRefund(tradeNo, body.Reason, c.GetInt("id"), body.IdempotencyKey, amount, site.Id)
	if applyErr != nil {
		writeAdtyFinanceError(c, applyErr)
		return
	}
	recordManageAuditFor(c, applied.Refund.UserId, "adty.site.order.refund.apply", map[string]any{
		"site_id":       site.Id,
		"trade_no":      tradeNo,
		"refund_id":     applied.Refund.RefundId,
		"reason":        strings.TrimSpace(body.Reason),
		"request_usd":   applied.Refund.RequestUSD.String(),
		"request_quota": applied.Refund.RequestQuota,
	})
	adtyOwnerRefundResult(applied, c.GetInt("id"))
	common.ApiSuccess(c, presentAdtyManualRefundResult(applied))
}

func writeOwnerManualRefundStep(c *gin.Context, step string, run func(tradeNo, refundID string, operatorID int, idemKey string, ownerSiteID ...int) (*model.AdtyManualRefundResult, error)) {
	site, tradeNo, _, ok := adtyOwnerOrderForRefundOrError(c)
	if !ok {
		return
	}
	var body struct {
		IdempotencyKey string `json:"idempotency_key"`
		Note           string `json:"note"`
		Status         string `json:"status"`
		Currency       string `json:"currency"`
		Amount         string `json:"amount"`
		PaidAt         int64  `json:"paid_at"`
		Voucher        string `json:"voucher"`
		Proof          string `json:"proof"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil && !errors.Is(err, io.EOF) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	refundID := strings.TrimSpace(c.Param("refund_id"))
	payout := model.AdtyManualRefundPayout{
		Status:   body.Status,
		Currency: body.Currency,
		PaidAt:   body.PaidAt,
		Voucher:  strings.TrimSpace(body.Voucher),
	}
	if payout.Voucher == "" {
		payout.Voucher = strings.TrimSpace(body.Proof)
	}
	if strings.TrimSpace(body.Amount) != "" {
		amount, err := common.ParseBoundedDecimalString(body.Amount, 12, 8)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		payout.Amount = amount
	}
	amount := ""
	if strings.TrimSpace(body.Amount) != "" {
		amount = payout.Amount.String()
	}
	primaryOp := service.AdtyOwnerOrderRefundStepOperation(tradeNo, refundID, step, body.Note, service.AdtyManualRefundStepPayout{
		Status: payout.Status, Currency: payout.Currency, Amount: amount,
		Voucher: payout.Voucher, PaidAt: payout.PaidAt,
	})
	if middleware.RequireSecurityProof(c, primaryOp) == nil {
		return
	}
	var result *model.AdtyManualRefundResult
	var err error
	switch step {
	case model.AdtyManualRefundStepPayout:
		result, err = model.RecordAdtyTopUpManualRefundPayout(tradeNo, refundID, c.GetInt("id"), body.IdempotencyKey, payout, site.Id)
	case model.AdtyManualRefundStepApprove:
		result, err = model.ApproveAdtyTopUpManualRefund(tradeNo, refundID, c.GetInt("id"), body.IdempotencyKey, body.Note, site.Id)
	case model.AdtyManualRefundStepTerminate:
		result, err = model.TerminateAdtyTopUpManualRefund(tradeNo, refundID, c.GetInt("id"), body.IdempotencyKey, body.Note, site.Id)
	default:
		result, err = run(tradeNo, refundID, c.GetInt("id"), body.IdempotencyKey, site.Id)
	}
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	audit := map[string]any{"site_id": site.Id, "trade_no": tradeNo, "refund_id": refundID, "step": step}
	refundUserID := 0
	if result != nil && result.Refund != nil {
		refundUserID = result.Refund.UserId
		audit["status"] = result.Refund.Status
		audit["shortfall_quota"] = result.Refund.ShortfallQuota
		audit["payout_status"] = result.Refund.PayoutStatus
	}
	recordManageAuditFor(c, refundUserID, "adty.site.order.refund."+step, audit)
	adtyOwnerRefundResult(result, c.GetInt("id"))
	common.ApiSuccess(c, presentAdtyManualRefundResult(result))
}

func ApproveAdtyOwnerOrderManualRefund(c *gin.Context) {
	writeOwnerManualRefundStep(c, model.AdtyManualRefundStepApprove, nil)
}

func ReclaimAdtyOwnerOrderManualRefund(c *gin.Context) {
	writeOwnerManualRefundStep(c, model.AdtyManualRefundStepReclaim, model.ReclaimAdtyTopUpManualRefund)
}

func PlanAdtyOwnerOrderManualRefundBonus(c *gin.Context) {
	writeOwnerManualRefundStep(c, model.AdtyManualRefundStepBonus, model.PlanAdtyTopUpManualRefundBonus)
}

func PlanAdtyOwnerOrderManualRefundCommission(c *gin.Context) {
	writeOwnerManualRefundStep(c, model.AdtyManualRefundStepCommission, model.PlanAdtyTopUpManualRefundCommission)
}

func RecordAdtyOwnerOrderManualRefundPayout(c *gin.Context) {
	writeOwnerManualRefundStep(c, model.AdtyManualRefundStepPayout, nil)
}

func CompleteAdtyOwnerOrderManualRefund(c *gin.Context) {
	writeOwnerManualRefundStep(c, model.AdtyManualRefundStepComplete, model.CompleteAdtyTopUpManualRefund)
}

func TerminateAdtyOwnerOrderManualRefund(c *gin.Context) {
	writeOwnerManualRefundStep(c, model.AdtyManualRefundStepTerminate, nil)
}
