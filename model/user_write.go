package model

import (
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"gorm.io/gorm"
	"strings"
)

func ensureRegistrableSiteTx(tx *gorm.DB, siteID int) (*AdtySite, error) {
	if siteID <= 0 {
		return nil, nil
	}
	hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil {
		return nil, err
	}
	if !hasSiteTable {
		return nil, nil
	}
	var site AdtySite
	if err := lockForUpdate(tx).Where("id = ?", siteID).First(&site).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSiteRegistrationUnavailable
		}
		return nil, err
	}
	if site.Status != AdtySiteStatusActive {
		return nil, ErrSiteRegistrationUnavailable
	}
	return &site, nil
}

func (user *User) prepareForInsert(tx *gorm.DB, hashPassword bool) error {
	user.Username = strings.TrimSpace(user.Username)
	user.Email = NormalizeEmail(user.Email)
	if user.Username == "" || !ValidateUsernameNoControl(user.Username) {
		return common.NewMessage("Invalid parameters")
	}
	if err := ensureEmailAvailableWithTx(tx, user.Email, user.SiteId, 0); err != nil {
		return err
	}
	if err := EnsureUsernameAvailableWithTx(tx, user.Username, 0); err != nil {
		return err
	}
	if !hashPassword || user.Password == "" {
		return nil
	}
	var err error
	user.Password, err = common.HashAccountPassword(user.Password)
	return err
}

// BindEmailToUser atomically checks email availability and assigns it to the
// user, serializing concurrent binds of the same email so two accounts cannot
// end up sharing one address. The email is normalized before check and store.
func BindEmailToUser(user *User, email string) error {
	email = NormalizeEmail(email)
	if err := DB.Transaction(func(tx *gorm.DB) error {
		siteID, err := siteIDForUser(tx, user.Id)
		if err != nil {
			return err
		}
		user.SiteId = siteID
		return withNormalizedEmailLock(tx, email, siteID, func(tx *gorm.DB) error {
			if err := ensureEmailAvailableWithTx(tx, email, siteID, user.Id); err != nil {
				return err
			}
			user.Email = email
			if err := user.UpdateWithTx(tx, false); err != nil {
				if isSiteEmailUniqueViolation(err) {
					return ErrEmailAlreadyTaken
				}
				return err
			}
			return nil
		})
	}); err != nil {
		return err
	}
	return updateUserCache(*user)
}

func ensureEmailAvailableWithTx(tx *gorm.DB, email string, siteID int, excludeUserID int) error {
	email = NormalizeEmail(email)
	if email == "" {
		return nil
	}
	query := emailQuery(tx, email, siteID)
	if excludeUserID > 0 {
		query = query.Where("id <> ?", excludeUserID)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrEmailAlreadyTaken
	}
	return nil
}

func (user *User) Insert(_ int) error {
	return user.InsertWithHook(0, nil)
}

// InsertWithHook creates a user like Insert. afterCreate, when set, runs in the
// same transaction once the row exists and has its id: if it returns an error
// the user is not created at all. Registration uses it to write records that
// must exist for every new account, such as the legal consent audit.
func (user *User) InsertWithHook(inviterId int, afterCreate func(tx *gorm.DB, created *User) error) error {
	var wrapped func(tx *gorm.DB, created *User, _ *AdtySite) error
	if afterCreate != nil {
		wrapped = func(tx *gorm.DB, created *User, _ *AdtySite) error {
			return afterCreate(tx, created)
		}
	}
	return user.InsertWithSiteHook(inviterId, wrapped)
}

