package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func setupClosedDebtPG18(t *testing.T) (*gorm.DB, epayAdminRootAuth, model.AdtySite, []model.AdtyCommissionOffset) {
	t.Helper()
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("ADTY_TEST_PG18_DSN not configured")
	}
	setupGuardsTestDB(t)
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, adminSQL.Close()) })
	var version int
	require.NoError(t, admin.Raw("SHOW server_version_num").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	t.Logf("PostgreSQL server_version_num=%d", version)
	schema := fmt.Sprintf("closed_debt_%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() { assert.NoError(t, admin.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	db, err := gorm.Open(postgres.Open(parsed.String()), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	model.DB, model.LOG_DB = db, db
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	t.Cleanup(func() { common.SetDatabaseTypes(oldMain, oldLog); model.ResetAdtyTableExistsCache() })
	model.ResetAdtyTableExistsCache()
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
	if common.SessionSecret == "" {
		oldSecret := common.SessionSecret
		common.SessionSecret = "synthetic-debt-session-secret"
		t.Cleanup(func() { common.SessionSecret = oldSecret })
	}
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.AuthFlow{}, &model.TwoFA{}, &model.AuditLog{}, &model.AuditIntent{}, &model.AdtyAnomalyDisposition{}))
	require.NoError(t, db.AutoMigrate(model.AdtySiteTables()...))
	auth := seedEpayAdminRootAuth(t, db)
	site := model.AdtySite{OwnerUserId: 100, Subdomain: "closed-debt", Status: model.AdtySiteStatusClosed, SettleHoldReason: "operating_shortfall"}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, service.EnsureAdtySiteWallets(site.Id))
	debts := []model.AdtyCommissionOffset{
		{Scope: model.AdtyCommissionOffsetScopeSiteEarning, OwnerKey: fmt.Sprintf("site:%d", site.Id), PendingNegativeUSD: decimal.NewFromInt(5), TotalNegativeUSD: decimal.NewFromInt(5)},
		{Scope: model.AdtyCommissionOffsetScopeSitePartner, OwnerKey: fmt.Sprintf("partner:%d:2", site.Id), PendingNegativeUSD: decimal.NewFromInt(3), TotalNegativeUSD: decimal.NewFromInt(3)},
	}
	require.NoError(t, db.Create(&debts).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{Kind: service.AdtyAnomalyBalanceLedgerGap, Ref: fmt.Sprintf("site:%d:close-negative", site.Id), SiteId: site.Id, Status: "open"}).Error)
	return db, auth, site, debts
}

