package controller

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const testTinyPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func setupGuardsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)

	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	tables := []any{
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteStaff{},
		&model.AdtyWithdrawal{},
		&model.AdtyBalanceLedger{},
		&model.AdtyGroup{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.Channel{},
		&model.Ability{},
		&model.Model{},
		&model.Vendor{},
	}
	tables = append(tables, model.ReferralTables()...)
	require.NoError(t, db.AutoMigrate(tables...))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	oldOptionMap := common.OptionMap

	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	model.DB = db
	model.LOG_DB = db
	model.InvalidatePricingCache()
	service.InvalidateAdtySiteCache()

	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptionMap
		common.OptionMapRWMutex.Unlock()
		model.InvalidatePricingCache()
		service.InvalidateAdtySiteCache()
		_ = sqlDB.Close()
	})

	return db
}

func TestUserReferralBlocksAdminAndRoot(t *testing.T) {
	db := setupGuardsTestDB(t)

	rootUser := model.User{Username: "guard_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	adminUser := model.User{Username: "guard_admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	normalUser := model.User{Username: "guard_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&rootUser).Error)
	require.NoError(t, db.Create(&adminUser).Error)
	require.NoError(t, db.Create(&normalUser).Error)

	router := gin.New()
	userGroup := router.Group("/api/user/referral", func(c *gin.Context) {
		uid, _ := strconv.Atoi(c.GetHeader("X-Test-User-ID"))
		role, _ := strconv.Atoi(c.GetHeader("X-Test-Role"))
		c.Set("id", uid)
		c.Set("role", role)
		c.Next()
	}, RejectAdminUserReferral)
	userGroup.GET("/profile", GetReferralProfile)
	userGroup.GET("/commissions", GetReferralCommissions)
	userGroup.POST("/upload", UploadReferralAsset)

	for _, tc := range []struct {
		name string
		user model.User
	}{
		{name: "admin", user: adminUser},
		{name: "root", user: rootUser},
	} {
		t.Run(tc.name+"_blocked_on_router_and_handler", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/user/referral/profile", nil)
			req.Header.Set("X-Test-User-ID", strconv.Itoa(tc.user.Id))
			req.Header.Set("X-Test-Role", strconv.Itoa(tc.user.Role))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusForbidden, rec.Code)

			var resp struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
			assert.False(t, resp.Success)
			assert.Equal(t, "Administrators cannot use user referral endpoints", resp.Message)

			// Direct handler call without router middleware must also reject.
			directRec := httptest.NewRecorder()
			directCtx, _ := gin.CreateTestContext(directRec)
			directCtx.Request = httptest.NewRequest(http.MethodGet, "/api/user/referral/profile", nil)
			directCtx.Set("id", tc.user.Id)
			directCtx.Set("role", tc.user.Role)
			GetReferralProfile(directCtx)
			assert.Equal(t, http.StatusForbidden, directRec.Code)

			var affCount int64
			require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("user_id = ?", tc.user.Id).Count(&affCount).Error)
			assert.Zero(t, affCount, "admin/root must never auto-create a referral affiliate row")
		})
	}

	t.Run("common_user_succeeds", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/user/referral/profile", nil)
		req.Header.Set("X-Test-User-ID", strconv.Itoa(normalUser.Id))
		req.Header.Set("X-Test-Role", strconv.Itoa(normalUser.Role))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)

		var resp struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		assert.True(t, resp.Success)

		var affCount int64
		require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("user_id = ?", normalUser.Id).Count(&affCount).Error)
		assert.Equal(t, int64(1), affCount)
	})
}