// InsertWithSiteHook creates a user like InsertWithHook and additionally passes
// the FOR UPDATE locked AdtySite row (nil for main site or when adty_sites is
// absent) to afterCreate so registration hooks validate and audit against the
// authoritative transactional site state.
func (user *User) InsertWithSiteHook(_ int, afterCreate func(tx *gorm.DB, created *User, lockedSite *AdtySite) error) error {
	user.Username = strings.TrimSpace(user.Username)
	user.Email = NormalizeEmail(user.Email)
	if user.Username == "" || !ValidateUsernameNoControl(user.Username) {
		return common.NewMessage("Invalid parameters")
	}
	// R8-04: Perform expensive bcrypt password hashing before opening the DB
	// transaction so row locks on adty_sites and email locks are held minimally.
	if user.Password != "" {
		hashed, err := common.HashAccountPassword(user.Password)
		if err != nil {
			return err
		}
		user.Password = hashed
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		lockedSite, err := ensureRegistrableSiteTx(tx, user.SiteId)
		if err != nil {
			return err
		}
		return withNormalizedEmailLock(tx, user.Email, user.SiteId, func(tx *gorm.DB) error {
			if err := user.prepareForInsert(tx, false); err != nil {
				return err
			}
			user.Quota = common.GetQuotaForNewUser()

			// 初始化用户设置，包括默认的边栏配置
			if user.Setting == "" {
				defaultSetting := dto.UserSetting{}
				// 这里暂时不设置SidebarModules，因为需要在用户创建后根据角色设置
				user.SetSetting(defaultSetting)
			}

			if err := createUserWithEmailConflict(tx, user); err != nil {
				return err
			}
			if afterCreate != nil {
				return afterCreate(tx, user, lockedSite)
			}
			return nil
		})
	}); err != nil {
		return err
	}

	user.finishInsert()
	return nil
}

func (user *User) finishInsert() {
	// 用户创建成功后，根据角色初始化边栏配置
	// 需要重新获取用户以确保有正确的ID和Role
	var createdUser User
	var err error
	if user.Id > 0 {
		err = DB.Select("id", "username", "role").First(&createdUser, user.Id).Error
	} else {
		err = DB.Select("id", "username", "role").Where("LOWER(username) = ?", NormalizeUsername(user.Username)).First(&createdUser).Error
	}
	if err == nil {
		// 生成基于角色的默认边栏配置
		defaultSidebarConfig := generateDefaultSidebarConfigForRole(createdUser.Role)
		if defaultSidebarConfig != "" {
			if err := MutateUserSetting(createdUser.Id, func(setting *dto.UserSetting) {
				if setting.SidebarModules == "" {
					setting.SidebarModules = defaultSidebarConfig
				}
			}); err != nil {
				common.SysError("initialize user sidebar setting: " + err.Error())
			} else {
				common.SysLog(common.LogText("initialized the sidebar config for new user %s (role: %d)", createdUser.Username, createdUser.Role))
			}
		}
	}

	if quotaForNewUser := common.GetQuotaForNewUser(); quotaForNewUser > 0 {
		RecordLog(user.Id, LogTypeSystem, common.NewMessage("New user sign-up bonus {{quota}}", map[string]any{"quota": logger.FormatQuota(quotaForNewUser)}))
	}
}

func (user *User) FinishInsert(_ int) {
	user.finishInsert()
}

// InsertWithTx inserts a new user within an existing transaction.
// This is used for OAuth registration where user creation and binding need to be atomic.
// Post-creation tasks (sidebar config, logs) are handled after the transaction commits.
func (user *User) InsertWithTx(tx *gorm.DB, _ int) error {
	if _, err := ensureRegistrableSiteTx(tx, user.SiteId); err != nil {
		return err
	}
	return withNormalizedEmailLock(tx, user.Email, user.SiteId, func(tx *gorm.DB) error {
		if err := user.prepareForInsert(tx, true); err != nil {
			return err
		}
		user.Quota = common.GetQuotaForNewUser()

		// 初始化用户设置
		if user.Setting == "" {
			defaultSetting := dto.UserSetting{}
			user.SetSetting(defaultSetting)
		}

		return createUserWithEmailConflict(tx, user)
	})
}