func TestPG18ClosedSiteDebtRepaymentRecordsExactSources(t *testing.T) {
	db, auth, site, debts := setupClosedDebtPG18(t)
	req := service.AdtyClosedSiteDebtRepaymentRequest{Proof: "offline-receipt-001", Reason: "verified bank receipt", IdempotencyKey: "repay-001", Allocations: []service.AdtyDebtRepaymentAllocationInput{{OffsetID: debts[1].Id, AmountUSD: "1"}, {OffsetID: debts[0].Id, AmountUSD: "2"}}}
	post := func(request service.AdtyClosedSiteDebtRepaymentRequest, proof string) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := common.Marshal(request)
		require.NoError(t, err)
		writer := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(writer)
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(site.Id)}}
		c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/sites/"+strconv.Itoa(site.Id)+"/debt-repayments", strings.NewReader(string(raw)))
		auth.apply(c, proof)
		PostAdtyAdminSiteDebtRepayment(c)
		return writer
	}
	assert.NotEqual(t, http.StatusOK, post(req, "").Code, "a Root session still requires step-up")
	operation := service.AdtyAdminSiteDebtRepaymentOperation(site.Id, req)
	proof := auth.issueProof(t, operation)
	changed := req
	changed.Proof = "another-receipt"
	assert.NotEqual(t, http.StatusOK, post(changed, proof).Code, "the proof must bind receipt and allocation contents")
	response := post(req, auth.issueProof(t, operation))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var records []model.AdtySiteDebtRepayment
	require.NoError(t, db.Find(&records).Error)
	require.Len(t, records, 1)
	assert.Equal(t, "3", records[0].AmountUSD.String())
	assert.Len(t, records[0].Allocations, 2)
	assert.NotEmpty(t, records[0].AuditEventID)
	require.NoError(t, db.Order("id").Find(&debts).Error)
	assert.Equal(t, "3", debts[0].PendingNegativeUSD.String())
	assert.Equal(t, "2", debts[1].PendingNegativeUSD.String())
	assert.Equal(t, "5", debts[0].TotalNegativeUSD.String(), "historical negative facts remain")
	replay := post(req, auth.issueProof(t, operation))
	require.Equal(t, http.StatusOK, replay.Code, replay.Body.String())
	var count int64
	require.NoError(t, db.Model(&model.AdtySiteDebtRepayment{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	var intentCount int64
	require.NoError(t, db.Model(&model.AuditIntent{}).Where("event_id = ?", records[0].AuditEventID).Count(&intentCount).Error)
	assert.EqualValues(t, 1, intentCount, "idempotent replay does not create another official audit intent")
	conflict := req
	conflict.Reason = "changed"
	assert.Equal(t, http.StatusConflict, post(conflict, auth.issueProof(t, service.AdtyAdminSiteDebtRepaymentOperation(site.Id, conflict))).Code)
	require.NoError(t, db.AutoMigrate(model.AdtySiteTables()...))
	require.NoError(t, db.AutoMigrate(model.AdtySiteTables()...))
	require.Error(t, db.Model(&records[0]).Update("reason", "rewritten").Error, "repayment facts are immutable")

	last := service.AdtyClosedSiteDebtRepaymentRequest{Proof: "offline-receipt-002", Reason: "final cleared receipt", IdempotencyKey: "repay-002", Allocations: []service.AdtyDebtRepaymentAllocationInput{{OffsetID: debts[0].Id, AmountUSD: "3"}, {OffsetID: debts[1].Id, AmountUSD: "2"}}}
	_, _, _, err := service.RecordAdtyClosedSiteDebtRepaymentWithAudit(site.Id, auth.user.Id, last)
	require.NoError(t, err)
	var anomaly model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("ref = ?", fmt.Sprintf("site:%d:close-negative", site.Id)).First(&anomaly).Error)
	assert.Equal(t, "resolved", anomaly.Status)
	require.NoError(t, db.First(&site, site.Id).Error)
	assert.Equal(t, "operating_shortfall", site.SettleHoldReason, "repayment never clears independent settlement holds")
	var wallets []model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ?", site.Id).Find(&wallets).Error)
	for _, wallet := range wallets {
		assert.True(t, wallet.Balance.IsZero(), "offline repayment cannot mint withdrawable funds")
	}
}

func TestPG18ClosedSiteDebtRepaymentRejectsInvalidOrUnauditedWrites(t *testing.T) {
	db, auth, site, debts := setupClosedDebtPG18(t)
	base := service.AdtyClosedSiteDebtRepaymentRequest{Proof: "offline-receipt", Reason: "verified receipt", IdempotencyKey: "repay", Allocations: []service.AdtyDebtRepaymentAllocationInput{{OffsetID: debts[0].Id, AmountUSD: "2"}}}
	for _, tc := range []struct {
		name   string
		change func(*service.AdtyClosedSiteDebtRepaymentRequest)
	}{
		{"blank proof", func(r *service.AdtyClosedSiteDebtRepaymentRequest) { r.Proof = "" }},
		{"overpayment", func(r *service.AdtyClosedSiteDebtRepaymentRequest) { r.Allocations[0].AmountUSD = "6" }},
		{"negative", func(r *service.AdtyClosedSiteDebtRepaymentRequest) { r.Allocations[0].AmountUSD = "-1" }},
		{"excess precision", func(r *service.AdtyClosedSiteDebtRepaymentRequest) { r.Allocations[0].AmountUSD = "0.000000001" }},
		{"duplicate source", func(r *service.AdtyClosedSiteDebtRepaymentRequest) {
			r.Allocations = append(r.Allocations, r.Allocations[0])
		}},
		{"foreign source", func(r *service.AdtyClosedSiteDebtRepaymentRequest) { r.Allocations[0].OffsetID = 99999 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := base
			request.Allocations = append([]service.AdtyDebtRepaymentAllocationInput(nil), base.Allocations...)
			tc.change(&request)
			_, _, _, err := service.RecordAdtyClosedSiteDebtRepaymentWithAudit(site.Id, auth.user.Id, request)
			require.Error(t, err)
		})
	}
	require.NoError(t, db.Model(&auth.user).Update("role", common.RoleAdminUser).Error)
	_, _, _, err := service.RecordAdtyClosedSiteDebtRepaymentWithAudit(site.Id, auth.user.Id, base)
	require.Error(t, err)
	require.NoError(t, db.Model(&auth.user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosing).Error)
	_, _, _, err = service.RecordAdtyClosedSiteDebtRepaymentWithAudit(site.Id, auth.user.Id, base)
	require.Error(t, err)
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosed).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).Update("balance", 1).Error)
	_, _, _, err = service.RecordAdtyClosedSiteDebtRepaymentWithAudit(site.Id, auth.user.Id, base)
	require.Error(t, err)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ?", site.Id).Update("balance", 0).Error)
	const failureCallback = "test:reject-debt-audit"
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register(failureCallback, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_intents" {
			tx.AddError(fmt.Errorf("synthetic audit outage"))
		}
	}))
	_, _, _, err = service.RecordAdtyClosedSiteDebtRepaymentWithAudit(site.Id, auth.user.Id, base)
	require.Error(t, err)
	require.NoError(t, db.Callback().Create().Remove(failureCallback))
	var debt model.AdtyCommissionOffset
	require.NoError(t, db.First(&debt, debts[0].Id).Error)
	assert.Equal(t, "5", debt.PendingNegativeUSD.String())
	var count int64
	require.NoError(t, db.Model(&model.AdtySiteDebtRepayment{}).Count(&count).Error)
	assert.Zero(t, count)

	start := make(chan struct{})
	errors := make(chan error, 2)
	var workers sync.WaitGroup
	for i := range 2 {
		workers.Go(func() {
			<-start
			request := base
			request.Proof, request.IdempotencyKey = fmt.Sprintf("concurrent-receipt-%d", i), fmt.Sprintf("concurrent-%d", i)
			request.Allocations = []service.AdtyDebtRepaymentAllocationInput{{OffsetID: debts[0].Id, AmountUSD: "4"}}
			_, _, _, err := service.RecordAdtyClosedSiteDebtRepaymentWithAudit(site.Id, auth.user.Id, request)
			errors <- err
		})
	}
	close(start)
	workers.Wait()
	close(errors)
	winners := 0
	for err := range errors {
		if err == nil {
			winners++
		}
	}
	assert.Equal(t, 1, winners)
	require.NoError(t, db.First(&debt, debts[0].Id).Error)
	assert.Equal(t, "1", debt.PendingNegativeUSD.String(), "concurrent receipts cannot overpay the original debt")
}

