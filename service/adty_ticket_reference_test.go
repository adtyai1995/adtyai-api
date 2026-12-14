package service

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestExpiredSupportTicketCannotEscapeRetentionByReopening(t *testing.T) {
	for _, tc := range []struct {
		name        string
		configured  bool
		closureAge  time.Duration
		updatedAge  time.Duration
		allowReopen bool
	}{
		{"expired closure ignores a recent unrelated update", true, 91 * 24 * time.Hour, time.Hour, false},
		{"recent closure overrides old ticket", true, time.Hour, 100 * 24 * time.Hour, true},
		{"unconfigured retention keeps reopening", false, 100 * 24 * time.Hour, 100 * 24 * time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupAdtyServiceTestDB(t, &model.Option{}, &model.User{}, &model.AdtyTicket{}, &model.AdtyTicketMessage{}, &model.AdtyTicketImage{}, &model.AdtySiteStaff{}, &model.AdtyNotificationPublication{}, &model.AuditIntent{}, &model.AuditLog{})
			if os.Getenv("ADTY_TEST_PG_DSN") != "" {
				db = openIsolatedServicePG18DB(t)
				require.NoError(t, db.AutoMigrate(&model.AdtyTicket{}, &model.AdtyTicketMessage{}, &model.AdtyTicketImage{}, &model.AdtySiteStaff{}, &model.AdtyNotificationPublication{}, &model.AuditIntent{}, &model.AuditLog{}))
				var version int
				require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
				require.Less(t, version, 190000)
				t.Logf("PostgreSQL server_version_num=%d", version)
			}
			if tc.configured {
				days := 90
				require.NoError(t, model.SaveAdtyDataRetentionPoliciesTx(db, map[string]model.AdtyDataRetentionPolicy{
					model.DataRetentionCategorySupportTickets: {RetentionDays: &days, Action: model.DataRetentionActionDelete},
				}))
			}
			user := model.User{Username: "retention_customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&user).Error)
			now := time.Now()
			ticket := model.AdtyTicket{UserId: user.Id, Title: "Synthetic closed ticket", Status: model.AdtyTicketClosed, CreatedAt: now.Add(-100 * 24 * time.Hour).Unix(), UpdatedAt: now.Add(-tc.updatedAge).Unix()}
			require.NoError(t, db.Create(&ticket).Error)
			event := model.AdtyTicketMessage{TicketId: ticket.Id, MessageType: model.AdtyTicketMsgTypeSystemEvent, Action: "status", Detail: model.AdtyTicketClosed, CreatedAt: now.Add(-tc.closureAge).Unix()}
			require.NoError(t, db.Create(&event).Error)
			detail, err := GetAdtyTicket(user.Id, ticket.Id, "personal")
			require.NoError(t, err)
			assert.Equal(t, tc.allowReopen, slices.Contains(detail.Actions, "reopen"), "detail actions follow the same retention cutoff as mutation")
			err = SetAdtyTicketStatusWithKey(user.Id, ticket.Id, "reopen", "", 0, "retention-reopen", event.Id, "personal")
			if tc.allowReopen {
				require.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, ErrAdtyTicketInvalid)
			}
			require.NoError(t, db.First(&ticket, ticket.Id).Error)
			if tc.allowReopen {
				assert.Equal(t, model.AdtyTicketPendingAssignment, ticket.Status)
			} else {
				assert.Equal(t, model.AdtyTicketClosed, ticket.Status, "expired evidence remains eligible for deletion")
			}
		})
	}
}

