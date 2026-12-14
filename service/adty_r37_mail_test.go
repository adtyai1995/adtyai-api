package service

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSystemEmailUnknownSMTPOutcomeRequiresReviewWithoutResend(t *testing.T) {
	for _, unknown := range []bool{true, false} {
		t.Run(fmt.Sprint(unknown), func(t *testing.T) {
			db := setupR37MailTest(t)
			if os.Getenv("ADTY_TEST_PG_DSN") != "" {
				db = openIsolatedServicePG18DB(t)
				var version int
				require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
				require.Less(t, version, 190000)
				t.Logf("PostgreSQL server_version_num=%d", version)
			}
			require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AdtyOutboxDelivery{}))
			calls := 0
			AdtySystemEmailSender = func(string, string, string, string) error {
				calls++
				if calls > 1 {
					return nil
				}
				if unknown {
					return fmt.Errorf("lost DATA acknowledgement: %w", common.ErrSMTPDeliveryUnknown)
				}
				return errors.New("temporary delivery rejection")
			}
			now := time.Now()
			row, err := DeliverAdtySystemEmail(AdtySystemEmailRequest{Category: AdtySystemEmailCategoryOrderNotice, Recipient: "synthetic@example.com", Subject: "Synthetic notice", Content: "Encrypted synthetic body", Now: now})
			require.Error(t, err)
			require.NotNil(t, row)
			require.Equal(t, 1, calls)
			if unknown {
				assert.Equal(t, "review", row.Status)
				assert.Zero(t, row.NextRetryAt)
				assert.NotEmpty(t, row.BodyCipher, "retain encrypted evidence for verified disposition")
			} else {
				assert.Equal(t, AdtySystemEmailStatusFailed, row.Status)
			}
			_, err = RetryAdtySystemEmails(now.Add(3 * time.Minute))
			require.NoError(t, err)
			require.NoError(t, db.First(row, row.Id).Error)
			if unknown {
				assert.Equal(t, 1, calls, "ambiguous SMTP acceptance must not generate a second message")
				assert.Equal(t, "review", row.Status)
				assert.Equal(t, 1, row.Attempts)
			} else {
				assert.Equal(t, 2, calls)
				assert.Equal(t, AdtySystemEmailStatusSent, row.Status)
			}
		})
	}
}

func setupR37MailTest(t *testing.T) *gorm.DB {
	t.Helper()
	t.Setenv("CRYPTO_SECRET", strings.Repeat("a", 32))

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(
		&model.AdtySite{},
		&model.AdtySiteDomain{},
		&model.AuditIntent{},
		&model.AuditLog{},
	); err != nil {
		t.Fatalf("automigrate: %v", err)
	}

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldLookup := adtyMailLookupIP
	oldSMTP := adtySendSubsiteSMTP
	oldResend := adtySendSubsiteResend
	oldDeliver := AdtyDeliverSiteEmail
	oldSystemSender := AdtySystemEmailSender

	model.DB = db
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = oldLogDB })
	InvalidateAdtySiteCache()

	t.Cleanup(func() {
		model.DB = oldDB
		adtyMailLookupIP = oldLookup
		adtySendSubsiteSMTP = oldSMTP
		adtySendSubsiteResend = oldResend
		AdtyDeliverSiteEmail = oldDeliver
		AdtySystemEmailSender = oldSystemSender
		InvalidateAdtySiteCache()
	})

	return db
}

func createR37MailTestSite(t *testing.T, db *gorm.DB, ownerID int, subdomain, brandName string) model.AdtySite {
	t.Helper()
	brandJSON := ""
	if brandName != "" {
		raw, err := common.Marshal(AdtySiteBrandInput{Name: brandName})
		if err != nil {
			t.Fatalf("marshal brand: %v", err)
		}
		brandJSON = string(raw)
	}
	site := model.AdtySite{
		OwnerUserId: ownerID,
		Subdomain:   subdomain,
		RootDomain:  "platform.test",
		Status:      model.AdtySiteStatusActive,
		Brand:       brandJSON,
	}
	if err := db.Create(&site).Error; err != nil {
		t.Fatalf("create site: %v", err)
	}
	InvalidateAdtySiteCache()
	return site
}

