package service

import (
	"bytes"
	"crypto/hmac"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const (
	VerificationMethodTwoFA               = "2fa"
	VerificationMethodPassword            = "password"
	VerificationMethodEmailCode           = "email_code"
	VerificationScopeChannelKeyRead       = "channel.key.read"
	VerificationScopeOptionSecurityUpdate = "option.security.update"
	VerificationScopeTaskPluginWrite      = "task_plugin.write"
	VerificationScopeTwoFASetup           = "2fa.setup"
	VerificationScopeTwoFADisable         = "2fa.disable"
	VerificationScopeTwoFABackupCodes     = "2fa.backup_codes.regenerate"
	VerificationScopeLogin                = "auth.login"
	VerificationScopeAccessTokenGenerate  = "access_token.generate"
	VerificationScopeAPIKeyRead           = "api_key.read"
	VerificationScopeAccessTokenRevoke    = "access_token.revoke"
	VerificationScopeAccessTokenUpdate    = "access_token.update"
	VerificationScopeAccountBind          = "account.binding.bind"
	VerificationScopePasswordSet          = "account.password.set"
	VerificationScopePasswordChange       = "account.password.change"
	VerificationScopeAccountDelete        = "account.delete"
	// Administrative step-up scopes bind the managed user into the proof so a
	// proof issued for one account cannot be replayed against another.
	VerificationScopeAdminUserCreate       = "admin.user.create"
	VerificationScopeAdminUserUpdate       = "admin.user.update"
	VerificationScopeAdminUserDelete       = "admin.user.delete"
	VerificationScopeAdminUserQuota        = "admin.user.quota"
	VerificationScopeAdminUserManage       = "admin.user.manage"
	VerificationScopeAdminUserTwoFADisable = "admin.user.2fa.disable"
	VerificationScopeAdminUserBindingClear = "admin.user.binding.clear"
	verificationScopeAdminUserPrefix       = "admin.user."
)

// adminUserManageActions are the ManageUser actions that change a user's
// status or role. Quota adjustments are not gated and deletion has its own scope.
var adminUserManageActions = []string{"disable", "enable", "promote", "demote"}

type verificationCodeLockedError struct{}

func (verificationCodeLockedError) Error() string {
	return "Too many incorrect codes. Start email verification again."
}
func (verificationCodeLockedError) Unwrap() error { return model.ErrPasswordVerificationLocked }

var (
	ErrVerificationFailed               = errors.New("Verification failed. Please try again.")
	ErrVerificationUnavailable          = errors.New("This verification method is currently unavailable.")
	ErrVerificationLocked               = model.ErrTwoFALocked
	ErrVerificationCodeLocked     error = verificationCodeLockedError{}
	ErrVerificationFlowRequired         = errors.New("This verification method requires its dedicated verification flow.")
	ErrVerificationContextInvalid       = errors.New("The action details are invalid.")
	ErrVerificationForbidden            = errors.New("You do not have permission to perform this action.")
	ErrSecurityEmailCodeDelivery        = errors.New("Failed to send email")
)

// VerificationOperation describes the action being authorized, independently of
// its authentication method. Each scope owns a strict, normalized context schema.
type VerificationOperation struct {
	Scope   string            `json:"scope"`
	Context common.RawMessage `json:"context,omitempty"`
}

type ChannelKeyReadContext struct {
	ChannelID int `json:"channel_id"`
}

// OptionSecurityUpdateContext binds a step-up proof for security-boundary option writes
// (mail delivery credentials, domain/proxy/auth security settings) to the exact option key.
type OptionSecurityUpdateContext struct {
	Key string `json:"key"`
}

func OptionSecurityUpdateOperation(key string) VerificationOperation {
	payload, _ := common.Marshal(OptionSecurityUpdateContext{Key: strings.TrimSpace(key)})
	return VerificationOperation{Scope: VerificationScopeOptionSecurityUpdate, Context: payload}
}

// TaskPluginWriteContext binds a step-up proof for high-risk task plugin
// uploads (create/update with source_sha256), activation/deletion (key + version),
// status toggles, dry-run execution, and marketplace source updates.
type TaskPluginWriteContext struct {
	Action       string `json:"action"`
	Key          string `json:"key,omitempty"`
	Version      string `json:"version,omitempty"`
	SourceSHA256 string `json:"source_sha256,omitempty"`
}

func TaskPluginWriteOperation(action, key string) VerificationOperation {
	payload, _ := common.Marshal(TaskPluginWriteContext{
		Action: strings.ToLower(strings.TrimSpace(action)),
		Key:    strings.TrimSpace(key),
	})
	return VerificationOperation{Scope: VerificationScopeTaskPluginWrite, Context: payload}
}

func TaskPluginUploadOperation(action, sourceSHA256 string) VerificationOperation {
	payload, _ := common.Marshal(TaskPluginWriteContext{
		Action:       strings.ToLower(strings.TrimSpace(action)),
		SourceSHA256: strings.ToLower(strings.TrimSpace(sourceSHA256)),
	})
	return VerificationOperation{Scope: VerificationScopeTaskPluginWrite, Context: payload}
}

func TaskPluginVersionOperation(action, key, version string) VerificationOperation {
	payload, _ := common.Marshal(TaskPluginWriteContext{
		Action:  strings.ToLower(strings.TrimSpace(action)),
		Key:     strings.TrimSpace(key),
		Version: strings.TrimSpace(version),
	})
	return VerificationOperation{Scope: VerificationScopeTaskPluginWrite, Context: payload}
}

func isLowerHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isJSONNullRaw(raw common.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// IsSecurityBoundaryOptionKey reports whether an option key governs a security boundary
// (mail delivery used by email_code step-up, domain/callback origins, SSRF / fetch controls,
// worker proxy, plugin switch, or authentication/registration controls) and therefore
// requires browser step-up proof.
func IsSecurityBoundaryOptionKey(key string) bool {
	trimmed := strings.TrimSpace(key)
	if strings.HasPrefix(trimmed, "fetch_setting.") ||
		strings.HasPrefix(trimmed, "quota_setting.") ||
		strings.HasPrefix(trimmed, "grok.") ||
		strings.HasPrefix(trimmed, "adty_epay_setting.") ||
		strings.HasPrefix(trimmed, "adty_topup_setting.") ||
		strings.HasPrefix(trimmed, "adty_bepusdt.") ||
		strings.HasPrefix(trimmed, "adty_site_setting.") {
		return true
	}
	switch trimmed {
	case "UserUsableGroups",
		"EmailProvider",
		"SMTPServer",
		"SMTPPort",
		"SMTPAccount",
		"SMTPToken",
		"SMTPFrom",
		"SMTPSSLEnabled",
		"SMTPStartTLSEnabled",
		"SMTPInsecureSkipVerify",
		"SMTPForceAuthLogin",
		"ResendApiKey",
		"ResendFrom",
		"ServerAddress",
		"TaskPublicAddress",
		"PasswordLoginEnabled",
		"PasswordRegisterEnabled",
		"RegisterEnabled",
		"EmailVerificationEnabled",
		"EmailDomainRestrictionEnabled",
		"EmailDomainWhitelist",
		"EmailAliasRestrictionEnabled",
		"TurnstileCheckEnabled",
		"TurnstileSiteKey",
		"TurnstileSecretKey",
		"CustomCallbackAddress",
		"WorkerUrl",
		"WorkerValidKey",
		"WorkerAllowHttpImageRequestEnabled",
		"TaskPluginEnabled",
		"SelfUseModeEnabled",
		"HomePageContent",
		"GroupRatio",
		"GroupGroupRatio",
		"TopupGroupRatio",
		"adty_group_model_allow",
		"QuotaForNewUser",
		"PreConsumedQuota",
		"Price",
		"USDExchangeRate",
		"MinTopUp",
		"tool_price_setting.prices",
		"global.pass_through_request_enabled":
		return true
	default:
		return false
	}
}

type AccountBindingContext struct {
	Provider string `json:"provider"`
	Email    string `json:"email,omitempty"`
	Code     string `json:"code,omitempty"`
}

type AdminUserContext struct {
	UserID int `json:"user_id"`
	// Action separates a password reset from an ordinary user edit under the
	// admin.user.update scope, so one proof cannot authorize the other.
	Action string `json:"action,omitempty"`
}

// AdminUserPasswordResetAction is the AdminUserContext action of POST /api/user/:id/reset-password.
const AdminUserPasswordResetAction = "password_reset"

// AdminUserQuotaContext binds a Root quota adjustment to its exact change.
type AdminUserQuotaContext struct {
	UserID         int    `json:"user_id"`
	Mode           string `json:"mode"`
	Value          int    `json:"value"`
	IdempotencyKey string `json:"idempotency_key"`
}

type AdminUserManageContext struct {
	UserID int    `json:"user_id"`
	Action string `json:"action"`
}

// AdminUserBindingContext names exactly one binding: a built-in binding type
// or a custom OAuth provider ID.
type AdminUserBindingContext struct {
	UserID      int    `json:"user_id"`
	BindingType string `json:"binding_type,omitempty"`
	ProviderID  int    `json:"provider_id,omitempty"`
}

type AdminUserCreateContext struct {
	Role int `json:"role"`
}

// AccessTokenGenerateContext binds a creation proof to the exact grant. Scopes
// are compared as a sorted, de-duplicated set.
type AccessTokenGenerateContext struct {
	Scopes    []string `json:"scopes"`
	ExpiresAt int64    `json:"expires_at"`
}

// AccessTokenUpdateContext binds a grant change to one token and the exact new
// grant, compared as a sorted, de-duplicated set.
type AccessTokenUpdateContext struct {
	TokenID int      `json:"token_id"`
	Scopes  []string `json:"scopes"`
}

// APIKeyReadContext binds an api_key.read proof to the exact token_id or sorted
// token_ids set being revealed (R3-050).
type APIKeyReadContext struct {
	TokenID  int   `json:"token_id,omitempty"`
	TokenIDs []int `json:"token_ids,omitempty"`
}

func APIKeyReadOperation(tokenID int) VerificationOperation {
	payload, _ := common.Marshal(APIKeyReadContext{TokenID: tokenID})
	return VerificationOperation{Scope: VerificationScopeAPIKeyRead, Context: payload}
}

func APIKeyReadBatchOperation(tokenIDs []int) VerificationOperation {
	payload, _ := common.Marshal(APIKeyReadContext{TokenIDs: tokenIDs})
	return VerificationOperation{Scope: VerificationScopeAPIKeyRead, Context: payload}
}

// AccessTokenRevokeContext names a single scoped personal access token ID.
type AccessTokenRevokeContext struct {
	TokenID int `json:"token_id,omitempty"`
}

const (
	maxAccessTokenContextScopes   = 128
	maxAccessTokenContextScopeLen = 64
)

// NormalizeAccessTokenScopeList trims, de-duplicates and sorts scope keys. It
// only checks the shape; grantability is checked against the scope catalog.
func NormalizeAccessTokenScopeList(scopes []string) ([]string, bool) {
	if len(scopes) == 0 || len(scopes) > maxAccessTokenContextScopes {
		return nil, false
	}
	normalized := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if scope == "" || len(scope) > maxAccessTokenContextScopeLen {
			return nil, false
		}
		normalized = append(normalized, scope)
	}
	slices.Sort(normalized)
	return slices.Compact(normalized), true
}

// VerificationBinding contains no original operation parameters. It can safely
// travel through a signed proof or a server-owned interactive verification flow.
type VerificationBinding struct {
	Scope       string `json:"scope"`
	ContextHash string `json:"context_hash"`
}

func BindVerificationOperation(operation VerificationOperation) (VerificationBinding, error) {
	var fields map[string]common.RawMessage
	if len(operation.Context) > 0 {
		if common.GetJsonType(operation.Context) != "object" || common.Unmarshal(operation.Context, &fields) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
	}
	var normalized any
	switch operation.Scope {
	case VerificationScopeChannelKeyRead:
		var context ChannelKeyReadContext
		if len(fields) != 1 || common.Unmarshal(fields["channel_id"], &context.ChannelID) != nil || context.ChannelID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeOptionSecurityUpdate:
		var context OptionSecurityUpdateContext
		if len(fields) != 1 || common.Unmarshal(fields["key"], &context.Key) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.Key = strings.TrimSpace(context.Key)
		if context.Key == "" || !IsSecurityBoundaryOptionKey(context.Key) {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeTaskPluginWrite:
		var context TaskPluginWriteContext
		if fields["action"] == nil || isJSONNullRaw(fields["action"]) || common.Unmarshal(operation.Context, &context) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		for k, rawVal := range fields {
			switch k {
			case "action", "key", "version", "source_sha256":
				if isJSONNullRaw(rawVal) {
					return VerificationBinding{}, ErrVerificationContextInvalid
				}
			default:
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		context.Key = strings.TrimSpace(context.Key)
		context.Version = strings.TrimSpace(context.Version)
		context.SourceSHA256 = strings.ToLower(strings.TrimSpace(context.SourceSHA256))
		switch context.Action {
		case "create", "update":
			if context.Key != "" || context.Version != "" || !isLowerHexSHA256(context.SourceSHA256) {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
		case "activate", "delete_version":
			if context.Key == "" || len(context.Key) > 128 || context.Version == "" || len(context.Version) > 64 || context.SourceSHA256 != "" {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
		case "status", "dryrun":
			if context.Key == "" || len(context.Key) > 128 || context.Version != "" || context.SourceSHA256 != "" {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
		case "marketplace_sources":
			if context.Key != "" || context.Version != "" || context.SourceSHA256 != "" {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
		default:
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAccountBind:
		var context AccountBindingContext
		if common.Unmarshal(operation.Context, &context) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.Provider = strings.TrimSpace(context.Provider)
		// Email is the only account binding left; third-party providers were retired.
		if context.Provider != "email" {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.Email = model.NormalizeEmail(context.Email)
		if len(fields) != 2 || common.Validate.Var(context.Email, "required,email") != nil || context.Code != "" {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAdminUserUpdate:
		var context AdminUserContext
		if common.Unmarshal(fields["user_id"], &context.UserID) != nil || context.UserID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		switch len(fields) {
		case 1:
		case 2:
			if common.Unmarshal(fields["action"], &context.Action) != nil || context.Action != AdminUserPasswordResetAction {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
		default:
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAdminUserDelete, VerificationScopeAdminUserTwoFADisable:
		var context AdminUserContext
		if len(fields) != 1 || common.Unmarshal(fields["user_id"], &context.UserID) != nil || context.UserID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAdminUserQuota:
		var context AdminUserQuotaContext
		if len(fields) != 4 || common.Unmarshal(operation.Context, &context) != nil || context.UserID <= 0 ||
			!slices.Contains([]string{"add", "subtract", "override"}, context.Mode) ||
			context.IdempotencyKey == "" || len(context.IdempotencyKey) > 128 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAdminUserManage:
		var context AdminUserManageContext
		if len(fields) != 2 || common.Unmarshal(operation.Context, &context) != nil || context.UserID <= 0 || !slices.Contains(adminUserManageActions, context.Action) {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAdminUserBindingClear:
		var context AdminUserBindingContext
		if len(fields) != 2 || common.Unmarshal(operation.Context, &context) != nil || context.UserID <= 0 || context.ProviderID < 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.BindingType = strings.ToLower(strings.TrimSpace(context.BindingType))
		if (context.BindingType == "") == (context.ProviderID == 0) || len(context.BindingType) > 32 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAdminUserCreate:
		var context AdminUserCreateContext
		if len(fields) != 1 || common.Unmarshal(fields["role"], &context.Role) != nil ||
			context.Role < common.RoleCommonUser || context.Role >= common.RoleRootUser ||
			!common.IsValidateRole(context.Role) {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAccessTokenGenerate:
		var context AccessTokenGenerateContext
		if len(fields) != 2 || fields["scopes"] == nil || fields["expires_at"] == nil ||
			common.Unmarshal(operation.Context, &context) != nil || context.ExpiresAt < 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		scopes, ok := NormalizeAccessTokenScopeList(context.Scopes)
		if !ok {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.Scopes = scopes
		normalized = context
	case VerificationScopeAccessTokenUpdate:
		var context AccessTokenUpdateContext
		if len(fields) != 2 || common.Unmarshal(operation.Context, &context) != nil || context.TokenID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		scopes, ok := NormalizeAccessTokenScopeList(context.Scopes)
		if !ok {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		context.Scopes = scopes
		normalized = context
	case VerificationScopeAccessTokenRevoke:
		var context AccessTokenRevokeContext
		if len(fields) != 1 || common.Unmarshal(operation.Context, &context) != nil || context.TokenID <= 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = context
	case VerificationScopeAPIKeyRead:
		var ctx APIKeyReadContext
		if len(fields) != 1 || common.Unmarshal(operation.Context, &ctx) != nil {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		hasSingle := ctx.TokenID > 0
		hasBatch := len(ctx.TokenIDs) > 0
		if hasSingle == hasBatch {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		if hasBatch {
			seen := make(map[int]struct{}, len(ctx.TokenIDs))
			dedup := make([]int, 0, len(ctx.TokenIDs))
			for _, id := range ctx.TokenIDs {
				if id <= 0 {
					return VerificationBinding{}, ErrVerificationContextInvalid
				}
				if _, ok := seen[id]; ok {
					continue
				}
				seen[id] = struct{}{}
				dedup = append(dedup, id)
			}
			slices.Sort(dedup)
			ctx.TokenIDs = dedup
		}
		normalized = ctx
	case VerificationScopeTwoFASetup,
		VerificationScopeTwoFADisable, VerificationScopeTwoFABackupCodes,
		VerificationScopePasswordSet, VerificationScopePasswordChange, VerificationScopeAccountDelete:
		if len(fields) != 0 {
			return VerificationBinding{}, ErrVerificationContextInvalid
		}
		normalized = struct{}{}
	default:
		if adtyIsTopUpVerificationScope(operation.Scope) {
			context, ok := adtyBindTopUpOperation(operation.Scope, fields, operation.Context)
			if !ok {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
			normalized = context
			break
		}
		if notice, ok := adtyBindNoticeOperation(operation.Scope, fields, operation.Context); ok {
			normalized = notice
			break
		}
		// 二开：站长中心的敏感操作（任务 11.6）
		context, ok := adtyBindSiteOwnerOperation(operation.Scope, fields, operation.Context)
		if !ok {
			if adtyIsSiteVerificationScope(operation.Scope) || adtyIsNoticeVerificationScope(operation.Scope) {
				return VerificationBinding{}, ErrVerificationContextInvalid
			}
			return VerificationBinding{}, ErrProofScope
		}
		normalized = context
	}
	payload, err := common.Marshal(struct {
		Scope   string `json:"scope"`
		Context any    `json:"context"`
	}{Scope: operation.Scope, Context: normalized})
	if err != nil {
		return VerificationBinding{}, err
	}
	return VerificationBinding{
		Scope:       operation.Scope,
		ContextHash: common.GenerateHMACWithKey(authSigningKey("verification-context"), string(payload)),
	}, nil
}

type SecurityProof struct {
	ProofToken string `json:"proof_token"`
	ExpiresAt  int64  `json:"expires_at"`
	Method     string `json:"method"`
	Scope      string `json:"scope"`
}

type VerificationMethodOption struct {
	Method    string `json:"method"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type VerificationRequirements struct {
	Scope                     string                     `json:"scope"`
	Methods                   []VerificationMethodOption `json:"methods"`
	PasswordEncryptionEnabled bool                       `json:"password_encryption_enabled"`
}

// securityVerificationPolicy is the only operation-to-method policy. Device
// support and disabled providers never turn an enrolled factor into an absent one.
func securityVerificationPolicy(scope string, state model.UserVerificationState) ([]VerificationMethodOption, error) {
	var enrolled []string
	if state.HasTwoFA {
		enrolled = append(enrolled, VerificationMethodTwoFA)
	}
	var methods []string
	switch scope {
	case VerificationScopeLogin:
		methods = enrolled
	case VerificationScopeChannelKeyRead, VerificationScopeOptionSecurityUpdate, VerificationScopeTaskPluginWrite:
		methods = importantOperationMethodsForScope(scope, state, enrolled)
	case VerificationScopeTwoFADisable, VerificationScopeTwoFABackupCodes:
		if !state.HasTwoFA {
			return nil, model.ErrTwoFANotEnabled
		}
		methods = enrolled
	case VerificationScopeTwoFASetup,
		VerificationScopeAccessTokenGenerate, VerificationScopeAccessTokenUpdate, VerificationScopeAccessTokenRevoke,
		VerificationScopeAPIKeyRead,
		VerificationScopeAccountBind,
		VerificationScopePasswordSet, VerificationScopePasswordChange, VerificationScopeAccountDelete,
		VerificationScopeAdminUserCreate, VerificationScopeAdminUserUpdate, VerificationScopeAdminUserDelete,
		VerificationScopeAdminUserQuota, VerificationScopeAdminUserManage,
		VerificationScopeAdminUserTwoFADisable, VerificationScopeAdminUserBindingClear:
		if scope == VerificationScopeAccountDelete && state.Role == common.RoleRootUser {
			return nil, ErrVerificationForbidden
		}
		if scope == VerificationScopeTwoFASetup && state.HasTwoFA {
			return nil, model.ErrTwoFAAlreadyEnabled
		}
		if (scope == VerificationScopePasswordSet && state.HasPassword) || (scope == VerificationScopePasswordChange && !state.HasPassword) {
			return nil, ErrVerificationForbidden
		}
		methods = importantOperationMethodsForScope(scope, state, enrolled)
	default:
		// 二开：财务管理/充值审批、站长中心和公告配置的敏感操作统一经各自判定函数登记，杜绝手工列表漏同步。
		if !adtyIsTopUpVerificationScope(scope) && !adtyIsSiteVerificationScope(scope) && !adtyIsNoticeVerificationScope(scope) {
			return nil, ErrProofScope
		}
		methods = importantOperationMethodsForScope(scope, state, enrolled)
	}
	options := make([]VerificationMethodOption, 0, len(methods))
	for _, method := range methods {
		options = append(options, VerificationMethodOption{Method: method, Available: true})
	}
	return options, nil
}

func GetVerificationRequirements(identity AuthIdentity, scope string) (*VerificationRequirements, error) {
	return GetVerificationRequirementsForSite(identity, scope, 0)
}

func GetVerificationRequirementsForSite(identity AuthIdentity, scope string, siteID int) (*VerificationRequirements, error) {
	if scope == VerificationScopeLogin {
		return nil, ErrProofScope
	}
	state, err := model.GetUserVerificationState(identity.UserID)
	if err != nil {
		return nil, err
	}
	if state.Status != common.UserStatusEnabled || state.AuthVersion != identity.UserAuthVersion {
		return nil, ErrAuthTokenInvalid
	}
	if (scope == VerificationScopeChannelKeyRead || scope == VerificationScopeOptionSecurityUpdate || scope == VerificationScopeTaskPluginWrite || scope == VerificationScopeAdminUserQuota) && state.Role != common.RoleRootUser {
		return nil, ErrVerificationForbidden
	}
	if adtyIsNoticeVerificationScope(scope) && state.Role != common.RoleRootUser {
		return nil, ErrVerificationForbidden
	}
	if strings.HasPrefix(scope, verificationScopeAdminUserPrefix) && state.Role < common.RoleAdminUser {
		return nil, ErrVerificationForbidden
	}
	if permission, ok := adminUserVerificationPermissions[scope]; ok && !AdtyAdminRoleCan(identity.UserID, state.Role, permission) {
		return nil, ErrVerificationForbidden
	}
	if adtyTopUpVerificationForbidden(identity, state.Role, scope) {
		return nil, ErrVerificationForbidden
	}
	if scope == VerificationScopeAdtyStaffCustomerManage {
		if identity.SessionID == "" {
			return nil, ErrVerificationForbidden
		}
		if _, accessToken := model.ParseAccessTokenSessionID(identity.SessionID); accessToken {
			return nil, ErrVerificationForbidden
		}
		if _, _, err := AdtyStaffAccess(identity.UserID, identity.UserAuthVersion, ""); err != nil {
			return nil, ErrVerificationForbidden
		}
	}
	if adtyIsSiteOwnerManagementScope(scope) {
		// GAP-P1-12: Allow both active/closing AND archived (closed) site owners
		// to obtain step-up proofs for permitted owner actions (archived owners
		// are restricted to earnings withdrawal, one-shot margin refund, and
		// custom domain unbinding by middleware & controllers).
		isAnyOwner, ownerErr := AdtyIsAnySiteOwnerStrict(identity.UserID)
		if ownerErr != nil || !isAnyOwner {
			return nil, ErrVerificationForbidden
		}
	}
	if err := requireAccessTokenVerificationScope(identity, scope); err != nil {
		return nil, err
	}
	methods, err := securityVerificationPolicy(scope, *state)
	if err != nil {
		return nil, err
	}
	// Root accounts MUST complete real step-up verification (TOTP or password)
	// for all sensitive actions; root_exempt is permanently disabled.
	requirements := &VerificationRequirements{Scope: scope, Methods: methods, PasswordEncryptionEnabled: common.PasswordLoginEncryptionEnabled}
	passwordLoginEnabled := common.GetPasswordLoginEnabled()
	if siteID > 0 && !adtyIsSiteOwnerManagementScope(scope) {
		passwordLoginEnabled = AdtyEffectiveAuthSettingsForSite(AdtySiteById(siteID)).PasswordLoginEnabled
	}
	for i := range methods {
		if methods[i].Method == VerificationMethodPassword && !passwordLoginEnabled && state.Role != common.RoleRootUser {
			switch scope {
			case VerificationScopeChannelKeyRead, VerificationScopeOptionSecurityUpdate, VerificationScopeTaskPluginWrite, VerificationScopeTwoFASetup,
				VerificationScopeAccessTokenGenerate, VerificationScopeAccessTokenUpdate, VerificationScopeAccessTokenRevoke,
				VerificationScopeAPIKeyRead,
				VerificationScopeAccountBind, VerificationScopePasswordSet, VerificationScopePasswordChange, VerificationScopeAccountDelete,
				VerificationScopeAdminUserCreate, VerificationScopeAdminUserUpdate, VerificationScopeAdminUserDelete,
				VerificationScopeAdminUserQuota, VerificationScopeAdminUserManage,
				VerificationScopeAdminUserTwoFADisable, VerificationScopeAdminUserBindingClear:
				methods[i].Available, methods[i].Reason = false, "Password authentication is disabled."
			default:
				if adtyIsTopUpVerificationScope(scope) || adtyIsSiteVerificationScope(scope) || adtyIsNoticeVerificationScope(scope) {
					methods[i].Available, methods[i].Reason = false, "Password authentication is disabled."
				}
			}
		}
	}
	return requirements, nil
}

func RequireVerificationMethod(identity AuthIdentity, scope, method string) (*VerificationRequirements, error) {
	return RequireVerificationMethodForSite(identity, scope, method, 0)
}

func RequireVerificationMethodForSite(identity AuthIdentity, scope, method string, siteID int) (*VerificationRequirements, error) {
	requirements, err := GetVerificationRequirementsForSite(identity, scope, siteID)
	if err != nil {
		return nil, err
	}
	for _, option := range requirements.Methods {
		if option.Method != method {
			continue
		}
		if !option.Available {
			return nil, ErrVerificationUnavailable
		}
		return requirements, nil
	}
	return nil, ErrProofMethod
}

// CompleteSecurityVerification runs after the concrete authentication ceremony.
// Recheck the session and policy after potentially slow external authentication.
func CompleteSecurityVerification(identity AuthIdentity, binding VerificationBinding, method string) (*SecurityProof, error) {
	return CompleteSecurityVerificationForSite(identity, binding, method, 0)
}

func CompleteSecurityVerificationForSite(identity AuthIdentity, binding VerificationBinding, method string, siteID int) (*SecurityProof, error) {
	if err := ValidateStepUpIdentity(identity); err != nil {
		return nil, err
	}
	if _, err := RequireVerificationMethodForSite(identity, binding.Scope, method, siteID); err != nil {
		return nil, err
	}
	token, expiresAt, err := IssueSecurityProof(identity, method, binding)
	if err != nil {
		return nil, err
	}
	return &SecurityProof{ProofToken: token, ExpiresAt: expiresAt, Method: method, Scope: binding.Scope}, nil
}

func completeSecurityVerificationWithBackupForSite(identity AuthIdentity, binding VerificationBinding, method, backupCode string, siteID int) (*SecurityProof, error) {
	if err := ValidateStepUpIdentity(identity); err != nil {
		return nil, err
	}
	if _, err := RequireVerificationMethodForSite(identity, binding.Scope, method, siteID); err != nil {
		return nil, err
	}
	token, expiresAt, err := issueSecurityProof(identity, method, binding, func(tx *gorm.DB) error {
		id, err := model.ConsumeUnusedBackupCodeWithTx(tx, identity.UserID, backupCode)
		if err != nil {
			return err
		}
		if id == 0 {
			return ErrVerificationFailed
		}
		return model.ResetTwoFAUsageWithTx(tx, identity.UserID)
	})
	if err != nil {
		return nil, err
	}
	return &SecurityProof{ProofToken: token, ExpiresAt: expiresAt, Method: method, Scope: binding.Scope}, nil
}

func acceptSecurityBackupCode(twoFA *model.TwoFA, code string) (string, error) {
	if twoFA == nil || !twoFA.IsEnabled {
		return "", model.ErrTwoFANotEnabled
	}
	if twoFA.IsLocked() {
		return "", ErrVerificationLocked
	}
	code = strings.TrimSpace(code)
	if _, numericErr := common.ValidateNumericCode(code); numericErr == nil {
		return "", VerifyTwoFactorCode(twoFA, code)
	}
	if !common.ValidateBackupCode(code) {
		if err := twoFA.IncrementFailedAttempts(); err != nil {
			return "", err
		}
		if twoFA.IsLocked() {
			return "", ErrVerificationLocked
		}
		return "", ErrVerificationFailed
	}
	matched, err := model.MatchUnusedBackupCode(twoFA.UserId, code)
	if err != nil {
		return "", err
	}
	if !matched {
		if err := twoFA.IncrementFailedAttempts(); err != nil {
			return "", err
		}
		if twoFA.IsLocked() {
			return "", ErrVerificationLocked
		}
		return "", ErrVerificationFailed
	}
	return common.NormalizeBackupCode(code), nil
}

// ConsumeOperationProof accepts a proof at most once. The consumption commits
// before the caller performs its action; an action failure must not restore it.
func ConsumeOperationProof(raw string, identity AuthIdentity, operation VerificationOperation) (*model.AuthFlowAuthorization, error) {
	return ConsumeOperationProofForSite(raw, identity, operation, 0)
}

func ConsumeOperationProofForSite(raw string, identity AuthIdentity, operation VerificationOperation, siteID int) (*model.AuthFlowAuthorization, error) {
	binding, err := BindVerificationOperation(operation)
	if err != nil {
		return nil, err
	}
	claims, err := verifySecurityProof(raw, identity, binding)
	if err != nil {
		return nil, err
	}
	if err := ValidateStepUpIdentity(identity); err != nil {
		return nil, err
	}
	if err := requireAccessTokenVerificationScopeForOperation(identity, operation); err != nil {
		return nil, err
	}
	if _, err := RequireVerificationMethodForSite(identity, binding.Scope, claims.Method, siteID); err != nil {
		return nil, err
	}
	flow, err := model.ConsumeAuthFlowWithAction(claims.ID, model.AuthFlowMatch{
		Purpose: model.AuthFlowPurposeSecurityProof, UserId: identity.UserID, SessionId: identity.SessionID,
	}, func(tx *gorm.DB, _ *model.AuthFlow) error {
		return model.ValidateAuthSessionWithTx(tx, identity)
	})
	switch {
	case errors.Is(err, model.ErrAuthFlowConsumed):
		return nil, ErrProofConsumed
	case errors.Is(err, model.ErrAuthFlowExpired):
		return nil, ErrAuthTokenExpired
	case errors.Is(err, model.ErrAuthFlowInvalid):
		return nil, ErrAuthTokenInvalid
	case err != nil:
		return nil, err
	}
	return &model.AuthFlowAuthorization{
		AuthSessionIdentity: identity, ProofID: flow.Id, Scope: binding.Scope,
		ContextHash: binding.ContextHash, Method: claims.Method, SiteID: siteID,
	}, nil
}

// ValidateFlowAuthorization permits a dedicated configuration flow to outlive
// its consumed proof, while retaining its operation, session and method policy.
func ValidateFlowAuthorization(identity AuthIdentity, operation VerificationOperation, authorization *model.AuthFlowAuthorization) error {
	siteID := 0
	if authorization != nil {
		siteID = authorization.SiteID
	}
	return ValidateFlowAuthorizationForSite(identity, operation, authorization, siteID)
}

func ValidateFlowAuthorizationForSite(identity AuthIdentity, operation VerificationOperation, authorization *model.AuthFlowAuthorization, siteID int) error {
	if authorization == nil || authorization.ProofID <= 0 || authorization.AuthSessionIdentity != identity {
		return model.ErrAuthFlowInvalid
	}
	binding, err := BindVerificationOperation(operation)
	if err != nil {
		return err
	}
	if authorization.Scope != binding.Scope || !hmac.Equal([]byte(authorization.ContextHash), []byte(binding.ContextHash)) {
		return model.ErrAuthFlowInvalid
	}
	if err := ValidateStepUpIdentity(identity); err != nil {
		return err
	}
	if err := requireAccessTokenVerificationScopeForOperation(identity, operation); err != nil {
		return err
	}
	_, err = RequireVerificationMethodForSite(identity, binding.Scope, authorization.Method, siteID)
	return err
}

type VerificationInput struct {
	Method            string            `json:"method"`
	Scope             string            `json:"scope"`
	Context           common.RawMessage `json:"context,omitempty"`
	Code              string            `json:"code,omitempty"`
	Password          string            `json:"password,omitempty"`
	PasswordEncrypted string            `json:"password_encrypted,omitempty"`
	EncryptionKeyID   string            `json:"encryption_key_id,omitempty"`
	// SiteID is the current request site (AdtyRequestSiteID). It is set by the
	// controller and must not be taken from client JSON.
	SiteID int `json:"-"`
}

func VerifySecurityInput(identity AuthIdentity, input VerificationInput) (*SecurityProof, error) {
	op := VerificationOperation{Scope: input.Scope, Context: input.Context}
	binding, err := BindVerificationOperation(op)
	if err != nil {
		return nil, err
	}
	if err := requireAccessTokenVerificationScopeForOperation(identity, op); err != nil {
		return nil, err
	}
	if _, err := RequireVerificationMethodForSite(identity, input.Scope, input.Method, input.SiteID); err != nil {
		return nil, err
	}
	switch input.Method {
	case VerificationMethodPassword:
		user, err := model.GetUserById(identity.UserID, true)
		if err != nil {
			return nil, err
		}
		// R1-017 / R2-007 / R4-07: Share isolated per-userID password lockout across
		// Login, /api/verify, and ChangeUserPassword so aliases cannot bypass it and
		// raw username input cannot collide with uid:<id>.
		if common.LoginLockedUser(user.Id) || common.LoginLocked(user.Username) || (user.Email != "" && common.LoginLockedForSite(user.Email, user.SiteId)) {
			return nil, model.ErrPasswordVerificationLocked
		}
		password := input.Password
		if common.PasswordLoginEncryptionEnabled {
			password, err = common.DecryptPassword(input.PasswordEncrypted, input.EncryptionKeyID)
			if err != nil {
				if recErr := common.RecordLoginFailureUser(user.Id); recErr != nil {
					common.SysError(common.LogText("security verification login failure lock unavailable: %s", recErr.Error()))
					return nil, model.ErrPasswordVerificationLocked
				}
				return nil, ErrVerificationFailed
			}
		}
		if password == "" || user.Password == "" || !common.ValidatePasswordAndHash(password, user.Password) {
			if recErr := common.RecordLoginFailureUser(user.Id); recErr != nil {
				common.SysError(common.LogText("security verification login failure lock unavailable: %s", recErr.Error()))
				return nil, model.ErrPasswordVerificationLocked
			}
			return nil, ErrVerificationFailed
		}
		model.ClearAccountLoginFailures(user.Id, user.Username, user.Email, user.SiteId)
	case VerificationMethodTwoFA:
		twoFA, err := model.GetTwoFAByUserId(identity.UserID)
		if err != nil {
			return nil, err
		}
		if twoFA == nil || !twoFA.IsEnabled {
			return nil, model.ErrTwoFANotEnabled
		}
		if twoFA.IsLocked() {
			return nil, ErrVerificationLocked
		}
		// G.14 #2: Regenerating backup codes and any Root high-risk step-up scope
		// require a live 6-digit TOTP code; backup recovery codes are strictly rejected.
		requireLiveTOTP := input.Scope == VerificationScopeTwoFABackupCodes
		if !requireLiveTOTP && isRootHighRiskVerificationScope(input.Scope) {
			state, stateErr := model.GetUserVerificationState(identity.UserID)
			if stateErr != nil {
				return nil, stateErr
			}
			if state.Role == common.RoleRootUser {
				requireLiveTOTP = true
			}
		}
		if requireLiveTOTP {
			if _, err := common.ValidateNumericCode(strings.TrimSpace(input.Code)); err != nil {
				// GAP-P1-05: Malformed / non-6-digit TOTP attempts must still count
				// toward the 5-attempt lockout so brute-force callers cannot probe freely.
				if incErr := twoFA.IncrementFailedAttempts(); incErr != nil {
					return nil, incErr
				}
				if twoFA.IsLocked() {
					return nil, ErrVerificationLocked
				}
				return nil, ErrVerificationFailed
			}
		}
		backupCode, err := acceptSecurityBackupCode(twoFA, input.Code)
		if err != nil {
			return nil, err
		}
		if backupCode != "" {
			return completeSecurityVerificationWithBackupForSite(identity, binding, input.Method, backupCode, input.SiteID)
		}
	case VerificationMethodEmailCode:
		return completeSecurityVerificationWithEmailCode(identity, binding, input)
	default:
		return nil, ErrProofMethod
	}
	return CompleteSecurityVerificationForSite(identity, binding, input.Method, input.SiteID)
}

// VerifyTwoFactorCode selects the verifier for a TOTP or backup code.
func VerifyTwoFactorCode(twoFA *model.TwoFA, code string) error {
	if twoFA == nil || !twoFA.IsEnabled {
		return model.ErrTwoFANotEnabled
	}
	if twoFA.IsLocked() {
		return ErrVerificationLocked
	}
	code = strings.TrimSpace(code)
	var valid bool
	var err error
	if numeric, numericErr := common.ValidateNumericCode(code); numericErr == nil {
		valid, err = twoFA.ValidateTOTPAndUpdateUsage(numeric)
	} else if common.ValidateBackupCode(code) {
		valid, err = twoFA.ValidateBackupCodeAndUpdateUsage(code)
	} else {
		if incErr := twoFA.IncrementFailedAttempts(); incErr != nil {
			return incErr
		}
		if twoFA.IsLocked() {
			return ErrVerificationLocked
		}
		return ErrVerificationFailed
	}
	if err != nil {
		if errors.Is(err, model.ErrTwoFALocked) {
			return ErrVerificationLocked
		}
		return err
	}
	if !valid {
		return ErrVerificationFailed
	}
	return nil
}

// CheckLoginTwoFactor 校验登录用的第二因素，不在这里核销。
// 返回的备用码和时间步要和会话写在同一个事务里，会话没留下就不能占用。
func CheckLoginTwoFactor(twoFA *model.TwoFA, code string) (string, int64, error) {
	if twoFA == nil || !twoFA.IsEnabled {
		return "", 0, model.ErrTwoFANotEnabled
	}
	if twoFA.IsLocked() {
		return "", 0, ErrVerificationLocked
	}
	code = strings.TrimSpace(code)
	if _, numericErr := common.ValidateNumericCode(code); numericErr == nil {
		plainSecret, err := twoFA.OpenSecret(nil)
		if err != nil {
			return "", 0, err
		}
		step, ok := common.MatchTOTPStep(plainSecret, code, time.Now())
		if !ok {
			if incErr := twoFA.IncrementFailedAttempts(); incErr != nil {
				return "", 0, incErr
			}
			if twoFA.IsLocked() {
				return "", 0, ErrVerificationLocked
			}
			return "", 0, ErrVerificationFailed
		}
		return "", step, nil
	}
	if !common.ValidateBackupCode(code) {
		if incErr := twoFA.IncrementFailedAttempts(); incErr != nil {
			return "", 0, incErr
		}
		if twoFA.IsLocked() {
			return "", 0, ErrVerificationLocked
		}
		return "", 0, ErrVerificationFailed
	}
	matched, err := model.MatchUnusedBackupCode(twoFA.UserId, code)
	if err != nil {
		return "", 0, err
	}
	if !matched {
		if incErr := twoFA.IncrementFailedAttempts(); incErr != nil {
			return "", 0, incErr
		}
		if twoFA.IsLocked() {
			return "", 0, ErrVerificationLocked
		}
		return "", 0, ErrVerificationFailed
	}
	return common.NormalizeBackupCode(code), 0, nil
}

// isRootHighRiskVerificationScope reports scopes where a Root account must
// never use email_code and, once 2FA is enabled, must strictly authenticate
// with TOTP without downgrading to password (G.14 #2/#6, OWASP ASVS).
func isRootHighRiskVerificationScope(scope string) bool {
	switch scope {
	case VerificationScopeChannelKeyRead,
		VerificationScopeOptionSecurityUpdate,
		VerificationScopeTaskPluginWrite,
		VerificationScopeAdtyAdminDataRetention,
		VerificationScopeAdtyAdminPricingPolicy,
		VerificationScopeAdtyAdminVoucherIssue,
		VerificationScopeAdtyAdminSiteLifecycle,
		VerificationScopeAdtyAdminResellerSettings,
		VerificationScopeAdtyAdminWithdrawSettings,
		VerificationScopeAdtyAdminBonusMethodWrite,
		VerificationScopeAdtyAdminSiteMargin,
		VerificationScopeAdtyAdminSiteMarginDebit,
		VerificationScopeAdtyAdminPartnerLeadApprove,
		VerificationScopeAdtyAdminSiteCreate,
		VerificationScopeAdtySiteWithdrawalReview,
		VerificationScopeAdtySitePartnerReferral,
		VerificationScopeAdtyEpayChannelWrite,
		VerificationScopeAdtyEpayChannelStatus,
		VerificationScopeAdtyPaymentSceneUpdate,
		VerificationScopeAdtyReferralAdminWrite,
		VerificationScopeAccessTokenGenerate,
		VerificationScopeAccessTokenUpdate,
		VerificationScopeAccessTokenRevoke,
		VerificationScopeAccountBind,
		VerificationScopePasswordSet,
		VerificationScopePasswordChange,
		VerificationScopeAccountDelete,
		VerificationScopeTwoFASetup,
		VerificationScopeTwoFADisable,
		VerificationScopeTwoFABackupCodes,
		VerificationScopeAPIKeyRead:
		return true
	}
	return strings.HasPrefix(scope, verificationScopeAdminUserPrefix) ||
		adtyIsTopUpVerificationScope(scope) ||
		adtyIsSiteVerificationScope(scope) ||
		adtyIsNoticeVerificationScope(scope)
}

// importantOperationMethodsForScope computes allowed step-up methods for an operation.
// For Root accounts on high-risk administrative, credential, or financial scopes:
//   - email_code is unconditionally excluded;
//   - once 2FA is enabled (state.HasTwoFA), password downgrade is strictly forbidden
//     so Root must verify with 2FA/TOTP (G.14 #2/#6).
func importantOperationMethodsForScope(scope string, state model.UserVerificationState, enrolled []string) []string {
	methods := make([]string, 0, 2+len(enrolled))
	rootHighRisk := state.Role == common.RoleRootUser && isRootHighRiskVerificationScope(scope)
	allowPassword := state.HasPassword
	allowEmailCode := state.HasEmail
	if rootHighRisk {
		allowEmailCode = false
		if state.HasTwoFA {
			allowPassword = false
		}
	}
	if allowPassword {
		methods = append(methods, VerificationMethodPassword)
	}
	if allowEmailCode {
		methods = append(methods, VerificationMethodEmailCode)
	}
	return append(methods, enrolled...)
}

// SecurityStepUpCodeKey scopes a step-up email code to the request site, the
// authenticated user, and the operation scope. The site portion uses the same
// SiteEmailCodeKey helper as registration and password-reset codes.
func SecurityStepUpCodeKey(email string, siteID, userID int, scope string) string {
	return fmt.Sprintf("%s:%d:%s", model.SiteEmailCodeKey(email, siteID), userID, strings.TrimSpace(scope))
}

// IssueSecurityEmailCode sends a purpose-bound, short-lived, single-use email
// code for an important-operation step-up. site is the current request site
// (nil is the main site, site ID 0).
func IssueSecurityEmailCode(identity AuthIdentity, scope string, site *model.AdtySite, statedLang string) error {
	siteID := 0
	if site != nil {
		siteID = site.Id
	}
	if _, err := RequireVerificationMethodForSite(identity, scope, VerificationMethodEmailCode, siteID); err != nil {
		return err
	}
	if err := common.VerificationStoreReady(); err != nil {
		return err
	}
	if err := EnsureAdtyRequestMailConfigured(site); err != nil {
		return err
	}
	user, err := model.GetUserById(identity.UserID, false)
	if err != nil {
		return err
	}
	email := model.NormalizeEmail(user.Email)
	if email == "" || !strings.Contains(email, "@") {
		return ErrVerificationUnavailable
	}
	code := common.GenerateVerificationCode(6)
	key := SecurityStepUpCodeKey(email, siteID, identity.UserID, scope)
	if err := common.RegisterVerificationCodeWithKey(key, code, common.SecurityStepUpPurpose); err != nil {
		return err
	}
	lang := strings.TrimSpace(statedLang)
	if lang != "" {
		lang = i18n.OfficialLanguage(lang)
	} else {
		lang = AccountMailLanguageForUser(user)
	}
	brandName := AdtyBrandFor(site).Name
	var subject string
	var mailMsg AdtyMailMessage
	if lang == i18n.LangZhCN {
		subject = brandName + " 安全验证"
		mailMsg = AdtyMailMessage{
			Title:    "确认敏感账号操作",
			Intro:    "请输入以下验证码以授权您发起的操作。",
			Code:     code,
			Footnote: fmt.Sprintf("该验证码在 %d 分钟内有效且仅可使用一次。如非本人操作，请忽略此邮件。", common.VerificationValidMinutes),
		}
	} else {
		subject = brandName + " security verification"
		mailMsg = AdtyMailMessage{
			Title:    "Confirm a sensitive account action",
			Intro:    "Enter this code to authorize the action you requested.",
			Code:     code,
			Footnote: fmt.Sprintf("This code expires in %d minutes and can be used once. If you did not request this action, ignore this email.", common.VerificationValidMinutes),
		}
	}
	content := AdtyRenderMail(site, mailMsg)
	if err := AdtySendSiteEmail(site, subject, email, content); err != nil {
		_, _ = common.ConsumeVerificationCodeWithKey(key, code, common.SecurityStepUpPurpose)
		if errors.Is(err, ErrAdtySiteMailNotConfigured) || errors.Is(err, ErrAdtyMainSiteMailNotConfigured) {
			return err
		}
		return ErrSecurityEmailCodeDelivery
	}
	return nil
}

func completeSecurityVerificationWithEmailCode(identity AuthIdentity, binding VerificationBinding, input VerificationInput) (*SecurityProof, error) {
	user, err := model.GetUserById(identity.UserID, false)
	if err != nil {
		return nil, err
	}
	email := model.NormalizeEmail(user.Email)
	code := strings.TrimSpace(input.Code)
	if email == "" || !strings.Contains(email, "@") || code == "" {
		return nil, ErrVerificationFailed
	}
	key := SecurityStepUpCodeKey(email, input.SiteID, identity.UserID, input.Scope)
	issued, status := common.ConsumeVerificationCodeWithKeyStatus(key, code, common.SecurityStepUpPurpose)
	if status != common.VerificationOK {
		if status == common.VerificationLocked {
			return nil, ErrVerificationCodeLocked
		}
		return nil, ErrVerificationFailed
	}
	proof, err := CompleteSecurityVerificationForSite(identity, binding, VerificationMethodEmailCode, input.SiteID)
	if err != nil {
		common.RestoreVerificationCodeWithKey(key, code, common.SecurityStepUpPurpose, issued)
		return nil, err
	}
	return proof, nil
}
