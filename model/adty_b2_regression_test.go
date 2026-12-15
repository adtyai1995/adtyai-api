package model

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupB2ModelTestDB(t *testing.T, tables ...any) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	if len(tables) > 0 {
		require.NoError(t, db.AutoMigrate(tables...))
	}
	oldDB := DB
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	DB = db
	t.Cleanup(func() {
		DB = oldDB
		common.RedisEnabled = oldRedis
		_ = sqlDB.Close()
	})
	return db
}

// B2-P0-01：退款外部抵扣金额转换必须经 WalletQuotaFromDecimalStrict 上界校验，严禁溢出回绕归零。
func TestB2P001ExternalOffsetOverflowRejected(t *testing.T) {
	ext := &PaymentOrder{
		TradeNo:      "ORD-P001",
		FaceUSD:      decimal.NewFromInt(1),
		CreditQuota:  500000,
		PaidAmount:   decimal.NewFromInt(1),
		PaidCurrency: "USD",
	}

	// 超大金额应显式报错，绝不静默返回 0 或负数
	hugeUSD := decimal.RequireFromString("999999999999999999999999999999")
	quota, err := adtyConvertExternalOffsetToQuota(ext, hugeUSD, "USD")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds wallet bound")
	assert.Zero(t, quota)

	// 正常金额按 face 上界截断且返回无错误
	normalUSD := decimal.RequireFromString("1.50")
	quota, err = adtyConvertExternalOffsetToQuota(ext, normalUSD, "USD")
	require.NoError(t, err)
	assert.Equal(t, int64(500000), quota)

	// 非美元币种按订单比例换算，超大金额同样报错
	cnyOrder := &PaymentOrder{
		TradeNo:      "ORD-P001-CNY",
		FaceUSD:      decimal.NewFromInt(1),
		CreditQuota:  500000,
		PaidAmount:   decimal.RequireFromString("0.000001"),
		PaidCurrency: "CNY",
	}
	quota, err = adtyConvertExternalOffsetToQuota(cnyOrder, hugeUSD, "CNY")
	require.Error(t, err)
	assert.Zero(t, quota)
}

// B2-P0-06：邮件 Outbox 非空 event_key 局部唯一索引，允许多个空串并阻断重复非空键。
func TestB2P006SystemEmailEventKeyPartialUniqueIndex(t *testing.T) {
	db := setupB2ModelTestDB(t, &AdtySystemEmailDelivery{})

	// 幂等重复安装局部唯一索引
	require.NoError(t, EnsureAdtySystemEmailEventKeyUniqueIndex(db))
	require.NoError(t, EnsureAdtySystemEmailEventKeyUniqueIndex(db))

	now := time.Now().Unix()
	// 多个空 event_key 允许共存
	require.NoError(t, db.Create(&AdtySystemEmailDelivery{
		EventKey:  "",
		Category:  "system",
		Recipient: "a@example.com",
		Subject:   "s1",
		Status:    "pending",
		CreatedAt: now,
	}).Error)
	require.NoError(t, db.Create(&AdtySystemEmailDelivery{
		EventKey:  "",
		Category:  "system",
		Recipient: "b@example.com",
		Subject:   "s2",
		Status:    "pending",
		CreatedAt: now,
	}).Error)

	// 非空 event_key 首次成功，重复应触发唯一约束冲突
	require.NoError(t, db.Create(&AdtySystemEmailDelivery{
		EventKey:  "evt:unique:1",
		Category:  "system",
		Recipient: "a@example.com",
		Subject:   "s3",
		Status:    "pending",
		CreatedAt: now,
	}).Error)
	dupErr := db.Create(&AdtySystemEmailDelivery{
		EventKey:  "evt:unique:1",
		Category:  "system",
		Recipient: "c@example.com",
		Subject:   "s4",
		Status:    "pending",
		CreatedAt: now,
	}).Error
	require.Error(t, dupErr)
}