func TestR37MailConfigCRUDAndSecretEncryption(t *testing.T) {
	db := setupR37MailTest(t)
	site := createR37MailTestSite(t, db, 201, "alpha", "Alpha AI")
	ctx := context.Background()

	adtyMailLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		if host == "smtp.public.example" {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}

	// 1. Default view before any row exists (unconfigured, provider="").
	defView, err := GetAdtySiteMailConfig(201)
	if err != nil {
		t.Fatalf("default get failed: %v", err)
	}
	if defView.Provider != "" || defView.SMTPPort != 587 {
		t.Fatalf("unexpected default view: %+v", defView)
	}
	if defView.SMTPTokenConfigured || defView.ResendApiKeyConfigured {
		t.Fatalf("expected no configured secrets by default: %+v", defView)
	}

	// 2. Saving platform provider is rejected under R-41 #8.
	if _, err := SaveAdtySiteMailConfig(ctx, 201, AdtySiteMailConfigUpdate{
		Provider:   model.AdtySiteMailProviderPlatform,
		SenderName: "Alpha Notifications",
	}); err == nil {
		t.Fatalf("expected platform mail provider to be rejected")
	}

	// 3. Save SMTP config with secret token -> sealed in DB, never returned in JSON view.
	smtpSecret := "smtp-super-secret-token-999"
	smtpView, err := SaveAdtySiteMailConfig(ctx, 201, AdtySiteMailConfigUpdate{
		Provider:            model.AdtySiteMailProviderSMTP,
		SMTPServer:          "smtp.public.example",
		SMTPPort:            587,
		SMTPAccount:         "auth@alpha.example",
		SMTPFrom:            "noreply@alpha.example",
		SMTPSenderName:      "Alpha Mailer",
		SMTPToken:           smtpSecret,
		SMTPStartTLSEnabled: true,
	})
	if err != nil {
		t.Fatalf("save smtp config: %v", err)
	}
	if !smtpView.SMTPTokenConfigured {
		t.Fatalf("expected smtp_token_configured=true")
	}
	viewBytes, err := common.Marshal(smtpView)
	if err != nil {
		t.Fatalf("marshal view: %v", err)
	}
	if strings.Contains(string(viewBytes), smtpSecret) {
		t.Fatalf("plaintext SMTP secret leaked in view JSON: %s", string(viewBytes))
	}

	storedPtr, storedFound, err := model.GetAdtySiteMailConfigRow(db, site.Id)
	if err != nil || !storedFound || storedPtr == nil {
		t.Fatalf("load stored config: found=%v err=%v", storedFound, err)
	}
	stored := *storedPtr
	if !strings.HasPrefix(stored.SMTPTokenCipher, "adty:secret:v1:") {
		t.Fatalf("expected sealed SMTP token cipher, got %q", stored.SMTPTokenCipher)
	}
	if strings.Contains(stored.SMTPTokenCipher, smtpSecret) {
		t.Fatalf("ciphertext must not contain plaintext token")
	}
	openedSMTP, err := model.OpenAdtyPurposeSecret(adtySiteMailSMTPPurpose(site.Id), stored.SMTPTokenCipher)
	if err != nil || openedSMTP != smtpSecret {
		t.Fatalf("open SMTP secret: got %q err=%v", openedSMTP, err)
	}

	// 4. Updating SMTP without passing SMTPToken preserves existing sealed secret.
	oldCipher := stored.SMTPTokenCipher
	smtpView2, err := SaveAdtySiteMailConfig(ctx, 201, AdtySiteMailConfigUpdate{
		Provider:            model.AdtySiteMailProviderSMTP,
		SMTPServer:          "smtp.public.example",
		SMTPPort:            465,
		SMTPAccount:         "auth@alpha.example",
		SMTPFrom:            "noreply@alpha.example",
		SMTPSenderName:      "Alpha Mailer v2",
		SMTPSSLEnabled:      true,
		SMTPStartTLSEnabled: false,
	})
	if err != nil {
		t.Fatalf("update smtp preserving secret: %v", err)
	}
	if !smtpView2.SMTPTokenConfigured || smtpView2.SMTPPort != 465 || !smtpView2.SMTPSSLEnabled {
		t.Fatalf("unexpected updated smtp view: %+v", smtpView2)
	}
	storedPtr, found, err := model.GetAdtySiteMailConfigRow(db, site.Id)
	if err != nil || !found {
		t.Fatalf("reload stored config: found=%v err=%v", found, err)
	}
	stored = *storedPtr
	if stored.SMTPTokenCipher != oldCipher {
		t.Fatalf("expected existing SMTP cipher preserved when token omitted")
	}

	// 5. Clearing SMTP token clears DB cipher and flips configured flag to false.
	smtpCleared, err := SaveAdtySiteMailConfig(ctx, 201, AdtySiteMailConfigUpdate{
		Provider:       model.AdtySiteMailProviderSMTP,
		SMTPServer:     "smtp.public.example",
		SMTPPort:       587,
		SMTPFrom:       "noreply@alpha.example",
		ClearSMTPToken: true,
	})
	if err != nil {
		t.Fatalf("clear smtp token: %v", err)
	}
	if smtpCleared.SMTPTokenConfigured {
		t.Fatalf("expected smtp_token_configured=false after clear")
	}
	storedPtr, found, err = model.GetAdtySiteMailConfigRow(db, site.Id)
	if err != nil || !found {
		t.Fatalf("reload after clear: found=%v err=%v", found, err)
	}
	stored = *storedPtr
	if stored.SMTPTokenCipher != "" {
		t.Fatalf("expected empty SMTPTokenCipher after clear, got %q", stored.SMTPTokenCipher)
	}

	// 6. Save Resend config: fails without key, succeeds with key, preserves on omit, rejects clear while resend active.
	if _, err := SaveAdtySiteMailConfig(ctx, 201, AdtySiteMailConfigUpdate{
		Provider:   model.AdtySiteMailProviderResend,
		ResendFrom: "mail@alpha.example",
	}); err == nil {
		t.Fatalf("expected error enabling resend without API key")
	}

	resendSecret := "re_live_subsite_secret_12345"
	resendView, err := SaveAdtySiteMailConfig(ctx, 201, AdtySiteMailConfigUpdate{
		Provider:         model.AdtySiteMailProviderResend,
		ResendFrom:       "mail@alpha.example",
		ResendSenderName: "Alpha Resend",
		ResendApiKey:     resendSecret,
	})
	if err != nil {
		t.Fatalf("save resend config: %v", err)
	}
	if !resendView.ResendApiKeyConfigured {
		t.Fatalf("expected resend_api_key_configured=true")
	}
	resendJSON, _ := common.Marshal(resendView)
	if strings.Contains(string(resendJSON), resendSecret) {
		t.Fatalf("plaintext Resend API key leaked in view JSON: %s", string(resendJSON))
	}

	storedPtr, found, err = model.GetAdtySiteMailConfigRow(db, site.Id)
	if err != nil || !found {
		t.Fatalf("reload resend stored config: found=%v err=%v", found, err)
	}
	stored = *storedPtr
	if !strings.HasPrefix(stored.ResendApiKeyCipher, "adty:secret:v1:") {
		t.Fatalf("expected sealed Resend API key cipher, got %q", stored.ResendApiKeyCipher)
	}
	openedResend, err := model.OpenAdtyPurposeSecret(adtySiteMailResendPurpose(site.Id), stored.ResendApiKeyCipher)
	if err != nil || openedResend != resendSecret {
		t.Fatalf("open Resend secret: got %q err=%v", openedResend, err)
	}

	// Omitting ResendApiKey preserves existing key.
	resendView2, err := SaveAdtySiteMailConfig(ctx, 201, AdtySiteMailConfigUpdate{
		Provider:         model.AdtySiteMailProviderResend,
		ResendFrom:       "hello@alpha.example",
		ResendSenderName: "Alpha Hello",
	})
	if err != nil {
		t.Fatalf("update resend preserving key: %v", err)
	}
	if !resendView2.ResendApiKeyConfigured || resendView2.ResendFrom != "hello@alpha.example" {
		t.Fatalf("unexpected updated resend view: %+v", resendView2)
	}

	// Clearing ResendApiKey while switching back to SMTP works.
	clearedResendView, err := SaveAdtySiteMailConfig(ctx, 201, AdtySiteMailConfigUpdate{
		Provider:            model.AdtySiteMailProviderSMTP,
		SMTPServer:          "smtp.public.example",
		SMTPPort:            587,
		SMTPAccount:         "auth@alpha.example",
		SMTPFrom:            "noreply@alpha.example",
		SMTPSenderName:      "Alpha Mailer",
		SMTPStartTLSEnabled: true,
		ClearResendApiKey:   true,
	})
	if err != nil {
		t.Fatalf("clear resend key on smtp switch: %v", err)
	}
	if clearedResendView.ResendApiKeyConfigured {
		t.Fatalf("expected resend_api_key_configured=false after clear")
	}

	// Audit records must never contain secrets.
	audits, _, err := model.ListAdtySiteAudits(db, site.Id, "mail_config_update", 0, 50)
	if err != nil {
		t.Fatalf("load audits: %v", err)
	}
	if len(audits) == 0 {
		t.Fatalf("expected mail_config_update audit entries")
	}
	for _, a := range audits {
		if strings.Contains(a.NewValue, smtpSecret) || strings.Contains(a.NewValue, resendSecret) ||
			strings.Contains(a.OldValue, smtpSecret) || strings.Contains(a.OldValue, resendSecret) {
			t.Fatalf("secret leaked into site audit: %+v", a)
		}
	}
}

