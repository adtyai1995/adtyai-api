package service

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// BreakGlassOptions captures validated options for local server-side Root
// emergency recovery (G.14 #6). Cleartext password flags on the command line
// are strictly forbidden.
type BreakGlassOptions struct {
	Username         string
	Reason           string
	Reset2FA         bool
	ResetPassword    bool
	GeneratePassword bool
	PasswordStdin    bool
	NewPassword      string
	Operator         string
}

// BreakGlassResult summarizes the committed emergency recovery action.
type BreakGlassResult struct {
	UserID              int
	Username            string
	Reset2FA            bool
	ResetPassword       bool
	GeneratedPassword   string
	NewAuthVersion      int64
	MustChangePassword  bool
	TwoFARebindRequired bool
	AuditEventID        string
	Warnings            []string
}

const (
	breakGlassPasswordLength = 24
	breakGlassPasswordChars  = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#$%^&*()-_=+"
)

// GenerateBreakGlassPassword generates a high-entropy one-time temporary
// password for Root emergency recovery.
func GenerateBreakGlassPassword() (string, error) {
	maxIdx := big.NewInt(int64(len(breakGlassPasswordChars)))
	buf := make([]byte, breakGlassPasswordLength)
	for i := range buf {
		n, err := rand.Int(rand.Reader, maxIdx)
		if err != nil {
			return "", fmt.Errorf("failed to generate random password: %w", err)
		}
		buf[i] = breakGlassPasswordChars[n.Int64()]
	}
	return string(buf), nil
}

func validBreakGlassPassword(password string) bool {
	length := utf8.RuneCountInString(password)
	return utf8.ValidString(password) && length >= 12 && length <= common.MaxAccountPasswordLength
}

// ParseBreakGlassCLIArgs parses break-glass CLI flags while explicitly
// rejecting any --password / -password cleartext CLI argument (G.14 #6).
func ParseBreakGlassCLIArgs(args []string, stdin io.Reader) (BreakGlassOptions, error) {
	for _, arg := range args {
		trimmed := strings.TrimSpace(arg)
		if trimmed == "--password" || trimmed == "-password" ||
			strings.HasPrefix(trimmed, "--password=") || strings.HasPrefix(trimmed, "-password=") {
			return BreakGlassOptions{}, errors.New("passing a password via --password CLI argument is forbidden; use --generate-password or --password-stdin")
		}
	}

	fs := flag.NewFlagSet("break-glass", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var opts BreakGlassOptions
	var resetTOTP bool
	fs.StringVar(&opts.Username, "username", "", "Target Root username (required if multiple Root accounts exist)")
	fs.StringVar(&opts.Reason, "reason", "", "Mandatory audit reason for break-glass recovery")
	fs.BoolVar(&opts.Reset2FA, "reset-2fa", false, "Clear Root 2FA/TOTP enrollment and require re-binding on next login")
	fs.BoolVar(&resetTOTP, "reset-totp", false, "Alias for --reset-2fa")
	fs.BoolVar(&opts.ResetPassword, "reset-password", false, "Reset Root password and set must_change_password=true")
	fs.BoolVar(&opts.GeneratePassword, "generate-password", false, "Generate a high-entropy one-time temporary password (implies --reset-password)")
	fs.BoolVar(&opts.PasswordStdin, "password-stdin", false, "Read replacement password from stdin (implies --reset-password)")
	fs.StringVar(&opts.Operator, "operator", "local-cli", "Operator identifier recorded in immutable audit log")

	if err := fs.Parse(args); err != nil {
		return BreakGlassOptions{}, err
	}
	if resetTOTP {
		opts.Reset2FA = true
	}
	if opts.GeneratePassword || opts.PasswordStdin {
		opts.ResetPassword = true
	}
	if opts.GeneratePassword && opts.PasswordStdin {
		return BreakGlassOptions{}, errors.New("--generate-password and --password-stdin are mutually exclusive")
	}
	opts.Username = strings.TrimSpace(opts.Username)
	opts.Reason = strings.TrimSpace(opts.Reason)
	opts.Operator = strings.TrimSpace(opts.Operator)
	if opts.Operator == "" {
		opts.Operator = "local-cli"
	}
	if !opts.Reset2FA && !opts.ResetPassword {
		return BreakGlassOptions{}, errors.New("at least one action is required: --reset-2fa and/or --reset-password (--generate-password or --password-stdin)")
	}
	if opts.Reason == "" {
		return BreakGlassOptions{}, errors.New("--reason is required for immutable audit logging")
	}
	if opts.ResetPassword {
		if opts.PasswordStdin {
			if stdin == nil {
				return BreakGlassOptions{}, errors.New("stdin is unavailable for --password-stdin")
			}
			reader := bufio.NewReader(stdin)
			line, err := reader.ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return BreakGlassOptions{}, fmt.Errorf("failed to read password from stdin: %w", err)
			}
			opts.NewPassword = strings.TrimRight(line, "\r\n")
			if !validBreakGlassPassword(opts.NewPassword) {
				return BreakGlassOptions{}, errors.New("password read from stdin must be between 12 and 128 characters")
			}
		} else {
			opts.GeneratePassword = true
		}
	}
	return opts, nil
}

