package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// When Root deletes an account that still holds a balance, the write-off is
// Root's act, not the user's. The audit record and the balance ledger entry
// must name Root as the actor and must not say the user waived their assets.
func TestAdminDeleteForfeitIsAttributedToTheAdministrator(t *testing.T) {
	db := setupRound7BatchBModelDB(t,
		&User{},
		&Token{},
		&UserAccessToken{},
		&UserSession{},
		&TwoFA{},
		&AuthFlow{},
		&AdtyBalanceLedger{},
		&ReferralAffiliate{},
		&ReferralCommission{},
		&AuditIntent{},
	)
	root := User{Id: 9101, Username: "forfeit_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	target := User{Id: 9102, Username: "forfeit_target", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 4000}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&target).Error)

	_, err := HardDeleteUserByIdForActorWithID(target.Id, root.Id, common.RoleRootUser, false)
	require.NoError(t, err)

	var intent AuditIntent
	require.NoError(t, db.Where("category = ?", AuditCategorySecurity).Order("id DESC").First(&intent).Error)
	var audit AuditLog
	require.NoError(t, common.Unmarshal([]byte(intent.Payload), &audit))
	assert.Equal(t, "user.account_delete.asset_forfeit", audit.Action)
	assert.Equal(t, root.Id, audit.UserId, "the audit actor is the administrator who deleted the account")
	assert.Equal(t, root.Username, audit.Username)
	assert.Equal(t, common.RoleRootUser, audit.ActorRole)
	assert.Equal(t, "admin_delete_forfeit", audit.Reason, "an administrator's write-off must not be recorded as the user's own waiver")
	assert.Equal(t, "9102", audit.ObjectId, "the audited object is the deleted account")

	var ledger AdtyBalanceLedger
	require.NoError(t, db.Where("user_id = ?", target.Id).First(&ledger).Error)
	assert.Equal(t, int64(-4000), ledger.DeltaQuota)
	assert.Equal(t, root.Id, ledger.OperatorId, "the balance write-off names the administrator as operator")
	assert.NotContains(t, ledger.Reason, "user confirmed")
}

// A user who deletes their own account and confirms the waiver is still
// recorded as the actor, with the waiver reason.
func TestSelfDeleteForfeitStaysAttributedToTheUser(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &User{}, &AdtyBalanceLedger{}, &AuditIntent{})
	user := User{Id: 9111, Username: "forfeit_self", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 2500}
	require.NoError(t, db.Create(&user).Error)

	require.NoError(t, forfeitUserAssetsOnDeleteTx(db, user.Id, true))

	var intent AuditIntent
	require.NoError(t, db.Where("category = ?", AuditCategorySecurity).Order("id DESC").First(&intent).Error)
	var audit AuditLog
	require.NoError(t, common.Unmarshal([]byte(intent.Payload), &audit))
	assert.Equal(t, user.Id, audit.UserId)
	assert.Equal(t, user.Username, audit.Username)
	assert.Equal(t, "user_self_delete_waiver", audit.Reason)

	var ledger AdtyBalanceLedger
	require.NoError(t, db.Where("user_id = ?", user.Id).First(&ledger).Error)
	assert.Equal(t, user.Id, ledger.OperatorId)
	assert.Contains(t, ledger.Reason, "user confirmed")
}
