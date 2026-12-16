package service

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound2P2_TranslationRejectsUntouchedChineseAndTelegramGateZeroRows(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.Option{}, &model.AdtyOutboxDelivery{}, &model.AdtyTelegramBinding{}, &model.AdtyTelegramBot{}, &model.User{})
	// R2-P2-19: Untouched Chinese output must be rejected by adtyTranslationKeepsFactsWithDB.
	assert.False(t, adtyTranslationKeepsFactsWithDB(db, "系统维护通知", "系统维护通知"))
	assert.False(t, adtyTranslationKeepsFactsWithDB(db, "系统维护通知", "Maintenance 维护"))
	assert.False(t, adtyTranslationKeepsFactsWithDB(db, "系统维护通知", "12345"))
	assert.True(t, adtyTranslationKeepsFactsWithDB(db, "系统维护通知 10%", "System maintenance notice 10%"))

	// R2-P2-19: ADTY_TELEGRAM_ALLOW_NETWORK=0 writes ZERO telegram outbox rows.
	t.Setenv("ADTY_TELEGRAM_ALLOW_NETWORK", "0")
	oldSender := AdtyTelegramSender
	AdtyTelegramSender = nil
	t.Cleanup(func() { AdtyTelegramSender = oldSender })

	require.NoError(t, QueueAdtyTelegramNotice(1, model.AdtyTelegramPurposeUser, "hello", "ev:r2p2:tg:off"))
	var cnt int64
	require.NoError(t, db.Model(&model.AdtyOutboxDelivery{}).Where("channel = ?", model.AdtyOutboxChannelTelegram).Count(&cnt).Error)
	assert.Equal(t, int64(0), cnt, "no telegram outbox rows may be written when ADTY_TELEGRAM_ALLOW_NETWORK=0")
}

func TestRound2P2_EdgeACMEEmailValidation(t *testing.T) {
	cfg := adty_setting.ResellerSetting{EdgeACMEEmail: "ops@example.com"}
	require.NoError(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_acme_email": "ops@example.com"}))

	for _, bad := range []string{"not-an-email", "ops@example.com\r\nX-Inject: 1", "Name <ops@example.com>", "a b@example.com"} {
		cfg.EdgeACMEEmail = bad
		assert.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_acme_email": bad}), "expected invalid email rejected: %q", bad)
	}
}

func TestRound2P2_PaymentOrderStatusProjectionAndCloseMailTeamNotice(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.PaymentOrder{}, &model.AdtyTeam{}, &model.AdtySite{}, &model.Option{})
	require.NoError(t, db.Create(&model.AdtyTeam{
		Id: 42, SiteId: 88, LeaderUserId: 901, Name: "AlphaTeam",
		Discount: decimal.RequireFromString("1.2"), Status: model.AdtyTeamStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R2_REFUND_1", UserId: 901, TeamId: 42, Provider: model.PaymentProviderAdtyBEpusdt,
		Business: model.AdtyBusinessTeamTopup, Status: "refunded", PayAmount: decimal.NewFromInt(10), PayCurrency: "USDT",
	}).Error)

	// Filtering or searching "refunded" must NOT leak raw refunded status; "closed" must match it!
	rowsRef, totalRef, err := model.ListUserPaymentOrdersFiltered(901, model.AdtyUserTopUpListFilter{Status: "refunded", Limit: 20})
	require.NoError(t, err)
	assert.Equal(t, int64(0), totalRef)
	assert.Empty(t, rowsRef)

	rowsClosed, totalClosed, err := model.ListUserPaymentOrdersFiltered(901, model.AdtyUserTopUpListFilter{Status: "closed", Limit: 20})
	require.NoError(t, err)
	assert.Equal(t, int64(1), totalClosed)
	assert.Len(t, rowsClosed, 1)

	teamRef, teamRefTotal, err := ListAdtyTeamTopupsPage(901, 42, "refunded", 1, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(0), teamRefTotal)
	assert.Empty(t, teamRef)

	teamClosed, teamClosedTotal, err := ListAdtyTeamTopupsPage(901, 42, "closed", 1, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(1), teamClosedTotal)
	assert.Len(t, teamClosed, 1)

	// R2-P2-17: Close migration email includes team leader paragraph when recipient leads an active team on that site.
	site := &model.AdtySite{Id: 88, Subdomain: "teamclose", Status: model.AdtySiteStatusClosing, CloseExecuteAt: time.Now().Unix() + 3600}
	_, body := renderAdtySiteCloseMigrationMail(site, &model.AdtySiteCloseMailRecipient{SiteId: 88, UserId: 901, Username: "leader901"})
	assert.Contains(t, body, "1.0x")
	assert.Contains(t, body, "Team Leader Notice")
}