// ExecuteBreakGlassAction runs the atomic DB update, mandatory immutable audit
// log persistence to LOG_DB (never silently continuing on failure), session &
// PAT revocation, auth_version bump, and Redis auth cache broadcast (G.14 #6).
func ExecuteBreakGlassAction(opts BreakGlassOptions) (*BreakGlassResult, error) {
	if model.DB == nil {
		return nil, errors.New("primary database is not initialized")
	}
	if model.LOG_DB == nil {
		return nil, errors.New("audit log database (LOG_DB) is not initialized; break-glass cannot proceed without immutable audit logging")
	}
	if !opts.Reset2FA && !opts.ResetPassword {
		return nil, errors.New("no break-glass action specified")
	}
	opts.Reason = strings.TrimSpace(opts.Reason)
	if opts.Reason == "" {
		return nil, errors.New("audit reason is required")
	}
	if opts.Operator == "" {
		opts.Operator = "local-cli"
	}

	var generatedPassword string
	var passwordHash string
	if opts.ResetPassword {
		rawPassword := opts.NewPassword
		if opts.GeneratePassword || rawPassword == "" {
			var err error
			rawPassword, err = GenerateBreakGlassPassword()
			if err != nil {
				return nil, err
			}
			generatedPassword = rawPassword
		}
		if !validBreakGlassPassword(rawPassword) {
			return nil, errors.New("break-glass password must be between 12 and 128 characters")
		}
		var err error
		passwordHash, err = common.HashAccountPassword(rawPassword)
		if err != nil {
			return nil, fmt.Errorf("failed to hash break-glass password: %w", err)
		}
	}

	res := &BreakGlassResult{
		Reset2FA:          opts.Reset2FA,
		ResetPassword:     opts.ResetPassword,
		GeneratedPassword: generatedPassword,
	}

	var auditEntry model.AuditLog
	var rootEmail string
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var roots []model.User
		q := model.AdtyLockForUpdate(tx).Where("role = ?", common.RoleRootUser)
		if opts.Username != "" {
			q = q.Where("username = ?", opts.Username)
		}
		if err := q.Order("id ASC").Find(&roots).Error; err != nil {
			return err
		}
		if len(roots) == 0 {
			return errors.New("no matching Root account found")
		}
		if len(roots) > 1 {
			return errors.New("multiple Root accounts found; specify --username explicitly")
		}
		root := roots[0]
		rootEmail = root.Email

		var existingTwoFA model.TwoFA
		twoFAErr := model.AdtyLockForUpdate(tx).Where("user_id = ?", root.Id).First(&existingTwoFA).Error
		hadTwoFA := twoFAErr == nil && existingTwoFA.IsEnabled
		if twoFAErr != nil && !errors.Is(twoFAErr, gorm.ErrRecordNotFound) {
			return twoFAErr
		}

		updates := map[string]any{}
		if opts.ResetPassword {
			updates["password"] = passwordHash
			updates["must_change_password"] = true
			res.MustChangePassword = true
		} else {
			res.MustChangePassword = root.MustChangePassword
		}
		if opts.Reset2FA {
			if err := tx.Unscoped().Where("user_id = ?", root.Id).Delete(&model.TwoFA{}).Error; err != nil {
				return fmt.Errorf("failed to clear 2FA record: %w", err)
			}
			updates["twofa_rebind_required"] = true
			res.TwoFARebindRequired = true
		} else {
			res.TwoFARebindRequired = root.TwoFARebindRequired
		}

		if len(updates) > 0 {
			if err := tx.Model(&model.User{}).Where("id = ?", root.Id).Updates(updates).Error; err != nil {
				return err
			}
		}

		nextVersion, err := model.IncrementUserAuthVersionWithTx(tx, root.Id)
		if err != nil {
			return err
		}
		if _, err := model.DeleteUserAccessTokensWithTx(tx, root.Id); err != nil {
			return err
		}
		nowUnix := time.Now().Unix()
		if err := tx.Model(&model.UserSession{}).
			Where("user_id = ? AND status <> ?", root.Id, model.UserSessionStatusRevoked).
			Updates(map[string]any{
				"status":         model.UserSessionStatusRevoked,
				"revoked_at":     nowUnix,
				"revoked_reason": "root_break_glass",
			}).Error; err != nil {
			return err
		}

		res.UserID = root.Id
		res.Username = root.Username
		res.NewAuthVersion = nextVersion

		siteID := 0
		entry, err := model.PrepareOfficialAuditLog(nil, model.OfficialAuditWrite{
			UserId:     root.Id,
			Username:   root.Username,
			ActorRole:  common.RoleRootUser,
			SiteID:     &siteID,
			ObjectType: "admin.user",
			ObjectID:   fmt.Sprintf("%d", root.Id),
			Action:     "root.break_glass",
			Category:   model.AuditCategorySecurity,
			Reason:     opts.Reason,
			Result:     model.AuditResultSuccess,
			Success:    true,
			Status:     200,
			AuthMethod: "break_glass_cli",
			Before: map[string]any{
				"username":              root.Username,
				"auth_version":          root.AuthVersion,
				"has_twofa":             hadTwoFA,
				"must_change_password":  root.MustChangePassword,
				"twofa_rebind_required": root.TwoFARebindRequired,
			},
			After: map[string]any{
				"username":              root.Username,
				"auth_version":          nextVersion,
				"reset_2fa":             opts.Reset2FA,
				"reset_password":        opts.ResetPassword,
				"must_change_password":  res.MustChangePassword,
				"twofa_rebind_required": res.TwoFARebindRequired,
				"operator":              opts.Operator,
			},
		})
		if err != nil {
			return fmt.Errorf("failed to prepare immutable audit entry: %w", err)
		}
		if err := model.AppendAuditIntentTx(tx, entry); err != nil {
			return fmt.Errorf("failed to persist immutable audit intent: %w", err)
		}
		auditEntry = entry
		res.AuditEventID = entry.EventId
		return nil
	})
	if err != nil {
		return nil, err
	}

	var postCommitErrs []error

	// Mandatory synchronous delivery to LOG_DB so immutable audit persistence is verified.
	// Because primary DB changes (including password overwrite and AuditIntent) have already
	// committed, never drop res on post-commit failure: return res with Warnings + error so
	// operators receive AuditEventID and GeneratedPassword and do not blindly re-run (G.14 #6).
	deliverCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if deliverErr := model.DeliverAuditIntent(deliverCtx, auditEntry.EventId); deliverErr != nil {
		wrapped := fmt.Errorf("break-glass DB changes committed (auth_version=%d, audit_event_id=%s) but immutable LOG_DB audit delivery failed: %w", res.NewAuthVersion, res.AuditEventID, deliverErr)
		res.Warnings = append(res.Warnings, wrapped.Error())
		postCommitErrs = append(postCommitErrs, wrapped)
	}

	// Refresh Redis user auth cache and advance committed auth_version floor so
	// every live replica immediately invalidates old sessions and PATs.
	if cacheErr := model.PublishUserAuthCache(res.UserID); cacheErr != nil {
		wrapped := fmt.Errorf("break-glass committed (auth_version=%d, audit_event_id=%s) but Redis auth cache broadcast failed: %w", res.NewAuthVersion, res.AuditEventID, cacheErr)
		res.Warnings = append(res.Warnings, wrapped.Error())
		postCommitErrs = append(postCommitErrs, wrapped)
	}
	if _, revokeErr := model.RevokeAllUserSessions(res.UserID, "root_break_glass"); revokeErr != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("session cache revocation warning (DB sessions already revoked): %v", revokeErr))
	}
	model.ClearAccountLoginFailures(res.UserID, res.Username, rootEmail, 0)
	if len(postCommitErrs) > 0 {
		return res, errors.Join(postCommitErrs...)
	}
	return res, nil
}

