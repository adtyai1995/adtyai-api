package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestApprovedAdminRemovalProofBindsActionTargetAndReason(t *testing.T) {
	InitAdtyHooks()
	first, err := BindVerificationOperation(AdtyAdminSiteRemoveOperation("notice_clear", 1, "reason"))
	require.NoError(t, err)
	for _, op := range []VerificationOperation{
		AdtyAdminSiteRemoveOperation("notice_clear", 2, "reason"),
		AdtyAdminSiteRemoveOperation("notice_clear", 1, "another reason"),
		AdtyAdminSiteRemoveOperation("domain_disable", 1, ""),
	} {
		binding, err := BindVerificationOperation(op)
		require.NoError(t, err)
		require.NotEqual(t, first.ContextHash, binding.ContextHash)
	}
	for _, raw := range []string{`{"action":"notice_clear","target_id":1}`, `{"action":"domain_disable","target_id":1,"reason":"changed"}`, `{"action":"notice_clear","target_id":0,"reason":""}`} {
		_, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAdtyAdminSiteRemove, Context: common.RawMessage(raw)})
		require.Error(t, err)
	}
	require.Error(t, requireAccessTokenVerificationScopeForOperation(AuthIdentity{UserID: 1, SessionID: model.AccessTokenSessionID(1)}, AdtyAdminSiteRemoveOperation("notice_clear", 1, "reason")))
	methods, err := securityVerificationPolicy(VerificationScopeAdtyAdminSiteRemove, model.UserVerificationState{Role: common.RoleRootUser, HasPassword: true, HasTwoFA: true})
	require.NoError(t, err)
	require.Equal(t, []VerificationMethodOption{{Method: VerificationMethodTwoFA, Available: true}}, methods)
}