// B2-P0-08：主站返佣 5 张表 20 个金额列保持 6 位小数精度，且 MarshalJSON 输出无引号 JSON Number。
func TestB2P008ReferralDecimalPrecisionAndJSONNumber(t *testing.T) {
	db := setupB2ModelTestDB(t, ReferralTables()...)

	acct := ReferralCommissionAccount{
		AffiliateId:     101,
		UserId:          201,
		PendingAmount:   decimal.RequireFromString("0.100001"),
		AvailableAmount: decimal.RequireFromString("0.200002"),
		FrozenAmount:    decimal.RequireFromString("0.300003"),
		WithdrawnAmount: decimal.RequireFromString("0.400004"),
	}
	require.NoError(t, CreateReferralCommissionAccountTx(db, &acct))

	comm := ReferralCommission{
		AffiliateId:          101,
		AffiliateUserId:      201,
		InviteeUserId:        202,
		SourceType:           "consume",
		SourceTradeNo:        "mconsume:2026-01-01T00:u202:abc",
		OrderType:            "consume",
		BaseAmount:           decimal.RequireFromString("12.345678"),
		PaidAmount:           decimal.RequireFromString("12.345678"),
		SettlementFxRate:     decimal.RequireFromString("1.000000"),
		SettlementBaseAmount: decimal.RequireFromString("12.345678"),
		Rate:                 decimal.RequireFromString("0.1250"),
		CommissionAmount:     decimal.RequireFromString("1.543210"),
		Status:               ReferralCommissionStatusAvailable,
	}
	require.NoError(t, db.Create(&comm).Error)

	ledger := ReferralCommissionLedger{
		AffiliateId:    101,
		UserId:         201,
		CommissionId:   comm.Id,
		Type:           "accrual",
		ExternalRefId:  "ext:ref:p008",
		DeltaPending:   decimal.RequireFromString("0.123456"),
		DeltaAvailable: decimal.RequireFromString("0.654321"),
		DeltaFrozen:    decimal.RequireFromString("0.000001"),
		DeltaWithdrawn: decimal.RequireFromString("0.000002"),
	}
	require.NoError(t, CreateReferralCommissionLedgerTx(db, &ledger))

	wd := FromReferralWithdrawal(&ReferralWithdrawal{
		AffiliateId:     101,
		UserId:          201,
		RequestedAmount: decimal.RequireFromString("1.543210"),
		Amount:          decimal.RequireFromString("1.543210"),
		FeeAmount:       decimal.RequireFromString("0.000005"),
		NetAmount:       decimal.RequireFromString("1.543205"),
		Status:          ReferralWithdrawalStatusPending,
	})
	wd.Items = AdtyJSONSlice[AdtyWithdrawalItemEntry]{{
		Id:           1,
		CommissionId: int64(comm.Id),
		AmountUSD:    decimal.RequireFromString("1.543210"),
		Status:       ReferralWithdrawalItemStatusFrozen,
	}}
	require.NoError(t, db.Create(&wd).Error)

	// 回读断言 Decimal 精确保持
	gotAcctPtr, err := FindReferralCommissionAccount(db, 101)
	require.NoError(t, err)
	gotAcct := *gotAcctPtr
	assert.True(t, gotAcct.AvailableAmount.Equal(decimal.RequireFromString("0.200002")))

	var gotRawWd AdtyWithdrawal
	require.NoError(t, db.First(&gotRawWd, wd.Id).Error)
	gotWd := gotRawWd.ToReferralWithdrawal()
	assert.True(t, gotWd.NetAmount.Equal(decimal.RequireFromString("1.543205")))
	gotItems := gotRawWd.ToReferralWithdrawalItems()
	require.Len(t, gotItems, 1)
	item := gotItems[0]

	// MarshalJSON 必须输出 JSON Number（不能被双引号包成字符串）
	rawAcct, err := common.Marshal(gotAcct)
	require.NoError(t, err)
	assert.Contains(t, string(rawAcct), `"available_amount":0.200002`)
	assert.NotContains(t, string(rawAcct), `"available_amount":"`)

	rawComm, err := common.Marshal(comm)
	require.NoError(t, err)
	assert.Contains(t, string(rawComm), `"commission_amount":1.54321`)
	assert.NotContains(t, string(rawComm), `"commission_amount":"`)

	rawLedger, err := common.Marshal(ledger)
	require.NoError(t, err)
	assert.Contains(t, string(rawLedger), `"delta_available":0.654321`)
	assert.NotContains(t, string(rawLedger), `"delta_available":"`)

	rawWd, err := common.Marshal(gotWd)
	require.NoError(t, err)
	assert.Contains(t, string(rawWd), `"net_amount":1.543205`)
	assert.NotContains(t, string(rawWd), `"net_amount":"`)

	rawItem, err := common.Marshal(item)
	require.NoError(t, err)
	assert.Contains(t, string(rawItem), `"allocated_amount":1.54321`)
	assert.NotContains(t, string(rawItem), `"allocated_amount":"`)
}