func (user *User) Update(updatePassword bool) error {
	var previousAuthVersion int64
	if err := DB.Model(&User{}).Where("id = ?", user.Id).Select("auth_version").Find(&previousAuthVersion).Error; err != nil {
		return err
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		return user.UpdateWithTx(tx, updatePassword)
	}); err != nil {
		return err
	}
	if err := updateUserCache(*user); err != nil {
		return err
	}
	if user.AuthVersion > previousAuthVersion {
		_, err := RevokeAllUserSessions(user.Id, "user_security_changed")
		return err
	}
	return nil
}

func (user *User) UpdateWithTx(tx *gorm.DB, updatePassword bool) error {
	var err error
	if updatePassword {
		user.Password, err = common.HashAccountPassword(user.Password)
		if err != nil {
			return err
		}
	}
	newUser := *user
	newUser.Username = strings.TrimSpace(newUser.Username)
	user.Username = newUser.Username
	current := User{}
	if err = lockForUpdate(tx).First(&current, user.Id).Error; err != nil {
		return err
	}
	if newUser.Username != "" {
		if !ValidateUsernameNoControl(newUser.Username) {
			return common.NewMessage("Invalid parameters")
		}
		if err = EnsureUsernameAvailableWithTx(tx, newUser.Username, user.Id); err != nil {
			return err
		}
	}
	// Updates(struct) ignores zero values. Match that behavior when deciding
	// whether this request actually changes authentication-sensitive state;
	// partial self-profile updates intentionally leave role/status/group empty.
	passwordChanged := updatePassword && current.Password != newUser.Password
	roleOrStatusChanged := (newUser.Role != 0 && current.Role != newUser.Role) ||
		(newUser.Status != 0 && current.Status != newUser.Status)
	authChanged := passwordChanged || roleOrStatusChanged ||
		(newUser.Group != "" && current.Group != newUser.Group)
	if authChanged {
		newUser.AuthVersion, err = IncrementUserAuthVersionWithTx(tx, user.Id)
		if err != nil {
			return err
		}
	}
	if passwordChanged || roleOrStatusChanged {
		if hasPATTable, tblErr := AdtyTableExists(tx, &UserAccessToken{}); tblErr != nil {
			return tblErr
		} else if hasPATTable {
			if _, err = DeleteUserAccessTokensWithTx(tx, user.Id); err != nil {
				return err
			}
		}
	}
	omitted := []string{
		"quota",
		"quota_pending",
		"used_quota",
		"request_count",
		"auth_version",
		"site_id",
		"inherited_from_site_id",
	}
	if !updatePassword {
		omitted = append(omitted, "password")
	}
	if err = tx.Model(&current).Omit(omitted...).Updates(newUser).Error; err != nil {
		if isUsernameUniqueViolation(err) {
			return ErrUsernameAlreadyTaken
		}
		return err
	}
	return tx.First(user, user.Id).Error
}

// ApplyManagedUserAccessTx persists only a role or status change for an
// administrator action. The user value already carries the requested role and
// status. Password, email, group, setting, and every other column stay as they
// are in the database, so a profile write that landed after the caller read
// the row is not restored from that old snapshot. changed is false when the
// locked row already has the requested role and status.
func ApplyManagedUserAccessTx(tx *gorm.DB, user *User) (bool, error) {
	return ApplyManagedUserAccessForActorTx(tx, user, common.RoleRootUser, false)
}

// ValidateUsernameNoControl reports whether username contains no ASCII or C1
// control characters (< 0x20 or 0x7f..0x9f) that could break CSV exports or logs (R4-30).
func ValidateUsernameNoControl(username string) bool {
	for _, r := range username {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return false
		}
	}
	return true
}

// PreLockScopedEmployeeRowsTx acquires row locks on any subsite staff and
// independent team employee rows for userID BEFORE locking users(userID),
// matching canonical AdtySiteStaff / AdtyTeamMember -> User lock order (R4-06).
func PreLockScopedEmployeeRowsTx(tx *gorm.DB, userID int) error {
	if tx == nil || userID <= 0 {
		return nil
	}
	hasStaffTable, err := AdtyTableExists(tx, &AdtySiteStaff{})
	if err != nil {
		return err
	}
	if hasStaffTable {
		var staffs []AdtySiteStaff
		if err := lockForUpdate(tx).Select("id").Where("user_id = ?", userID).Order("id ASC").Find(&staffs).Error; err != nil {
			return err
		}
	}
	hasTeamMemberTable, err := AdtyTableExists(tx, &AdtyTeamMember{})
	if err != nil {
		return err
	}
	if hasTeamMemberTable {
		var members []AdtyTeamMember
		if err := lockForUpdate(tx).Select("id").Where("user_id = ? AND independent_employee = ?", userID, true).Order("id ASC").Find(&members).Error; err != nil {
			return err
		}
	}
	return nil
}