func TestPostAdtySiteWithdrawalQRRetiresAlipayQRButKeepsPaymentProof(t *testing.T) {
	t.Chdir(t.TempDir())
	db := setupGuardsTestDB(t)

	owner := model.User{Username: "qr_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{
		OwnerUserId: owner.Id,
		Subdomain:   "qrowner",
		RootDomain:  "example.com",
		Status:      model.AdtySiteStatusActive,
	}
	require.NoError(t, db.Create(&site).Error)

	pngBytes, err := base64.StdEncoding.DecodeString(testTinyPNGBase64)
	require.NoError(t, err)

	makeUploadReq := func(purpose string) *http.Request {
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		if purpose != "" {
			require.NoError(t, writer.WriteField("purpose", purpose))
		}
		part, createErr := writer.CreateFormFile("file", "test.png")
		require.NoError(t, createErr)
		_, writeErr := part.Write(pngBytes)
		require.NoError(t, writeErr)
		require.NoError(t, writer.Close())
		req := httptest.NewRequest(http.MethodPost, "/api/adty/site/withdrawals/qr", &buf)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		return req
	}

	for _, tc := range []struct {
		name    string
		purpose string
	}{
		{name: "default_purpose", purpose: ""},
		{name: "explicit_withdrawal_qr", purpose: model.ReferralAssetPurposeWithdrawalQR},
	} {
		t.Run(tc.name+"_returns_410", func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = makeUploadReq(tc.purpose)
			c.Set("id", owner.Id)
			c.Set("role", owner.Role)

			PostAdtySiteWithdrawalQR(c)

			assert.Equal(t, http.StatusGone, rec.Code)
			var assetCount int64
			require.NoError(t, db.Model(&model.ReferralAsset{}).Count(&assetCount).Error)
			assert.Zero(t, assetCount, "retired Alipay QR upload must not persist any asset")
		})
	}

	t.Run("payment_proof_remains_allowed_for_active_owner", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = makeUploadReq(model.ReferralAssetPurposePaymentProof)
		c.Set("id", owner.Id)
		c.Set("role", owner.Role)

		PostAdtySiteWithdrawalQR(c)

		assert.Equal(t, http.StatusOK, rec.Code)
		var resp struct {
			Success bool `json:"success"`
			Data    struct {
				URL string `json:"url"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		assert.True(t, resp.Success)
		assert.True(t, strings.HasPrefix(resp.Data.URL, "/api/referral-assets/"))

		var assetCount int64
		require.NoError(t, db.Model(&model.ReferralAsset{}).Where("purpose = ?", model.ReferralAssetPurposePaymentProof).Count(&assetCount).Error)
		assert.Equal(t, int64(1), assetCount)
	})
}

func TestRetiredSiteTermsAndSelfUseTokenReturn410(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name    string
		method  string
		target  string
		handler gin.HandlerFunc
	}{
		{name: "site_terms_accept", method: http.MethodPost, target: "/api/adty/site/terms/accept", handler: AcceptAdtySiteTerms},
		{name: "retired_expiring_gift", method: http.MethodPost, target: "/api/adty/admin/users/1/expiring-gifts", handler: PostAdtyRetiredExpiringGift},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(tc.method, tc.target, nil)
			c.Set("id", 1)
			c.Set("role", common.RoleRootUser)

			tc.handler(c)

			assert.Equal(t, http.StatusGone, rec.Code)
			var resp struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
			assert.False(t, resp.Success)
			assert.NotEmpty(t, resp.Message)
		})
	}
}

func TestUptimeOnlyQuotesSelectableGroups(t *testing.T) {
	db := setupGuardsTestDB(t)
	old := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(old)) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"free":0,"default":1}`))
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "unpriced", Names: model.AdtyLangText{"en": "Unpriced"}, Descs: model.AdtyLangText{}}).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/uptime/status", nil)
	items := prepareUptimeResultsForRequest(c, []UptimeGroupResult{{GroupID: "unpriced"}, {GroupID: "free"}}, 0)
	require.Len(t, items, 2)
	assert.Nil(t, items[0].GroupRatio)
	require.NotNil(t, items[1].GroupRatio)
	assert.Zero(t, *items[1].GroupRatio)
}

