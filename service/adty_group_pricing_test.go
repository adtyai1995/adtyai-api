package service

import (
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestResolveAdtySiteMarkupForGroupFallsBackAndOverrides(t *testing.T) {
	prices := []model.AdtySitePrice{
		{Id: 1, UserId: 0, Group: "", Model: "", Markup: decimal.RequireFromString("1.25")},
		{Id: 2, UserId: 0, GroupEnabled: true, Group: "vip", Model: "", Markup: decimal.RequireFromString("2.5")},
		{Id: 5, Group: "standard", Markup: decimal.NewFromInt(8)},
		// Legacy model/customer rows must not become active in the new resolver.
		{Id: 3, UserId: 7, GroupEnabled: true, Group: "vip", Model: "", Markup: decimal.RequireFromString("9")},
		{Id: 4, UserId: 0, GroupEnabled: true, Group: "vip", Model: "gpt-4", Markup: decimal.RequireFromString("8")},
	}
	require.True(t, ResolveAdtySiteMarkupForGroup(prices, "vip").Equal(decimal.RequireFromString("2.5")))
	require.True(t, ResolveAdtySiteMarkupForGroup(prices, "standard").Equal(decimal.RequireFromString("1.25")))
	require.True(t, ResolveAdtySiteMarkupForGroup(prices, "").Equal(decimal.RequireFromString("1.25")))
}

func TestAdtyTeamGroupRatioBoundsMatchTeamSite(t *testing.T) {
	require.NoError(t, validateAdtyTeamDiscountForSite(0, decimal.RequireFromString("0.85")))
	require.Error(t, validateAdtyTeamDiscountForSite(0, decimal.RequireFromString("1.01")))
	require.NoError(t, validateAdtyTeamDiscountForSite(9, decimal.RequireFromString("2.5")))
	require.ErrorIs(t, validateAdtyTeamDiscountForSite(9, decimal.RequireFromString("0.99")), ErrAdtySubsiteTeamDiscountBelowFloor)
}

func TestSaveAdtyTeamPricingUsesGroupOverrideAndOwnerScope(t *testing.T) {
	db := setupAdtyServiceTestDB(t, &model.User{}, &model.AdtySite{}, &model.AdtyTeam{}, &model.AdtyTeamPriceRule{}, &model.AdtyGroup{})
	require.NoError(t, db.Create(&model.User{Id: 101, Username: "site-owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "vip", Names: model.AdtyLangText{"en": "VIP"}, Descs: model.AdtyLangText{}}).Error)
	site := model.AdtySite{OwnerUserId: 101, Subdomain: "site-101", Status: model.AdtySiteStatusActive}
	otherOwner := model.User{Id: 202, Username: "other-owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&otherOwner).Error)
	otherSite := model.AdtySite{OwnerUserId: otherOwner.Id, Subdomain: "site-202", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&otherSite).Error)
	team := model.AdtyTeam{SiteId: site.Id, Name: "pricing", Discount: decimal.RequireFromString("1.5"), Status: model.AdtyTeamStatusActive}
	require.NoError(t, db.Create(&team).Error)

	groupRatio := decimal.RequireFromString("2.25")
	result, err := SaveAdtyTeamPricing(AdtyTeamPricingInput{
		TeamID:          team.Id,
		ActorID:         site.OwnerUserId,
		SiteID:          site.Id,
		GroupPayRatios:  map[string]decimal.Decimal{"vip": groupRatio},
		ExpectedVersion: 0,
	})
	require.NoError(t, err)
	require.Equal(t, "2.25", result.GroupPayRatios["vip"])
	require.Len(t, result.PricingGroups, 1)
	require.Equal(t, "active", result.SiteStatus)
	before, err := readAdtyTeamPrice(db, team.Id, "vip")
	require.NoError(t, err)
	require.Equal(t, int64(1), before.RuleVersion)
	same := team.Discount
	result, err = SaveAdtyTeamPricing(AdtyTeamPricingInput{TeamID: team.Id, SiteID: site.Id, ActorID: site.OwnerUserId, ExpectedVersion: result.Version, DefaultPayRatio: &same})
	require.NoError(t, err)
	after, err := readAdtyTeamPrice(db, team.Id, "vip")
	require.NoError(t, err)
	require.Equal(t, int64(2), after.PricingVersion)
	require.Equal(t, before.RuleVersion, after.RuleVersion)
	require.Equal(t, before.RuleID, after.RuleID)

	resolved, err := ResolveAdtyTeamPayRatio(team.Id, "vip")
	require.NoError(t, err)
	require.True(t, resolved.Equal(groupRatio))

	defaultRatio := decimal.RequireFromString("1.75")
	_, err = SaveAdtyTeamPricing(AdtyTeamPricingInput{
		TeamID:          team.Id,
		ActorID:         otherSite.OwnerUserId,
		SiteID:          otherSite.Id,
		DefaultPayRatio: &defaultRatio,
		ExpectedVersion: result.Version,
	})
	require.ErrorIs(t, err, ErrAdtyTeamForbidden)
}

func setupGroupPricingPG18(t *testing.T) (*gorm.DB, model.AdtySite, model.AdtyTeam) {
	t.Helper()
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyGroup{}, &model.AdtyTeamPriceRule{}))
	root := model.User{Id: 123, Username: "pricing-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	for _, id := range []string{"vip", "standard", "other"} {
		require.NoError(t, db.Create(&model.AdtyGroup{ID: id, Names: model.AdtyLangText{"en": id}, Descs: model.AdtyLangText{}}).Error)
	}
	cost := decimal.New(8, -1)
	owner := model.User{Id: 222, Username: "pricing-owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "pricing", Status: model.AdtySiteStatusActive, CostFactor: &cost}
	require.NoError(t, db.Create(&site).Error)
	team := model.AdtyTeam{SiteId: site.Id, Name: "pricing", Discount: decimal.New(12, -1), Status: model.AdtyTeamStatusActive}
	require.NoError(t, db.Create(&team).Error)
	require.NoError(t, db.Create(&model.AdtyTeamPriceRule{TeamId: team.Id, Group: "vip", PayRatio: decimal.NewFromInt(2)}).Error)
	require.NoError(t, db.Create(&[]model.AdtySitePrice{
		{SiteId: site.Id, Markup: decimal.NewFromInt(2), Version: 5},
		{SiteId: site.Id, Group: "vip", GroupEnabled: true, Markup: decimal.New(12, -1), Version: 17},
	}).Error)
	return db, site, team
}

func TestGroupPricingPG18EffectiveAuditAndMail(t *testing.T) {
	db, site, _ := setupGroupPricingPG18(t)
	patch := AdtySitePricingInput{SiteId: site.Id, ActorId: site.OwnerUserId, ExpectedVersion: 17, GroupMarkups: map[string]decimal.Decimal{"vip": decimal.Zero}}
	_, err := SaveAdtySitePricing(patch)
	require.ErrorIs(t, err, ErrAdtySiteMailNotConfigured)
	prices, version, groups, err := LoadAdtyOwnerPricing(&site)
	require.NoError(t, err)
	require.Len(t, groups, 3)
	require.Equal(t, int64(17), version)
	require.Equal(t, "1.2", ResolveAdtySiteMarkupForGroup(prices, "vip").String())
	patch.GroupMarkups["vip"] = decimal.New(11, -1)
	_, err = SaveAdtySitePricing(patch)
	require.NoError(t, err)
	require.NoError(t, model.SaveAdtySiteMailConfigRowTx(db, model.AdtySiteMailConfig{SiteId: site.Id, Provider: model.AdtySiteMailProviderSMTP, SMTPServer: "mail.invalid", SMTPFrom: "site@example.invalid"}))
	patch.ExpectedVersion = 18
	nextDefault := decimal.New(17, -1)
	patch.DefaultMarkup = &nextDefault
	patch.GroupMarkups["vip"] = decimal.Zero
	result, err := SaveAdtySitePricing(patch)
	require.NoError(t, err)
	require.Len(t, result.Raised, 1)
	require.Equal(t, "vip", result.Raised[0].Group)
	require.Equal(t, "1.7", result.Raised[0].Markup.String())
	history, _, err := ListAdtySitePricingHistory(site.Id, 0, 0, 10)
	require.NoError(t, err)
	changes := map[int64]string{}
	for _, rev := range history {
		if rev.Group == "vip" {
			changes[rev.Version] = rev.Before + "->" + rev.After
		}
	}
	require.Equal(t, map[int64]string{18: "1.2->1.1", 19: "1.1->1.7"}, changes)
	_, err = SaveAdtySitePricing(patch)
	require.ErrorIs(t, err, ErrAdtySitePricingConflict)
}

func TestGroupPricingPG18NotifyOnlyEffectiveRetailRaises(t *testing.T) {
	db, site, _ := setupGroupPricingPG18(t)
	require.NoError(t, db.Model(&site).Update("allowed_groups", `["vip","standard","other"]`).Error)
	require.NoError(t, db.Create(&model.Option{Key: "GroupRatio", Value: `{"vip":1,"standard":1,"other":0}`}).Error)
	// VIP already has its own price, standard gets an override in the same
	// save, and the only remaining inherited group is free.
	next := decimal.NewFromInt(3)
	patch := AdtySitePricingInput{SiteId: site.Id, ActorId: site.OwnerUserId, ExpectedVersion: 17, DefaultMarkup: &next,
		GroupMarkups: map[string]decimal.Decimal{"standard": decimal.NewFromInt(2)}}
	result, err := SaveAdtySitePricing(patch)
	require.NoError(t, err)
	require.Empty(t, result.Raised)
	require.Equal(t, "2", ResolveAdtySiteMarkupForGroup(result.Prices, "standard").String())
	patch.ExpectedVersion = result.Version
	patch.DefaultMarkup = nil
	patch.GroupMarkups["standard"] = decimal.Zero
	_, err = SaveAdtySitePricing(patch)
	require.ErrorIs(t, err, ErrAdtySiteMailNotConfigured)
	require.NoError(t, model.SaveAdtySiteMailConfigRowTx(db, model.AdtySiteMailConfig{SiteId: site.Id, Provider: model.AdtySiteMailProviderSMTP, SMTPServer: "mail.invalid", SMTPFrom: "price@example.invalid"}))
	result, err = SaveAdtySitePricing(patch)
	require.NoError(t, err)
	require.Len(t, result.Raised, 1)
	require.Equal(t, "standard", result.Raised[0].Group)
	require.Equal(t, "3", result.Raised[0].Markup.String())
	require.NoError(t, db.Model(&site).Update("allowed_groups", `["vip"]`).Error)
	next = decimal.NewFromInt(4)
	result, err = SaveAdtySitePricing(AdtySitePricingInput{SiteId: site.Id, ExpectedVersion: result.Version, DefaultMarkup: &next})
	require.NoError(t, err)
	require.Empty(t, result.Raised)
}

func TestGroupPricingPG18MidjourneyRefundLogUsesFrozenGroup(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.Task{}, &model.Log{}))
	user := model.User{Username: "mj-refund-group", Status: common.UserStatusEnabled, Quota: 1000, UsedQuota: 200, Group: "current"}
	require.NoError(t, db.Create(&user).Error)
	snapshot, err := model.EncodeRequestPriceSnapshot(&model.RequestPriceSnapshot{
		BillingGroup: "original", ModelBasePrice: "1", FinalPrice: "2", GroupRatio: "2", SiteCostFactor: "1",
		SiteMarkupRatio: "0", Currency: "USD", BillingUnit: "request", AcceptedAt: 1, RuleVersion: "platform",
	})
	require.NoError(t, err)
	key := "request:mj-refund-group"
	_, err = model.ReserveBillingOperation(model.BillingOperation{OperationKey: key, UserId: user.Id, PriceSnapshot: snapshot}, 200)
	require.NoError(t, err)
	task := model.Midjourney{UserId: user.Id, MjId: "mj-refund-group", Action: "IMAGINE", Status: "FAILURE", Progress: "100%", Quota: 200, BillingChargePending: true, BillingOperationKey: key, BillingPriceSnapshot: snapshot}
	require.NoError(t, task.Insert())
	_, _, err = model.ApplyBillingSettlement(key)
	require.NoError(t, err)
	task.BillingChargePending = false
	require.True(t, RefundMidjourneyQuota(t.Context(), &task, "Composition failed"))
	var logs []model.Log
	require.NoError(t, db.Where(&model.Log{UserId: user.Id, Group: "original"}).Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, model.LogTypeRefund, logs[0].Type)
	require.Equal(t, 200, logs[0].Quota)
}

func TestGroupPricingPG18AllowlistAndStatus(t *testing.T) {
	db, site, team := setupGroupPricingPG18(t)
	allowed := `["standard"]`
	_, _, err := AdjustAdtySiteWithAuditForActor(site.Id, 123, 0, false, AdtySiteAdjust{AllowedGroups: &allowed, Reason: "restrict"})
	require.NoError(t, err)
	prices, v, groups, err := LoadAdtyOwnerPricing(&site)
	require.NoError(t, err)
	require.Equal(t, int64(18), v)
	require.Len(t, prices, 1)
	require.Len(t, groups, 1)
	require.Equal(t, "standard", groups[0].ID)
	view, err := GetAdtyTeamPricing(team.Id)
	require.NoError(t, err)
	require.Empty(t, view.GroupPayRatios)
	require.Equal(t, int64(1), view.Version)
	require.Equal(t, groups, view.PricingGroups)
	require.Equal(t, "0.8", view.CostFactor)
	detail, err := GetAdtyTeamAdminDetail(team.Id, &site.Id)
	require.NoError(t, err)
	require.Equal(t, view, detail.Pricing)
	wrongSite := site.Id + 1
	_, err = GetAdtyTeamAdminDetail(team.Id, &wrongSite)
	require.Error(t, err)
	ratio := decimal.New(16, -1)
	patch := AdtyTeamPricingInput{TeamID: team.Id, ActorID: 123, ExpectedVersion: 1, GroupPayRatios: map[string]decimal.Decimal{"vip": ratio}}
	_, err = SaveAdtyTeamPricing(patch)
	require.ErrorIs(t, err, model.ErrAdtyGroupNotFound)
	require.NoError(t, db.Create(&model.AdtyTeamPriceRule{TeamId: team.Id, Group: "vip", PayRatio: ratio}).Error)
	patch.GroupPayRatios["vip"] = decimal.Zero
	view, err = SaveAdtyTeamPricing(patch)
	require.NoError(t, err)
	require.Empty(t, view.GroupPayRatios)
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosing).Error)
	for _, scope := range []int{0, site.Id} {
		_, err = SaveAdtyTeamPricing(AdtyTeamPricingInput{TeamID: team.Id, SiteID: scope, ActorID: site.OwnerUserId, ExpectedVersion: view.Version, DefaultPayRatio: &ratio})
		require.ErrorIs(t, err, ErrAdtyTeamForbidden)
	}
	var count int64
	require.NoError(t, db.Model(&model.AuditIntent{}).Where("payload LIKE ?", "%disallowed_removed%").Count(&count).Error)
	require.Equal(t, int64(2), count)
}