func TestRound2P2_SiteReferralPolicyReductionPublishesNotification(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteReferralRate{},
		&model.AdtySiteReferralAuditLog{},
		&model.AdtyNotificationPublication{},
		&model.ReferralBinding{},
	)
	capUSD := decimal.NewFromInt(100)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 91, OwnerUserId: 9101, Subdomain: "s91", Status: model.AdtySiteStatusActive,
		MarketingPolicy: model.AdtySiteMarketingPolicy{PendingCoverageCap: &capUSD},
	}).Error)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: 91, Rate: decimal.RequireFromString("0.15"), Enabled: true,
	}))
	lowerRate := "0.10"
	require.NoError(t, SaveAdtyOwnerSiteMarketingWithAudit(91, 9101, AdtySiteMarketingUpdate{Rate: &lowerRate}, "127.0.0.1", "test"))

	var notices []model.AdtyNotificationPublication
	require.NoError(t, db.Where("issuer_site_id = ? AND business = ?", 91, "site_referral_policy_change").Find(&notices).Error)
	assert.Len(t, notices, 1)
	assert.Contains(t, notices[0].Content, "15%")
	assert.Contains(t, notices[0].Content, "10%")
}

func TestRound2P2_OfficialAuditIPPersistedInIntent(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.AuditIntent{}, &model.AuditLog{}, &model.User{})
	require.NoError(t, db.Create(&model.User{Id: 9201, Username: "ip_actor", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	ev, err := appendAdtyOfficialAuditWithIPTx(db, 9201, 0, "legal_consent", "9201", "adty.legal.consent_accepted", "register", "", "203.0.113.42", nil, map[string]any{"ok": true}, model.AuditResultSuccess)
	require.NoError(t, err)
	require.NotNil(t, ev)
	assert.Equal(t, "203.0.113.42", ev.Ip)

	var intent model.AuditIntent
	require.NoError(t, db.Where("event_id = ?", ev.EventId).First(&intent).Error)
	assert.Contains(t, intent.Payload, `"ip":"203.0.113.42"`)
}

func TestTeamRegistrationLegalConsentAuditIsAtomic(t *testing.T) {
	t.Run("employee_registration", func(t *testing.T) {
		db := setupB2ServiceTestDB(t,
			&model.User{},
			&model.Option{},
			&model.AdtyTeam{},
			&model.AdtyTeamMember{},
			&model.AdtyTeamInvite{},
			&model.AdtyAccount{},
			&model.AuditIntent{},
			&model.AuditLog{},
		)
		leader := model.User{
			Username: "team_emp_leader",
			Role:     common.RoleCommonUser,
			Status:   common.UserStatusEnabled,
		}
		require.NoError(t, db.Create(&leader).Error)
		team := model.AdtyTeam{
			SiteId:       0,
			Name:         "Atomic Emp Team",
			LeaderUserId: leader.Id,
			Discount:     decimal.NewFromInt(1),
			Status:       model.AdtyTeamStatusActive,
		}
		require.NoError(t, db.Create(&team).Error)

		const inviteCode = "team-emp-atomic-code-0123456789"
		sum := sha256.Sum256([]byte(inviteCode))
		invite := model.AdtyTeamInvite{
			TeamId:    team.Id,
			SiteId:    0,
			Kind:      model.AdtyTeamInviteKindDirect,
			Purpose:   model.AdtyTeamEmployeeInvitePurpose,
			CodeHash:  hex.EncodeToString(sum[:]),
			CreatedBy: leader.Id,
			ExpiresAt: time.Now().Add(time.Hour).Unix(),
		}
		require.NoError(t, db.Create(&invite).Error)

		// Force the legal consent audit intent write to fail inside the transaction.
		require.NoError(t, db.Exec(`
			CREATE TRIGGER fail_legal_consent_intent
			BEFORE INSERT ON audit_intents
			WHEN instr(NEW.payload, 'adty.legal.consent_accepted') > 0
			BEGIN
				SELECT RAISE(ABORT, 'forced legal consent audit failure');
			END;
		`).Error)

		meta := AdtyTeamClientMeta{IP: "203.0.113.10", AgreementAccepted: true}
		_, err := RegisterAdtyTeamEmployee(inviteCode, "atomic_emp", "StrongTeamPass123!", "Atomic Emp", 0, meta)
		require.Error(t, err)

		var userCount, memberCount, intentCount int64
		require.NoError(t, db.Model(&model.User{}).Where("username = ?", "atomic_emp").Count(&userCount).Error)
		require.NoError(t, db.Model(&model.AdtyTeamMember{}).Count(&memberCount).Error)
		require.NoError(t, db.Model(&model.AuditIntent{}).Count(&intentCount).Error)
		assert.Zero(t, userCount, "failed consent audit must roll back the created employee user")
		assert.Zero(t, memberCount, "failed consent audit must roll back the team membership")
		assert.Zero(t, intentCount, "failed consent audit must roll back all audit intents")

		var reloadedInvite model.AdtyTeamInvite
		require.NoError(t, db.First(&reloadedInvite, invite.Id).Error)
		assert.Zero(t, reloadedInvite.UsedBy, "failed consent audit must preserve the invite code")
		assert.Zero(t, reloadedInvite.UsedAt)

		// Drop the fault trigger and confirm the same invite commits atomically with consent audit.
		require.NoError(t, db.Exec(`DROP TRIGGER fail_legal_consent_intent`).Error)
		view, err := RegisterAdtyTeamEmployee(inviteCode, "atomic_emp", "StrongTeamPass123!", "Atomic Emp", 0, meta)
		require.NoError(t, err)
		require.NotNil(t, view)
		assert.Positive(t, view.UserId)

		var consentIntent model.AuditIntent
		require.NoError(t, db.Where("payload LIKE ?", `%adty.legal.consent_accepted%`).First(&consentIntent).Error)
		var consentLog model.AuditLog
		require.NoError(t, common.UnmarshalJsonStr(consentIntent.Payload, &consentLog))
		assert.Equal(t, "adty.legal.consent_accepted", consentLog.Action)
		assert.Equal(t, "team_employee_registration", consentLog.Reason)
		assert.Equal(t, "203.0.113.10", consentLog.Ip)
		assert.Contains(t, consentLog.AfterValue, `"flow":"team_employee_registration"`)
	})

	t.Run("team_creation_registration", func(t *testing.T) {
		db := setupB2ServiceTestDB(t,
			&model.User{},
			&model.Option{},
			&model.AdtyTeam{},
			&model.AdtyTeamMember{},
			&model.AdtyTeamInvite{},
			&model.AdtyAccount{},
			&model.AuditIntent{},
			&model.AuditLog{},
		)
		root := model.User{
			Username: "team_reg_root",
			Role:     common.RoleRootUser,
			Status:   common.UserStatusEnabled,
		}
		require.NoError(t, db.Create(&root).Error)

		const regCode = "team-reg-atomic-code-0123456789"
		link := model.AdtyTeamInvite{
			SiteId:    0,
			Kind:      model.AdtyTeamInviteKindRegistration,
			CodeHash:  hashAdtyTeamRegistrationCode(regCode),
			CreatedBy: root.Id,
			ExpiresAt: time.Now().Add(time.Hour).Unix(),
		}
		require.NoError(t, db.Create(&link).Error)

		require.NoError(t, db.Exec(`
			CREATE TRIGGER fail_legal_consent_intent
			BEFORE INSERT ON audit_intents
			WHEN instr(NEW.payload, 'adty.legal.consent_accepted') > 0
			BEGIN
				SELECT RAISE(ABORT, 'forced legal consent audit failure');
			END;
		`).Error)

		siteID := 0
		meta := AdtyTeamClientMeta{IP: "203.0.113.20", AgreementAccepted: true}
		_, err := CompleteAdtyTeamRegistration(regCode, "atomic_leader", "StrongTeamPass123!", "Atomic Team", &siteID, meta)
		require.Error(t, err)

		var userCount, teamCount, intentCount int64
		require.NoError(t, db.Model(&model.User{}).Where("username = ?", "atomic_leader").Count(&userCount).Error)
		require.NoError(t, db.Model(&model.AdtyTeam{}).Count(&teamCount).Error)
		require.NoError(t, db.Model(&model.AuditIntent{}).Count(&intentCount).Error)
		assert.Zero(t, userCount, "failed consent audit must roll back the created leader user")
		assert.Zero(t, teamCount, "failed consent audit must roll back the created team")
		assert.Zero(t, intentCount, "failed consent audit must roll back all audit intents")

		var reloadedLink model.AdtyTeamInvite
		require.NoError(t, db.First(&reloadedLink, link.Id).Error)
		assert.Zero(t, reloadedLink.UsedBy, "failed consent audit must preserve the registration link")
		assert.Zero(t, reloadedLink.TeamId)

		require.NoError(t, db.Exec(`DROP TRIGGER fail_legal_consent_intent`).Error)
		created, err := CompleteAdtyTeamRegistration(regCode, "atomic_leader", "StrongTeamPass123!", "Atomic Team", &siteID, meta)
		require.NoError(t, err)
		require.NotNil(t, created)
		assert.Positive(t, created.Team.LeaderUserId)

		var consentIntent model.AuditIntent
		require.NoError(t, db.Where("payload LIKE ?", `%adty.legal.consent_accepted%`).First(&consentIntent).Error)
		var consentLog model.AuditLog
		require.NoError(t, common.UnmarshalJsonStr(consentIntent.Payload, &consentLog))
		assert.Equal(t, "adty.legal.consent_accepted", consentLog.Action)
		assert.Equal(t, "team_registration", consentLog.Reason)
		assert.Equal(t, "203.0.113.20", consentLog.Ip)
		assert.Contains(t, consentLog.AfterValue, `"flow":"team_registration"`)
	})

	t.Run("corrupted_subsite_legal_docs_fail_closed", func(t *testing.T) {
		db := setupB2ServiceTestDB(t, &model.AuditIntent{}, &model.AuditLog{}, &model.User{})
		corruptedSite := &model.AdtySite{
			Id:        77,
			LegalDocs: "{not-valid-json",
		}
		ev, err := adtyAppendLegalConsentAuditWithIPTx(db, "203.0.113.30", 9202, corruptedSite, "register")
		require.Error(t, err)
		assert.Nil(t, ev)
		var count int64
		require.NoError(t, db.Model(&model.AuditIntent{}).Count(&count).Error)
		assert.Zero(t, count)
	})

	t.Run("referral_view_distinguishes_pre_cutover_and_funded", func(t *testing.T) {
		db := setupB2ServiceTestDB(t,
			&model.Option{},
			&model.User{},
			&model.AdtySite{},
			&model.AdtySiteReferralRate{},
			&model.AdtySiteWallet{},
			&model.AdtyCommissionOffset{},
		)
		site := model.AdtySite{
			Id:                       92,
			OwnerUserId:              9205,
			Subdomain:                "s92",
			Status:                   model.AdtySiteStatusActive,
			InviteFundingStartedAtUS: 0,
		}
		require.NoError(t, db.Create(&site).Error)
		require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
			SiteId:  92,
			Rate:    decimal.RequireFromString("0.1"),
			Enabled: true,
		}))
		view, err := LoadAdtyOwnerSiteReferral(site.Id, site.OwnerUserId)
		require.NoError(t, err)
		assert.Equal(t, "ready", view.FundingStatus)
		assert.Equal(t, "pre_cutover", view.FundingMode)
		assert.Zero(t, view.InviteFundingStartedAtUS)

		cutover := time.Now().UnixMicro()
		require.NoError(t, db.Model(&site).Update("invite_funding_started_at_us", cutover).Error)
		view, err = LoadAdtyOwnerSiteReferral(site.Id, site.OwnerUserId)
		require.NoError(t, err)
		assert.Equal(t, "ready", view.FundingStatus)
		assert.Equal(t, "funded", view.FundingMode)
		assert.Equal(t, cutover, view.InviteFundingStartedAtUS)
	})
}