func TestRetiredTicketReferences(t *testing.T) {
	db := setupAdtyServiceTestDB(t, &model.Option{}, &model.User{}, &model.AdtyTeam{}, &model.AdtyTeamMember{},
		&model.PaymentOrder{}, &model.AdtyManualRefund{}, &model.AdtyTicket{}, &model.AdtyTicketMessage{}, &model.AdtyTicketImage{},
		&model.AdtyNotificationPublication{}, &model.AdtyOutboxDelivery{}, &model.AdtySiteStaff{}, &model.AuditIntent{}, &model.AuditLog{})
	user := model.User{Username: "ticket_customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	team := model.AdtyTeam{LeaderUserId: user.Id, Status: model.AdtyTeamStatusActive}
	require.NoError(t, db.Create(&team).Error)
	member := model.AdtyTeamMember{TeamId: team.Id, UserId: user.Id, Role: model.AdtyTeamRoleLeader, Status: model.AdtyTeamMemberActive}
	require.NoError(t, db.Create(&member).Error)

	for _, tc := range []struct {
		scope, retired, order string
		teamID                int64
	}{
		{"personal", "refund", "topup", 0},
		{"team", "team_refund", "team_order", team.Id},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			ref := tc.scope + "-ref"
			payment := model.PaymentOrder{TradeNo: ref, UserId: user.Id, TeamId: tc.teamID, RefundedAt: 1}
			require.NoError(t, db.Create(&payment).Error)
			actor := adtyTicketActor{User: user, TeamId: tc.teamID, TeamRole: model.AdtyTeamRoleLeader}
			require.NoError(t, validateTicketReference(db, actor, tc.teamID, tc.order, ref))
			history := model.AdtyTicket{Title: "refund question", UserId: user.Id, TeamId: tc.teamID,
				TeamShared: tc.teamID != 0, Status: model.AdtyTicketNew, RelatedKind: tc.retired, RelatedRef: ref}
			require.NoError(t, db.Create(&history).Error)
			body := "I have a refund question about an earlier payment."
			msg := model.AdtyTicketMessage{TicketId: history.Id, AuthorId: user.Id, AuthorRole: "customer", Visibility: model.AdtyTicketVisibilityPublic, Body: body}
			require.NoError(t, db.Create(&msg).Error)
			require.NoError(t, model.CreateAdtyTicketEventTx(db, &model.AdtyTicketEvent{TicketId: history.Id, Action: "create", Detail: tc.retired}))

			_, err := CreateAdtyTicket(user.Id, AdtyTicketInput{Audience: tc.scope, Title: "Billing question", Body: body, RelatedKind: tc.retired, RelatedRef: ref})
			require.ErrorIs(t, err, ErrAdtyTicketInvalid)
			_, err = RelatedOpenAdtyTickets(user.Id, tc.scope, tc.retired, ref)
			require.ErrorIs(t, err, ErrAdtyTicketInvalid)
			matches, err := RelatedOpenAdtyTickets(user.Id, tc.scope, tc.order, ref)
			require.NoError(t, err)
			require.Empty(t, matches)
			found, err := SearchAdtyTicketPageWithFilter(user.Id, AdtyTicketSearchFilter{Search: ref}, 0, 1, 10, tc.scope)
			require.NoError(t, err)
			require.Empty(t, found.Tickets)

			detail, err := GetAdtyTicket(user.Id, history.Id, tc.scope)
			require.NoError(t, err)
			require.Empty(t, detail.Ticket.RelatedKind)
			require.Empty(t, detail.Ticket.RelatedRef)
			require.Equal(t, history.Title, detail.Ticket.Title)
			require.Len(t, detail.Messages, 1)
			require.Equal(t, body, detail.Messages[0].Body)
			require.Len(t, detail.Events, 1)
			require.Empty(t, detail.Events[0].Detail)

			customerText := "想通过客服协商退款 / I have a refund question."
			created, err := CreateAdtyTicket(user.Id, AdtyTicketInput{
				Audience: tc.scope, Title: "充值咨询", Type: "billing", Body: customerText,
			})
			require.NoError(t, err)
			ordinary, err := GetAdtyTicket(user.Id, created.Id, tc.scope)
			require.NoError(t, err)
			require.Len(t, ordinary.Messages, 1)
			require.Equal(t, customerText, ordinary.Messages[0].Body)

			order := model.AdtyTicket{UserId: user.Id, TeamId: tc.teamID, TeamShared: tc.teamID != 0, Status: model.AdtyTicketNew, RelatedKind: tc.order, RelatedRef: ref}
			require.NoError(t, db.Create(&order).Error)
			matches, err = RelatedOpenAdtyTickets(user.Id, tc.scope, tc.order, ref)
			require.NoError(t, err)
			require.Len(t, matches, 1)
			require.Equal(t, order.Id, matches[0].Id)
		})
	}
}

func setupTicketRoutingDB(t *testing.T, extra ...any) *gorm.DB {
	t.Helper()
	tables := []any{&model.Option{}, &model.User{}, &model.AdtySiteStaff{}, &model.AdtyTicket{}, &model.AdtyTicketMessage{},
		&model.AdtyTicketImage{}, &model.AdtyNotificationPublication{}, &model.AuditIntent{}, &model.AuditLog{}}
	if os.Getenv("ADTY_TEST_PG_DSN") == "" {
		return setupAdtyServiceTestDB(t, append(tables, extra...)...)
	}
	db := openIsolatedServicePG18DB(t)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.Less(t, version, 190000)
	require.NoError(t, db.AutoMigrate(extra...))
	return db
}

func setupTicketRequestTeam(t *testing.T, db *gorm.DB) (model.User, model.User, model.AdtyTeam) {
	t.Helper()
	member := model.User{Username: "ticket_member", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	leader := model.User{Username: "ticket_leader", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&member).Error)
	require.NoError(t, db.Create(&leader).Error)
	team := model.AdtyTeam{LeaderUserId: leader.Id, Status: model.AdtyTeamStatusActive}
	require.NoError(t, db.Create(&team).Error)
	require.NoError(t, db.Create(&[]model.AdtyTeamMember{
		{TeamId: team.Id, UserId: member.Id, Role: model.AdtyTeamRoleMember, Status: model.AdtyTeamMemberActive},
		{TeamId: team.Id, UserId: leader.Id, Role: model.AdtyTeamRoleLeader, Status: model.AdtyTeamMemberActive},
	}).Error)
	return member, leader, team
}