func TestPricingAndUptimeIgnoreLegacyGroupGroupRatioAndAutoGroup(t *testing.T) {
	db := setupGuardsTestDB(t)

	oldGroupRatio := ratio_setting.GroupRatio2JSONString()
	oldUsableGroups := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() {
		_ = ratio_setting.UpdateGroupRatioByJSONString(oldGroupRatio)
		_ = setting.UpdateUserUsableGroupsByJSONString(oldUsableGroups)
	})

	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1.0,"vip":2.0}`))
	require.NoError(t, db.Create(&model.Option{Key: "GroupGroupRatio", Value: `{"vip":{"default":0.25,"vip":0.5}}`}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "group_ratio_setting.group_group_ratio", Value: `{"vip":{"default":0.1}}`}).Error)
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"auto":"Auto group","default":"Default","vip":"VIP"}`))

	vipUser := model.User{Username: "legacy_vip", Group: "vip", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&vipUser).Error)

	// 1. GetPricing must not apply GroupGroupRatio or inject "auto" or return auto_groups.
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
	c.Set("id", vipUser.Id)
	GetPricing(c)
	require.Equal(t, http.StatusOK, rec.Code)

	var pricingResp struct {
		Success     bool               `json:"success"`
		GroupRatio  map[string]float64 `json:"group_ratio"`
		UsableGroup map[string]string  `json:"usable_group"`
		AutoGroups  []string           `json:"auto_groups"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &pricingResp))
	assert.True(t, pricingResp.Success)
	assert.InDelta(t, 1.0, pricingResp.GroupRatio["default"], 1e-6)
	assert.InDelta(t, 2.0, pricingResp.GroupRatio["vip"], 1e-6)
	assert.NotContains(t, pricingResp.UsableGroup, "auto")
	assert.Empty(t, pricingResp.AutoGroups)

	// 2. Requesting ?group=auto must be rejected with 403.
	autoRec := httptest.NewRecorder()
	autoCtx, _ := gin.CreateTestContext(autoRec)
	autoCtx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing?group=auto", nil)
	autoCtx.Set("id", vipUser.Id)
	GetPricing(autoCtx)
	assert.Equal(t, http.StatusForbidden, autoRec.Code)

	// 3. resolveUptimeGroupRatios must ignore stale GroupGroupRatio.
	uptimeCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	uptimeCtx.Request = httptest.NewRequest(http.MethodGet, "/api/uptime/status", nil)
	uptimeCtx.Set("id", vipUser.Id)
	ratios := resolveUptimeGroupRatios(uptimeCtx, 0, []UptimeGroupResult{
		{GroupID: "default"},
		{GroupID: "vip"},
	})
	assert.InDelta(t, 1.0, ratios["default"], 1e-6)
	assert.InDelta(t, 2.0, ratios["vip"], 1e-6)
}

// A non-Root administrator with user-read permission may not see site orders (rules/03 §4). The user
// ledger carries the order number, amount and balance of every top-up, so it must hide whatever came
// from a site order, a site adjustment or a site gift batch, and refuse a user who still belongs to a site.
func TestUserLedgerHidesSiteFundsFromNonRootAdmin(t *testing.T) {
	t.Run("offline", func(t *testing.T) { checkUserLedgerSiteScope(t, setupGuardsTestDB(t)) })
	t.Run("postgres18", func(t *testing.T) {
		dsn := strings.TrimSpace(os.Getenv("ADTY_TEST_PG_DSN"))
		if dsn == "" {
			t.Skip("ADTY_TEST_PG_DSN not set")
		}
		db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlDB.Close() })
		var version int
		require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
		require.GreaterOrEqual(t, version, 180000)
		require.Less(t, version, 190000)
		t.Logf("PostgreSQL server_version_num=%d", version)
		schema := fmt.Sprintf("adty_ledger_scope_%d", time.Now().UnixNano())
		require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
		t.Cleanup(func() { require.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		pgDB, err := gorm.Open(postgres.Open(dsn+sep+"search_path="+schema), &gorm.Config{})
		require.NoError(t, err)
		sqlPG, err := pgDB.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlPG.Close() })
		oldDB, oldLog := model.DB, model.LOG_DB
		oldMain, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
		oldRedis, oldMemory := common.RedisEnabled, common.MemoryCacheEnabled
		model.DB, model.LOG_DB = pgDB, pgDB
		common.RedisEnabled, common.MemoryCacheEnabled = false, false
		common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
		t.Cleanup(func() {
			model.DB, model.LOG_DB = oldDB, oldLog
			common.RedisEnabled, common.MemoryCacheEnabled = oldRedis, oldMemory
			common.SetDatabaseTypes(oldMain, oldLogType)
		})
		require.NoError(t, pgDB.AutoMigrate(&model.User{}, &model.AdtyBalanceLedger{}))
		checkUserLedgerSiteScope(t, pgDB)
	})
}

func checkUserLedgerSiteScope(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.PaymentOrder{}, &model.AdtyFinancialAdjustment{}, &model.AdtyFundBatch{}))

	root := model.User{Username: "ledger_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	admin := model.User{Username: "ledger_admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	migrated := model.User{Username: "ledger_migrated", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	siteCustomer := model.User{Username: "ledger_site_customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 7}
	for _, u := range []*model.User{&root, &admin, &migrated, &siteCustomer} {
		require.NoError(t, db.Create(u).Error)
	}
	require.NoError(t, db.Create(&model.PaymentOrder{TradeNo: "MAIN-1", SiteId: 0, UserId: migrated.Id}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{TradeNo: "SITE-1", SiteId: 7, UserId: migrated.Id}).Error)
	mainAdjust := model.AdtyFinancialAdjustment{UserId: migrated.Id, SiteId: 0, Mode: "quota", Direction: "credit", IdempotencyKey: "adj-main"}
	siteAdjust := model.AdtyFinancialAdjustment{UserId: migrated.Id, SiteId: 7, Mode: "quota", Direction: "credit", IdempotencyKey: "adj-site"}
	require.NoError(t, db.Create(&mainAdjust).Error)
	require.NoError(t, db.Create(&siteAdjust).Error)
	siteID, unknownSite := 7, (*int)(nil)
	siteBatch := model.AdtyFundBatch{UserId: migrated.Id, SiteId: &siteID, Kind: "gift", Source: "site-gift", OwnerType: model.AdtyBalanceOwnerUser}
	unknownBatch := model.AdtyFundBatch{UserId: migrated.Id, SiteId: unknownSite, Kind: "gift", Source: "legacy-gift", OwnerType: model.AdtyBalanceOwnerUser}
	inheritedBatch := model.AdtyFundBatch{UserId: migrated.Id, Kind: "gift", Source: "SITE-1", OwnerType: model.AdtyBalanceOwnerUser}
	require.NoError(t, db.Create(&siteBatch).Error)
	require.NoError(t, db.Create(&unknownBatch).Error)
	require.NoError(t, db.Create(&inheritedBatch).Error)

	entries := []model.AdtyBalanceLedger{
		{UserId: migrated.Id, Type: model.AdtyLedgerTypeTopUp, RefType: "topup", RefId: "MAIN-1", Reason: "main top-up"},
		{UserId: migrated.Id, Type: model.AdtyLedgerTypeTopUp, RefType: "topup", RefId: "SITE-1", Reason: "site top-up"},
		{UserId: migrated.Id, Type: model.AdtyLedgerTypeRefund, RefType: "topup", RefId: "SITE-1", Reason: "site refund"},
		{UserId: migrated.Id, Type: model.AdtyLedgerTypeManualAdjust, RefType: "financial_adjustment", RefId: strconv.FormatInt(mainAdjust.Id, 10), Reason: "main adjustment"},
		{UserId: migrated.Id, Type: model.AdtyLedgerTypeManualAdjust, RefType: "financial_adjustment", RefId: strconv.FormatInt(siteAdjust.Id, 10), Reason: "site adjustment"},
		{UserId: migrated.Id, Type: model.AdtyLedgerTypeGiftExpire, RefType: "fund_batch", RefId: "batch:" + strconv.FormatInt(siteBatch.Id, 10) + "|source:site-gift", Reason: "site gift expired"},
		{UserId: migrated.Id, Type: model.AdtyLedgerTypeGiftExpire, RefType: "fund_batch", RefId: "batch:" + strconv.FormatInt(unknownBatch.Id, 10) + "|source:legacy-gift", Reason: "unproven gift expired"},
		{UserId: migrated.Id, Type: model.AdtyLedgerTypeGiftExpire, RefType: "fund_batch", RefId: "batch:" + strconv.FormatInt(inheritedBatch.Id, 10) + "|source:SITE-1", Reason: "inherited site gift expired"},
		{UserId: migrated.Id, Type: model.AdtyLedgerTypeManualAdjust, Reason: "no reference at all"},
	}
	for i := range entries {
		require.NoError(t, db.Create(&entries[i]).Error)
	}
	require.NoError(t, db.Create(&model.AdtyBalanceLedger{UserId: siteCustomer.Id, Type: model.AdtyLedgerTypeTopUp, RefType: "topup", RefId: "SITE-1", Reason: "live site customer"}).Error)

	read := func(actor model.User, target model.User) (int, []string) {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/adty/admin/users/"+strconv.Itoa(target.Id)+"/ledger?p=1&page_size=50", nil)
		ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
		ctx.Set("id", actor.Id)
		ctx.Set("role", actor.Role)
		GetAdtyUserLedger(ctx)
		var resp struct {
			Data struct {
				Total int `json:"total"`
				Items []struct {
					Reason string `json:"reason"`
				} `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		reasons := make([]string, 0, len(resp.Data.Items))
		for _, item := range resp.Data.Items {
			reasons = append(reasons, item.Reason)
		}
		if len(reasons) > 0 {
			assert.Equal(t, len(reasons), resp.Data.Total, "the total counts exactly what the actor may see")
		}
		return rec.Code, reasons
	}

	_, rootReasons := read(root, migrated)
	assert.Len(t, rootReasons, len(entries), "Root sees the whole ledger")

	code, adminReasons := read(admin, migrated)
	assert.Equal(t, http.StatusOK, code)
	assert.ElementsMatch(t, []string{"main top-up", "main adjustment", "unproven gift expired", "no reference at all"}, adminReasons,
		"a non-Root administrator cannot read an identified site source")

	_, siteReasons := read(admin, siteCustomer)
	assert.Empty(t, siteReasons, "a user who still belongs to a site is not readable by a non-Root administrator")
}