func TestPG18ClosedSiteDebtRepaymentSessionAndProofBinding(t *testing.T) {
	db, auth, site, debts := setupClosedDebtPG18(t)
	request := service.AdtyClosedSiteDebtRepaymentRequest{Proof: "bank-receipt-123", Reason: "receipt verified", IdempotencyKey: "verified-123", Allocations: []service.AdtyDebtRepaymentAllocationInput{{OffsetID: debts[0].Id, AmountUSD: "0.00000001"}}}
	post := func(body service.AdtyClosedSiteDebtRepaymentRequest, proof string, pat, session bool) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := common.Marshal(body)
		require.NoError(t, err)
		router := gin.New()
		router.Use(func(c *gin.Context) {
			auth.apply(c, proof)
			if !session {
				c.Set("session_id", "")
			}
			c.Set("use_access_token", pat)
		})
		router.POST("/sites/:id/debt-repayments", PostAdtyAdminSiteDebtRepayment)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/sites/%d/debt-repayments", site.Id), strings.NewReader(string(raw))))
		return response
	}
	op := service.AdtyAdminSiteDebtRepaymentOperation(site.Id, request)
	proof := auth.issueProof(t, op)
	assert.Equal(t, http.StatusForbidden, post(request, proof, true, true).Code)
	assert.Equal(t, http.StatusForbidden, post(request, proof, false, false).Code)
	for _, tc := range []struct {
		name   string
		change func(*service.AdtyClosedSiteDebtRepaymentRequest)
	}{
		{"proof", func(r *service.AdtyClosedSiteDebtRepaymentRequest) { r.Proof = "other-receipt" }},
		{"reason", func(r *service.AdtyClosedSiteDebtRepaymentRequest) { r.Reason = "other-reason" }},
		{"key", func(r *service.AdtyClosedSiteDebtRepaymentRequest) { r.IdempotencyKey = "other-key" }},
		{"source", func(r *service.AdtyClosedSiteDebtRepaymentRequest) { r.Allocations[0].OffsetID = debts[1].Id }},
		{"amount", func(r *service.AdtyClosedSiteDebtRepaymentRequest) { r.Allocations[0].AmountUSD = "1" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := request
			changed.Allocations = append([]service.AdtyDebtRepaymentAllocationInput(nil), request.Allocations...)
			tc.change(&changed)
			assert.Equal(t, http.StatusForbidden, post(changed, auth.issueProof(t, op), false, true).Code)
		})
	}
	assert.Equal(t, http.StatusOK, post(request, proof, false, true).Code)
	assert.Equal(t, http.StatusForbidden, post(request, proof, false, true).Code, "single-use proof cannot be replayed")
	_, _, replayed, err := service.RecordAdtyClosedSiteDebtRepaymentWithAudit(site.Id, auth.user.Id, request)
	require.NoError(t, err)
	assert.True(t, replayed)
	var debt model.AdtyCommissionOffset
	require.NoError(t, db.First(&debt, debts[0].Id).Error)
	assert.Equal(t, "4.99999999", debt.PendingNegativeUSD.String())
	request.IdempotencyKey = "new-key-same-receipt"
	_, _, _, err = service.RecordAdtyClosedSiteDebtRepaymentWithAudit(site.Id, auth.user.Id, request)
	require.ErrorIs(t, err, model.ErrAdtyIdempotencyConflict, "one receipt cannot be booked twice with different keys")

	state, err := service.GetAdtyClosedSiteDebtState(site.Id, auth.user.Id)
	require.NoError(t, err)
	require.Len(t, state.Repayments, 1)
	assert.Equal(t, "bank-receipt-123", state.Repayments[0].Proof)
	assert.Len(t, state.Offsets, 2)
	state, err = service.GetAdtyClosedSiteDebtState(site.Id, auth.user.Id, "verified-123")
	require.NoError(t, err)
	require.NotNil(t, state.RequestedRepayment, "a reloaded client can locate the committed original key")
	assert.Equal(t, "bank-receipt-123", state.RequestedRepayment.Proof)
	state, err = service.GetAdtyClosedSiteDebtState(site.Id, auth.user.Id, "not-committed")
	require.NoError(t, err)
	assert.Nil(t, state.RequestedRepayment)
	require.NoError(t, db.Model(&auth.user).Update("role", common.RoleAdminUser).Error)
	_, err = service.GetAdtyClosedSiteDebtState(site.Id, auth.user.Id)
	assert.ErrorIs(t, err, service.ErrVerificationForbidden, "non-Root must not read repayment evidence")
	require.NoError(t, db.Model(&auth.user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: auth.user.Id, Secret: "synthetic-unused", IsEnabled: true}).Error)
	_, err = service.RequireVerificationMethod(auth.identity, service.VerificationScopeAdtyAdminSiteDebtRepayment, service.VerificationMethodPassword)
	assert.Error(t, err, "enrolled Root cannot downgrade this action to password")
}