func TestAdtyTicketRequestAudienceUsesPayerAtRequestTime(t *testing.T) {
	db := setupTicketRoutingDB(t, &model.Token{}, &model.Log{}, &model.BillingOperation{}, &model.AdtyBalanceLedger{}, &model.AdtyTeam{}, &model.AdtyTeamMember{})
	member, leader, team := setupTicketRequestTeam(t, db)
	list, err := SearchAdtyTicketPageWithFilter(member.Id, AdtyTicketSearchFilter{}, 0, 1, 20, "personal")
	require.NoError(t, err)
	require.Equal(t, team.Id, list.TeamID)
	previous := team.Id + 1
	draft := AdtyTicketInput{Audience: "team", ExpectedTeamID: &previous, Type: "other", Title: "Team A", Body: "Not for team B", Idempotency: "team-draft"}
	_, err = CreateAdtyTicket(member.Id, draft)
	require.ErrorIs(t, err, ErrAdtyTicketInvalid)
	draft.ExpectedTeamID = &list.TeamID
	shared, err := CreateAdtyTicket(member.Id, draft)
	require.NoError(t, err)
	assert.Equal(t, team.Id, shared.TeamId)
	draft.Audience, draft.ExpectedTeamID = "personal", nil
	_, err = CreateAdtyTicket(member.Id, draft)
	require.ErrorIs(t, err, ErrAdtyTicketInvalid)
	const end int64 = 1700000100
	for _, tc := range []struct {
		ref                 string
		bound               int64
		snapshot, operation string
		operationTeamID     int64
		operationSet        bool
		teamLedger          bool
		expected            string
	}{
		{"later", end + 1, "", "", 0, false, false, ""},
		{"in-flight", end - 1, "", "", 0, false, false, ""},
		{"same-second", end - 10, "", "", 0, false, false, ""},
		{"undated", 0, "", "", 0, false, false, ""},
		{"already-bound", end - 11, "", "", 0, false, false, "team"},
		{"archived-personal", end - 11, model.BillingPayerPersonal, "", 0, false, false, "personal"},
		{"archived-team", 0, model.BillingPayerTeam, "", 0, false, false, "team"},
		{"op-personal-conflicts-with-log", end - 11, model.BillingPayerTeam, model.BillingPayerPersonal, 0, true, false, ""},
		{"op-team", 0, "", model.BillingPayerTeam, team.Id, true, false, "team"},
		{"linked-op", end - 11, "", model.BillingPayerPersonal, 0, true, false, "personal"},
		{"empty-kind-team-id", 0, "", "", team.Id, true, false, "team"},
		{"empty-kind-personal-recovered", 0, model.BillingPayerPersonal, "", 0, true, false, "personal"},
		{"empty-kind-zero-unproven", 0, "", "", 0, true, false, ""},
		{"unknown-kind-team-recovered", 0, model.BillingPayerTeam, "unknown", 0, true, false, "team"},
		{"unknown-kind-unproven", 0, "", "unknown", 0, true, false, ""},
		{"team-kind-zero-unproven", 0, "", model.BillingPayerTeam, 0, true, false, ""},
		{"team-kind-zero-ledger-recovered", 0, "", model.BillingPayerTeam, 0, true, true, "team"},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			token := model.Token{UserId: member.Id, Key: tc.ref, TeamId: team.Id, TeamBoundAt: tc.bound}
			require.NoError(t, db.Create(&token).Error)
			other := model.NewLogOther()
			op := model.BillingOperation{OperationKey: "request:" + tc.ref, Kind: "request", UserId: member.Id, TokenId: token.Id}
			if tc.snapshot != "" {
				op.PayerKind = tc.snapshot
				if tc.snapshot == model.BillingPayerTeam {
					op.PayerTeamId = team.Id
				}
				stampRequestUsageOwner(other, &op)
			}
			if tc.operationSet {
				op.PayerKind, op.PayerTeamId = tc.operation, tc.operationTeamID
				if tc.ref == "linked-op" {
					op.OperationKey = "request:original"
					other.SetAdmin("billing_operation_key", op.OperationKey)
				}
				require.NoError(t, db.Create(&op).Error)
			}
			if tc.teamLedger {
				require.NoError(t, db.Create(&model.AdtyBalanceLedger{
					OwnerType: model.AdtyBalanceOwnerTeam, OwnerId: team.Id, OperatorId: member.Id,
					RefId: op.OperationKey, Type: "reserve",
				}).Error)
			}
			require.NoError(t, db.Create(&model.Log{UserId: member.Id, TokenId: token.Id, RequestId: tc.ref,
				CreatedAt: end, UseTime: 10, Type: model.LogTypeConsume, ModelName: "test-model", Other: other.JSONString()}).Error)
			input := AdtyTicketInput{Audience: tc.expected, Type: "api", Title: "Request charge", Body: "Who paid?", RelatedKind: "request", RelatedRef: tc.ref}
			audience, err := AdtyTicketRequestAudience(member.Id, tc.ref)
			if tc.expected == "" {
				require.ErrorIs(t, err, ErrAdtyTicketInvalid)
				_, err = CreateAdtyTicket(member.Id, input)
				require.ErrorIs(t, err, ErrAdtyTicketInvalid)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, audience)
			wrongAudience := "team"
			if tc.expected == "team" {
				wrongAudience = "personal"
			}
			input.Audience = wrongAudience
			_, err = CreateAdtyTicket(member.Id, input)
			require.ErrorIs(t, err, ErrAdtyTicketInvalid)
			input.Audience = tc.expected
			created, err := CreateAdtyTicket(member.Id, input)
			require.NoError(t, err)
			assert.Equal(t, tc.expected == "team", created.TeamShared)
			assert.Equal(t, "test-model", created.RelatedModel)
			leaderAudience, err := AdtyTicketRequestAudience(leader.Id, tc.ref)
			if tc.expected == "team" {
				require.NoError(t, err)
				assert.Equal(t, "team", leaderAudience)
				assert.Equal(t, team.Id, created.TeamId)
			} else {
				require.ErrorIs(t, err, ErrAdtyTicketInvalid)
				assert.Zero(t, created.TeamId)
				_, err = GetAdtyTicket(leader.Id, created.Id, "team")
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			}
		})
	}
	t.Run("personal-movement-recovers-unset-payer", func(t *testing.T) {
		ref := "personal-movement-recovery"
		token := model.Token{UserId: member.Id, Key: ref, TeamId: team.Id}
		require.NoError(t, db.Create(&token).Error)
		op := model.BillingOperation{OperationKey: "request:" + ref, Kind: "request", UserId: member.Id, TokenId: token.Id,
			Movements: model.AdtyJSONSlice[model.BillingOperationMovement]{{OperationKey: "request:" + ref, UserId: member.Id, WalletDelta: -1}}}
		require.NoError(t, db.Create(&op).Error)
		require.NoError(t, db.Create(&model.Log{UserId: member.Id, TokenId: token.Id, RequestId: ref,
			CreatedAt: end, UseTime: 10, Type: model.LogTypeConsume}).Error)
		audience, err := AdtyTicketRequestAudience(member.Id, ref)
		require.NoError(t, err)
		assert.Equal(t, "personal", audience)
	})
}