func TestR37MailSSRFProtection(t *testing.T) {
	_ = setupR37MailTest(t)
	ctx := context.Background()

	dnsRecords := map[string][]net.IPAddr{
		"public.example.com":     {{IP: net.ParseIP("93.184.216.34")}},
		"mixed.example.com":      {{IP: net.ParseIP("93.184.216.34")}, {IP: net.ParseIP("10.0.0.5")}},
		"rebind.example.com":     {{IP: net.ParseIP("169.254.169.254")}},
		"ipv6public.example.com": {{IP: net.ParseIP("2606:4700:4700::1111")}},
	}
	adtyMailLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		if ips, ok := dnsRecords[host]; ok {
			return ips, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}

	blockedHosts := []string{
		"",
		"   ",
		"localhost",
		"sub.localhost",
		"printer.local",
		"metadata.internal",
		"smtp.example.com:587",
		"https://smtp.example.com",
		"smtp.example.com/path",
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.169.254",
		"0.0.0.0",
		"100.64.0.1",
		"192.0.0.1",
		"198.18.0.1",
		"240.0.0.1",
		"::1",
		"::",
		"fc00::1",
		"fe80::1",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"mixed.example.com",
		"rebind.example.com",
	}
	for _, host := range blockedHosts {
		if ips, err := ValidateSubsiteSMTPHost(ctx, host); err == nil {
			t.Errorf("expected host %q to be blocked, but got IPs %v", host, ips)
		}
	}

	allowedHosts := []string{
		"1.1.1.1",
		"93.184.216.34",
		"public.example.com",
		"ipv6public.example.com",
	}
	for _, host := range allowedHosts {
		ips, err := ValidateSubsiteSMTPHost(ctx, host)
		if err != nil || len(ips) == 0 {
			t.Errorf("expected host %q to be allowed, got ips=%v err=%v", host, ips, err)
		}
	}
}

