package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const siteEmailUniqueIndex = "ux_users_site_normalized_email"

// SiteEmailCodeKey scopes a verification or password-reset code to one site so
// the same address on two sites cannot share or consume each other's codes.
func SiteEmailCodeKey(email string, siteID int) string {
	return strconv.Itoa(siteID) + ":" + NormalizeEmail(email)
}

func siteEmailLockKey(email string, siteID int) string {
	return SiteEmailCodeKey(email, siteID)
}

// PasswordResetCodeKey binds a password-reset challenge to one account: the
// site-scoped email, unique user_id, username, inherited-site mapping, and
// current auth_version so password changes, revocations, or Root Break-Glass
// immediately invalidate any pre-existing reset token.
func PasswordResetCodeKey(user *User) string {
	if user == nil {
		return ""
	}
	return fmt.Sprintf("%s:%d:%s:%d:%d", SiteEmailCodeKey(user.Email, user.SiteId), user.Id, NormalizeUsername(user.Username), user.InheritedFromSiteId, user.AuthVersion)
}

func findSiteOwnerForEmailChallenge(email string, siteID int) (*User, error) {
	if siteID <= 0 || DB == nil {
		return nil, ErrEmailNotFound
	}
	hasSiteTable, err := AdtyTableExists(DB, &AdtySite{})
	if err != nil {
		return nil, err
	}
	if !hasSiteTable {
		return nil, ErrEmailNotFound
	}
	var site AdtySite
	if err := DB.Select("id", "owner_user_id", "status").
		Where("id = ? AND status NOT IN (?, ?, ?)", siteID, AdtySiteStatusClosed, AdtySiteStatusDeleting, AdtySiteStatusPending).
		First(&site).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEmailNotFound
		}
		return nil, err
	}
	if site.OwnerUserId <= 0 {
		return nil, ErrEmailNotFound
	}
	var owner User
	if err := DB.Where("id = ? AND site_id = 0 AND LOWER(email) = ?", site.OwnerUserId, email).First(&owner).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEmailNotFound
		}
		return nil, err
	}
	return &owner, nil
}