// SyncStaffAndTeamDisabledAuthVersionTx advances disabled_auth_version on
// owner-disabled site staff or leader-disabled independent team employee rows
// whose previous version matched prevAuthVersion, so routine admin maintenance
// (password reset, group edit, 2FA reset) never locks out re-enable (R4-06).
func SyncStaffAndTeamDisabledAuthVersionTx(tx *gorm.DB, userID int, prevAuthVersion, nextAuthVersion int64) error {
	if tx == nil || userID <= 0 || prevAuthVersion <= 0 || nextAuthVersion <= 0 || prevAuthVersion == nextAuthVersion {
		return nil
	}
	hasStaffTable, err := AdtyTableExists(tx, &AdtySiteStaff{})
	if err != nil {
		return err
	}
	if hasStaffTable {
		if err := tx.Model(&AdtySiteStaff{}).
			Where("user_id = ? AND status = ? AND disabled_auth_version = ?", userID, "disabled", prevAuthVersion).
			Update("disabled_auth_version", nextAuthVersion).Error; err != nil {
			return err
		}
	}
	hasTeamMemberTable, err := AdtyTableExists(tx, &AdtyTeamMember{})
	if err != nil {
		return err
	}
	if hasTeamMemberTable {
		if err := tx.Model(&AdtyTeamMember{}).
			Where("user_id = ? AND independent_employee = ? AND status = ? AND disabled_auth_version = ?",
				userID, true, AdtyTeamMemberDisabled, prevAuthVersion).
			Update("disabled_auth_version", nextAuthVersion).Error; err != nil {
			return err
		}
	}
	return nil
}