func TestAdtyTicketRequestAudienceBillingLogs(t *testing.T) {
	db := setupTicketRoutingDB(t, &model.Token{}, &model.Task{}, &model.BillingOperation{}, &model.AdtyBalanceLedger{},
		&model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.PaymentOrder{}, &model.AdtySite{})
	if mainDSN := os.Getenv("ADTY_TEST_PG_DSN"); mainDSN != "" {
		// Prefer the separate log database; a single-DSN run still isolates the two schemas.
		if logDSN := os.Getenv("ADTY_TEST_PG_LOG_DSN"); logDSN != "" {
			t.Setenv("ADTY_TEST_PG_DSN", logDSN)
		}
		logDB := openIsolatedServicePG18DB(t)
		t.Setenv("ADTY_TEST_PG_DSN", mainDSN)
		model.DB, model.LOG_DB = db, logDB
		for name, conn := range map[string]*gorm.DB{"main": db, "log": logDB} {
			var version int
			require.NoError(t, conn.Raw("SHOW server_version_num").Scan(&version).Error)
			require.GreaterOrEqual(t, version, 180000)
			require.Less(t, version, 190000)
			t.Logf("%s PostgreSQL server_version_num=%d", name, version)
		}
	}
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	member, leader, team := setupTicketRequestTeam(t, db)
	const accepted int64 = 1700000000
	token := model.Token{UserId: member.Id, Key: "billing-log-key", TeamId: team.Id, TeamBoundAt: accepted + 10}
	require.NoError(t, db.Create(&token).Error)
	oldHook, oldConsume, oldExport := model.AdtyOnTaskBillingLog, common.LogConsumeEnabled, common.DataExportEnabled
	model.AdtyOnTaskBillingLog, common.LogConsumeEnabled, common.DataExportEnabled = adtyRecordTaskBillingEarning, true, false
	t.Cleanup(func() {
		model.AdtyOnTaskBillingLog, common.LogConsumeEnabled, common.DataExportEnabled = oldHook, oldConsume, oldExport
	})

	for _, tc := range []struct {
		kind    string
		logType int
		payer   string
		teamID  int64
	}{
		{"task", model.LogTypeConsume, model.BillingPayerPersonal, 0},
		{"mj_refund", model.LogTypeRefund, model.BillingPayerTeam, team.Id},
		{"mj_charge", model.LogTypeConsume, model.BillingPayerPersonal, 0},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			snap := &model.RequestPriceSnapshot{SchemaVersion: model.RequestPriceSnapshotVersion, ModelName: "frozen-model",
				ModelBasePrice: "1", GroupRatio: "1", SiteCostFactor: "1", SiteMarkupRatio: "1", FinalPrice: "1",
				Currency: model.RequestPriceCurrencyUSD, BillingUnit: model.BillingUnitPerCall, RuleVersion: "1",
				AcceptedAt: accepted, BillingGroup: "original-group", PayerKind: tc.payer, PayerTeamID: tc.teamID, TeamApplied: tc.teamID > 0}
			price, err := model.EncodeRequestPriceSnapshot(snap)
			require.NoError(t, err)
			root := model.BillingOperation{OperationKey: "request:initial-" + tc.kind, UserId: member.Id, TokenId: token.Id,
				Kind: "request", PayerKind: tc.payer, PayerTeamId: tc.teamID, PriceSnapshot: price}
			task := model.Task{UserId: member.Id, TaskID: "job-" + tc.kind, SubmitTime: accepted,
				PrivateData: model.TaskPrivateData{TokenId: token.Id, BillingContext: &model.TaskBillingContext{PriceSnapshot: snap}}}
			if tc.kind != "task" {
				root.Kind, root.OperationKey = "mj_charge", "mj:initial-"+tc.kind
				task.Platform = constant.TaskPlatformMidjourney
				task.PrivateData.MidjourneyBilling = &model.MidjourneyBillingPrivateData{TokenId: token.Id,
					BillingOperationKey: root.OperationKey, BillingPayerKind: tc.payer, BillingPayerTeamId: tc.teamID, BillingPriceSnapshot: price}
			}
			task.PrivateData.BillingOperationKey = root.OperationKey
			require.NoError(t, db.Create(&task).Error)
			root.ReferenceId = task.ID
			require.NoError(t, db.Create(&root).Error)
			op := root
			if tc.kind != "mj_charge" {
				op.Kind, op.EarningRootKey = tc.kind, root.OperationKey
				op.OperationKey = "task:" + strconv.FormatInt(task.ID, 10) + ":adjust:20"
				if tc.kind == "mj_refund" {
					op.OperationKey = "mj:" + strconv.FormatInt(task.ID, 10) + ":refund"
				}
				require.NoError(t, db.Create(&op).Error)
			}
			if tc.kind == "task" {
				other := taskBillingOther(&task)
				other.SetAdmin("billing_operation_key", op.OperationKey)
				model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{UserId: member.Id, TokenId: token.Id,
					LogType: tc.logType, Quota: 10, Other: other})
			} else {
				op.ReservedQuota, op.AppliedQuota = 10, 10
				recordMidjourneyBillingLog(task.Midjourney(), &op, tc.logType, "")
			}
			var log model.Log
			require.NoError(t, model.LOG_DB.Last(&log).Error)
			require.NotEmpty(t, log.RequestId)
			require.Contains(t, log.Other, op.OperationKey)
			require.Contains(t, log.Other, "request_usage_owner")
			audience, err := AdtyTicketRequestAudience(member.Id, log.RequestId)
			require.NoError(t, err)
			assert.Equal(t, tc.payer, audience)
			input := AdtyTicketInput{Title: "Charge", Body: "Who paid?", RelatedKind: "request", RelatedRef: log.RequestId, Audience: "team"}
			if tc.teamID > 0 {
				input.Audience = "personal"
			}
			_, err = CreateAdtyTicket(member.Id, input)
			require.ErrorIs(t, err, ErrAdtyTicketInvalid)
			input.Audience = audience
			created, err := CreateAdtyTicket(member.Id, input)
			require.NoError(t, err)
			assert.Equal(t, tc.teamID, created.TeamId)
			assert.Equal(t, snap.BillingGroup, created.RelatedGroup)
			assert.Equal(t, snap.ModelName, created.RelatedModel)
			assert.Equal(t, accepted, created.RelatedAt)
			_, err = GetAdtyTicket(leader.Id, created.Id, "team")
			if tc.teamID > 0 {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			}
		})
	}

	t.Run("legacy task uses original billing and never the settlement-time binding", func(t *testing.T) {
		job := model.Task{TaskID: "older-job", UserId: member.Id, SubmitTime: accepted,
			PrivateData: model.TaskPrivateData{TokenId: token.Id, BillingOperationKey: "request:original-payment"}}
		require.NoError(t, db.Create(&job).Error)
		other := taskBillingOther(&job)
		model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{UserId: member.Id, TokenId: token.Id,
			LogType: model.LogTypeConsume, Quota: 5, Other: other})
		var log model.Log
		require.NoError(t, model.LOG_DB.Last(&log).Error)
		require.Contains(t, log.Other, job.TaskID)
		require.Zero(t, log.UseTime)
		for _, id := range []int{member.Id, leader.Id} {
			_, err := AdtyTicketRequestAudience(id, log.RequestId)
			require.ErrorIs(t, err, ErrAdtyTicketInvalid)
		}
		input := AdtyTicketInput{Title: "Adjustment", Body: "Private details", RelatedKind: "request", RelatedRef: log.RequestId, Audience: "team"}
		_, err := CreateAdtyTicket(member.Id, input)
		require.ErrorIs(t, err, ErrAdtyTicketInvalid)
		require.NoError(t, db.Create(&model.BillingOperation{OperationKey: job.PrivateData.BillingOperationKey,
			Kind: "request", ReferenceId: job.ID, TokenId: token.Id, UserId: member.Id, PayerKind: model.BillingPayerPersonal}).Error)
		audience, err := AdtyTicketRequestAudience(member.Id, log.RequestId)
		require.NoError(t, err)
		require.Equal(t, "personal", audience)
		input.Audience = audience
		created, err := CreateAdtyTicket(member.Id, input)
		require.NoError(t, err)
		_, err = GetAdtyTicket(leader.Id, created.Id, "team")
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)

		// A later adjustment claiming a different payer cannot override the original operation.
		adjustment := model.BillingOperation{OperationKey: "task:late-adjustment", Kind: "task", ReferenceId: job.ID,
			EarningRootKey: job.PrivateData.BillingOperationKey, UserId: member.Id, TokenId: token.Id,
			PayerKind: model.BillingPayerTeam, PayerTeamId: team.Id}
		require.NoError(t, db.Create(&adjustment).Error)
		other.SetAdmin("billing_operation_key", adjustment.OperationKey)
		model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{UserId: member.Id, TokenId: token.Id,
			LogType: model.LogTypeRefund, Quota: 5, Other: other})
		var refund model.Log
		require.NoError(t, model.LOG_DB.Last(&refund).Error)
		require.Contains(t, refund.Other, adjustment.OperationKey)
		_, err = AdtyTicketRequestAudience(leader.Id, refund.RequestId)
		require.ErrorIs(t, err, ErrAdtyTicketInvalid)
		input.Audience, input.RelatedRef = "team", refund.RequestId
		_, err = CreateAdtyTicket(member.Id, input)
		require.ErrorIs(t, err, ErrAdtyTicketInvalid)
	})

	t.Run("unproven logs cannot become shared tickets", func(t *testing.T) {
		for _, tc := range []struct {
			ref              string
			logType, elapsed int
			other            string
		}{
			{"no-duration", model.LogTypeConsume, 0, ""},
			{"late-adjustment", model.LogTypeConsume, 2, `{"is_task":true}`},
			{"late-refund", model.LogTypeRefund, 2, ""},
			{"unrelated-system", model.LogTypeSystem, 2, ""},
		} {
			row := model.Log{UserId: member.Id, TokenId: token.Id, CreatedAt: accepted + 100, RequestId: tc.ref,
				Type: tc.logType, UseTime: tc.elapsed, Other: tc.other}
			require.NoError(t, model.LOG_DB.Create(&row).Error)
			_, err := AdtyTicketRequestAudience(member.Id, tc.ref)
			assert.ErrorIs(t, err, ErrAdtyTicketInvalid, tc.ref)
			_, err = CreateAdtyTicket(member.Id, AdtyTicketInput{Audience: "team", Title: "Charge", Body: "Who paid?", RelatedKind: "request", RelatedRef: tc.ref})
			assert.ErrorIs(t, err, ErrAdtyTicketInvalid, tc.ref)
		}
	})

	t.Run("top-up trace is not a request; personal ledger remains linkable", func(t *testing.T) {
		model.RecordTopupLog(member.Id, common.NewMessage("Top-up"), "", "test", "test")
		var topup model.Log
		require.NoError(t, model.LOG_DB.Where("type=?", model.LogTypeTopup).Last(&topup).Error)
		require.NotEmpty(t, topup.RequestId)
		_, err := AdtyTicketRequestAudience(member.Id, topup.RequestId)
		require.ErrorIs(t, err, ErrAdtyTicketInvalid)
		input := AdtyTicketInput{Title: "Credit", Body: "Check credit", RelatedKind: "request", RelatedRef: topup.RequestId, Audience: "personal"}
		_, err = CreateAdtyTicket(member.Id, input)
		require.ErrorIs(t, err, ErrAdtyTicketInvalid)
		assert.NotContains(t, topup.Other, "topup_order")
		ledger := model.AdtyBalanceLedger{UserId: member.Id, RefId: "credit-order", Type: "topup"}
		require.NoError(t, db.Create(&ledger).Error)
		input.RelatedKind, input.RelatedRef = "ledger", strconv.FormatInt(ledger.Id, 10)
		_, err = CreateAdtyTicket(member.Id, input)
		require.NoError(t, err)
	})

	t.Run("committed credits expose the original order in customer logs", func(t *testing.T) {
		oldCompleted, oldCommitted := model.AdtyAfterTopUpCompleted, model.AdtyAfterTopUpCreditCommitted
		model.AdtyAfterTopUpCompleted, model.AdtyAfterTopUpCreditCommitted = nil, nil
		t.Cleanup(func() {
			model.AdtyAfterTopUpCompleted, model.AdtyAfterTopUpCreditCommitted = oldCompleted, oldCommitted
		})
		for _, tc := range []struct {
			business, kind, audience string
			userID                   int
			teamID                   int64
		}{
			{model.AdtyBusinessWalletTopup, "topup", "personal", member.Id, 0},
			{model.AdtyBusinessTeamTopup, "team_order", "team", leader.Id, team.Id},
			{model.AdtyBusinessOwnerMarginTopup, "", "", member.Id, 0},
		} {
			order := model.PaymentOrder{UserId: tc.userID, TradeNo: "credit-" + tc.business, TeamId: tc.teamID, Business: tc.business,
				Provider: model.PaymentProviderAdtyEpay, Method: "alipay", Status: common.TopUpStatusSuccess, PaidCurrency: "CNY", CreditQuota: 500000}
			require.NoError(t, db.Create(&order).Error)
			model.FinishAdtyTopUpCredit(&order, int(order.CreditQuota), "192.0.2.1")
			logs, _, err := model.GetUserLogs(tc.userID, model.LogFilter{Type: model.LogTypeTopup}, 0, 1)
			require.NoError(t, err)
			require.Len(t, logs, 1)
			log := logs[0]
			assert.Empty(t, log.Ip)
			assert.NotContains(t, log.Other, "admin_info")
			assert.NotContains(t, log.Other, "CNY")
			var other struct {
				Order *struct {
					TradeNo string `json:"trade_no"`
					TeamID  int64  `json:"team_id"`
				} `json:"topup_order"`
			}
			require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
			if tc.kind == "" {
				assert.Nil(t, other.Order)
				continue
			}
			require.NotNil(t, other.Order)
			assert.Equal(t, order.TradeNo, other.Order.TradeNo)
			assert.Equal(t, order.TeamId, other.Order.TeamID)
			// The wallet return filters customer history; My Team loads the exact order.
			if tc.teamID == 0 {
				views, _, err := model.ListUserPaymentOrdersFiltered(tc.userID, model.AdtyUserTopUpListFilter{
					Business: model.AdtyBusinessWalletTopup, TradeNo: other.Order.TradeNo, Limit: 10})
				require.NoError(t, err)
				require.Len(t, views, 1)
				assert.Equal(t, order.TradeNo, views[0].TradeNo)
			} else {
				view, err := model.GetUserPaymentOrder(other.Order.TradeNo, tc.userID)
				require.NoError(t, err)
				require.NotNil(t, view.Ext)
				assert.Equal(t, model.AdtyBusinessTeamTopup, view.Ext.Business)
				assert.Equal(t, tc.teamID, view.Ext.TeamId)
			}
			_, err = AdtyTicketRequestAudience(tc.userID, log.RequestId)
			require.ErrorIs(t, err, ErrAdtyTicketInvalid)
			created, err := CreateAdtyTicket(tc.userID, AdtyTicketInput{Title: "Credit", Body: "Check order", Audience: tc.audience,
				RelatedKind: tc.kind, RelatedRef: other.Order.TradeNo})
			require.NoError(t, err)
			assert.Equal(t, order.TeamId, created.TeamId)
		}
	})
}