func TestUserLedgerAndClosedSiteWithdrawalsPopulateActorUsernames(t *testing.T) {
	db := setupGuardsTestDB(t)

	rootUser := model.User{Username: "actor_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	customer := model.User{Username: "actor_customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	reviewer := model.User{Username: "actor_reviewer", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	payer := model.User{Username: "actor_payer", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	failer := model.User{Username: "actor_failer", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	legacyActor := model.User{Username: "actor_legacy", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	for _, u := range []*model.User{&rootUser, &customer, &reviewer, &payer, &failer, &legacyActor} {
		require.NoError(t, db.Create(u).Error)
	}

	// 1. User balance ledger returns operator_username for positive operator_id.
	opEntry := model.AdtyBalanceLedger{
		UserId:        customer.Id,
		DeltaQuota:    500000,
		BalanceBefore: 0,
		BalanceAfter:  500000,
		Type:          model.AdtyLedgerTypeManualAdjust,
		Reason:        "manual topup",
		OperatorId:    rootUser.Id,
	}
	sysEntry := model.AdtyBalanceLedger{
		UserId:        customer.Id,
		DeltaQuota:    100000,
		BalanceBefore: 500000,
		BalanceAfter:  600000,
		Type:          model.AdtyLedgerTypeTopUp,
		Reason:        "online topup",
		OperatorId:    0,
	}
	require.NoError(t, db.Create(&opEntry).Error)
	require.NoError(t, db.Create(&sysEntry).Error)

	ledgerRec := httptest.NewRecorder()
	ledgerCtx, _ := gin.CreateTestContext(ledgerRec)
	ledgerCtx.Request = httptest.NewRequest(http.MethodGet, "/api/adty/admin/users/"+strconv.Itoa(customer.Id)+"/ledger?p=1&page_size=20", nil)
	ledgerCtx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(customer.Id)}}
	ledgerCtx.Set("id", rootUser.Id)
	ledgerCtx.Set("role", rootUser.Role)
	GetAdtyUserLedger(ledgerCtx)
	require.Equal(t, http.StatusOK, ledgerRec.Code)

	var ledgerResp struct {
		Success bool `json:"success"`
		Data    struct {
			Total int `json:"total"`
			Items []struct {
				ID               int64  `json:"id"`
				OperatorID       int    `json:"operator_id"`
				OperatorUsername string `json:"operator_username"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(ledgerRec.Body.Bytes(), &ledgerResp))
	assert.True(t, ledgerResp.Success)
	require.Len(t, ledgerResp.Data.Items, 2)
	byID := map[int64]string{}
	for _, item := range ledgerResp.Data.Items {
		byID[item.ID] = item.OperatorUsername
	}
	assert.Equal(t, rootUser.Username, byID[opEntry.Id])
	assert.Empty(t, byID[sysEntry.Id])

	// 2. Closed-site commission withdrawals expose all actor username fields.
	closedSite := model.AdtySite{
		OwnerUserId: legacyActor.Id,
		Subdomain:   "closed-actors",
		RootDomain:  "example.com",
		Status:      model.AdtySiteStatusClosed,
	}
	require.NoError(t, db.Create(&closedSite).Error)
	withdrawal := model.FromAdtySiteInviteWithdrawal(&model.AdtySiteInviteWithdrawal{
		SiteId:           closedSite.Id,
		UserId:           customer.Id,
		RequestedUSD:     decimal.NewFromInt(20),
		AmountUSD:        decimal.NewFromInt(20),
		NetUSD:           decimal.NewFromInt(20),
		Method:           "usdt",
		Network:          "TRC20",
		Status:           model.AdtySiteInviteWithdrawPaid,
		IdempotencyKey:   "closed-actor-test-1",
		ReviewedBy:       reviewer.Id,
		PaidBy:           payer.Id,
		FailureBy:        failer.Id,
		LegacyDecisionBy: legacyActor.Id,
	})
	require.NoError(t, db.Create(&withdrawal).Error)

	wRec := httptest.NewRecorder()
	wCtx, _ := gin.CreateTestContext(wRec)
	wCtx.Request = httptest.NewRequest(http.MethodGet, "/api/user/admin/referral/closed-site-withdrawals?p=1&page_size=20", nil)
	wCtx.Set("id", rootUser.Id)
	wCtx.Set("role", rootUser.Role)
	GetClosedSiteInviteWithdrawals(wCtx)
	require.Equal(t, http.StatusOK, wRec.Code)

	var wResp struct {
		Success bool `json:"success"`
		Data    struct {
			Items []struct {
				ID                       int64  `json:"id"`
				Username                 string `json:"username"`
				ReviewedByUsername       string `json:"reviewed_by_username"`
				PaidByUsername           string `json:"paid_by_username"`
				FailureByUsername        string `json:"failure_by_username"`
				LegacyDecisionByUsername string `json:"legacy_decision_by_username"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wRec.Body.Bytes(), &wResp))
	assert.True(t, wResp.Success)
	require.Len(t, wResp.Data.Items, 1)
	row := wResp.Data.Items[0]
	assert.Equal(t, customer.Username, row.Username)
	assert.Equal(t, reviewer.Username, row.ReviewedByUsername)
	assert.Equal(t, payer.Username, row.PaidByUsername)
	assert.Equal(t, failer.Username, row.FailureByUsername)
	assert.Equal(t, legacyActor.Username, row.LegacyDecisionByUsername)
}

func TestRechargeBonusEndpointsUSDTOnly(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AuditIntent{}, &model.AuditLog{}, &model.TwoFA{}, &model.UserSession{}, &model.AuthFlow{}))

	oldBonusDB := model.DB
	oldSecret := common.SessionSecret
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-bonus-guards"
	}
	adty_setting.SetAuthoritativeBonusDB(db)
	t.Cleanup(func() {
		common.SessionSecret = oldSecret
		adty_setting.SetAuthoritativeBonusDB(oldBonusDB)
		_ = adty_setting.ApplyMethodBonusOption(adty_setting.TopupSettingKeyMethodBonus, "{}")
		_ = adty_setting.ApplyMethodBonusOption(adty_setting.TopupSettingKeySiteMethodBonus, "{}")
	})

	rootAuth := seedEpayAdminRootAuth(t, db)

	require.NoError(t, db.Create(&model.Option{
		Key:   adty_setting.TopupSettingKeyMethodBonus,
		Value: `{"alipay":{"enabled":true,"rate":"0.05"},"wxpay":{"enabled":true,"rate":"0.04"},"usdt":{"enabled":true,"rate":"0.03"}}`,
	}).Error)

	// GET main-site bonus methods strips legacy Alipay/WeChat Pay keys.
	getRec := httptest.NewRecorder()
	getCtx, _ := gin.CreateTestContext(getRec)
	getCtx.Request = httptest.NewRequest(http.MethodGet, "/api/adty/admin/bonus-methods", nil)
	GetAdtyMainMethodBonus(getCtx)
	require.Equal(t, http.StatusOK, getRec.Code)
	var getResp struct {
		Success bool                                    `json:"success"`
		Data    map[string]adty_setting.MethodBonusRule `json:"data"`
	}
	require.NoError(t, common.Unmarshal(getRec.Body.Bytes(), &getResp))
	assert.True(t, getResp.Success)
	assert.Equal(t, map[string]adty_setting.MethodBonusRule{"usdt": {Enabled: true, Rate: "0.03"}}, getResp.Data)

	// PUT main-site rejects Alipay and WeChat Pay before step-up proof.
	for _, method := range []string{"alipay", "wxpay"} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/bonus-methods", strings.NewReader(`{"method":"`+method+`","enabled":true,"rate":"0.05"}`))
		rootAuth.apply(ctx, "")
		PutAdtyMainMethodBonus(ctx)
		assert.Contains(t, rec.Body.String(), "Recharge bonus is only supported for USDT")
	}

	// PUT main-site rejects missing step-up proof with 403.
	noProofRec := httptest.NewRecorder()
	noProofCtx, _ := gin.CreateTestContext(noProofRec)
	noProofCtx.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/bonus-methods", strings.NewReader(`{"method":"usdt","enabled":true,"rate":"0.025"}`))
	rootAuth.apply(noProofCtx, "")
	PutAdtyMainMethodBonus(noProofCtx)
	assert.Equal(t, http.StatusForbidden, noProofRec.Code)
	assert.Contains(t, noProofRec.Body.String(), "SECURITY_PROOF_REQUIRED")

	// PUT main-site accepts USDT with valid step-up proof and cleans legacy keys from options.
	putRec := httptest.NewRecorder()
	putCtx, _ := gin.CreateTestContext(putRec)
	putCtx.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/bonus-methods", strings.NewReader(`{"method":"usdt","enabled":true,"rate":"0.025"}`))
	rootAuth.apply(putCtx, rootAuth.issueProof(t, service.AdtyAdminBonusMethodWriteOperation(0, "main_rates")))
	PutAdtyMainMethodBonus(putCtx)
	require.Equal(t, http.StatusOK, putRec.Code, putRec.Body.String())
	var putResp struct {
		Success bool                                    `json:"success"`
		Data    map[string]adty_setting.MethodBonusRule `json:"data"`
	}
	require.NoError(t, common.Unmarshal(putRec.Body.Bytes(), &putResp))
	assert.True(t, putResp.Success)
	assert.Equal(t, map[string]adty_setting.MethodBonusRule{"usdt": {Enabled: true, Rate: "0.025"}}, putResp.Data)

	var opt model.Option
	require.NoError(t, db.Where("key = ?", adty_setting.TopupSettingKeyMethodBonus).First(&opt).Error)
	assert.NotContains(t, opt.Value, "alipay")
	assert.NotContains(t, opt.Value, "wxpay")

	// PUT subsite rejects Alipay and WeChat Pay before step-up verification.
	owner := model.User{Username: "bonus_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "bonusonly", RootDomain: "example.com", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)

	for _, method := range []string{"alipay", "wxpay"} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodPut, "/api/adty/site/bonus-methods", strings.NewReader(`{"method":"`+method+`","enabled":true,"rate":"0.05"}`))
		ctx.Set("id", owner.Id)
		ctx.Set("role", owner.Role)
		PutAdtySiteMethodBonus(ctx)
		assert.Contains(t, rec.Body.String(), "Recharge bonus is only supported for USDT")
	}
}

func TestP35TicketImageSetsSandboxCSPHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/adty/tickets/1/images/2", nil)
	c.Params = gin.Params{{Key: "id", Value: "1"}, {Key: "imageId", Value: "2"}}
	c.Set("id", 10)
	GetAdtyTicketImage(c)
	assert.Equal(t, "default-src 'none'; sandbox", rec.Header().Get("Content-Security-Policy"))
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
}

func TestPersonalQuotaAdjustStrictlyRootOnly(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AuditIntent{}, &model.AuditLog{}))

	admin := model.User{Username: "quota_admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	target := model.User{Username: "quota_target", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 1000}
	require.NoError(t, db.Create(&admin).Error)
	require.NoError(t, db.Create(&target).Error)

	// 1. adtyCheckManageAction rejects ordinary admin for add_quota.
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/manage", nil)
	c.Set("id", admin.Id)
	c.Set("role", admin.Role)
	assert.False(t, adtyCheckManageAction(c, ManageRequest{Id: target.Id, Action: "add_quota"}))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// 2. manageUserQuota itself rejects ordinary admin with 403 and leaves quota untouched.
	rec2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(rec2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/api/user/manage", nil)
	c2.Set("id", admin.Id)
	c2.Set("role", admin.Role)
	c2.Set("username", admin.Username)
	manageUserQuota(c2, ManageRequest{
		Id:             target.Id,
		Action:         "add_quota",
		Mode:           "add",
		Value:          500,
		Reason:         "should be blocked",
		IdempotencyKey: "admin-blocked-1",
	})
	assert.Equal(t, http.StatusForbidden, rec2.Code)

	var reloaded model.User
	require.NoError(t, db.First(&reloaded, target.Id).Error)
	assert.Equal(t, 1000, reloaded.Quota)
}

func TestPutAdtyDataRetentionRejectsStatutoryReadOnlyCategories(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.AdtyDataRetentionPolicy{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.TwoFA{},
		&model.UserSession{},
		&model.AuthFlow{},
	))
	oldSecret := common.SessionSecret
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-retention-guard"
	}
	t.Cleanup(func() { common.SessionSecret = oldSecret })

	rootAuth := seedEpayAdminRootAuth(t, db)
	for _, cat := range []string{
		model.DataRetentionCategoryOrdersPayments,
		model.DataRetentionCategoryFinancialLedgers,
		model.DataRetentionCategoryNotificationHistory,
		model.DataRetentionCategoryTaskArtifacts,
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		body := `{"policies":[{"category":"` + cat + `","retention_days":180,"action":"delete"}]}`
		c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/data-retention", strings.NewReader(body))
		rootAuth.apply(c, rootAuth.issueProof(t, service.AdtyAdminDataRetentionOperation()))
		PutAdtyDataRetention(c)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "category=%s body=%s", cat, rec.Body.String())
		assert.Contains(t, rec.Body.String(), service.ErrDataRetentionReadOnlyCategory.Error())
	}

	// NEW-P2-02: Owner settlement sheet sanitization strips cumulative topup/paid totals.
	sanitized, err := sanitizeOwnerSettlementSheet(model.AdtySiteSettlementSheet{
		Id:             1,
		SiteId:         2,
		BusinessDay:    "2026-12-01",
		TopupFaceUSD:   decimal.RequireFromString("999"),
		PaidUSD:        decimal.RequireFromString("888"),
		PaidByCurrency: `{"USD":"888"}`,
		SpreadUSD:      decimal.RequireFromString("12.34"),
		BatchId:        "internal-batch",
	})
	require.NoError(t, err)
	assert.NotContains(t, sanitized, "topup_face_usd")
	assert.NotContains(t, sanitized, "paid_usd")
	assert.NotContains(t, sanitized, "paid_by_currency")
	assert.NotContains(t, sanitized, "batch_id")
	assert.Contains(t, sanitized, "spread_usd")
}