func isActiveSiteOwnerForSite(userID, siteID int) (bool, error) {
	if userID <= 0 || siteID <= 0 || DB == nil {
		return false, nil
	}
	hasSiteTable, err := AdtyTableExists(DB, &AdtySite{})
	if err != nil {
		return false, err
	}
	if !hasSiteTable {
		return false, nil
	}
	var count int64
	if err := DB.Model(&AdtySite{}).
		Where("id = ? AND owner_user_id = ? AND status NOT IN (?, ?, ?)", siteID, userID, AdtySiteStatusClosed, AdtySiteStatusDeleting, AdtySiteStatusPending).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// IsEligibleForSelfServicePasswordResetTx checks whether user may initiate or complete
// public email-based self-service password reset on reqSiteID.
// Admins, Root, and subsite staff are unconditionally excluded; active/closing/pending/deleting
// subsite owners are excluded on the main site (reqSiteID == 0) so they only recover on their
// own subsite domain (while purely closed/archived site owners may still recover on the main site).
func IsEligibleForSelfServicePasswordResetTx(tx *gorm.DB, user *User, reqSiteID int) (bool, error) {
	if user == nil || user.Id <= 0 || user.Status != common.UserStatusEnabled {
		return false, nil
	}
	if user.Role >= common.RoleAdminUser || user.StaffSiteId != 0 {
		return false, nil
	}
	if tx == nil {
		tx = DB
	}
	if tx == nil {
		return true, nil
	}
	if reqSiteID == 0 && user.SiteId == 0 {
		hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
		if err != nil {
			return false, err
		}
		if hasSiteTable {
			var count int64
			if err := tx.Model(&AdtySite{}).
				Where("owner_user_id = ? AND status IN ?", user.Id, []string{
					AdtySiteStatusPending,
					AdtySiteStatusActive,
					AdtySiteStatusClosing,
					AdtySiteStatusDeleting,
				}).
				Count(&count).Error; err != nil {
				return false, err
			}
			if count > 0 {
				return false, nil
			}
		}
	}
	if reqSiteID > 0 && user.SiteId == 0 {
		hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
		if err != nil {
			return false, err
		}
		if !hasSiteTable {
			return false, nil
		}
		var count int64
		if err := tx.Model(&AdtySite{}).
			Where("id = ? AND owner_user_id = ? AND status NOT IN (?, ?, ?)", reqSiteID, user.Id, AdtySiteStatusClosed, AdtySiteStatusDeleting, AdtySiteStatusPending).
			Count(&count).Error; err != nil {
			return false, err
		}
		if count == 0 {
			return false, nil
		}
	}
	if reqSiteID > 0 && user.SiteId > 0 && user.SiteId != reqSiteID {
		return false, nil
	}
	return true, nil
}

func IsEligibleForSelfServicePasswordReset(user *User, reqSiteID int) (bool, error) {
	return IsEligibleForSelfServicePasswordResetTx(DB, user, reqSiteID)
}

// GetUniqueUserOrSiteOwnerByEmail resolves a unique account matching email on siteID.
// On sub-sites (siteID > 0), the site's independent owner account (users.site_id = 0)
// is also eligible so site owners can sign in and recover passwords on their own domain.
func GetUniqueUserOrSiteOwnerByEmail(email string, siteID int) (*User, error) {
	email = NormalizeEmail(email)
	if email == "" {
		return nil, ErrEmailNotFound
	}
	var users []User
	if err := DB.Where("LOWER(email) = ? AND site_id = ?", email, siteID).Limit(2).Find(&users).Error; err != nil {
		return nil, err
	}
	if siteID > 0 {
		owner, err := findSiteOwnerForEmailChallenge(email, siteID)
		if err != nil && !errors.Is(err, ErrEmailNotFound) {
			return nil, err
		}
		if owner != nil {
			duplicate := false
			for i := range users {
				if users[i].Id == owner.Id {
					duplicate = true
					break
				}
			}
			if !duplicate {
				users = append(users, *owner)
			}
		}
	}
	switch len(users) {
	case 0:
		return nil, ErrEmailNotFound
	case 1:
		return &users[0], nil
	default:
		return nil, ErrEmailAmbiguous
	}
}

// ResolveUserForEmailChallenge locates the account a login or reset challenge
// should bind to. Email alone is accepted only when it uniquely identifies a
// user on the site. When the same site has more than one account with that
// email, username is required and must belong to that email and site.
func ResolveUserForEmailChallenge(email, username string, siteID int) (*User, error) {
	email = NormalizeEmail(email)
	username = strings.TrimSpace(username)
	if username != "" {
		user, err := findLiveUserByUsername(DB, username)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrEmailNotFound
			}
			return nil, err
		}
		if user.SiteId != siteID {
			if !(siteID > 0 && user.SiteId == 0) {
				return nil, ErrEmailNotFound
			}
			isOwner, ownerErr := isActiveSiteOwnerForSite(user.Id, siteID)
			if ownerErr != nil {
				return nil, ownerErr
			}
			if !isOwner {
				return nil, ErrEmailNotFound
			}
		}
		if email != "" && NormalizeEmail(user.Email) != email {
			return nil, ErrEmailNotFound
		}
		return user, nil
	}
	if email == "" {
		return nil, ErrEmailNotFound
	}
	return GetUniqueUserOrSiteOwnerByEmail(email, siteID)
}

func siteIDForUser(tx *gorm.DB, userID int) (int, error) {
	if tx == nil {
		tx = DB
	}
	var user User
	if err := tx.Select("site_id").First(&user, userID).Error; err != nil {
		return 0, err
	}
	return user.SiteId, nil
}

func createUserWithEmailConflict(tx *gorm.DB, user *User) error {
	if err := tx.Create(user).Error; err != nil {
		if isSiteEmailUniqueViolation(err) {
			return ErrEmailAlreadyTaken
		}
		if isUsernameUniqueViolation(err) {
			return ErrUsernameAlreadyTaken
		}
		return err
	}
	return nil
}

func isSiteEmailUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return strings.Contains(pgErr.ConstraintName, siteEmailUniqueIndex)
	}
	if !isAdtyUniqueViolation(err) {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, strings.ToLower(siteEmailUniqueIndex)) ||
		(strings.Contains(text, "users.site_id") && strings.Contains(text, "email"))
}