func TestAdtyComplaintIsMainHandledAndSiteScopedOut(t *testing.T) {
	t.Cleanup(authz.AdtyClearAdminBaseline())
	authz.AdtyRegisterResources()
	db := setupTicketRoutingDB(t, &model.AdtySite{}, &model.AuthzPolicy{})
	owner := model.User{Username: "site_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "complaint-site", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	customer := model.User{Username: "site_customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: site.Id}
	staff := model.User{Username: "site_staff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: site.Id, StaffSiteId: site.Id}
	mainUser := model.User{Username: "main_customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	support := model.User{Username: "main_support", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	for _, user := range []*model.User{&customer, &staff, &mainUser, &support} {
		require.NoError(t, db.Create(user).Error)
	}
	require.NoError(t, db.Create(&model.AuthzPolicy{Subject: authz.UserSubject(support.Id), Resource: authz.AdtyTicketManage.Resource, Action: authz.AdtyTicketManage.Action}).Error)
	require.NoError(t, db.Create(&model.AdtySiteStaff{SiteId: site.Id, OwnerUserId: owner.Id, UserId: staff.Id, Role: "support",
		Permissions: common.GetJsonString([]string{AdtyStaffTicketManage}), Status: "enabled"}).Error)
	input := AdtyTicketInput{Audience: "personal", Type: "complaint", Title: "Site complaint", Body: "Please check order ORD-1.", Idempotency: "complaint-1"}
	for _, id := range []int{mainUser.Id, owner.Id, staff.Id} {
		_, err := CreateAdtyTicket(id, input)
		require.ErrorIs(t, err, ErrAdtyTicketForbidden)
	}
	for _, invalid := range []AdtyTicketInput{
		{}, {Audience: "team"}, {Audience: "personal", RelatedKind: "topup", RelatedRef: "ORD-1"},
		{Audience: "personal", RelatedRef: "ORD-1"}, {Audience: "personal", RelatedModel: "model"},
		{Audience: "personal", RelatedGroup: "group"}, {Audience: "personal", RelatedError: "error"},
	} {
		invalid.Type, invalid.Title, invalid.Body = input.Type, input.Title, input.Body
		_, err := CreateAdtyTicket(customer.Id, invalid)
		require.ErrorIs(t, err, ErrAdtyTicketInvalid)
	}
	created, err := CreateAdtyTicket(customer.Id, input)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyTicketKindSupport, created.Kind)
	assert.Equal(t, site.Id, created.SiteId)
	require.NotNil(t, created.HandlingSiteId)
	assert.Zero(t, *created.HandlingSiteId)
	assert.Zero(t, created.TeamId)
	assert.False(t, created.TeamShared)
	ordinary := input
	ordinary.Type = "other"
	_, err = CreateAdtyTicket(customer.Id, ordinary)
	require.ErrorIs(t, err, ErrAdtyTicketInvalid)

	dir, originalDir := t.TempDir(), adtyTicketImageDir
	adtyTicketImageDir = func() string { return dir }
	t.Cleanup(func() { adtyTicketImageDir = originalDir })
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	attachment, err := AttachAdtyTicketImageWithOptions(customer.Id, created.Id, created.InitialMessageId, model.AdtyTicketVisibilityPublic,
		data.Bytes(), AdtyTicketImageAttachOptions{SilentInitial: true}, "personal")
	require.NoError(t, err)
	for _, tc := range []struct {
		scope string
		id    int
	}{{"owner", owner.Id}, {"staff", staff.Id}} {
		t.Run(tc.scope, func(t *testing.T) {
			list, err := SearchAdtyTicketPageWithFilter(tc.id, AdtyTicketSearchFilter{}, 0, 1, 20, tc.scope)
			require.NoError(t, err)
			assert.Empty(t, list.Tickets)
			assert.Zero(t, list.Badges.Pending)
			actor, err := loadAdtyTicketWorkspace(db, tc.id, tc.scope)
			require.NoError(t, err)
			badges := map[string]int64{}
			collectAdtyTicketBadgesInto(badges, actor, &site, nil)
			assert.Contains(t, badges, AdtyBadgeTicketsPending)
			assert.Zero(t, badges[AdtyBadgeTicketsPending])
			_, err = GetAdtyTicket(tc.id, created.Id, tc.scope)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			_, _, err = OpenAdtyTicketImage(tc.id, created.Id, attachment.Id, tc.scope)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			_, err = ReplyAdtyTicket(int64(tc.id), created.Id, "Local reply", "", tc.scope)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			require.ErrorIs(t, SetAdtyTicketStatusWithKey(tc.id, created.Id, "", "", tc.id, "", 0, tc.scope), gorm.ErrRecordNotFound)
			require.ErrorIs(t, SetAdtyTicketStatusWithKey(support.Id, created.Id, "", "", tc.id, "", 0, "platform_main"), ErrAdtyTicketInvalid)
		})
	}
	for _, tc := range []struct {
		scope string
		id    int
	}{{"personal", customer.Id}, {"platform_main", support.Id}} {
		list, err := SearchAdtyTicketPageWithFilter(tc.id, AdtyTicketSearchFilter{Type: "complaint"}, 0, 1, 20, tc.scope)
		require.NoError(t, err)
		require.Len(t, list.Tickets, 1)
		assert.Equal(t, created.Id, list.Tickets[0].Id)
		_, _, err = OpenAdtyTicketImage(tc.id, created.Id, attachment.Id, tc.scope)
		require.NoError(t, err)
	}
	main, err := GetAdtyTicket(support.Id, created.Id, "platform_main")
	require.NoError(t, err)
	require.Len(t, main.Assignees, 1)
	assert.Equal(t, support.Id, main.Assignees[0].Id)
	require.NoError(t, SetAdtyTicketStatusWithKey(support.Id, created.Id, "", "", support.Id, "", 0, "platform_main"))
	_, err = NoteAdtyTicket(support.Id, created.Id, "Internal only", "", "platform_main")
	require.NoError(t, err)
	_, err = ReplyAdtyTicket(int64(support.Id), created.Id, "We are investigating.", "", "platform_main")
	require.NoError(t, err)
	detail, err := GetAdtyTicket(customer.Id, created.Id, "personal")
	require.NoError(t, err)
	require.Len(t, detail.Messages, 2)
	assert.Equal(t, input.Body, detail.Messages[0].Body)
	assert.Equal(t, "We are investigating.", detail.Messages[1].Body)
	assert.Equal(t, model.AdtyTicketWaitingUser, detail.Ticket.Status)
	_, err = ReplyAdtyTicket(int64(customer.Id), created.Id, "Thank you", "", "personal")
	require.NoError(t, err)
	var notices []model.AdtyNotificationPublication
	require.NoError(t, db.Where("ticket_id=?", created.Id).Find(&notices).Error)
	var recipients []int
	for _, row := range notices {
		notice := row.ToAdtyTicketNotice()
		assert.Zero(t, notice.SiteId)
		assert.Contains(t, []int{customer.Id, support.Id}, notice.UserId)
		if notice.Action == "reply" {
			recipients = append(recipients, notice.UserId)
		}
	}
	assert.ElementsMatch(t, []int{customer.Id, support.Id}, recipients)
	for _, tc := range []struct {
		id   int
		host *model.AdtySite
		path string
	}{
		{customer.Id, &site, "/support"}, {support.Id, nil, "/admin-tickets"},
		{owner.Id, &site, ""}, {staff.Id, &site, ""},
	} {
		inbox, scope, err := adtyTicketInboxQuery(tc.id, tc.host)
		require.NoError(t, err)
		var rows []model.AdtyNotificationPublication
		require.NoError(t, inbox.Where("ticket_id=?", created.Id).Find(&rows).Error)
		if tc.path == "" {
			assert.Empty(t, rows)
			continue
		}
		require.NotEmpty(t, rows)
		for _, row := range rows {
			item := formatTicketInboxNotice(row.ToAdtyTicketNotice(), scope)
			assert.Equal(t, tc.path+"#case-"+strconv.FormatInt(created.Id, 10), item["ticket_path"])
		}
	}

	ordinary.Idempotency = "ordinary-1"
	normal, err := CreateAdtyTicket(customer.Id, ordinary)
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return transferSiteTicketsToMainTx(tx, site.Id) }))
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosed).Error)
	require.NoError(t, db.Model(&customer).Update("site_id", 0).Error)
	require.NoError(t, backfillClosedSiteTicketHandoffs())
	var transferred []int64
	require.NoError(t, db.Model(&model.AdtyTicketMessage{}).Where("action=?", "site_handoff").Pluck("ticket_id", &transferred).Error)
	assert.Equal(t, []int64{normal.Id}, transferred)
	main, err = GetAdtyTicket(support.Id, created.Id, "platform_main")
	require.NoError(t, err)
	assert.Equal(t, site.Id, main.Ticket.SiteId)
	assert.Equal(t, support.Id, main.Ticket.AssigneeId)
	assert.Equal(t, model.AdtyTicketInProgress, main.Ticket.Status)
	require.NoError(t, SetAdtyTicketStatusWithKey(customer.Id, created.Id, "resolve", "", 0, "", 0, "personal"))
	detail, err = GetAdtyTicket(customer.Id, created.Id, "personal")
	require.NoError(t, err)
	assert.Equal(t, model.AdtyTicketResolved, detail.Ticket.Status)
}

