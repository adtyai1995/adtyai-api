package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// AdtySiteLegalDocMaxBytes caps each single-language legal document body on a subsite.
const AdtySiteLegalDocMaxBytes = 200 * 1024

func normalizeAdtyLegalLang(lang string) string {
	trimmed := strings.TrimSpace(lang)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(strings.ReplaceAll(trimmed, "_", "-"))
	switch {
	case lower == "zh" || lower == "zhcn" || strings.HasPrefix(lower, "zh-"):
		return "zh-CN"
	case lower == "en" || strings.HasPrefix(lower, "en-"):
		return "en"
	default:
		return trimmed
	}
}

// AdtyRequestLegalLang returns the explicit ?lang= query value if present,
// otherwise falls back to the Accept-Language header.
func AdtyRequestLegalLang(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if lang := strings.TrimSpace(c.Query("lang")); lang != "" {
		return lang
	}
	return i18n.ParseAcceptLanguage(c.GetHeader("Accept-Language"))
}

// AdtyHasLegalText reports whether any language entry has non-whitespace content.
func AdtyHasLegalText(texts map[string]string) bool {
	for _, v := range texts {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// AdtyResolveLegalText selects the best non-empty text for lang with fallback order:
// requested normalized lang -> "en" -> "zh-CN" -> first non-empty key in sorted key order -> "".
func AdtyResolveLegalText(texts map[string]string, lang string) string {
	if len(texts) == 0 {
		return ""
	}
	norm := normalizeAdtyLegalLang(lang)
	if norm != "" {
		if v := strings.TrimSpace(texts[norm]); v != "" {
			return v
		}
		if raw := strings.TrimSpace(lang); raw != "" && raw != norm {
			if v := strings.TrimSpace(texts[raw]); v != "" {
				return v
			}
		}
	}
	for _, fallback := range []string{"en", "zh-CN"} {
		if fallback == norm {
			continue
		}
		if v := strings.TrimSpace(texts[fallback]); v != "" {
			return v
		}
	}
	keys := make([]string, 0, len(texts))
	for k := range texts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := strings.TrimSpace(texts[k]); v != "" {
			return v
		}
	}
	return ""
}

// AdtyMainLegalDocEnabled reports whether a legal document is enabled on the main site.
func AdtyMainLegalDocEnabled(doc string) bool {
	switch doc {
	case "user-agreement":
		return AdtyHasLegalText(adty_setting.GetLegalSetting().UserAgreement) ||
			strings.TrimSpace(system_setting.GetLegalSettings().UserAgreement) != ""
	case "privacy-policy":
		return AdtyHasLegalText(adty_setting.GetLegalSetting().PrivacyPolicy) ||
			strings.TrimSpace(system_setting.GetLegalSettings().PrivacyPolicy) != ""
	default:
		return false
	}
}

// AdtyLegalConsentRequiredForRequest reports whether sign-up on the current request's
// site requires accepting legal terms. Subsites never inherit main site legal settings.
// Corrupted legal_docs JSON fails closed (requires consent) instead of silently bypassing.
func AdtyLegalConsentRequiredForRequest(c *gin.Context) bool {
	if site := AdtySiteForRequest(c); site != nil {
		legal, err := AdtySiteLegalForWithError(site)
		if err != nil {
			common.SysError(common.LogText("decode site %d legal_docs failed: %s", site.Id, err.Error()))
			return true
		}
		return AdtyHasLegalText(legal.UserAgreement) || AdtyHasLegalText(legal.PrivacyPolicy)
	}
	return AdtyMainLegalConsentRequired()
}

func legalMapSHA256(texts map[string]string, fallback string) string {
	if len(texts) == 0 && strings.TrimSpace(fallback) == "" {
		return ""
	}
	h := sha256.New()
	if len(texts) > 0 {
		keys := make([]string, 0, len(texts))
		for k := range texts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := strings.TrimSpace(texts[k])
			if v == "" {
				continue
			}
			_, _ = h.Write([]byte(k))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(v))
			_, _ = h.Write([]byte{0})
		}
	}
	if fb := strings.TrimSpace(fallback); fb != "" {
		_, _ = h.Write([]byte("legacy\x00" + fb))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// AdtyRecordLegalConsentAudit writes a structured legal consent audit record
// (site_id, document SHA-256 versions, client IP, flow) for registration and
// team invite registration flows (GAP-P1-16).
func AdtyRecordLegalConsentAudit(c *gin.Context, userID int, site *model.AdtySite, flow string) {
	if userID <= 0 || model.DB == nil {
		return
	}
	siteID := 0
	var agreementHash, privacyHash string
	if site != nil {
		siteID = site.Id
		if legal, err := AdtySiteLegalForWithError(site); err == nil {
			agreementHash = legalMapSHA256(legal.UserAgreement, "")
			privacyHash = legalMapSHA256(legal.PrivacyPolicy, "")
		} else {
			agreementHash = "corrupted_legal_docs"
		}
	} else {
		ls := adty_setting.GetLegalSetting()
		up := system_setting.GetLegalSettings()
		agreementHash = legalMapSHA256(ls.UserAgreement, up.UserAgreement)
		privacyHash = legalMapSHA256(ls.PrivacyPolicy, up.PrivacyPolicy)
	}
	ip := ""
	if c != nil {
		ip = c.ClientIP()
	}
	after := map[string]any{
		"flow":                  strings.TrimSpace(flow),
		"site_id":               siteID,
		"user_id":               userID,
		"ip":                    ip,
		"user_agreement_sha256": agreementHash,
		"privacy_policy_sha256": privacyHash,
		"accepted_at":           time.Now().Unix(),
	}
	if hasIntent, err := model.AdtyTableExists(model.DB, &model.AuditIntent{}); err == nil && hasIntent {
		var ev *model.AuditLog
		if txErr := model.DB.Transaction(func(tx *gorm.DB) error {
			var aErr error
			ev, aErr = appendAdtyOfficialAuditTx(tx, userID, siteID, "legal_consent", strconv.Itoa(userID),
				"adty.legal.consent_accepted", flow, "", nil, after, model.AuditResultSuccess)
			if aErr == nil && ev != nil && ip != "" {
				ev.Ip = ip
			}
			return aErr
		}); txErr == nil && ev != nil {
			deliverAdtyCommittedAudit(*ev)
		}
	}
}

func normalizeAdtySiteLegalMap(in map[string]string) map[string]string {
	out := map[string]string{}
	if len(in) == 0 {
		return out
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, rawKey := range keys {
		norm := normalizeAdtyLegalLang(rawKey)
		if norm != "en" && norm != "zh-CN" {
			continue
		}
		trimmed := strings.TrimSpace(in[rawKey])
		if trimmed == "" {
			continue
		}
		if rawKey == norm || out[norm] == "" {
			out[norm] = trimmed
		}
	}
	return out
}

func sanitizeAdtySiteLegalMap(in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	if len(in) == 0 {
		return out, nil
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, rawKey := range keys {
		norm := normalizeAdtyLegalLang(rawKey)
		if norm != "en" && norm != "zh-CN" {
			continue
		}
		trimmed := strings.TrimSpace(in[rawKey])
		if len(trimmed) > AdtySiteLegalDocMaxBytes {
			return nil, common.NewMessage("Legal document content is too long")
		}
		if trimmed == "" {
			continue
		}
		if rawKey == norm || out[norm] == "" {
			out[norm] = trimmed
		}
	}
	return out, nil
}

// AdtySiteLegalForWithError decodes a subsite's own legal documents and surfaces
// JSON corruption errors to callers that must fail closed.
func AdtySiteLegalForWithError(site *model.AdtySite) (model.AdtySiteLegalDocs, error) {
	var parsed model.AdtySiteLegalDocs
	if site != nil && strings.TrimSpace(site.LegalDocs) != "" {
		if err := common.UnmarshalJsonStr(site.LegalDocs, &parsed); err != nil {
			return model.AdtySiteLegalDocs{
				UserAgreement: map[string]string{},
				PrivacyPolicy: map[string]string{},
			}, err
		}
	}
	return model.AdtySiteLegalDocs{
		UserAgreement: normalizeAdtySiteLegalMap(parsed.UserAgreement),
		PrivacyPolicy: normalizeAdtySiteLegalMap(parsed.PrivacyPolicy),
	}, nil
}

// AdtySiteLegalFor decodes a subsite's own legal documents with guaranteed non-nil maps
// and normalized formal language keys (en, zh-CN). It never reads main site settings.
func AdtySiteLegalFor(site *model.AdtySite) model.AdtySiteLegalDocs {
	docs, _ := AdtySiteLegalForWithError(site)
	return docs
}

func adtyLegalNonEmptyLangs(texts map[string]string) []string {
	langs := make([]string, 0, len(texts))
	for k, v := range texts {
		if strings.TrimSpace(v) != "" {
			langs = append(langs, k)
		}
	}
	sort.Strings(langs)
	return langs
}

func adtySiteLegalAuditSummary(docs model.AdtySiteLegalDocs) map[string]any {
	return map[string]any{
		"user_agreement_langs": adtyLegalNonEmptyLangs(docs.UserAgreement),
		"privacy_policy_langs": adtyLegalNonEmptyLangs(docs.PrivacyPolicy),
	}
}

// SaveAdtySiteLegal validates ownership and site status, sanitizes formal languages
// (en, zh-CN), writes legal_docs on AdtySite, records a legal_update audit row, and
// invalidates the site cache.
func SaveAdtySiteLegal(siteId, ownerUserId int, input model.AdtySiteLegalDocs) error {
	if siteId <= 0 || ownerUserId <= 0 {
		return ErrAdtySiteNotOwner
	}
	userAgreement, err := sanitizeAdtySiteLegalMap(input.UserAgreement)
	if err != nil {
		return err
	}
	privacyPolicy, err := sanitizeAdtySiteLegalMap(input.PrivacyPolicy)
	if err != nil {
		return err
	}
	sanitized := model.AdtySiteLegalDocs{
		UserAgreement: userAgreement,
		PrivacyPolicy: privacyPolicy,
	}
	var auditEvent *model.AuditLog
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteId).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if site.OwnerUserId != ownerUserId {
			return ErrAdtySiteNotOwner
		}
		switch site.Status {
		case model.AdtySiteStatusActive:
		case model.AdtySiteStatusClosing, model.AdtySiteStatusClosed:
			return ErrAdtySiteClosing
		default:
			return ErrAdtySiteNotOwner
		}
		oldDocs := AdtySiteLegalFor(&site)
		// Merge only the two editable documents, preserving archived fields on upgrades.
		stored := map[string]any{}
		if strings.TrimSpace(site.LegalDocs) != "" {
			var err error
			stored, err = common.DecodeJsonObjectUseNumber(site.LegalDocs)
			if err != nil {
				return err
			}
		}
		stored["user_agreement"] = sanitized.UserAgreement
		stored["privacy_policy"] = sanitized.PrivacyPolicy
		raw, err := common.Marshal(stored)
		if err != nil {
			return err
		}
		if err := tx.Model(&site).Update("legal_docs", string(raw)).Error; err != nil {
			return err
		}
		oldSummary := adtySiteLegalAuditSummary(oldDocs)
		newSummary := adtySiteLegalAuditSummary(sanitized)
		if err := recordSiteCompatibilityAuditTx(
			tx,
			site.Id,
			"legal_update",
			ownerUserId,
			oldSummary,
			newSummary,
			"",
		); err != nil {
			return err
		}
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditTx(
			tx,
			ownerUserId,
			site.Id,
			"site_legal",
			strconv.Itoa(site.Id),
			"adty.site.legal_update",
			"",
			"",
			oldSummary,
			newSummary,
			model.AuditResultSuccess,
		)
		return auditErr
	})
	if err != nil {
		return err
	}
	if auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
	}
	InvalidateAdtySiteCache()
	return nil
}