func TestGroupPricingPG18KeyScopeAndFreeze(t *testing.T) {
	db, site, team := setupGroupPricingPG18(t)
	enabled := resellerSetting().Enabled
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"adty_reseller_setting.enabled": "true"}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"adty_reseller_setting.enabled": strconv.FormatBool(enabled)}))
	})
	user := createR37SiteCustomer(t, db, site.Id, "pricing-member")
	member := model.AdtyTeamMember{UserId: user.Id, TeamId: team.Id, Status: model.AdtyTeamMemberActive}
	require.NoError(t, db.Create(&member).Error)
	token := model.Token{UserId: user.Id, TeamId: team.Id, TeamKeyStatus: model.AdtyTeamMemberActive, Group: "vip", Key: "test-pricing-vip"}
	require.NoError(t, db.Create(&token).Error)
	InvalidateAdtySiteCache()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/api/pricing", nil)
	c.Set("id", user.Id)
	ratios := map[string]float64{"vip": 3, "other": 2}
	quotes, err := AdtyDisplayPricing(c, site.Id, ratios, []model.Pricing{{}})
	require.NoError(t, err)
	require.Equal(t, "personal", quotes.PriceScope)
	require.Equal(t, 2.88, ratios["vip"])
	require.Equal(t, ratios, quotes.Models[0].GroupRatio)
	require.Equal(t, 4.8, quotes.TeamGroupRatio["vip"])
	require.Equal(t, 1.92, quotes.TeamGroupRatio["other"])
	personal, _ := AdtyApplySiteMarkupDecimal(c, user.Id, token.Group, decimal.NewFromInt(3), "m")
	require.Equal(t, "2.88", personal.String())
	c.Set(string(constant.ContextKeyTokenId), token.Id)
	billed, k := AdtyApplySiteMarkupDecimal(c, user.Id, token.Group, decimal.NewFromInt(3), "m")
	require.False(t, AdtyTeamPriceBlocked(c))
	require.Equal(t, "4.8", billed.String())
	require.Equal(t, "2", k.String())
	info := &relaycommon.RelayInfo{UsingGroup: "vip", OriginModelName: "m"}
	info.PriceData.ModelRatio = 1
	AdtyFreezeRequestPriceSnapshot(c, info)
	snap := AdtyFrozenPriceSnapshot(c)
	require.NotNil(t, snap)
	require.Equal(t, "1.2", snap.RetailMarkupK)
	require.Equal(t, "2", snap.StoredMarkupK)
	require.Equal(t, "2", snap.TeamPayRatio)
	require.Equal(t, "group", snap.TeamPriceSource)
	require.Contains(t, snap.RuleVersion, ":v0:group:row:")
	require.Equal(t, "2.88", snap.SellPrice)
	require.Equal(t, "4.8", snap.FinalPrice)
	require.NoError(t, db.Model(&member).Update("independent_employee", true).Error)
	ratios = map[string]float64{"vip": 3}
	quotes, err = AdtyDisplayPricing(c, site.Id, ratios, []model.Pricing{{}})
	require.NoError(t, err)
	require.Equal(t, "team", quotes.PriceScope)
	require.Nil(t, quotes.TeamGroupRatio)
	require.Equal(t, 4.8, quotes.Models[0].GroupRatio["vip"])
	next := decimal.New(18, -1)
	_, err = SaveAdtyTeamPricing(AdtyTeamPricingInput{TeamID: team.Id, DefaultPayRatio: &next, GroupPayRatios: map[string]decimal.Decimal{"vip": decimal.Zero}})
	require.NoError(t, err)
	again, _ := AdtyApplySiteMarkupDecimal(c, user.Id, token.Group, decimal.NewFromInt(3), "m")
	require.Equal(t, "4.8", again.String())
	task := &model.Task{}
	task.PrivateData.BillingContext = &model.TaskBillingContext{}
	AdtyStampTaskSiteBilling(c, task.PrivateData.BillingContext)
	frozen, ok := adtyTaskRecalcGroupRatioDecimal(task)
	require.True(t, ok)
	require.Equal(t, "4.8", frozen.String())
	task.PrivateData.BillingContext.PriceSnapshot = nil
	_, ok = adtyTaskRecalcGroupRatioDecimal(task)
	require.False(t, ok)
	task.PrivateData.BillingContext.GroupRatio = 2.75
	old, ok := adtyTaskRecalcGroupRatioDecimal(task)
	require.True(t, ok)
	require.Equal(t, "2.75", old.String())
}