// B2-P1-03：超过 100 条 reviewing 异常记录时，第 105 条精准命中并拦截；batch_register 不阻断站点资金写入。
func TestB2P103FundRestrictionBeyond100Rows(t *testing.T) {
	db := setupB2ModelTestDB(t, &User{}, &AdtyAnomalyDisposition{})

	// 写入 104 条无关 reviewing 记录
	for i := 1; i <= 104; i++ {
		require.NoError(t, db.Create(&AdtyAnomalyDisposition{
			Kind:      "operating_shortfall",
			Ref:       fmt.Sprintf("unrelated-%d", i),
			Status:    "reviewing",
			AccountId: 5000 + i,
			SiteId:    900 + i,
		}).Error)
	}
	// 第 105 条命中账号 777
	require.NoError(t, db.Create(&AdtyAnomalyDisposition{
		Kind:      "balance_drift",
		Ref:       "target-acct-777",
		Status:    "reviewing",
		AccountId: 777,
	}).Error)
	// batch_register 站点级记录不应阻断资金写入
	require.NoError(t, db.Create(&AdtyAnomalyDisposition{
		Kind:   "batch_register",
		Ref:    "88",
		Status: "reviewing",
		SiteId: 88,
	}).Error)

	err := RejectRestrictedAdtyFundWrite(db, AdtyFundWrite{AccountID: 777})
	require.ErrorIs(t, err, ErrAdtyFundWriteRestricted)

	err = RejectRestrictedAdtyFundWrite(db, AdtyFundWrite{SiteID: 88})
	require.NoError(t, err)

	// Site-level operating_shortfall review restricts owner/site writes by default,
	// but customer API pre-consume opts into AllowOperatingShortfallReview.
	require.NoError(t, db.Create(&AdtyAnomalyDisposition{
		Kind:   "operating_shortfall",
		Ref:    "site:89:slot:2026121512",
		Status: "reviewing",
		SiteId: 89,
	}).Error)
	err = RejectRestrictedAdtyFundWrite(db, AdtyFundWrite{SiteID: 89})
	require.ErrorIs(t, err, ErrAdtyFundWriteRestricted)
	err = RejectRestrictedAdtyFundWrite(db, AdtyFundWrite{
		SiteID:                        89,
		AccountID:                     9999,
		AllowOperatingShortfallReview: true,
	})
	require.NoError(t, err)
}

// B2-P2-02：ReverseSettledAdtyFundAllocationsTx 按 giveBack 精确扣减 Held（不误清残余预扣）；
// moveCustomerRefundOperatingTx 在分站缺少 operating 钱包时 fail-closed 显式报错。
func TestB2P202FundAllocationReverseHeldAndMissingOperatingWallet(t *testing.T) {
	db := setupB2ModelTestDB(t,
		&Option{},
		&AdtySite{},
		&AdtySiteWallet{},
		&AdtySiteWalletLedger{},
		&AdtyFundBatch{},
		&AdtyFundAllocation{},
		&PaymentOrder{},
		&AdtyManualRefund{},
		&AdtyAnomalyDisposition{},
	)

	// 1) Held=100, Settled=60，逆冲 20 后 Held 应为 80、Settled 应为 40（而非 Held 被硬覆写为 40）
	batch := AdtyFundBatch{
		UserId:    301,
		Kind:      AdtyFundBatchKindPrincipal,
		Source:    "legacy",
		Original:  200,
		Remaining: 140,
		Status:    "active",
	}
	require.NoError(t, db.Create(&batch).Error)
	alloc := AdtyFundAllocation{
		UserId:      301,
		BatchId:     batch.Id,
		OperationId: "op:p202:1",
		Seq:         1,
		Kind:        AdtyFundBatchKindPrincipal,
		Source:      "legacy",
		Held:        100,
		Settled:     60,
	}
	require.NoError(t, db.Create(&alloc).Error)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return ReverseSettledAdtyFundAllocationsTx(tx, 301, "op:p202:1", "rev:p202:1", 20)
	}))

	var gotAlloc AdtyFundAllocation
	require.NoError(t, db.First(&gotAlloc, alloc.Id).Error)
	assert.Equal(t, int64(80), gotAlloc.Held)
	assert.Equal(t, int64(40), gotAlloc.Settled)

	var gotBatch AdtyFundBatch
	require.NoError(t, db.First(&gotBatch, batch.Id).Error)
	assert.Equal(t, int64(160), gotBatch.Remaining)

	// 2) 分站处于 active 但缺少 operating 钱包时，客户退款扣款必须报错 fail-closed
	site := AdtySite{Id: 55, Status: AdtySiteStatusActive, Subdomain: "s55"}
	require.NoError(t, db.Create(&site).Error)
	ext := &PaymentOrder{
		TradeNo:     "ORD-MISS-WALLET",
		UserId:      301,
		SiteId:      55,
		CreditQuota: 500000,
	}
	refund := &AdtyManualRefund{RefundId: "RF-MISS-WALLET"}
	err := db.Transaction(func(tx *gorm.DB) error {
		return moveCustomerRefundOperatingTx(tx, ext, refund, 500000, 1, false)
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "operating wallet not found")
}