// ExecuteBreakGlassCLI parses arguments, runs ExecuteBreakGlassAction, and writes
// operator output to stdout/stderr without touching the root filesystem.
func ExecuteBreakGlassCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	opts, err := ParseBreakGlassCLIArgs(args, stdin)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "break-glass error: %v\n", err)
		return 2
	}
	res, err := ExecuteBreakGlassAction(opts)
	if res != nil {
		if err == nil {
			_, _ = fmt.Fprintf(stdout, "Break-glass recovery succeeded for root user %q (id=%d, auth_version=%d, audit_event_id=%s).\n",
				res.Username, res.UserID, res.NewAuthVersion, res.AuditEventID)
		} else {
			_, _ = fmt.Fprintf(stdout, "Break-glass DB changes COMMITTED for root user %q (id=%d, auth_version=%d, audit_event_id=%s) with post-commit warnings; do NOT blindly re-run.\n",
				res.Username, res.UserID, res.NewAuthVersion, res.AuditEventID)
		}
		if res.Reset2FA {
			_, _ = fmt.Fprintln(stdout, "2FA cleared; user will be prompted to re-bind 2FA upon next login.")
		}
		if res.ResetPassword {
			_, _ = fmt.Fprintln(stdout, "Password reset with must_change_password=true; all previous sessions and PATs have been revoked.")
			if res.GeneratedPassword != "" {
				_, _ = fmt.Fprintf(stdout, "One-time temporary password (shown once): %s\n", res.GeneratedPassword)
			}
		}
		for _, w := range res.Warnings {
			_, _ = fmt.Fprintf(stderr, "break-glass post-commit warning: %s\n", w)
		}
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "break-glass completed with post-commit error (audit_event_id=%s): %v\n", res.AuditEventID, err)
			return 1
		}
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "break-glass failed: %v\n", err)
		return 1
	}
	return 0
}
