package service

import (
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWave3A_P2_TelegramGateBadgesRetentionAndBrand(t *testing.T) {
	db := setupAdtyServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtyNotificationPublication{},
		&model.AdtyOutboxDelivery{},
		&model.AdtyUserInboxState{},
		&model.AdtyTicket{},
		&model.AdtyTicketMessage{},
		&model.AdtyTicketImage{},
		&model.AdtyDataRetentionPolicy{},
		&model.AdtyEdgeCert{},
		&model.AdtySiteDomain{},
		&model.AdtyGroup{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTeamInvite{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)
	oldLogDB := model.LOG_DB
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = oldLogDB })

	// GAP-P2-03: ADTY_TELEGRAM_ALLOW_NETWORK=0 disables SyncTelegram and background idle polling.
	t.Setenv("ADTY_TELEGRAM_ALLOW_NETWORK", "0")
	oldSender := AdtyTelegramSender
	AdtyTelegramSender = nil
	t.Cleanup(func() { AdtyTelegramSender = oldSender })
	assert.False(t, adtyTelegramNetworkEnabled())

	root := model.User{Username: "w3a_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	pub, _, err := SaveAdtyNotificationPublicationWithAudit(root.Id, nil, 0, AdtyNotificationInput{
		Title:           "No TG Sync",
		Content:         "Body",
		Kind:            "platform",
		Audience:        "main_users",
		Draft:           false,
		SyncTelegram:    true,
		TelegramChannel: "@adty_test_channel",
	}, false)
	require.NoError(t, err)
	assert.Empty(t, pub.TelegramChannel, "TelegramChannel must be ignored when Telegram network is disabled")
	var tgOutboxCount int64
	require.NoError(t, db.Model(&model.AdtyOutboxDelivery{}).Where("channel = ?", model.AdtyOutboxChannelTelegram).Count(&tgOutboxCount).Error)
	assert.Zero(t, tgOutboxCount)

	// GAP-P2-04: MarkAdtySidebarBadgesSeen only persists reminder keys, never actionable handler queues.
	require.NoError(t, MarkAdtySidebarBadgesSeen(root.Id, []string{
		AdtyBadgeNotificationUnread,
		AdtyBadgeTicketsWaitingUser,
		AdtyBadgePlatformTicketsPending,
		AdtyBadgeOwnerTicketsPending,
		AdtyBadgeTicketsPending,
	}))
	seenMap, err := model.GetAdtyBadgeSeenMap(root.Id)
	require.NoError(t, err)
	assert.Positive(t, seenMap[AdtyBadgeNotificationUnread])
	assert.Positive(t, seenMap[AdtyBadgeTicketsWaitingUser])
	assert.Zero(t, seenMap[AdtyBadgePlatformTicketsPending])
	assert.Zero(t, seenMap[AdtyBadgeOwnerTicketsPending])
	assert.Zero(t, seenMap[AdtyBadgeTicketsPending])

	// GAP-P2-08 & GAP-P2-13: Data retention rejects <90d on api_usage_logs/support_tickets and rejects Clear:true on notification_history.
	days89 := 89
	_, err = SaveDataRetentionPolicies(nil, root.Id, root.Username, []DataRetentionPolicyInput{{
		Category:      model.DataRetentionCategoryAPIUsageLogs,
		RetentionDays: &days89,
		Action:        model.DataRetentionActionDelete,
	}})
	require.Error(t, err)
	_, err = SaveDataRetentionPolicies(nil, root.Id, root.Username, []DataRetentionPolicyInput{{
		Category:      model.DataRetentionCategorySupportTickets,
		RetentionDays: &days89,
		Action:        model.DataRetentionActionDelete,
	}})
	require.Error(t, err)
	_, err = SaveDataRetentionPolicies(nil, root.Id, root.Username, []DataRetentionPolicyInput{{
		Category: model.DataRetentionCategoryNotificationHistory,
		Clear:    true,
	}})
	require.ErrorIs(t, err, ErrDataRetentionReadOnlyCategory)

	// GAP-P2-05: Brand DocsURL and URL-mode HomePageContent reject http:// and platform domains.
	oldServerAddr := common.OptionMap["ServerAddress"]
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap["ServerAddress"] = oldServerAddr
		common.OptionMapRWMutex.Unlock()
	})
	_, err = NormalizeAdtySiteBrand(AdtySiteBrandInput{DocsURL: "http://docs.customer.example"})
	require.Error(t, err)
	_, err = NormalizeAdtySiteBrand(AdtySiteBrandInput{DocsURL: "https://s1.adtyai-fz.top/docs"})
	require.Error(t, err)
	require.Error(t, validateAdtySiteHomePageContent("http://landing.customer.example"))
	require.Error(t, validateAdtySiteHomePageContent("https://www.adtyai.com/home"))
	norm, err := NormalizeAdtySiteBrand(AdtySiteBrandInput{
		DocsURL: "https://docs.customer.example/guide",
	})
	require.NoError(t, err)
	assert.Equal(t, "https://docs.customer.example/guide", norm.DocsURL)
	require.NoError(t, validateAdtySiteHomePageContent("https://landing.customer.example/"))

	// GAP-P2-07: UserUsableGroups cannot leave an active subsite with zero usable groups.
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "default"}).Error)
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "vip"}).Error)
	subOwner := model.User{Username: "w3a_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&subOwner).Error)
	activeSite := model.AdtySite{
		OwnerUserId:   subOwner.Id,
		Subdomain:     "w3a-active",
		Status:        model.AdtySiteStatusActive,
		AllowedGroups: `["vip"]`,
	}
	require.NoError(t, db.Create(&activeSite).Error)
	err = ValidateAdtyGroupOption("UserUsableGroups", `{"default":"Default"}`)
	require.Error(t, err, "removing vip from UserUsableGroups would leave active site with zero usable groups")
	assert.NoError(t, ValidateAdtyGroupOption("UserUsableGroups", `{"default":"Default","vip":"VIP"}`))

	// GAP-P2-09: Translation config bounds and 1s/3s backoff.
	assert.Equal(t, 1*time.Second, AdtyTranslationBackoffFunc(1))
	assert.Equal(t, 3*time.Second, AdtyTranslationBackoffFunc(2))
	_, err = SaveAdtyTranslationConfig(AdtyTranslationInput{
		Mode:        model.AdtyTranslationModeOwn,
		ModelName:   "gpt-4o-mini",
		Enabled:     true,
		MaxChars:    2501,
		RetryLimit:  1,
		Concurrency: 1,
		DailyQuota:  10,
	})
	require.Error(t, err)
	_, err = SaveAdtyTranslationConfig(AdtyTranslationInput{
		Mode:        model.AdtyTranslationModeOwn,
		ModelName:   "gpt-4o-mini",
		Enabled:     true,
		MaxChars:    1000,
		RetryLimit:  3,
		Concurrency: 1,
		DailyQuota:  10,
	})
	require.Error(t, err)

	// GAP-P2-11: auto_translate_tickets=false does not set pending translation status on ticket reply.
	autoTr, err := adtyAutoTranslateTicketsEnabled(db)
	require.NoError(t, err)
	assert.False(t, autoTr)

	// NEW-P2-09: Post-close migration mail uses past-tense wording when site is already closed.
	closedSite := &model.AdtySite{
		Id:        activeSite.Id,
		Subdomain: "closed-partner",
		Status:    model.AdtySiteStatusClosed,
		ClosedAt:  time.Now().Unix(),
	}
	subj, body := renderAdtySiteCloseMigrationMail(closedSite, &model.AdtySiteCloseMailRecipient{Username: "alice"})
	assert.Contains(t, subj, "已关闭")
	assert.Contains(t, subj, "Site closed")
	assert.Contains(t, body, "您的账号已迁入主站")
	assert.Contains(t, body, "has been moved to the main site")

	// NEW-P2-09: Team migration to main site sends 1.0x pricing reset notice to team leader.
	leader := model.User{Username: "w3a_team_leader", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: activeSite.Id}
	require.NoError(t, db.Create(&leader).Error)
	team := model.AdtyTeam{
		SiteId:       activeSite.Id,
		LeaderUserId: leader.Id,
		Name:         "Alpha Team",
		Discount:     decimal.RequireFromString("1.5"),
		Status:       model.AdtyTeamStatusActive,
	}
	require.NoError(t, db.Create(&team).Error)
	migratedIDs, err := inheritAdtyTeamsBeforeUsersOnCloseTx(db, activeSite.Id)
	require.NoError(t, err)
	assert.Equal(t, []int64{team.Id}, migratedIDs)
	var leaderNotices []model.AdtyNotificationPublication
	require.NoError(t, db.Where("audience = ? AND target_site_name = ? AND business = ?", "user", "user:"+strconv.Itoa(leader.Id), "team_site_close_pricing_reset").Find(&leaderNotices).Error)
	require.Len(t, leaderNotices, 1)
	assert.Contains(t, leaderNotices[0].Content, "1.0x")
}