func TestGroupPricingPG18TeamReadNeverCombinesPricingRevisions(t *testing.T) {
	db, _, team := setupGroupPricingPG18(t)
	onePointTwo := decimal.New(12, -1)
	require.NoError(t, db.Model(&team).Update("discount", onePointTwo).Error)
	start := make(chan struct{})
	done := make(chan struct{})
	observed := make(chan string, 1)
	var readers sync.WaitGroup
	readers.Add(1)
	go func() {
		defer readers.Done()
		<-start
		for {
			value, err := ResolveAdtyTeamPayRatio(team.Id, "vip")
			if err != nil {
				select {
				case observed <- "error: " + err.Error():
				default:
				}
				return
			}
			if !value.Equal(decimal.NewFromInt(2)) && !value.Equal(decimal.New(18, -1)) {
				select {
				case observed <- value.String():
				default:
				}
				return
			}
			select {
			case <-done:
				return
			default:
			}
		}
	}()
	close(start)
	stop := sync.OnceFunc(func() { close(done); readers.Wait() })
	defer stop()
	version := int64(0)
	for i := 0; i < 60; i++ {
		next := decimal.New(18, -1)
		groups := map[string]decimal.Decimal{"vip": decimal.Zero}
		if i%2 == 1 {
			next = onePointTwo
			groups["vip"] = decimal.NewFromInt(2)
		}
		result, err := SaveAdtyTeamPricing(AdtyTeamPricingInput{TeamID: team.Id, DefaultPayRatio: &next, GroupPayRatios: groups, ExpectedVersion: version})
		require.NoError(t, err)
		version = result.Version
	}
	stop()
	select {
	case value := <-observed:
		t.Fatalf("observed an uncommitted team price combination: %s", value)
	default:
	}
}

