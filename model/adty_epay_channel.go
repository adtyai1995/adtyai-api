package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ErrAdtyEpayDailyLimit means this order would push the method over its daily cap.
var ErrAdtyEpayDailyLimit = errors.New("epay daily limit reached")

// 易支付多通道（任务 5.1）。

const (
	AdtyEpayStatusEnabled     = "enabled"
	AdtyEpayStatusMaintenance = "maintenance"
	AdtyEpayStatusDisabled    = "disabled"
	AdtyEpayStatusRevoked     = "revoked"

	AdtyEpayReasonManual = "manual"
	AdtyEpayReasonUnpaid = "unpaid"
	AdtyEpayReasonProbe  = "probe"

	AdtyEpayOrderModeAPI    = "api"
	AdtyEpayOrderModeSubmit = "submit"

	AdtyEpaySignTypeMD5 = "MD5"
	AdtyEpaySignTypeRSA = "RSA"

	adtyEpayMerchantKeyPurpose        = "adty_epay_channel:merchant_key"
	adtyEpayMerchantPrivateKeyPurpose = "adty_epay_channel:merchant_private_key"
)

var ErrAdtyEpayChannelNotFound = errors.New("adty epay channel not found")

// AdtyEpayChannel 是一个易支付商户。商户密钥与商户私钥不序列化给前端。
type AdtyEpayChannel struct {
	Id                   int                                  `json:"id"`
	Name                 string                               `json:"name" gorm:"type:varchar(128)"`
	GatewayURL           string                               `json:"gateway_url" gorm:"column:gateway_url;type:varchar(512)"`
	MerchantId           string                               `json:"merchant_id" gorm:"type:varchar(128)"`
	MerchantKey          string                               `json:"-" gorm:"column:merchant_key;type:text"`
	SignType             string                               `json:"sign_type" gorm:"column:sign_type;type:varchar(16);not null;default:'MD5'"`
	MerchantPrivateKey   string                               `json:"-" gorm:"column:merchant_private_key;type:text"`
	PlatformPublicKey    string                               `json:"platform_public_key" gorm:"column:platform_public_key;type:text"`
	Priority             int                                  `json:"priority"`
	Weight               int                                  `json:"weight"`
	OrderMode            string                               `json:"order_mode" gorm:"type:varchar(16)"`
	ProbeMode            string                               `json:"probe_mode" gorm:"type:varchar(16)"`
	Status               string                               `json:"status" gorm:"type:varchar(16);index"`
	StatusReason         string                               `json:"status_reason" gorm:"type:varchar(16)"`
	UnpaidStreak         int                                  `json:"unpaid_streak"`
	UnpaidThreshold      int                                  `json:"unpaid_threshold"`
	ProbeFailCount       int                                  `json:"probe_fail_count"`
	ProbeOkCount         int                                  `json:"probe_ok_count"`
	LastProbeAt          int64                                `json:"last_probe_at"`
	ConfigVersion        int64                                `json:"-" gorm:"not null;default:0"`
	CreatedAt            int64                                `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt            int64                                `json:"updated_at" gorm:"autoUpdateTime"`
	Methods              AdtyJSONSlice[AdtyEpayChannelMethod] `json:"methods" gorm:"column:methods"`
	CredentialDecryptErr bool                                 `json:"credential_decrypt_error,omitempty" gorm:"-"`
}

// EffectiveSignType returns the canonical signature type ("MD5" or "RSA"),
// treating empty values as "MD5" for backward compatibility.
func (channel *AdtyEpayChannel) EffectiveSignType() string {
	if channel != nil && strings.EqualFold(strings.TrimSpace(channel.SignType), AdtyEpaySignTypeRSA) {
		return AdtyEpaySignTypeRSA
	}
	return AdtyEpaySignTypeMD5
}

// IsRSA reports whether this channel uses Epay v2 RSA signing.
func (channel *AdtyEpayChannel) IsRSA() bool {
	return channel.EffectiveSignType() == AdtyEpaySignTypeRSA
}

// HasCredentials reports whether the signing credentials required by SignType are present.
func (channel *AdtyEpayChannel) HasCredentials() bool {
	if channel == nil || channel.CredentialDecryptErr {
		return false
	}
	if channel.IsRSA() {
		return strings.TrimSpace(channel.MerchantPrivateKey) != "" &&
			strings.TrimSpace(channel.PlatformPublicKey) != ""
	}
	return strings.TrimSpace(channel.MerchantKey) != ""
}

func (AdtyEpayChannel) TableName() string {
	return "adty_epay_channels"
}

// AfterFind transparently decrypts sealed payment credentials while remaining
// backward-compatible with legacy plaintext rows until they are next saved.
// Decryption failure isolates only the affected channel (failing closed via
// CredentialDecryptErr + blank in-memory keys) so healthy channels remain
// available and Root can re-key, revoke, or delete the broken row via API.
func (channel *AdtyEpayChannel) AfterFind(_ *gorm.DB) error {
	if channel == nil {
		return nil
	}
	isRSA := channel.IsRSA()
	if strings.HasPrefix(channel.MerchantKey, adtySecretPrefix) {
		plain, err := OpenAdtyPurposeSecret(adtyEpayMerchantKeyPurpose, channel.MerchantKey)
		if err != nil {
			channel.MerchantKey = ""
			if !isRSA {
				channel.CredentialDecryptErr = true
			}
			common.SysError(common.LogText("adty epay channel %d merchant_key decrypt failed: %s", channel.Id, err.Error()))
		} else {
			channel.MerchantKey = plain
		}
	}
	if strings.HasPrefix(channel.MerchantPrivateKey, adtySecretPrefix) {
		plain, err := OpenAdtyPurposeSecret(adtyEpayMerchantPrivateKeyPurpose, channel.MerchantPrivateKey)
		if err != nil {
			channel.MerchantPrivateKey = ""
			if isRSA {
				channel.CredentialDecryptErr = true
			}
			common.SysError(common.LogText("adty epay channel %d merchant_private_key decrypt failed: %s", channel.Id, err.Error()))
		} else {
			channel.MerchantPrivateKey = plain
		}
	}
	for i := range channel.Methods {
		if channel.Methods[i].ChannelId == 0 {
			channel.Methods[i].ChannelId = channel.Id
		}
		if channel.Methods[i].Id == 0 && channel.Id > 0 {
			channel.Methods[i].Id = adtyEpayMethodID(channel.Id, i+1)
		}
		if channel.Methods[i].TypeCode == "" {
			channel.Methods[i].TypeCode = channel.Methods[i].Method
		}
	}
	return nil
}

func adtyEpayMethodID(channelID, seq int) int {
	return (channelID << 8) | (seq & 0xff)
}

func sealAdtyEpayChannelCredentials(channel *AdtyEpayChannel, omitKey, omitPrivateKey bool) error {
	if channel == nil {
		return nil
	}
	if !omitKey && channel.MerchantKey != "" {
		sealed, err := SealAdtyPurposeSecret(adtyEpayMerchantKeyPurpose, channel.MerchantKey)
		if err != nil {
			return err
		}
		channel.MerchantKey = sealed
	}
	if !omitPrivateKey && channel.MerchantPrivateKey != "" {
		sealed, err := SealAdtyPurposeSecret(adtyEpayMerchantPrivateKeyPurpose, channel.MerchantPrivateKey)
		if err != nil {
			return err
		}
		channel.MerchantPrivateKey = sealed
	}
	return nil
}

// AdtyEpayChannelMethod 是一个通道上的一种支付方式和它的限额。限额 0 表示不限。
type AdtyEpayChannelMethod struct {
	Id            int             `json:"id"`
	ChannelId     int             `json:"channel_id"`
	Method        string          `json:"method"`
	TypeCode      string          `json:"type_code"`
	MinCNY        decimal.Decimal `json:"min_cny"`
	MaxCNY        decimal.Decimal `json:"max_cny"`
	DailyLimitCNY decimal.Decimal `json:"daily_limit_cny"`
	ReturnType    string          `json:"return_type"`
	Enabled       bool            `json:"enabled"`
	// DisplayName 是钱包里给客户看的名字，比如「支付宝1」；空着就按方式显示。
	DisplayName string `json:"display_name"`
}

// MethodFor 返回这个通道上已启用的某种方式。
func (channel *AdtyEpayChannel) MethodFor(method string) *AdtyEpayChannelMethod {
	for i := range channel.Methods {
		if channel.Methods[i].Method == method && channel.Methods[i].Enabled {
			return &channel.Methods[i]
		}
	}
	return nil
}

// MethodByTypeCode 按回调里的 type 找方式（个别易支付程序的代码和方式名不同）。
func (channel *AdtyEpayChannel) MethodByTypeCode(typeCode string) *AdtyEpayChannelMethod {
	for i := range channel.Methods {
		code := channel.Methods[i].TypeCode
		if code == "" {
			code = channel.Methods[i].Method
		}
		if code == typeCode {
			return &channel.Methods[i]
		}
	}
	return nil
}

// SameNonSecretPaymentIdentity compares non-secret payment routing and
// verification fields (used when existing secret decryption failed so Root
// can re-key broken secrets without mutating channel identity on channels with orders).
func (channel *AdtyEpayChannel) SameNonSecretPaymentIdentity(other *AdtyEpayChannel) bool {
	if other == nil || channel.Id != other.Id || channel.MerchantId != other.MerchantId ||
		channel.EffectiveSignType() != other.EffectiveSignType() ||
		channel.PlatformPublicKey != other.PlatformPublicKey ||
		channel.GatewayURL != other.GatewayURL ||
		channel.OrderMode != other.OrderMode || len(channel.Methods) != len(other.Methods) {
		return false
	}
	codes := make(map[string]string, len(channel.Methods))
	for _, method := range channel.Methods {
		code := method.TypeCode
		if code == "" {
			code = method.Method
		}
		codes[method.Method] = code
	}
	for _, method := range other.Methods {
		code := method.TypeCode
		if code == "" {
			code = method.Method
		}
		if original, ok := codes[method.Method]; !ok || original != code {
			return false
		}
		delete(codes, method.Method)
	}
	return true
}

// SamePaymentIdentity compares the credentials and method mapping used for
// checkout, callbacks and queries. Operational limits and labels may change.
func (channel *AdtyEpayChannel) SamePaymentIdentity(other *AdtyEpayChannel) bool {
	if !channel.SameNonSecretPaymentIdentity(other) {
		return false
	}
	if channel.IsRSA() {
		return channel.MerchantPrivateKey == other.MerchantPrivateKey
	}
	return channel.MerchantKey == other.MerchantKey
}

// PreservesOrderVerificationIdentity reports whether updating channel to other
// preserves callback/query verification compatibility for existing in-flight
// orders (same merchant, gateway, sign type, credentials, and unchanged
// TypeCode for every existing method; switching OrderMode or adding new
// methods preserves existing order verification).
func (channel *AdtyEpayChannel) PreservesOrderVerificationIdentity(other *AdtyEpayChannel) bool {
	if other == nil || channel.Id != other.Id ||
		strings.TrimSpace(channel.MerchantId) != strings.TrimSpace(other.MerchantId) ||
		strings.TrimSpace(channel.GatewayURL) != strings.TrimSpace(other.GatewayURL) ||
		channel.EffectiveSignType() != other.EffectiveSignType() ||
		channel.PlatformPublicKey != other.PlatformPublicKey {
		return false
	}
	if channel.IsRSA() {
		if channel.MerchantPrivateKey != other.MerchantPrivateKey {
			return false
		}
	} else if channel.MerchantKey != other.MerchantKey {
		return false
	}
	nextCodes := make(map[string]string, len(other.Methods))
	for _, method := range other.Methods {
		code := method.TypeCode
		if code == "" {
			code = method.Method
		}
		nextCodes[method.Method] = code
	}
	for _, method := range channel.Methods {
		code := method.TypeCode
		if code == "" {
			code = method.Method
		}
		nextCode, ok := nextCodes[method.Method]
		if !ok || nextCode != code {
			return false
		}
	}
	return true
}

// AdtyEpayOrderMatchesChannelMerchantGateway reports whether an order's frozen
// merchant ID and gateway URL still match the channel's current configuration.
func AdtyEpayOrderMatchesChannelMerchantGateway(ext *PaymentOrder, channel *AdtyEpayChannel) bool {
	if ext == nil || channel == nil || ext.ChannelId != channel.Id {
		return false
	}
	if merchant := strings.TrimSpace(ext.ProviderMerchantId); merchant != "" && merchant != strings.TrimSpace(channel.MerchantId) {
		return false
	}
	if gateway := strings.TrimRight(strings.TrimSpace(ext.CheckoutGateway), "/"); gateway != "" &&
		gateway != strings.TrimRight(strings.TrimSpace(channel.GatewayURL), "/") {
		return false
	}
	return true
}

// AdtyEpayOrderMatchesChannelIdentity reports whether an active pending order
// still matches the channel's current payment configuration version, merchant
// ID, and gateway URL, preventing reuse of stale checkout links after edits.
func AdtyEpayOrderMatchesChannelIdentity(ext *PaymentOrder, channel *AdtyEpayChannel) bool {
	if !AdtyEpayOrderMatchesChannelMerchantGateway(ext, channel) {
		return false
	}
	return ext.ChannelConfigVersion == channel.ConfigVersion
}