func TestAdtyOwnerPersonalScopeCannotReadOrReplayPlatformComplaint(t *testing.T) {
	db := setupTicketRoutingDB(t, &model.AdtySite{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyTicketImage{})
	owner := model.User{Username: "complaint_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "owner-complaint-scope", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	platform := 0
	ticket := model.AdtyTicket{Kind: model.AdtyTicketKindSupport, SiteId: site.Id, UserId: owner.Id,
		HandlingSiteId: &platform, Type: adtyTicketTypeComplaint, Title: "Platform complaint", Status: model.AdtyTicketNew}
	require.NoError(t, db.Create(&ticket).Error)
	const replayKey = "legacy-owner-complaint"
	dedupe := ticketCreateDedupe(-1, owner.Id, replayKey)
	message := model.AdtyTicketMessage{TicketId: ticket.Id, AuthorId: owner.Id, AuthorRole: "customer",
		MessageType: model.AdtyTicketMsgTypeMessage, Visibility: model.AdtyTicketVisibilityPublic,
		Body: "Existing platform complaint", Dedupe: &dedupe}
	require.NoError(t, db.Create(&message).Error)
	image := model.AdtyTicketImage{ObjectId: "owner-complaint-image", TicketId: ticket.Id, MessageId: message.Id,
		UploaderId: owner.Id, UploaderRole: "customer", Visibility: model.AdtyTicketVisibilityPublic, Mime: "image/png", Size: 1}
	require.NoError(t, db.Create(&image).Error)

	actor, err := loadAdtyTicketWorkspace(db, owner.Id, "personal")
	require.NoError(t, err)
	require.True(t, actor.OwnerTickets)
	assert.False(t, actor.canReadOwnTicket(ticket))
	assert.False(t, actor.canRead(ticket))

	list, err := SearchAdtyTicketPageWithFilter(owner.Id, AdtyTicketSearchFilter{}, 0, 1, 20, "personal")
	require.NoError(t, err)
	assert.Empty(t, list.Tickets)
	assert.Zero(t, list.Total)
	assert.Zero(t, list.Badges.Pending)
	_, err = GetAdtyTicket(owner.Id, ticket.Id, "personal")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = AuthorizedAdtyTicketImage(owner.Id, ticket.Id, image.Id, "personal")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, _, err = OpenAdtyTicketImage(owner.Id, ticket.Id, image.Id, "personal")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = AttachAdtyTicketImageWithOptions(owner.Id, ticket.Id, message.Id, model.AdtyTicketVisibilityPublic,
		nil, AdtyTicketImageAttachOptions{}, "personal")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	_, err = CreateAdtyTicket(owner.Id, AdtyTicketInput{Audience: "personal", Type: adtyTicketTypeComplaint,
		Title: "Retry complaint", Body: "Retry this existing case", Idempotency: replayKey})
	require.ErrorIs(t, err, ErrAdtyTicketForbidden)
}