func TestSendSMTPWithConfigExtractsEnvelopeAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock smtp: %v", err)
	}
	defer ln.Close()

	var (
		mu       sync.Mutex
		mailFrom string
		rcptTo   []string
		dataBody string
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
		writeLine := func(line string) {
			_, _ = rw.WriteString(line + "\r\n")
			_ = rw.Flush()
		}
		writeLine("220 mock.smtp.test ESMTP")
		inData := false
		var bodyLines []string
		for {
			line, readErr := rw.ReadString('\n')
			if readErr != nil {
				return
			}
			trimmed := strings.TrimRight(line, "\r\n")
			if inData {
				if trimmed == "." {
					inData = false
					mu.Lock()
					dataBody = strings.Join(bodyLines, "\r\n")
					mu.Unlock()
					writeLine("250 2.0.0 OK")
					continue
				}
				bodyLines = append(bodyLines, trimmed)
				continue
			}
			upper := strings.ToUpper(trimmed)
			switch {
			case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
				writeLine("250-mock.smtp.test")
				writeLine("250 OK")
			case strings.HasPrefix(upper, "MAIL FROM:"):
				mu.Lock()
				mailFrom = strings.TrimSpace(trimmed[len("MAIL FROM:"):])
				mu.Unlock()
				writeLine("250 OK")
			case strings.HasPrefix(upper, "RCPT TO:"):
				mu.Lock()
				rcptTo = append(rcptTo, strings.TrimSpace(trimmed[len("RCPT TO:"):]))
				mu.Unlock()
				writeLine("250 OK")
			case upper == "DATA":
				inData = true
				writeLine("354 Start mail input")
			case upper == "QUIT":
				writeLine("221 Bye")
				return
			default:
				writeLine("250 OK")
			}
		}
	}()

	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split addr: %v", err)
	}
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	dialed := false
	err = common.SendSMTPEmailWithConfig(common.SMTPTransportConfig{
		Server: host,
		Port:   port,
		From:   "My Brand <noreply@example.com>",
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialed = true
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}, "", "Hello Subject", "dest@example.org", "<p>Body</p>")
	if err != nil {
		t.Fatalf("SendSMTPEmailWithConfig failed: %v", err)
	}
	<-done

	if !dialed {
		t.Fatalf("expected custom DialContext to be used")
	}
	mu.Lock()
	defer mu.Unlock()
	if mailFrom != "<noreply@example.com>" {
		t.Fatalf("expected envelope MAIL FROM <noreply@example.com>, got %q", mailFrom)
	}
	if len(rcptTo) != 1 || rcptTo[0] != "<dest@example.org>" {
		t.Fatalf("unexpected RCPT TO: %v", rcptTo)
	}
	if !strings.Contains(dataBody, `From: "My Brand" <noreply@example.com>`) {
		t.Fatalf("expected RFC 5322 From header with display name, got:\n%s", dataBody)
	}
	if !strings.Contains(dataBody, "@example.com>") {
		t.Fatalf("expected Message-ID with pure domain @example.com>, got:\n%s", dataBody)
	}
}