func TestRechargeBonusHighRateRequiresExplicitConfirmation(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AuditIntent{}, &model.AuditLog{}, &model.TwoFA{}, &model.UserSession{}, &model.AuthFlow{}))

	oldBonusDB := model.DB
	oldSecret := common.SessionSecret
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-high-bonus"
	}
	adty_setting.SetAuthoritativeBonusDB(db)
	t.Cleanup(func() {
		common.SessionSecret = oldSecret
		adty_setting.SetAuthoritativeBonusDB(oldBonusDB)
		_ = adty_setting.ApplyMethodBonusOption(adty_setting.TopupSettingKeyMethodBonus, "{}")
		_ = adty_setting.ApplyMethodBonusOption(adty_setting.TopupSettingKeySiteMethodBonus, "{}")
	})

	rootAuth := seedEpayAdminRootAuth(t, db)

	// 1. Main-site rate > 20% without confirm_high_bonus is rejected with 400 (before step-up proof).
	recReject := httptest.NewRecorder()
	ctxReject, _ := gin.CreateTestContext(recReject)
	ctxReject.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/bonus-methods", strings.NewReader(`{"method":"usdt","enabled":true,"rate":"0.25"}`))
	rootAuth.apply(ctxReject, "")
	PutAdtyMainMethodBonus(ctxReject)
	assert.Equal(t, http.StatusBadRequest, recReject.Code)
	assert.Contains(t, recReject.Body.String(), "Recharge bonus rate above 20% requires explicit confirmation")

	// 2. Main-site rate == 20% does NOT require confirm_high_bonus.
	recBoundary := httptest.NewRecorder()
	ctxBoundary, _ := gin.CreateTestContext(recBoundary)
	ctxBoundary.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/bonus-methods", strings.NewReader(`{"method":"usdt","enabled":true,"rate":"0.2"}`))
	rootAuth.apply(ctxBoundary, rootAuth.issueProof(t, service.AdtyAdminBonusMethodWriteOperation(0, "main_rates")))
	PutAdtyMainMethodBonus(ctxBoundary)
	require.Equal(t, http.StatusOK, recBoundary.Code, recBoundary.Body.String())

	// 3. Main-site rate > 20% WITH confirm_high_bonus=true succeeds.
	recConfirm := httptest.NewRecorder()
	ctxConfirm, _ := gin.CreateTestContext(recConfirm)
	ctxConfirm.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/bonus-methods", strings.NewReader(`{"method":"usdt","enabled":true,"rate":"0.25","confirm_high_bonus":true}`))
	rootAuth.apply(ctxConfirm, rootAuth.issueProof(t, service.AdtyAdminBonusMethodWriteOperation(0, "main_rates")))
	PutAdtyMainMethodBonus(ctxConfirm)
	require.Equal(t, http.StatusOK, recConfirm.Code, recConfirm.Body.String())

	// 4. Subsite rate > 20% without confirm_high_bonus is also rejected with 400.
	owner := model.User{Username: "high_bonus_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "highbonus", RootDomain: "example.com", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)

	recSiteReject := httptest.NewRecorder()
	ctxSiteReject, _ := gin.CreateTestContext(recSiteReject)
	ctxSiteReject.Request = httptest.NewRequest(http.MethodPut, "/api/adty/site/bonus-methods", strings.NewReader(`{"method":"usdt","enabled":true,"rate":"0.25"}`))
	ctxSiteReject.Set("id", owner.Id)
	ctxSiteReject.Set("role", owner.Role)
	PutAdtySiteMethodBonus(ctxSiteReject)
	assert.Equal(t, http.StatusBadRequest, recSiteReject.Code)
	assert.Contains(t, recSiteReject.Body.String(), "Recharge bonus rate above 20% requires explicit confirmation")
}