func TestTeamPreConsumeExemptsSiteOperatingShortfallReview(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.Token{},
		&model.Option{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTeamLedger{},
		&model.AdtyBalanceLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyAnomalyDisposition{},
		&model.BillingOperation{},
		&model.BillingOperationMovement{},
		&model.AdtySiteWallet{},
		&model.ReferralBinding{},
		&model.AdtySiteReferralRate{},
		&model.AdtyCommissionOffset{},
	)
	oldReserve := model.AdtyTeamReserveHook
	model.AdtyTeamReserveHook = reserveAdtyTeamQuotaHook
	t.Cleanup(func() { model.AdtyTeamReserveHook = oldReserve })

	site := model.AdtySite{
		Id:          95,
		OwnerUserId: 9501,
		Subdomain:   "s95",
		Status:      model.AdtySiteStatusActive,
	}
	leader := model.User{
		Id:       9502,
		SiteId:   site.Id,
		Username: "team_shortfall_leader",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	member := model.User{
		Id:       9503,
		SiteId:   site.Id,
		Username: "team_shortfall_member",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&leader).Error)
	require.NoError(t, db.Create(&member).Error)

	team := model.AdtyTeam{
		Id:           951,
		SiteId:       site.Id,
		Name:         "Subsite Shortfall Team",
		LeaderUserId: leader.Id,
		SharedQuota:  1000,
		Discount:     decimal.NewFromInt(1),
		Status:       model.AdtyTeamStatusActive,
	}
	require.NoError(t, db.Create(&team).Error)
	require.NoError(t, db.Create(&model.AdtyTeamMember{
		TeamId: team.Id, UserId: leader.Id, Role: model.AdtyTeamRoleLeader, Status: model.AdtyTeamMemberActive,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyTeamMember{
		TeamId: team.Id, UserId: member.Id, Role: model.AdtyTeamRoleMember, Status: model.AdtyTeamMemberActive,
	}).Error)

	token := model.Token{
		UserId:         member.Id,
		TeamId:         team.Id,
		TeamKeyStatus:  model.AdtyTeamMemberActive,
		Key:            "team-shortfall-exempt-key",
		Name:           "team-shortfall-exempt-key",
		Status:         common.TokenStatusEnabled,
		UnlimitedQuota: true,
		ExpiredTime:    -1,
	}
	require.NoError(t, db.Create(&token).Error)

	// Site-level operating_shortfall reviewing must NOT block customer team API pre-consume.
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:   "operating_shortfall",
		Ref:    "site:95:slot:2026121600",
		Status: "reviewing",
		SiteId: site.Id,
	}).Error)

	op, err := model.ReserveBillingOperationChecked(model.BillingOperation{
		OperationKey:   "request:team-shortfall-exempt",
		UserId:         member.Id,
		SiteId:         site.Id,
		TokenId:        token.Id,
		TokenUnlimited: true,
		PayerKind:      model.BillingPayerTeam,
		PayerTeamId:    team.Id,
	}, 120, true)
	require.NoError(t, err)
	require.NotNil(t, op)
	assert.Equal(t, 120, op.ReservedQuota)

	var updatedTeam model.AdtyTeam
	require.NoError(t, db.First(&updatedTeam, team.Id).Error)
	assert.Equal(t, int64(880), updatedTeam.SharedQuota)

	// Account-level reviewing on the team leader must still block team pre-consume.
	leaderAnomaly := model.AdtyAnomalyDisposition{
		Kind:      "operating_shortfall",
		Ref:       "acct:9502",
		Status:    "reviewing",
		SiteId:    site.Id,
		AccountId: leader.Id,
	}
	require.NoError(t, db.Create(&leaderAnomaly).Error)
	_, err = model.ReserveBillingOperationChecked(model.BillingOperation{
		OperationKey:   "request:team-leader-acct-blocked",
		UserId:         member.Id,
		SiteId:         site.Id,
		TokenId:        token.Id,
		TokenUnlimited: true,
		PayerKind:      model.BillingPayerTeam,
		PayerTeamId:    team.Id,
	}, 50, true)
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
	require.NoError(t, db.Model(&leaderAnomaly).Update("status", "closed").Error)

	// Non-shortfall site-level reviewing must still block team pre-consume.
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:   "balance_ledger_gap",
		Ref:    "site:95:gap",
		Status: "reviewing",
		SiteId: site.Id,
	}).Error)
	_, err = model.ReserveBillingOperationChecked(model.BillingOperation{
		OperationKey:   "request:team-site-gap-blocked",
		UserId:         member.Id,
		SiteId:         site.Id,
		TokenId:        token.Id,
		TokenUnlimited: true,
		PayerKind:      model.BillingPayerTeam,
		PayerTeamId:    team.Id,
	}, 50, true)
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	require.NoError(t, db.First(&updatedTeam, team.Id).Error)
	assert.Equal(t, int64(880), updatedTeam.SharedQuota)
}