func TestGroupPricingPG18BindBetweenQuoteAndReserve(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.Task{}, &model.AdtyTeamPriceRule{}))
	oldReserve, oldSettle := model.AdtyTeamReserveHook, model.AdtyTeamSettleHook
	model.AdtyTeamReserveHook, model.AdtyTeamSettleHook = reserveAdtyTeamQuotaHook, settleAdtyTeamQuotaHook
	t.Cleanup(func() { model.AdtyTeamReserveHook, model.AdtyTeamSettleHook = oldReserve, oldSettle })
	user := model.User{Username: "pricing-owner-key", Status: common.UserStatusEnabled, Quota: 1000}
	require.NoError(t, db.Create(&user).Error)
	team := model.AdtyTeam{Name: "pricing-team", LeaderUserId: user.Id, Status: model.AdtyTeamStatusActive, SharedQuota: 1000, Discount: decimal.New(8, -1)}
	require.NoError(t, db.Create(&team).Error)
	require.NoError(t, db.Create(&model.AdtyTeamMember{TeamId: team.Id, UserId: user.Id, Status: model.AdtyTeamMemberActive, Role: model.AdtyTeamRoleLeader}).Error)
	require.NoError(t, db.Create(&model.AdtyTeamPriceRule{TeamId: team.Id, Group: "vip", PayRatio: decimal.New(5, -1)}).Error)
	token := model.Token{UserId: user.Id, Key: "test-price-binding", Group: "vip", Status: common.TokenStatusEnabled, UnlimitedQuota: true, ExpiredTime: -1}
	require.NoError(t, db.Create(&token).Error)
	quote := func(id string) (model.BillingOperation, int) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set(string(constant.ContextKeyTokenId), token.Id)
		billed, _ := AdtyApplySiteMarkupDecimal(c, user.Id, "vip", decimal.NewFromInt(2), "m")
		require.False(t, AdtyTeamPriceBlocked(c))
		info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenUnlimited: true, UsingGroup: "vip", OriginModelName: "m"}
		info.PriceData.ModelRatio = 1
		AdtyFreezeRequestPriceSnapshot(c, info)
		session := &BillingSession{operationKey: "request:" + id, relayInfo: info, requestContext: c}
		spec := session.durableSpec()
		require.NotEmpty(t, spec.PriceSnapshot)
		return spec, common.QuotaFromDecimal(billed.Mul(decimal.NewFromInt(100)))
	}
	// Force the interleaving at the exact boundary between quoting and the wallet transaction.
	stale, amount := quote("bind-stale")
	require.Equal(t, 200, amount)
	require.NoError(t, BindAdtyTeamKey(user.Id, token.Id, team.Id))
	_, err := model.ReserveBillingOperationChecked(stale, amount, true)
	require.ErrorIs(t, err, model.ErrBillingOperationConflict)
	var count int64
	require.NoError(t, db.Model(&model.BillingOperation{}).Where("operation_key = ?", stale.OperationKey).Count(&count).Error)
	require.Zero(t, count)
	fresh, amount := quote("team-paid")
	require.Equal(t, 100, amount)
	require.NoError(t, db.Model(&token).Update("group", "other").Error)
	_, err = model.ReserveBillingOperationChecked(fresh, amount, true)
	require.ErrorIs(t, err, model.ErrBillingOperationConflict)
	require.NoError(t, db.Model(&token).Update("group", "vip").Error)
	for _, key := range []string{"team-paid", "team-refund"} {
		spec, quota := quote(key)
		row, err := model.ReserveBillingOperationChecked(spec, quota, true)
		require.NoError(t, err)
		require.Equal(t, team.Id, row.PayerTeamId)
		require.Equal(t, model.BillingPayerTeam, row.PayerKind)
		require.NoError(t, db.First(&team, team.Id).Error)
		if key == "team-paid" {
			require.Equal(t, int64(900), team.SharedQuota)
		} else {
			require.Equal(t, int64(840), team.SharedQuota)
		}
		target := 60
		if key == "team-refund" {
			target = 0
		}
		require.NoError(t, model.QueueBillingSettlement(spec.OperationKey, target, target == 0))
		_, _, err = model.ApplyBillingSettlement(spec.OperationKey)
		require.NoError(t, err)
		require.NoError(t, db.First(&team, team.Id).Error)
		require.Equal(t, int64(940), team.SharedQuota)
		require.NoError(t, db.First(&user, user.Id).Error)
		require.Equal(t, 1000, user.Quota)
	}
}

