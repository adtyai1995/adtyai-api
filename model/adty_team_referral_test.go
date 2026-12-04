package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTeamReferralCutoffMigrationPreservesReleaseAndJoinTimes(t *testing.T) {
	db := setupB2ModelTestDB(t, &AdtyTeam{}, &AdtyTeamMember{})
	require.NoError(t, db.Exec("INSERT INTO adty_teams (id, leader_user_id,name,discount,status,referral_cutoff_at) VALUES (1,10,'old',1,'closed',NULL)").Error)
	require.NoError(t, db.Exec("INSERT INTO adty_team_members (team_id,user_id,role,status,independent_employee,referral_cutoff_at) VALUES (1,11,'member','left',false,0)").Error)
	require.NoError(t, backfillTeamReferralCutoffs(db, 100))
	var newMember = AdtyTeamMember{TeamId: 1, UserId: 12, Role: "member", Status: "active"}
	require.NoError(t, db.Create(&newMember).Error)
	require.Greater(t, newMember.ReferralCutoffAt, int64(100))
	require.NoError(t, backfillTeamReferralCutoffs(db, 200))
	var team AdtyTeam
	require.NoError(t, db.First(&team, 1).Error)
	require.EqualValues(t, 100, team.ReferralCutoffAt)
	var rows []AdtyTeamMember
	require.NoError(t, db.Order("user_id").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.EqualValues(t, 100, rows[0].ReferralCutoffAt)
	require.Equal(t, newMember.ReferralCutoffAt, rows[1].ReferralCutoffAt)
}