func TestR37MailSubsiteDeliveryRouting(t *testing.T) {
	db := setupR37MailTest(t)
	site := createR37MailTestSite(t, db, 301, "bravo", "Bravo Brand")
	ctx := context.Background()

	common.OptionMapRWMutex.Lock()
	oldOptionMapNil := common.OptionMap == nil
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	oldSystemName := common.SystemName
	oldSMTPFrom := common.SMTPFrom
	oldProvider, hadProvider := common.OptionMap["EmailProvider"]
	common.SystemName = "MAIN PLATFORM NAME"
	common.SMTPFrom = "platform@main.test"
	common.OptionMap["EmailProvider"] = "smtp"
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.SystemName = oldSystemName
		common.SMTPFrom = oldSMTPFrom
		if oldOptionMapNil {
			common.OptionMap = nil
		} else if hadProvider {
			common.OptionMap["EmailProvider"] = oldProvider
		} else {
			delete(common.OptionMap, "EmailProvider")
		}
		common.OptionMapRWMutex.Unlock()
	})

	adtyMailLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}

	var gotSMTPServer, gotSMTPDisplayName, gotSMTPToken string
	var gotResendKey, gotResendFrom, gotResendDisplayName string

	adtySendSubsiteSMTP = func(cfg common.SMTPTransportConfig, fromHeader, subject, receiver, content string) error {
		gotSMTPServer = cfg.Server
		gotSMTPDisplayName = cfg.DisplayName
		gotSMTPToken = cfg.Token
		if cfg.DialContext == nil {
			return fmt.Errorf("expected SSRF-safe DialContext on subsite SMTP config")
		}
		return nil
	}
	adtySendSubsiteResend = func(apiKey, fromAddr, displayName, subject, receiver, content string) error {
		gotResendKey = apiKey
		gotResendFrom = fromAddr
		gotResendDisplayName = displayName
		return nil
	}

	// 1. Default (no config row): sending fails explicitly under R-41 #8A (no platform fallback).
	if err := AdtySendSiteEmail(&site, "Test", "user@example.com", "<p>hi</p>"); !errors.Is(err, ErrAdtySiteMailNotConfigured) {
		t.Fatalf("expected ErrAdtySiteMailNotConfigured when unconfigured, got %v", err)
	}

	// 2. Legacy DB row with provider="platform" also returns ErrAdtySiteMailNotConfigured and renders provider="".
	if err := model.SaveAdtySiteMailConfigRowTx(db, model.AdtySiteMailConfig{
		SiteId:     site.Id,
		Provider:   model.AdtySiteMailProviderPlatform,
		SenderName: "Legacy Platform",
		SMTPPort:   587,
	}); err != nil {
		t.Fatalf("seed legacy platform row: %v", err)
	}
	legacyView, err := GetAdtySiteMailConfig(301)
	if err != nil {
		t.Fatalf("get legacy view: %v", err)
	}
	if legacyView.Provider != "" {
		t.Fatalf("expected legacy platform row to surface as unconfigured, got %q", legacyView.Provider)
	}
	if err := AdtySendSiteEmail(&site, "Test", "user@example.com", "<p>hi</p>"); !errors.Is(err, ErrAdtySiteMailNotConfigured) {
		t.Fatalf("expected ErrAdtySiteMailNotConfigured for legacy platform row, got %v", err)
	}
	if err := TestAdtySiteMailConfig(ctx, 301, "owner@example.com"); !errors.Is(err, ErrAdtySiteMailNotConfigured) {
		t.Fatalf("expected TestAdtySiteMailConfig to reject unconfigured subsite, got %v", err)
	}

	// 3. SMTP config dispatches via subsite SMTP with decrypted token and site brand fallback.
	if _, err := SaveAdtySiteMailConfig(ctx, 301, AdtySiteMailConfigUpdate{
		Provider:            model.AdtySiteMailProviderSMTP,
		SMTPServer:          "smtp.bravo.example",
		SMTPPort:            587,
		SMTPAccount:         "user@bravo.example",
		SMTPFrom:            "noreply@bravo.example",
		SMTPToken:           "bravo-smtp-pass",
		SMTPStartTLSEnabled: true,
	}); err != nil {
		t.Fatalf("save smtp config: %v", err)
	}
	if err := AdtySendSiteEmail(&site, "Test", "user@example.com", "<p>hi</p>"); err != nil {
		t.Fatalf("subsite smtp send: %v", err)
	}
	if gotSMTPServer != "smtp.bravo.example" || gotSMTPToken != "bravo-smtp-pass" || gotSMTPDisplayName != "Bravo Brand" {
		t.Fatalf("unexpected smtp dispatch: server=%q token=%q display=%q", gotSMTPServer, gotSMTPToken, gotSMTPDisplayName)
	}

	// 4. Resend config dispatches via subsite Resend with decrypted API key and custom display name.
	if _, err := SaveAdtySiteMailConfig(ctx, 301, AdtySiteMailConfigUpdate{
		Provider:         model.AdtySiteMailProviderResend,
		ResendFrom:       "alerts@bravo.example",
		ResendSenderName: "Bravo Alerts",
		ResendApiKey:     "re_bravo_secret_key",
	}); err != nil {
		t.Fatalf("save resend config: %v", err)
	}
	if err := AdtySendSiteEmail(&site, "Test", "user@example.com", "<p>hi</p>"); err != nil {
		t.Fatalf("subsite resend send: %v", err)
	}
	if gotResendKey != "re_bravo_secret_key" || gotResendFrom != "alerts@bravo.example" || gotResendDisplayName != "Bravo Alerts" {
		t.Fatalf("unexpected resend dispatch: key=%q from=%q display=%q", gotResendKey, gotResendFrom, gotResendDisplayName)
	}

	// 5. System email outbox row with SiteId > 0 routes through AdtySendSiteEmail (Resend here).
	gotResendKey = ""
	if err := db.AutoMigrate(&AdtySystemEmailDelivery{}); err != nil {
		t.Fatalf("migrate outbox: %v", err)
	}
	row, err := DeliverAdtySystemEmail(AdtySystemEmailRequest{
		Category:  AdtySystemEmailCategoryOrderNotice,
		SiteID:    site.Id,
		Recipient: "customer@example.com",
		Subject:   "Order Notice",
		Content:   "<p>order</p>",
	})
	if err != nil {
		t.Fatalf("DeliverAdtySystemEmail failed: %v", err)
	}
	if row.Status != AdtySystemEmailStatusSent || gotResendKey != "re_bravo_secret_key" {
		t.Fatalf("expected outbox delivery via subsite resend, status=%q key=%q", row.Status, gotResendKey)
	}

	// 6. TestAdtySiteMailConfig validates recipient and sends through saved config.
	if err := TestAdtySiteMailConfig(ctx, 301, "bad;user@example.com"); err == nil {
		t.Fatalf("expected error for multi-recipient test email")
	}
	gotResendKey = ""
	if err := TestAdtySiteMailConfig(ctx, 301, "owner@example.com"); err != nil {
		t.Fatalf("TestAdtySiteMailConfig failed: %v", err)
	}
	if gotResendKey != "re_bravo_secret_key" {
		t.Fatalf("expected TestAdtySiteMailConfig to dispatch via saved resend config, got key=%q", gotResendKey)
	}

	// 7. Official audit redaction scrubs smtp_token and resend_api_key.
	entry, err := model.PrepareOfficialAuditLog(nil, model.OfficialAuditWrite{
		SiteID:     model.OfficialAuditSiteIDPointer(site.Id),
		ObjectType: "site_mail_config",
		ObjectID:   fmt.Sprintf("%d", site.Id),
		Action:     "site.mail_config.update",
		Result:     model.AuditResultSuccess,
		After: map[string]any{
			"provider":       "smtp",
			"smtp_token":     "top-secret-smtp",
			"resend_api_key": "re_top_secret_key",
		},
	})
	if err != nil {
		t.Fatalf("PrepareOfficialAuditLog failed: %v", err)
	}
	if strings.Contains(entry.AfterValue, "top-secret-smtp") || strings.Contains(entry.AfterValue, "re_top_secret_key") {
		t.Fatalf("expected smtp_token and resend_api_key to be redacted, got %s", entry.AfterValue)
	}
}