func TestGroupPricingPG18FreshSupplyAndOptionalTeamQuote(t *testing.T) {
	db, site, team := setupGroupPricingPG18(t)
	enabled := resellerSetting().Enabled
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"adty_reseller_setting.enabled": "true"}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"adty_reseller_setting.enabled": strconv.FormatBool(enabled)}))
	})
	user := createR37SiteCustomer(t, db, site.Id, "fresh-price")
	member := model.AdtyTeamMember{TeamId: team.Id, UserId: user.Id, Status: model.AdtyTeamMemberActive}
	require.NoError(t, db.Create(&member).Error)
	token := model.Token{UserId: user.Id, TeamId: team.Id, TeamKeyStatus: model.AdtyTeamMemberActive, Group: "vip", Key: "test-fresh-price"}
	require.NoError(t, db.Create(&token).Error)
	InvalidateAdtySiteCache()
	require.Equal(t, "0.8", AdtySiteById(site.Id).CostFactor.String())
	require.NoError(t, db.Model(&site).Update("cost_factor", decimal.New(9, -1)).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("id", user.Id)
	ratios := map[string]float64{"vip": 3}
	quotes, err := AdtyDisplayPricing(c, site.Id, ratios, nil)
	require.NoError(t, err)
	require.Equal(t, 3.24, ratios["vip"])
	require.Equal(t, 5.4, quotes.TeamGroupRatio["vip"])
	personal, _ := AdtyApplySiteMarkupDecimal(c, user.Id, "vip", decimal.NewFromInt(3), "m")
	require.Equal(t, "3.24", personal.String())
	c.Set(string(constant.ContextKeyTokenId), token.Id)
	billed, _ := AdtyApplySiteMarkupDecimal(c, user.Id, "vip", decimal.NewFromInt(3), "m")
	require.Equal(t, "5.4", billed.String())
	factors, ok := adtyPriceFactorsFromContext(c)
	require.True(t, ok)
	require.Equal(t, "3.24", factors.SellPrice.String())
	require.Equal(t, "2.7", factors.SupplyPrice.String())
	require.NoError(t, db.Model(&team).Update("discount", decimal.New(2, -1)).Error)
	ratios = map[string]float64{"vip": 3}
	quotes, err = AdtyDisplayPricing(c, site.Id, ratios, nil)
	require.NoError(t, err)
	require.Equal(t, 3.24, ratios["vip"])
	require.Nil(t, quotes.TeamGroupRatio)
	require.True(t, quotes.TeamPriceUnavailable)
	require.NoError(t, db.Model(&member).Update("independent_employee", true).Error)
	_, err = AdtyDisplayPricing(c, site.Id, map[string]float64{"vip": 3}, nil)
	require.ErrorIs(t, err, ErrAdtyTeamInvalid)
}