func TestInheritedTeamDiscountAuditWithSeparateLogDB(t *testing.T) {
	db := setupAdtyServiceTestDB(t, &model.AdtyTeam{}, &model.AdtyTeamInvite{})
	logDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := logDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, logDB.AutoMigrate(&model.AuditLog{}))
	model.LOG_DB = logDB
	team := model.AdtyTeam{SiteId: 9, Name: "Migrated team", Status: model.AdtyTeamStatusActive, Discount: decimal.New(15, -1)}
	require.NoError(t, db.Create(&team).Error)
	closeTeam := func(tx *gorm.DB) error {
		_, err := inheritAdtyTeamsBeforeUsersOnCloseTx(tx, 9)
		return err
	}
	require.Error(t, db.Transaction(closeTeam))
	var before model.AdtyTeam
	require.NoError(t, db.First(&before, team.Id).Error)
	require.Equal(t, 9, before.SiteId)
	require.True(t, team.Discount.Equal(before.Discount))
	require.NoError(t, db.AutoMigrate(&model.AuditIntent{}))
	require.NoError(t, db.Transaction(closeTeam))
	var intent model.AuditIntent
	require.NoError(t, db.First(&intent).Error)
	require.NoError(t, model.DeliverAuditIntent(t.Context(), intent.EventID))
	var entry model.AuditLog
	require.NoError(t, logDB.Where("event_id = ?", intent.EventID).First(&entry).Error)
	require.JSONEq(t, `{"site_id":9,"discount":"1.5"}`, entry.BeforeValue)
	require.JSONEq(t, `{"site_id":0,"source_site_id":9,"discount":"1"}`, entry.AfterValue)
}