// EnsureSiteEmailUniqueIndex makes a non-empty email unique within a live site
// identity. Inherited main-site accounts keep a distinct inherited_from_site_id
// so the same address can exist next to a pre-existing main account (A.16.3)
// without being merged. Empty emails may still repeat. Conflicting rows that
// share site_id, email, and inherited_from_site_id must be resolved first.
func EnsureSiteEmailUniqueIndex(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("site email unique index: database is nil")
	}
	hasUserTable, err := AdtyTableExists(db, &User{})
	if err != nil {
		return err
	}
	if !hasUserTable {
		return nil
	}
	if err := ensureInheritedFromSiteIDColumn(db); err != nil {
		return err
	}
	var duplicates int64
	if err := db.Raw(`
		SELECT COUNT(*) FROM (
			SELECT site_id, inherited_from_site_id, LOWER(email) AS normalized_email
			FROM users
			WHERE email <> ''
			GROUP BY site_id, inherited_from_site_id, LOWER(email)
			HAVING COUNT(*) > 1
		) AS duplicated
	`).Scan(&duplicates).Error; err != nil {
		return fmt.Errorf("count duplicate site emails: %w", err)
	}
	if duplicates > 0 {
		return fmt.Errorf("duplicate site emails must be resolved before the unique index")
	}
	current, err := siteEmailUniqueIndexIsCurrent(db)
	if err != nil {
		return err
	}
	if current {
		return nil
	}
	if err := dropSiteEmailUniqueIndex(db); err != nil {
		return err
	}
	return createExprUniqueIndexIdempotent(db, "users", siteEmailUniqueIndex, "site_id, LOWER(email), inherited_from_site_id", "email <> ''")
}

func ensureInheritedFromSiteIDColumn(db *gorm.DB) error {
	hasCol, err := AdtyColumnExists(db, &User{}, "inherited_from_site_id")
	if err != nil {
		return err
	}
	if hasCol {
		return nil
	}
	if err := db.Migrator().AddColumn(&User{}, "InheritedFromSiteId"); err != nil {
		return fmt.Errorf("add inherited_from_site_id: %w", err)
	}
	return nil
}

func dropSiteEmailUniqueIndex(db *gorm.DB) error {
	if err := dropIndexIfExists(db, "users", siteEmailUniqueIndex); err != nil {
		return fmt.Errorf("drop site email unique index: %w", err)
	}
	return nil
}

func siteEmailUniqueIndexIsCurrent(db *gorm.DB) (bool, error) {
	if !db.Migrator().HasIndex("users", siteEmailUniqueIndex) {
		return false, nil
	}
	definition, supported, err := readIndexDefinition(db, siteEmailUniqueIndex)
	if err != nil {
		return false, fmt.Errorf("inspect site email unique index: %w", err)
	}
	if !supported {
		return false, nil
	}
	normalized := strings.ToLower(definition)
	return strings.Contains(normalized, "inherited_from_site_id") && strings.Contains(normalized, "lower(email)"), nil
}

// ListPasswordResetUsernames returns only accounts eligible on the requesting site.
func ListPasswordResetUsernames(email string, siteID int) ([]string, error) {
	tx := DB
	hasSites, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil {
		return nil, err
	}
	query := tx.Model(&User{}).Select("id", "username").Where("site_id = ? AND LOWER(email) = ? AND status = ? AND role < ? AND staff_site_id = 0",
		siteID, NormalizeEmail(email), common.UserStatusEnabled, common.RoleAdminUser)
	if hasSites {
		activeOwners := tx.Model(&AdtySite{}).Select("1").Where("owner_user_id = users.id AND status IN ?", []string{
			AdtySiteStatusPending, AdtySiteStatusActive, AdtySiteStatusClosing, AdtySiteStatusDeleting,
		})
		query = query.Where("NOT EXISTS (?)", activeOwners)
	}
	var names []string
	seen := make(map[string]struct{})
	var page []User
	err = query.FindInBatches(&page, 200, func(_ *gorm.DB, _ int) error {
		for _, u := range page {
			if name := strings.TrimSpace(u.Username); name != "" {
				if _, ok := seen[name]; !ok {
					seen[name] = struct{}{}
					names = append(names, name)
				}
			}
		}
		return nil
	}).Error
	if err != nil {
		return nil, err
	}
	if siteID > 0 && hasSites {
		owner, ownerErr := findSiteOwnerForEmailChallenge(email, siteID)
		if ownerErr != nil && !errors.Is(ownerErr, ErrEmailNotFound) {
			return nil, ownerErr
		}
		if owner != nil {
			eligible, eligErr := IsEligibleForSelfServicePasswordResetTx(tx, owner, siteID)
			if eligErr != nil {
				return nil, eligErr
			}
			if eligible {
				if name := strings.TrimSpace(owner.Username); name != "" {
					if _, ok := seen[name]; !ok {
						names = append(names, name)
					}
				}
			}
		}
	}
	return names, nil
}