func TestAdtySiteMigrationPostCommitTokensAndCustomerPATs(t *testing.T) {
	db := setupB2ModelTestDB(t,
		&User{},
		&Token{},
		&UserAccessToken{},
		&AdtySiteStaff{},
		&AdtyTeamMember{},
		&AdtyFundBatch{}, &PaymentOrder{},
	)

	cust := User{Id: 501, Username: "site7_cust", Status: common.UserStatusEnabled, SiteId: 7, AuthVersion: 1}
	staff := User{Id: 502, Username: "site7_staff", Status: common.UserStatusEnabled, SiteId: 0, StaffSiteId: 7, AuthVersion: 1}
	other := User{Id: 503, Username: "main_other", Status: common.UserStatusEnabled, SiteId: 0, AuthVersion: 1}
	require.NoError(t, db.Create(&cust).Error)
	require.NoError(t, db.Create(&staff).Error)
	require.NoError(t, db.Create(&other).Error)

	require.NoError(t, db.Create(&Token{Id: 601, UserId: cust.Id, Key: "sk-cust-key-1", Name: "cust-key", Status: common.TokenStatusEnabled}).Error)
	require.NoError(t, db.Create(&Token{Id: 602, UserId: staff.Id, Key: "sk-staff-key-1", Name: "staff-key", Status: common.TokenStatusEnabled}).Error)
	require.NoError(t, db.Create(&Token{Id: 603, UserId: other.Id, Key: "sk-other-key-1", Name: "other-key", Status: common.TokenStatusEnabled}).Error)

	require.NoError(t, db.Create(&UserAccessToken{UserId: cust.Id, Name: "cust-pat", TokenHint: "pat_c1", TokenHash: "hash-cust-pat-1", Scopes: `["read"]`}).Error)
	require.NoError(t, db.Create(&UserAccessToken{UserId: staff.Id, Name: "staff-pat", TokenHint: "pat_s1", TokenHash: "hash-staff-pat-1", Scopes: `["read"]`}).Error)
	require.NoError(t, db.Create(&UserAccessToken{UserId: other.Id, Name: "other-pat", TokenHint: "pat_o1", TokenHash: "hash-other-pat-1", Scopes: `["read"]`}).Error)

	// Enable RedisEnabled flag with nil RDB? Keep RedisEnabled=false for SQLite unit test,
	// and verify the returned tokens slice carries both revoked keys for post-commit invalidation.
	for _, order := range []PaymentOrder{
		{TradeNo: "site-order", SiteId: 7, UserId: cust.Id},
		{TradeNo: "other-site", SiteId: 8, UserId: cust.Id},
		{TradeNo: "other-user", SiteId: 7, UserId: other.Id},
		{TradeNo: "team-order", SiteId: 7, UserId: cust.Id, TeamId: 9},
		{TradeNo: "team-business", SiteId: 7, UserId: cust.Id, Business: AdtyBusinessTeamTopup},
		{TradeNo: "owner-margin", SiteId: 7, UserId: cust.Id, Business: AdtyBusinessOwnerMarginTopup},
		{TradeNo: "margin-voucher", SiteId: 7, UserId: cust.Id, Provider: AdtyVoucherProvider, Method: AdtyVoucherPurposeSiteMargin},
	} {
		require.NoError(t, db.Create(&order).Error)
	}
	for _, source := range []string{"site-order", "other-site", "other-user", "team-order", "team-business", "owner-margin", "margin-voucher", "missing"} {
		require.NoError(t, db.Create(&AdtyFundBatch{UserId: cust.Id, Kind: AdtyFundBatchKindPrincipal, Source: source, Remaining: 21}).Error)
	}
	require.NoError(t, db.Create(&AdtyFundBatch{UserId: cust.Id, Kind: AdtyFundBatchKindBonus, Source: "site-order", Remaining: 15}).Error)
	var movedPrincipal int64
	var movedIDs []int
	var revokedTokens []Token
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		movedIDs, movedPrincipal, revokedTokens, err = AdtySetUsersSiteWithMovedPrincipalTx(tx, 7, 0)
		return err
	}))
	require.EqualValues(t, 21, movedPrincipal)
	var migrated []AdtyFundBatch
	require.NoError(t, db.Where("site_id = 0").Find(&migrated).Error)
	require.Len(t, migrated, 1)
	require.Equal(t, "site-order", migrated[0].Source)
	require.Equal(t, AdtyFundBatchKindPrincipal, migrated[0].Kind)
	var untouched int64
	require.NoError(t, db.Model(&AdtyFundBatch{}).Where("site_id IS NULL").Count(&untouched).Error)
	require.EqualValues(t, 8, untouched)
	assert.Equal(t, []int{cust.Id}, movedIDs)
	revokedKeys := make([]string, 0, len(revokedTokens))
	for _, tok := range revokedTokens {
		revokedKeys = append(revokedKeys, tok.Key)
	}
	assert.ElementsMatch(t, []string{"sk-cust-key-1", "sk-staff-key-1"}, revokedKeys)
	require.NoError(t, AdtyInvalidateTokensCache(revokedTokens))

	// Both customer and staff PATs must be deleted; unrelated user PAT must remain intact.
	var custPATs, staffPATs, otherPATs int64
	require.NoError(t, db.Model(&UserAccessToken{}).Where("user_id = ?", cust.Id).Count(&custPATs).Error)
	require.NoError(t, db.Model(&UserAccessToken{}).Where("user_id = ?", staff.Id).Count(&staffPATs).Error)
	require.NoError(t, db.Model(&UserAccessToken{}).Where("user_id = ?", other.Id).Count(&otherPATs).Error)
	assert.Zero(t, custPATs, "migrated customer PATs must be revoked on site close")
	assert.Zero(t, staffPATs, "closing subsite staff PATs must be revoked on site close")
	assert.Equal(t, int64(1), otherPATs, "unrelated user PATs must not be touched")

	// Migrated customer API tokens and staff API tokens are soft-deleted.
	var activeMovedTokens int64
	require.NoError(t, db.Model(&Token{}).Where("user_id IN ?", []int{cust.Id, staff.Id}).Count(&activeMovedTokens).Error)
	assert.Zero(t, activeMovedTokens)
}

