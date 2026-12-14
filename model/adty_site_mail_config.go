package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	AdtySiteMailProviderPlatform = "platform"
	AdtySiteMailProviderSMTP     = "smtp"
	AdtySiteMailProviderResend   = "resend"
)

// AdtySiteMailConfig stores a subsite's standalone outbound email configuration
// aligned with the main site's Email & Notifications settings (Platform / SMTP / Resend).
// Secrets are stored encrypted via SealAdtyPurposeSecret and never serialized in JSON.
type AdtySiteMailConfig struct {
	SiteId                 int    `json:"site_id"`
	Provider               string `json:"provider"`
	SenderName             string `json:"sender_name"`
	SMTPServer             string `json:"smtp_server"`
	SMTPPort               int    `json:"smtp_port"`
	SMTPAccount            string `json:"smtp_account"`
	SMTPFrom               string `json:"smtp_from"`
	SMTPSenderName         string `json:"smtp_sender_name"`
	SMTPTokenCipher        string `json:"-"`
	SMTPSSLEnabled         bool   `json:"smtp_ssl_enabled"`
	SMTPStartTLSEnabled    bool   `json:"smtp_starttls_enabled"`
	SMTPInsecureSkipVerify bool   `json:"smtp_insecure_skip_verify"`
	SMTPForceAuthLogin     bool   `json:"smtp_force_auth_login"`
	ResendFrom             string `json:"resend_from"`
	ResendSenderName       string `json:"resend_sender_name"`
	ResendApiKeyCipher     string `json:"-"`
	UpdatedAt              int64  `json:"updated_at"`
}

// AdtySiteMailConfigStored is persisted inside adty_sites.mail_config JSONB, preserving
// the encrypted secret fields that carry json:"-" on AdtySiteMailConfig.
type AdtySiteMailConfigStored struct {
	Provider               string `json:"provider"`
	SenderName             string `json:"sender_name"`
	SMTPServer             string `json:"smtp_server"`
	SMTPPort               int    `json:"smtp_port"`
	SMTPAccount            string `json:"smtp_account"`
	SMTPFrom               string `json:"smtp_from"`
	SMTPSenderName         string `json:"smtp_sender_name"`
	SMTPTokenCipher        string `json:"smtp_token_cipher"`
	SMTPSSLEnabled         bool   `json:"smtp_ssl_enabled"`
	SMTPStartTLSEnabled    bool   `json:"smtp_starttls_enabled"`
	SMTPInsecureSkipVerify bool   `json:"smtp_insecure_skip_verify"`
	SMTPForceAuthLogin     bool   `json:"smtp_force_auth_login"`
	ResendFrom             string `json:"resend_from"`
	ResendSenderName       string `json:"resend_sender_name"`
	ResendApiKeyCipher     string `json:"resend_api_key_cipher"`
	UpdatedAt              int64  `json:"updated_at"`
}

func (s AdtySiteMailConfigStored) ToModel(siteID int) AdtySiteMailConfig {
	return AdtySiteMailConfig{
		SiteId:                 siteID,
		Provider:               s.Provider,
		SenderName:             s.SenderName,
		SMTPServer:             s.SMTPServer,
		SMTPPort:               s.SMTPPort,
		SMTPAccount:            s.SMTPAccount,
		SMTPFrom:               s.SMTPFrom,
		SMTPSenderName:         s.SMTPSenderName,
		SMTPTokenCipher:        s.SMTPTokenCipher,
		SMTPSSLEnabled:         s.SMTPSSLEnabled,
		SMTPStartTLSEnabled:    s.SMTPStartTLSEnabled,
		SMTPInsecureSkipVerify: s.SMTPInsecureSkipVerify,
		SMTPForceAuthLogin:     s.SMTPForceAuthLogin,
		ResendFrom:             s.ResendFrom,
		ResendSenderName:       s.ResendSenderName,
		ResendApiKeyCipher:     s.ResendApiKeyCipher,
		UpdatedAt:              s.UpdatedAt,
	}
}

func ToAdtySiteMailConfigStored(c AdtySiteMailConfig) AdtySiteMailConfigStored {
	return AdtySiteMailConfigStored{
		Provider:               c.Provider,
		SenderName:             c.SenderName,
		SMTPServer:             c.SMTPServer,
		SMTPPort:               c.SMTPPort,
		SMTPAccount:            c.SMTPAccount,
		SMTPFrom:               c.SMTPFrom,
		SMTPSenderName:         c.SMTPSenderName,
		SMTPTokenCipher:        c.SMTPTokenCipher,
		SMTPSSLEnabled:         c.SMTPSSLEnabled,
		SMTPStartTLSEnabled:    c.SMTPStartTLSEnabled,
		SMTPInsecureSkipVerify: c.SMTPInsecureSkipVerify,
		SMTPForceAuthLogin:     c.SMTPForceAuthLogin,
		ResendFrom:             c.ResendFrom,
		ResendSenderName:       c.ResendSenderName,
		ResendApiKeyCipher:     c.ResendApiKeyCipher,
		UpdatedAt:              c.UpdatedAt,
	}
}

func GetAdtySiteMailConfigRow(db *gorm.DB, siteID int) (*AdtySiteMailConfig, bool, error) {
	if db == nil || siteID <= 0 {
		return nil, false, nil
	}
	var site AdtySite
	res := db.Select("id", "mail_config").Where("id = ?", siteID).Limit(1).Find(&site)
	if res.Error != nil {
		return nil, false, res.Error
	}
	if res.RowsAffected == 0 || site.MailConfig.Data == nil {
		return nil, false, nil
	}
	cfg := site.MailConfig.Data.ToModel(siteID)
	return &cfg, true, nil
}

func SaveAdtySiteMailConfigRowTx(tx *gorm.DB, cfg AdtySiteMailConfig) error {
	stored := ToAdtySiteMailConfigStored(cfg)
	return tx.Model(&AdtySite{}).Where("id = ?", cfg.SiteId).
		Update("mail_config", AdtyJSONObject[AdtySiteMailConfigStored]{Data: &stored}).Error
}

var ErrAdtySiteMailNotConfigured = common.NewMessage("Site email sending is not configured. Configure SMTP or Resend first.")

// Both retail edits and group migrations must check the same sender in their transaction.
func EnsureAdtySiteMailConfiguredTx(db *gorm.DB, site *AdtySite) error {
	if site == nil || site.Id <= 0 {
		return nil
	}
	cfg, found, err := GetAdtySiteMailConfigRow(db, site.Id)
	if err != nil {
		return err
	}
	if !found || cfg == nil {
		return ErrAdtySiteMailNotConfigured
	}
	switch cfg.Provider {
	case AdtySiteMailProviderSMTP:
		effectiveFrom := strings.TrimSpace(cfg.SMTPFrom)
		if effectiveFrom == "" {
			effectiveFrom = strings.TrimSpace(cfg.SMTPAccount)
		}
		if strings.TrimSpace(cfg.SMTPServer) == "" || effectiveFrom == "" {
			return ErrAdtySiteMailNotConfigured
		}
		return nil
	case AdtySiteMailProviderResend:
		if strings.TrimSpace(cfg.ResendApiKeyCipher) == "" || strings.TrimSpace(cfg.ResendFrom) == "" {
			return ErrAdtySiteMailNotConfigured
		}
		return nil
	default:
		return ErrAdtySiteMailNotConfigured
	}
}
