package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestApprovedPrivilegedAccessTokenRequiresFiniteNinetyDayExpiry(t *testing.T) {
	for _, owner := range []bool{false, true} {
		t.Run(fmt.Sprint("owner=", owner), func(t *testing.T) {
			db := setupRound7BatchBModelDB(t, &User{}, &UserSession{}, &UserAccessToken{}, &AdtySite{})
			role := common.RoleRootUser
			if owner {
				role = common.RoleCommonUser
			}
			user := User{Username: "privileged-pat", Role: role, Status: common.UserStatusEnabled, AuthVersion: 1}
			require.NoError(t, db.Create(&user).Error)
			if owner {
				require.NoError(t, db.Create(&AdtySite{OwnerUserId: user.Id, Subdomain: "pat-owner", Status: AdtySiteStatusActive}).Error)
			}
			session := UserSession{SID: "privileged-session", UserID: user.Id, Version: 1, UserAuthVersion: 1,
				Status: UserSessionStatusActive, ExpiresAt: time.Now().Add(time.Hour).Unix()}
			require.NoError(t, db.Create(&session).Error)
			identity := AuthSessionIdentity{UserID: user.Id, SessionID: session.SID, UserAuthVersion: 1, SessionVersion: 1}
			now := time.Now().Unix()
			for index, expiry := range []int64{0, now + 91*86400, now + 90*86400} {
				token := &UserAccessToken{TokenHash: fmt.Sprint("pat-", index), ExpiresAt: expiry}
				err := CreateUserAccessToken(identity, token, 10)
				if index < 2 {
					require.Error(t, err, "privileged PAT cannot be permanent or exceed 90 days")
				} else {
					require.NoError(t, err)
				}
			}
		})
	}
}

func TestApprovedPrivilegedAccessTokenOldTokensExpireFromIssuance(t *testing.T) {
	db := setupB2ModelTestDB(t, &User{}, &UserAccessToken{}, &AdtySite{})
	user := User{Username: "old-admin-pat", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&user).Error)
	now := time.Now().Unix()
	for index, issued := range []int64{now - 91*86400, now - 30*86400} {
		token := UserAccessToken{UserId: user.Id, TokenHash: fmt.Sprint("old-pat-", index), CreatedAt: issued}
		require.NoError(t, db.Create(&token).Error)
		identity := AuthSessionIdentity{UserID: user.Id, SessionID: AccessTokenSessionID(token.Id), UserAuthVersion: 1, SessionVersion: 1}
		err := ValidateAccessTokenIdentity(identity)
		if index == 0 {
			require.ErrorIs(t, err, ErrUserSessionInactive)
		} else {
			require.NoError(t, err)
		}
	}
	listed, err := ListUserAccessTokens(user.Id)
	require.NoError(t, err)
	require.Len(t, listed, 2)
	for _, token := range listed {
		require.Equal(t, token.CreatedAt+90*86400, token.ExpiresAt, "the security page must show the same expiry as authentication")
	}
}

func TestApprovedAccessTokenDisplayUsesEffectiveExpiryWithoutChangingStoredExpiry(t *testing.T) {
	now := time.Now().Unix()
	for _, test := range []struct {
		name       string
		role       int
		owner      bool
		expiresAt  int64
		wantExpiry int64
	}{
		{"admin long expiry", common.RoleAdminUser, false, now + 150*86400, now + 60*86400},
		{"admin shorter expiry", common.RoleAdminUser, false, now + 7*86400, now + 7*86400},
		{"archived owner permanent", common.RoleCommonUser, true, 0, now + 60*86400},
		{"ordinary permanent", common.RoleCommonUser, false, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := setupB2ModelTestDB(t, &User{}, &UserAccessToken{}, &AdtySite{})
			user := User{Username: "expiry-display", Role: test.role, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&user).Error)
			if test.owner {
				require.NoError(t, db.Create(&AdtySite{OwnerUserId: user.Id, Subdomain: "archived-owner", Status: AdtySiteStatusClosed}).Error)
			}
			stored := UserAccessToken{UserId: user.Id, TokenHash: "display-expiry", CreatedAt: now - 30*86400, ExpiresAt: test.expiresAt}
			require.NoError(t, db.Create(&stored).Error)
			listed, err := ListUserAccessTokens(user.Id)
			require.NoError(t, err)
			require.Len(t, listed, 1)
			require.Equal(t, test.wantExpiry, listed[0].ExpiresAt)
			detail, err := GetUserAccessToken(user.Id, stored.Id)
			require.NoError(t, err)
			require.Equal(t, test.wantExpiry, detail.ExpiresAt)
			var reloaded UserAccessToken
			require.NoError(t, db.First(&reloaded, stored.Id).Error)
			require.Equal(t, test.expiresAt, reloaded.ExpiresAt, "displaying effective expiry must not rewrite historical token facts")
		})
	}
}
