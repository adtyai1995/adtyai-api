package service

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	db := setupAdtyServiceTestDB(t, &model.User{}, &model.AdtyTeam{}, &model.AdtyTeamMember{},
		&model.PaymentOrder{}, &model.AdtyManualRefund{}, &model.AdtyTicket{}, &model.AdtyTicketMessage{}, &model.AdtyTicketImage{},
		&model.AdtyNotificationPublication{}, &model.AdtyOutboxDelivery{}, &model.AdtySiteStaff{})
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