func TestGroupPricingPG18ScheduledRetail(t *testing.T) {
	db, site, _ := setupGroupPricingPG18(t)
	const due = 1700000123
	require.NoError(t, db.Model(&model.AdtySitePrice{}).Where("site_id = ?", site.Id).Updates(map[string]any{"pending_markup": 3, "pending_at": due}).Error)
	require.NoError(t, db.Create(&model.AdtySitePrice{SiteId: site.Id, Model: "retired", Markup: decimal.NewFromInt(1), PendingMarkup: decimal.NewFromInt(5), PendingAt: due}).Error)
	apply := func(now int64, want int64) {
		n, err := ApplyDueAdtyRetailPrices(now)
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	apply(due-1, 0)
	_, err := SaveAdtySitePricing(AdtySitePricingInput{SiteId: site.Id, ExpectedVersion: 17, GroupMarkups: map[string]decimal.Decimal{"vip": decimal.New(11, -1)}, Now: due - 1})
	require.NoError(t, err)
	apply(due, 1)
	apply(due+1, 0)
	prices, version, _, err := LoadAdtyOwnerPricing(&site)
	require.NoError(t, err)
	require.EqualValues(t, 19, version)
	require.Equal(t, "1.1", ResolveAdtySiteMarkupForGroup(prices, "vip").String())
	require.Equal(t, "3", ResolveAdtySiteMarkupForGroup(prices, "other").String())
	for _, row := range prices {
		require.Zero(t, row.PendingAt)
		require.True(t, row.PendingMarkup.IsZero())
	}
	history, _, err := ListAdtySitePricingHistory(site.Id, 0, 0, 10)
	require.NoError(t, err)
	var activations int
	for _, row := range history {
		if row.Action == "activated" {
			activations++
			require.Equal(t, "2", row.Before)
			require.Equal(t, "3", row.After)
		}
	}
	require.Equal(t, 1, activations)
}

func TestGroupPricingPG18MigrationMail(t *testing.T) {
	db, site, _ := setupGroupPricingPG18(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	user := createR37SiteCustomer(t, db, site.Id, "migration-price")
	require.NoError(t, db.Create(&model.Token{UserId: user.Id, Group: "vip", Key: "migration-pricing", Status: common.TokenStatusEnabled, ExpiredTime: -1}).Error)
	require.NoError(t, db.Model(&user).Update("email", "pricing@example.invalid").Error)
	require.NoError(t, db.Create(&model.Option{Key: "GroupRatio", Value: `{"vip":1,"standard":1,"other":1}`}).Error)
	// A higher source override replaces the destination's inherited price.
	require.NoError(t, db.Model(&model.AdtySitePrice{}).Where(`"group" = ?`, "vip").Update("markup", 3).Error)
	original := AdtySendSiteEmailAsync
	t.Cleanup(func() { AdtySendSiteEmailAsync = original })
	var mails int
	AdtySendSiteEmailAsync = func(_ *model.AdtySite, _, receiver, content string) {
		require.Equal(t, "pricing@example.invalid", receiver)
		require.Contains(t, content, "other")
		var moved model.AdtySitePrice
		require.NoError(t, db.Where(`site_id = ? AND "group" = ?`, site.Id, "other").First(&moved).Error)
		require.Equal(t, "3", moved.Markup.String())
		mails++
	}
	_, err := MigrateAdtyGroup("vip", "other", 123)
	require.ErrorIs(t, err, ErrAdtySiteMailNotConfigured)
	require.Zero(t, mails)
	require.NoError(t, model.SaveAdtySiteMailConfigRowTx(db, model.AdtySiteMailConfig{SiteId: site.Id, Provider: model.AdtySiteMailProviderSMTP, SMTPServer: "mail.invalid", SMTPFrom: "price@example.invalid"}))
	moved, err := MigrateAdtyGroup("vip", "other", 123)
	require.NoError(t, err)
	require.Len(t, moved.RetailRaises, 1)
	require.True(t, moved.RetailRaises[0].TargetRaised)
	require.False(t, moved.RetailRaises[0].SourceRaised)
	require.Equal(t, 1, mails)
	var movedKey model.Token
	require.NoError(t, db.Where("user_id = ?", user.Id).First(&movedKey).Error)
	require.Equal(t, "other", movedKey.Group)
}

func TestGroupPricingPG18MigrationBaseOnly(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyGroup{}, &model.Channel{}, &model.Ability{}))
	for _, id := range []string{"source", "dest"} {
		require.NoError(t, db.Create(&model.AdtyGroup{ID: id, Names: model.AdtyLangText{"en": id}, Descs: model.AdtyLangText{}}).Error)
	}
	require.NoError(t, db.Create(&model.Option{Key: "GroupRatio", Value: `{"source":1,"dest":2}`}).Error)
	_, site := createR37SiteWithOwner(t, db, "source-only")
	_, other := createR37SiteWithOwner(t, db, "unrelated")
	user := createR37SiteCustomer(t, db, site.Id, "base-only")
	token := model.Token{UserId: user.Id, Group: "source", Key: "migration-base", Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, db.Create(&token).Error)
	_, err := model.MigrateAdtyGroup("source", "dest", 123)
	require.ErrorIs(t, err, ErrAdtySiteMailNotConfigured)
	require.NoError(t, db.First(&token, token.Id).Error)
	require.Equal(t, "source", token.Group)
	require.NoError(t, model.SaveAdtySiteMailConfigRowTx(db, model.AdtySiteMailConfig{SiteId: site.Id, Provider: model.AdtySiteMailProviderSMTP, SMTPServer: "mail.invalid", SMTPFrom: "price@example.invalid"}))
	moved, err := model.MigrateAdtyGroup("source", "dest", 123)
	require.NoError(t, err)
	require.Len(t, moved.RetailRaises, 1)
	require.True(t, moved.RetailRaises[0].SourceRaised)
	require.NotEqual(t, other.Id, moved.RetailRaises[0].SiteID)
}