// syncStaffAndTeamDisabledAuthVersionBatchTx aligns disabled_auth_version for
// a batch of users whose auth_version was just incremented in bulk, avoiding
// per-user N+1 queries during site close (S03-P2-02).
func syncStaffAndTeamDisabledAuthVersionBatchTx(tx *gorm.DB, userIDs []int, prevAuthVersionByID map[int]int64) error {
	if tx == nil || len(userIDs) == 0 {
		return nil
	}
	nextVersion := func(prev int64) int64 {
		if prev < 1 {
			return 2
		}
		return prev + 1
	}
	hasStaffTable, err := AdtyTableExists(tx, &AdtySiteStaff{})
	if err != nil {
		return err
	}
	if hasStaffTable {
		var staffs []AdtySiteStaff
		if err := tx.Select("id", "user_id", "disabled_auth_version").
			Where("user_id IN ? AND status = ? AND disabled_auth_version > 0", userIDs, "disabled").
			Find(&staffs).Error; err != nil {
			return err
		}
		for _, s := range staffs {
			prev := prevAuthVersionByID[s.UserId]
			if prev > 0 && s.DisabledAuthVersion == prev {
				if err := tx.Model(&AdtySiteStaff{}).Where("id = ?", s.Id).
					Update("disabled_auth_version", nextVersion(prev)).Error; err != nil {
					return err
				}
			}
		}
	}
	hasTeamMemberTable, err := AdtyTableExists(tx, &AdtyTeamMember{})
	if err != nil {
		return err
	}
	if hasTeamMemberTable {
		var members []AdtyTeamMember
		if err := tx.Select("id", "user_id", "disabled_auth_version").
			Where("user_id IN ? AND independent_employee = ? AND status = ? AND disabled_auth_version > 0",
				userIDs, true, AdtyTeamMemberDisabled).
			Find(&members).Error; err != nil {
			return err
		}
		for _, m := range members {
			prev := prevAuthVersionByID[m.UserId]
			if prev > 0 && m.DisabledAuthVersion == prev {
				if err := tx.Model(&AdtyTeamMember{}).Where("id = ?", m.Id).
					Update("disabled_auth_version", nextVersion(prev)).Error; err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func ApplyManagedUserAccessForActorTx(tx *gorm.DB, user *User, actorRole int, denyAdminTarget bool) (bool, error) {
	if tx == nil || user == nil || user.Id <= 0 {
		return false, fmt.Errorf("invalid managed user update")
	}
	// R4-06: Pre-lock scoped employee tables before locking users(id).
	if err := PreLockScopedEmployeeRowsTx(tx, user.Id); err != nil {
		return false, err
	}
	var current User
	if err := lockForUpdate(tx).Select("id", "role", "status", "site_id", "staff_site_id", "auth_version").Where("id = ?", user.Id).First(&current).Error; err != nil {
		return false, err
	}
	if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= current.Role {
		return false, ErrUserQuotaPermission
	}
	if current.Role == common.RoleRootUser && (user.Status == common.UserStatusDisabled || (user.Role != 0 && user.Role < common.RoleRootUser)) {
		return false, ErrUserQuotaPermission
	}
	if denyAdminTarget && current.Role >= common.RoleAdminUser {
		return false, ErrAdminTargetSessionRequired
	}
	hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil {
		return false, err
	}
	hasStaffTable, err := AdtyTableExists(tx, &AdtySiteStaff{})
	if err != nil {
		return false, err
	}
	hasTeamMemberTable, err := AdtyTableExists(tx, &AdtyTeamMember{})
	if err != nil {
		return false, err
	}
	updates := map[string]any{}
	if user.Role != 0 && user.Role != current.Role {
		if user.Role >= common.RoleAdminUser && user.Role > current.Role {
			if current.SiteId > 0 || current.StaffSiteId > 0 {
				return false, ErrCannotPromoteScopedUser
			}
			if hasSiteTable {
				var ownerCount int64
				if err := tx.Model(&AdtySite{}).
					Where("owner_user_id = ?", current.Id).
					Count(&ownerCount).Error; err != nil {
					return false, err
				}
				if ownerCount > 0 {
					return false, ErrCannotPromoteScopedUser
				}
			}
			if hasTeamMemberTable {
				var empCount int64
				if err := tx.Model(&AdtyTeamMember{}).
					Where("user_id = ? AND independent_employee = ?", current.Id, true).
					Count(&empCount).Error; err != nil {
					return false, err
				}
				if empCount > 0 {
					return false, ErrCannotPromoteScopedUser
				}
			}
		}
		updates["role"] = user.Role
	}
	clearScopedDisableVersions := false
	rebindStaffDisableVersion := false
	rebindTeamDisableVersion := false
	if user.Status == common.UserStatusDisabled {
		if current.Status != common.UserStatusDisabled {
			updates["status"] = common.UserStatusDisabled
		}
		// R4-06: Even if already disabled by a site owner or team leader, a platform
		// disable must revoke owner/leader re-enable authority by clearing disabled_auth_version.
		if current.StaffSiteId > 0 && hasStaffTable {
			var stamped int64
			if err := tx.Model(&AdtySiteStaff{}).Where("user_id = ? AND disabled_auth_version <> 0", current.Id).Count(&stamped).Error; err != nil {
				return false, err
			}
			if stamped > 0 {
				clearScopedDisableVersions = true
			}
		}
		if hasTeamMemberTable {
			var stamped int64
			if err := tx.Model(&AdtyTeamMember{}).Where("user_id = ? AND independent_employee = ? AND disabled_auth_version <> 0", current.Id, true).Count(&stamped).Error; err != nil {
				return false, err
			}
			if stamped > 0 {
				clearScopedDisableVersions = true
			}
		}
	} else if user.Status != 0 && user.Status != current.Status {
		// R2-31 / R4-06: Prevent admin enable from resurrecting deleted staff or
		// bypassing owner-only disable; if platform-banned while owner-disabled
		// (or legacy disabled_auth_version == 0), lift only the platform ban by
		// rebinding disabled_auth_version so the site owner regains enable control.
		if user.Status == common.UserStatusEnabled && current.StaffSiteId > 0 {
			if hasSiteTable {
				var site AdtySite
				if err := tx.Select("id", "status").Where("id = ?", current.StaffSiteId).Limit(1).Find(&site).Error; err != nil {
					return false, err
				}
				if site.Id == 0 || site.Status != AdtySiteStatusActive {
					return false, common.NewMessage("Cannot enable a staff account of a closed site")
				}
			}
			if hasStaffTable {
				var staff AdtySiteStaff
				res := tx.Where("user_id = ?", current.Id).Limit(1).Find(&staff)
				if res.Error != nil {
					return false, res.Error
				}
				if res.RowsAffected == 0 || staff.Status == "deleted" {
					return false, common.NewMessage("Deleted site staff accounts cannot be re-enabled")
				}
				if staff.Status != "enabled" {
					if current.Status == common.UserStatusDisabled && (staff.DisabledAuthVersion == 0 || staff.DisabledAuthVersion != current.AuthVersion) {
						rebindStaffDisableVersion = true
					} else {
						return false, common.NewMessage("Disabled site staff accounts must be re-enabled by the site owner")
					}
				}
			}
		}
		// R3-022 / R4-06: Same dual-control lift for independent team employees.
		if user.Status == common.UserStatusEnabled && hasTeamMemberTable {
			var empMembers []AdtyTeamMember
			if err := tx.Where("user_id = ? AND independent_employee = ?", current.Id, true).Find(&empMembers).Error; err != nil {
				return false, err
			}
			hasTeamTable := false
			if len(empMembers) > 0 {
				var teamErr error
				hasTeamTable, teamErr = AdtyTableExists(tx, &AdtyTeam{})
				if teamErr != nil {
					return false, teamErr
				}
			}
			for _, m := range empMembers {
				if m.Status == AdtyTeamMemberDeleted || m.Status == AdtyTeamMemberLeft || m.DeletedAt != 0 {
					return false, common.NewMessage("Deleted or removed team employee accounts cannot be re-enabled")
				}
				if hasTeamTable && m.TeamId > 0 {
					var team AdtyTeam
					if err := tx.Select("id", "status").Where("id = ?", m.TeamId).Limit(1).Find(&team).Error; err != nil {
						return false, err
					}
					if team.Id == 0 || team.Status != AdtyTeamStatusActive {
						return false, common.NewMessage("Cannot enable an employee account of a closed team")
					}
				}
				if m.Status == AdtyTeamMemberDisabled {
					if current.Status == common.UserStatusDisabled && (m.DisabledAuthVersion == 0 || m.DisabledAuthVersion != current.AuthVersion) {
						rebindTeamDisableVersion = true
					} else {
						return false, common.NewMessage("Team-disabled employee accounts must be re-enabled by the team leader")
					}
				}
			}
		}
		if rebindStaffDisableVersion || rebindTeamDisableVersion {
			// Lift platform ban without activating an owner/leader-disabled employee.
			user.Status = current.Status
		} else {
			updates["status"] = user.Status
		}
	}
	if len(updates) == 0 && !clearScopedDisableVersions && !rebindStaffDisableVersion && !rebindTeamDisableVersion {
		return false, nil
	}
	next, err := IncrementUserAuthVersionWithTx(tx, user.Id)
	if err != nil {
		return false, err
	}
	if clearScopedDisableVersions || (user.Status == common.UserStatusDisabled && user.Status != current.Status) {
		if current.StaffSiteId > 0 && hasStaffTable {
			if err := tx.Model(&AdtySiteStaff{}).Where("user_id = ?", current.Id).Update("disabled_auth_version", 0).Error; err != nil {
				return false, err
			}
		}
		if hasTeamMemberTable {
			if err := tx.Model(&AdtyTeamMember{}).Where("user_id = ? AND independent_employee = ?", current.Id, true).Update("disabled_auth_version", 0).Error; err != nil {
				return false, err
			}
		}
	}
	if rebindStaffDisableVersion && hasStaffTable {
		if err := tx.Model(&AdtySiteStaff{}).Where("user_id = ? AND status = ?", current.Id, "disabled").Update("disabled_auth_version", next).Error; err != nil {
			return false, err
		}
	}
	if rebindTeamDisableVersion && hasTeamMemberTable {
		if err := tx.Model(&AdtyTeamMember{}).Where("user_id = ? AND independent_employee = ? AND status = ?", current.Id, true, AdtyTeamMemberDisabled).Update("disabled_auth_version", next).Error; err != nil {
			return false, err
		}
	}
	if (user.Status == common.UserStatusDisabled && (user.Status != current.Status || clearScopedDisableVersions)) ||
		(user.Role != 0 && user.Role < current.Role) {
		if _, err := DeleteUserAccessTokensWithTx(tx, user.Id); err != nil {
			return false, err
		}
	}
	if len(updates) > 0 {
		if err := tx.Model(&User{}).Where("id = ?", user.Id).Updates(updates).Error; err != nil {
			return false, err
		}
	}
	user.AuthVersion = next
	return true, nil
}

func (user *User) Edit(updatePassword bool) error {
	var previousAuthVersion int64
	if err := DB.Model(&User{}).Where("id = ?", user.Id).Select("auth_version").Find(&previousAuthVersion).Error; err != nil {
		return err
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		return user.EditWithTx(tx, updatePassword)
	}); err != nil {
		return err
	}
	if err := updateUserCache(*user); err != nil {
		return err
	}
	if user.AuthVersion > previousAuthVersion {
		_, err := RevokeAllUserSessions(user.Id, "user_security_changed")
		return err
	}
	return nil
}

func (user *User) EditWithTx(tx *gorm.DB, updatePassword bool) error {
	return user.EditWithOptionsTx(tx, updatePassword, true)
}

func (user *User) EditWithOptionsTx(tx *gorm.DB, updatePassword bool, updateGroup bool) error {
	var err error
	if updatePassword {
		user.Password, err = common.HashAccountPassword(user.Password)
		if err != nil {
			return err
		}
	}

	newUser := *user
	newUser.Username = strings.TrimSpace(newUser.Username)
	user.Username = newUser.Username
	if newUser.Username == "" || !ValidateUsernameNoControl(newUser.Username) {
		return common.NewMessage("Invalid parameters")
	}
	updates := map[string]any{
		"username":     newUser.Username,
		"display_name": newUser.DisplayName,
		"remark":       newUser.Remark,
	}
	if updateGroup {
		updates["group"] = newUser.Group
	}
	if updatePassword {
		updates["password"] = newUser.Password
	}

	// R5-18 / R6-05: Only pre-lock adty_groups when the caller intends to update
	// group (preserving canonical adty_groups -> users lock order and allowing
	// non-group edits on users with legacy soft-deleted groups).
	var targetGroupDeleted bool
	if updateGroup && newUser.Group != "" {
		targetGroupDeleted, err = preLockAdtyGroupRowAllowDeletedTx(tx, newUser.Group)
		if err != nil {
			return err
		}
	}
	if err = PreLockScopedEmployeeRowsTx(tx, user.Id); err != nil {
		return err
	}
	current := User{}
	if err = lockForUpdate(tx).First(&current, user.Id).Error; err != nil {
		return err
	}
	if err = EnsureUsernameAvailableWithTx(tx, newUser.Username, user.Id); err != nil {
		return err
	}
	if updateGroup && newUser.Group != current.Group && targetGroupDeleted {
		return ErrAdtyGroupNotFound
	}
	passwordChanged := updatePassword && current.Password != newUser.Password
	groupChanged := updateGroup && current.Group != newUser.Group
	authChanged := passwordChanged || groupChanged
	if authChanged {
		newUser.AuthVersion, err = IncrementUserAuthVersionWithTx(tx, user.Id)
		if err != nil {
			return err
		}
		if err = SyncStaffAndTeamDisabledAuthVersionTx(tx, user.Id, current.AuthVersion, newUser.AuthVersion); err != nil {
			return err
		}
	}
	if passwordChanged {
		if _, err = DeleteUserAccessTokensWithTx(tx, user.Id); err != nil {
			return err
		}
	}
	if err = tx.Model(&current).Updates(updates).Error; err != nil {
		if isUsernameUniqueViolation(err) {
			return ErrUsernameAlreadyTaken
		}
		return err
	}
	return tx.First(user, user.Id).Error
}

// ErrSiteOwnerRootRequired is returned when a non-root administrator attempts to
// modify a site owner's (including archived owner's) password, 2FA, or bindings.
var ErrSiteOwnerRootRequired = errors.New("only root administrator may modify site owner security credentials")

// AdtyIsAnySiteOwnerTx reports inside tx whether userId owns any active, closing,
// closed (archived), or deleting subsite. Performs a plain SELECT (no row lock).
func AdtyIsAnySiteOwnerTx(tx *gorm.DB, userId int) (bool, error) {
	if tx == nil || userId <= 0 {
		return false, nil
	}
	hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil || !hasSiteTable {
		return false, err
	}
	var count int64
	if err := tx.Model(&AdtySite{}).
		Where("owner_user_id = ? AND status IN ?", userId, []string{
			AdtySiteStatusActive,
			AdtySiteStatusClosing,
			AdtySiteStatusClosed,
			AdtySiteStatusDeleting,
		}).
		Limit(1).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func (user *User) ClearBindingForActor(bindingType string, actorRole int, denyAdminTarget bool) error {
	return user.ClearBindingForActorWithAuditAndHook(bindingType, actorRole, denyAdminTarget, nil, nil)
}

func (user *User) ClearBindingForActorWithAudit(bindingType string, actorRole int, denyAdminTarget bool, auditEvent *AuditLog) error {
	return user.ClearBindingForActorWithAuditAndHook(bindingType, actorRole, denyAdminTarget, auditEvent, nil)
}

func (user *User) ClearBindingForActorWithAuditAndHook(bindingType string, actorRole int, denyAdminTarget bool, auditEvent *AuditLog, onTx func(tx *gorm.DB, isSiteOwner bool) error) error {
	if user.Id == 0 {
		return errors.New("user id is empty")
	}

	bindingColumnMap := map[string]string{
		"email":    "email",
		"telegram": "telegram_id",
	}

	column, ok := bindingColumnMap[bindingType]
	if !ok {
		return errors.New("invalid binding type")
	}

	if err := DB.Transaction(func(tx *gorm.DB) error {
		var current User
		if err := lockForUpdate(tx).Select("id", "role").First(&current, user.Id).Error; err != nil {
			return err
		}
		if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= current.Role {
			return ErrUserQuotaPermission
		}
		if denyAdminTarget && current.Role >= common.RoleAdminUser {
			return ErrAdminTargetSessionRequired
		}
		isSiteOwner, ownerErr := AdtyIsAnySiteOwnerTx(tx, user.Id)
		if ownerErr != nil {
			return ownerErr
		}
		if isSiteOwner && actorRole > 0 && actorRole != common.RoleRootUser {
			return ErrSiteOwnerRootRequired
		}
		if err := tx.Model(&User{}).Where("id = ?", user.Id).Update(column, "").Error; err != nil {
			return err
		}
		if onTx != nil {
			if err := onTx(tx, isSiteOwner); err != nil {
				return err
			}
		}
		if auditEvent != nil {
			return AppendAuditIntentTx(tx, *auditEvent)
		}
		return nil
	}); err != nil {
		return err
	}

	if err := DB.Where("id = ?", user.Id).First(user).Error; err != nil {
		return err
	}

	return updateUserCache(*user)
}