func TestR37PlatformSMTPFromStripsMainSiteDisplayName(t *testing.T) {
	db := setupR37MailTest(t)
	site := createR37MailTestSite(t, db, 401, "subalpha", "SubSite")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	var (
		mu       sync.Mutex
		mailFrom string
		dataBody string
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
		writeLine := func(line string) {
			_, _ = rw.WriteString(line + "\r\n")
			_ = rw.Flush()
		}
		writeLine("220 mock.smtp.test ESMTP")
		inData := false
		var bodyLines []string
		for {
			line, readErr := rw.ReadString('\n')
			if readErr != nil {
				return
			}
			trimmed := strings.TrimRight(line, "\r\n")
			if inData {
				if trimmed == "." {
					inData = false
					mu.Lock()
					dataBody = strings.Join(bodyLines, "\r\n")
					mu.Unlock()
					writeLine("250 2.0.0 OK")
					continue
				}
				bodyLines = append(bodyLines, trimmed)
				continue
			}
			upper := strings.ToUpper(trimmed)
			switch {
			case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
				writeLine("250-mock.smtp.test")
				writeLine("250 OK")
			case strings.HasPrefix(upper, "MAIL FROM:"):
				mu.Lock()
				mailFrom = strings.TrimSpace(trimmed[len("MAIL FROM:"):])
				mu.Unlock()
				writeLine("250 OK")
			case upper == "DATA":
				inData = true
				writeLine("354 Start mail input")
			case upper == "QUIT":
				writeLine("221 Bye")
				return
			default:
				writeLine("250 OK")
			}
		}
	}()

	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)
	var port int
	_, err = fmt.Sscanf(portStr, "%d", &port)
	require.NoError(t, err)

	common.OptionMapRWMutex.Lock()
	oldOptionMapNil := common.OptionMap == nil
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	oldProvider, hadProvider := common.OptionMap["EmailProvider"]
	oldSystemName := common.SystemName
	oldSMTPServer := common.SMTPServer
	oldSMTPPort := common.SMTPPort
	oldSMTPAccount := common.SMTPAccount
	oldSMTPFrom := common.SMTPFrom
	oldSMTPToken := common.SMTPToken
	oldSMTPSSL := common.SMTPSSLEnabled
	oldSMTPStartTLS := common.SMTPStartTLSEnabled
	oldSMTPForceLogin := common.SMTPForceAuthLogin
	oldSMTPInsecure := common.SMTPInsecureSkipVerify

	common.OptionMap["EmailProvider"] = "smtp"
	common.SystemName = "MainSite System"
	common.SMTPServer = host
	common.SMTPPort = port
	common.SMTPAccount = ""
	common.SMTPFrom = "MainSite <noreply@main.com>"
	common.SMTPToken = ""
	common.SMTPSSLEnabled = false
	common.SMTPStartTLSEnabled = false
	common.SMTPForceAuthLogin = false
	common.SMTPInsecureSkipVerify = false
	common.OptionMapRWMutex.Unlock()

	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.SystemName = oldSystemName
		common.SMTPServer = oldSMTPServer
		common.SMTPPort = oldSMTPPort
		common.SMTPAccount = oldSMTPAccount
		common.SMTPFrom = oldSMTPFrom
		common.SMTPToken = oldSMTPToken
		common.SMTPSSLEnabled = oldSMTPSSL
		common.SMTPStartTLSEnabled = oldSMTPStartTLS
		common.SMTPForceAuthLogin = oldSMTPForceLogin
		common.SMTPInsecureSkipVerify = oldSMTPInsecure
		if oldOptionMapNil {
			common.OptionMap = nil
		} else if hadProvider {
			common.OptionMap["EmailProvider"] = oldProvider
		} else {
			delete(common.OptionMap, "EmailProvider")
		}
		common.OptionMapRWMutex.Unlock()
	})

	// 1. AdtySenderFor strips the main-site display name from common.SMTPFrom.
	sender := AdtySenderFor(&site)
	assert.Equal(t, "SubSite <noreply@main.com>", sender)
	assert.NotContains(t, sender, "MainSite")

	// 2. End-to-end SMTP delivery via resolveSMTPFrom yields the subsite display name, never main-site.
	require.NoError(t, common.SendSMTPEmailFrom(sender, "Verify Email", "customer@example.org", "<p>hello</p>"))
	<-done

	mu.Lock()
	gotMailFrom := mailFrom
	gotBody := dataBody
	mu.Unlock()
	assert.Equal(t, "<noreply@main.com>", gotMailFrom)
	assert.Contains(t, gotBody, `From: "SubSite" <noreply@main.com>`)
	assert.NotContains(t, gotBody, "MainSite")

	// 3. Fallback to common.SMTPAccount also strips any display name cleanly.
	common.OptionMapRWMutex.Lock()
	common.SMTPFrom = "   "
	common.SMTPAccount = "MainAcct <acct@main.com>"
	common.OptionMapRWMutex.Unlock()

	assert.Equal(t, "SubSite <acct@main.com>", AdtySenderFor(&site))
}