func TestGroupPricingDefaultPayerAcrossEndpoints(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyTeamPriceRule{}))
	old := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(old)) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"vip":2,"other":3}`))
	user := model.User{Username: "price-scope", Group: "other", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	team := model.AdtyTeam{Name: "main", LeaderUserId: user.Id, Discount: decimal.New(8, -1), Status: model.AdtyTeamStatusActive}
	require.NoError(t, db.Create(&team).Error)
	require.NoError(t, db.Create(&model.AdtyTeamPriceRule{TeamId: team.Id, Group: "vip", PayRatio: decimal.New(5, -1)}).Error)
	member := model.AdtyTeamMember{TeamId: team.Id, UserId: user.Id, Role: model.AdtyTeamRoleLeader, Status: model.AdtyTeamMemberActive}
	require.NoError(t, db.Create(&member).Error)
	for _, employee := range []bool{false, true} {
		require.NoError(t, db.Model(&member).Update("independent_employee", employee).Error)
		want, scope := 2.0, "personal"
		if employee {
			want, scope = 1, "team"
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("id", user.Id)
		c.Request = httptest.NewRequest("GET", "/api/pricing", nil)
		GetPricing(c)
		var response struct {
			Scope  string             `json:"price_scope"`
			Ratios map[string]float64 `json:"group_ratio"`
			Team   map[string]float64 `json:"team_group_ratio"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
		require.Equal(t, scope, response.Scope)
		require.Equal(t, want, response.Ratios["vip"])
		if employee {
			require.Nil(t, response.Team)
		} else {
			require.Equal(t, map[string]float64{"vip": 1, "other": 2.4}, response.Team)
		}
		require.Equal(t, want, resolveUptimeGroupRatios(c, 0, []UptimeGroupResult{{GroupID: "vip"}})["vip"])
		rec = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(rec)
		c.Set("id", user.Id)
		c.Request = httptest.NewRequest("GET", "/api/user/groups", nil)
		GetUserGroups(c)
		var groups struct {
			Data map[string]struct {
				Ratio float64 `json:"ratio"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &groups))
		require.Equal(t, want, groups.Data["vip"].Ratio)
	}
}