func TestAdtyBusinessLocationFixedShanghai(t *testing.T) {
	db := setupB2ModelTestDB(t, &Option{})
	require.NoError(t, db.Create(&Option{Key: "adty.business_timezone", Value: "America/New_York"}).Error)

	locStrict, err := AdtyBusinessLocationStrict(db)
	require.NoError(t, err)
	require.NotNil(t, locStrict)
	loc := AdtyBusinessLocation(db)
	require.NotNil(t, loc)

	probe := time.Date(2026, 6, 15, 16, 30, 0, 0, time.UTC)
	_, offsetStrict := probe.In(locStrict).Zone()
	_, offset := probe.In(loc).Zone()
	assert.Equal(t, 8*3600, offsetStrict, "AdtyBusinessLocationStrict must stay fixed at UTC+8 Asia/Shanghai")
	assert.Equal(t, 8*3600, offset, "AdtyBusinessLocation must stay fixed at UTC+8 Asia/Shanghai")
	assert.Equal(t, "Asia/Shanghai", locStrict.String())
	assert.Equal(t, "2026-06-16 00:30:00", probe.In(loc).Format("2006-01-02 15:04:05"))
}

func TestTicketNumberUsesShanghaiYear(t *testing.T) {
	previousLocal := time.Local
	time.Local = time.FixedZone("test-server", -5*3600)
	t.Cleanup(func() { time.Local = previousLocal })
	for _, tc := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 12, 31, 15, 59, 59, 0, time.UTC), "TK2026-000042"},
		{time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC), "TK2027-000042"},
	} {
		assert.Equal(t, tc.want, FormatAdtyTicketNo(42, tc.at.Unix()))
	}
}