func TestAdtyTransactionalMailLocalization(t *testing.T) {
	oldDefaultLang := common.DefaultLanguage
	t.Cleanup(func() { common.DefaultLanguage = oldDefaultLang })
	common.DefaultLanguage = ""

	t.Run("template Lang and FallbackLinkLabel follow message language", func(t *testing.T) {
		zhHTML := AdtyRenderMail(nil, AdtyMailMessage{
			Title:       "重置您的密码",
			Intro:       "请点击下方按钮为您的账号设置新密码。",
			ActionLabel: "重置密码",
			ActionURL:   "https://example.com/user/reset",
		})
		assert.Contains(t, zhHTML, `<html dir="ltr" lang="zh-CN">`)
		assert.Contains(t, zhHTML, `<body dir="ltr" lang="zh-CN"`)
		assert.Contains(t, zhHTML, "或者复制此链接到浏览器打开：")

		enHTML := AdtyRenderMail(nil, AdtyMailMessage{
			Title:       "Prices on 星辰 AI have increased",
			Intro:       "New pricing: default → 1.5",
			ActionLabel: "Sign in",
			ActionURL:   "https://example.com/sign-in",
		})
		assert.Contains(t, enHTML, `<html dir="ltr" lang="en">`)
		assert.Contains(t, enHTML, "Or copy this link into your browser:")
		assert.NotContains(t, enHTML, "或者复制此链接到浏览器打开")

		bilingualHTML := AdtyRenderMail(nil, AdtyMailMessage{
			Title:       "站点即将关闭 / Site closure",
			ActionLabel: "登录主站 / Sign in on the main site",
			ActionURL:   "https://example.com/",
		})
		assert.Contains(t, bilingualHTML, "或者复制此链接到浏览器打开 / Or copy this link into your browser:")
	})

	t.Run("language resolution honors user setting, request context, and default language", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest(http.MethodGet, "/api/verification", nil)
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
		c.Request = req
		assert.Equal(t, i18n.LangZhCN, AccountMailLanguageForContext(c))

		zhUser := &model.User{}
		zhUser.SetSetting(dto.UserSetting{Language: "zhCN"})
		assert.Equal(t, i18n.LangZhCN, AccountMailLanguageForUser(zhUser))

		c2, _ := gin.CreateTestContext(httptest.NewRecorder())
		enReq := httptest.NewRequest(http.MethodGet, "/api/verification?lang=en", nil)
		enReq.Header.Set("Accept-Language", "zh-CN")
		c2.Request = enReq
		assert.Equal(t, i18n.LangEn, AccountMailLanguageForContext(c2))
		assert.Equal(t, i18n.LangZhCN, AccountMailLanguageForUserAndContext(zhUser, c2))

		assert.Equal(t, i18n.LangZhCN, notifyDeliveryLanguage(dto.UserSetting{NotifyType: dto.NotifyTypeEmail, Language: "zhCN"}))
		assert.Equal(t, i18n.LangEn, notifyDeliveryLanguage(dto.UserSetting{NotifyType: dto.NotifyTypeEmail, Language: "en"}))

		common.DefaultLanguage = i18n.LangZhCN
		assert.Equal(t, i18n.LangZhCN, notifyDeliveryLanguage(dto.UserSetting{NotifyType: dto.NotifyTypeEmail}))
		assert.Equal(t, i18n.LangZhCN, AccountMailLanguageForUser(&model.User{}))
		common.DefaultLanguage = ""
	})

	t.Run("transactional producers localize zh-CN and en", func(t *testing.T) {
		w := &model.ReferralWithdrawal{
			Amount:       decimal.RequireFromString("12.50"),
			AccountType:  model.ReferralWithdrawToAlipay,
			PaymentTxnNo: "TXN-123",
		}
		zhPaidSubj, zhPaidBody := renderReferralWithdrawalMail(nil, w, true, "", i18n.LangZhCN)
		assert.Contains(t, zhPaidSubj, "已打款")
		assert.Contains(t, zhPaidBody, "打款凭证号：TXN-123")
		assert.Contains(t, zhPaidBody, `lang="zh-CN"`)

		enRejSubj, enRejBody := renderReferralWithdrawalMail(nil, w, false, "mismatch", i18n.LangEn)
		assert.Contains(t, enRejSubj, "was rejected")
		assert.Contains(t, enRejBody, "Reason: mismatch")
		assert.Contains(t, enRejBody, `lang="en"`)

		db := setupR37MailTest(t)
		site := createR37MailTestSite(t, db, 501, "gamma", "Gamma AI")
		sealedKey, err := model.SealAdtyPurposeSecret(adtySiteMailResendPurpose(site.Id), "re_gamma_key")
		require.NoError(t, err)
		require.NoError(t, model.SaveAdtySiteMailConfigRowTx(db, model.AdtySiteMailConfig{
			SiteId:             site.Id,
			Provider:           model.AdtySiteMailProviderResend,
			ResendFrom:         "mail@gamma.example",
			ResendSenderName:   "Gamma Mail",
			ResendApiKeyCipher: sealedKey,
		}))

		var gotSubject, gotBody string
		adtySendSubsiteResend = func(_, _, _, subject, _, content string) error {
			gotSubject = subject
			gotBody = content
			return nil
		}
		require.NoError(t, TestAdtySiteMailConfigWithLang(context.Background(), 501, "owner@gamma.example", i18n.LangZhCN))
		assert.Equal(t, "Gamma AI - 测试邮件", gotSubject)
		assert.Contains(t, gotBody, "您的站点邮件配置工作正常。")
		assert.Contains(t, gotBody, `lang="zh-CN"`)

		type capturedMail struct {
			subject  string
			receiver string
			content  string
		}
		var delivered []capturedMail
		AdtyDeliverSiteEmail = func(_ *model.AdtySite, subject, receiver, content string) error {
			delivered = append(delivered, capturedMail{subject: subject, receiver: receiver, content: content})
			return nil
		}

		require.NoError(t, sendEmailNotify(&site, "u@example.com", dto.NewNotify(
			dto.NotifyTypeQuotaExceed,
			"您的额度即将用尽",
			"余额不足",
			[]any{"提示", "$1.00", "https://gamma.platform.test/wallet"},
		), i18n.LangZhCN))
		require.Len(t, delivered, 1)
		assert.Contains(t, delivered[0].content, "前往充值")
		assert.Contains(t, delivered[0].content, "或者复制此链接到浏览器打开：")
		assert.Contains(t, delivered[0].content, `lang="zh-CN"`)

		delivered = nil
		require.NoError(t, sendEmailBindingCodes(model.EmailBindingState{
			SiteID:       site.Id,
			Email:        "new@example.com",
			CurrentEmail: "old@example.com",
		}, emailBindingCodes{New: "123456", Old: "654321"}, i18n.LangZhCN))
		require.Len(t, delivered, 2)
		assert.Equal(t, "Gamma AI 邮箱绑定确认", delivered[0].subject)
		assert.Contains(t, delivered[0].content, "确认新邮箱地址")
		assert.Contains(t, delivered[1].content, "确认更换邮箱地址")
		assert.Equal(t, AdtySystemEmailCategoryEmailBinding, inferAdtySystemEmailCategory(delivered[0].subject, delivered[0].content))

		oldAsync := AdtySendSiteEmailAsync
		oldReminderInterval := AdtyReminderInterval
		AdtyReminderInterval = 0
		t.Cleanup(func() {
			AdtySendSiteEmailAsync = oldAsync
			AdtyReminderInterval = oldReminderInterval
		})
		var reminderSubj, reminderBody string
		AdtySendSiteEmailAsync = func(_ *model.AdtySite, subject, _, content string) {
			reminderSubj = subject
			reminderBody = content
		}
		gin.SetMode(gin.TestMode)
		cRem, _ := gin.CreateTestContext(httptest.NewRecorder())
		remReq := httptest.NewRequest(http.MethodGet, "/api/verification", nil)
		remReq.Header.Set("Accept-Language", "zh-CN")
		cRem.Request = remReq
		assert.True(t, AdtySendRegisteredReminder(cRem, "zh-reminder-unique@example.com"))
		assert.Contains(t, reminderSubj, "登录提示")
		assert.Contains(t, reminderBody, "直接登录或找回密码")
		assert.Contains(t, reminderBody, `lang="zh-CN"`)
		assert.Equal(t, AdtySystemEmailCategoryRegisteredReminder, inferAdtySystemEmailCategory(reminderSubj, reminderBody))
	})
}
