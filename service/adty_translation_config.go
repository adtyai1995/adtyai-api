package service

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const (
	AdtyTranslationNotReady      = "英文译文未就绪"
	adtyTranslationLeaseDuration = 5 * time.Minute
)

var (
	ErrAdtyTranslationInvalid = common.NewMessage("Invalid parameters")
	ErrAdtyTranslationSelf    = common.NewMessage("The translator cannot call this relay")
	ErrAdtyTranslationQuota   = common.NewMessage("Daily translation quota reached")

	adtyTranslationFlight       sync.Mutex
	adtyTranslationInflight     int
	adtyTranslationUsageMu      sync.Mutex
	adtyTranslationSiteUsageDay string
	adtyTranslationSiteUsageDB  *gorm.DB
	adtyTranslationSiteCalls    map[int]int

	adtyAmountToken = regexp.MustCompile(`\d+(?:\.\d+)?`)
	// Keep query and fragment punctuation inside links; leave trailing prose punctuation outside.
	adtyURLToken            = regexp.MustCompile(`https?://[^\s，。；！？）)“”‘’"'<>]*[^\s，。；！？）)“”‘’"'<>.,;:!?]`)
	adtyPlaceholderToken    = regexp.MustCompile(`\{\{[^}]+\}\}|\{[0-9]+\}|%[sd]`)
	adtyOrderToken          = regexp.MustCompile(`[A-Za-z]{0,6}\d{6,}`)
	adtyWordRunToken        = regexp.MustCompile(`[A-Za-z]+`)
	adtyCurrencySymbolToken = regexp.MustCompile(`[$¥￥€£]`)
	adtyAmountPrefix        = regexp.MustCompile("(?:" + adtyWordRunToken.String() + "|" + adtyCurrencySymbolToken.String() + ")$")
	adtyAmountSuffix        = regexp.MustCompile("^(?:" + adtyWordRunToken.String() + "|" + adtyCurrencySymbolToken.String() + ")")
	adtyNumberLabel         = regexp.MustCompile(`(?i)\bno\.\s*[a-z]{0,6}\d+`)
	adtySentenceBreak       = regexp.MustCompile(`[。！？!?；;\n]+|\.(?:\s+|$)`)
	adtyNegationSource      = regexp.MustCompile(`不|未|禁止|没有|勿|无法|无效|无权|尚无|暂无|拒绝|驳回`)
	adtyNegationTarget      = regexp.MustCompile(`(?i)\b(not|no|never|without|cannot|can['’]t|do not|don['’]t|doesn['’]t|didn['’]t|isn['’]t|aren['’]t|wasn['’]t|weren['’]t|won['’]t|wouldn['’]t|shouldn['’]t|couldn['’]t|mustn['’]t|haven['’]t|hasn['’]t|hadn['’]t|unable|unavailable|prohibited|forbidden|invalid|denied|rejected|declined|blocked|disallowed|refused|none|neither|nor)\b`)
	adtyHTMLTagPattern      = regexp.MustCompile(`(?i)</?(?:p|br|div|span|strong|b|em|i|u|h[1-6]|ul|ol|li|blockquote|font)\b[^>]*>`)

	adtyProtectedCurrencies = map[string]struct{}{
		"USD":  {},
		"USDT": {},
		"USDC": {},
		"EUR":  {},
		"CNY":  {},
		"RMB":  {},
		"HKD":  {},
		"GBP":  {},
		"JPY":  {},
		"CAD":  {},
		"AUD":  {},
		"SGD":  {},
	}
)

// AdtyTranslateFunc performs one system translation using the Root-configured
// translator over HTTP (see adty_translation_provider.go); it does not debit a customer.
func AdtyTranslateFunc(modelName, text string) (string, error) {
	return adtyTranslateViaProvider(modelName, text)
}

// AdtyTranslationBackoffFunc calculates the retry backoff duration for 1-based retry index
// (1s on retry 1, 3s on retry >= 2 per GAP-P2-09).
func AdtyTranslationBackoffFunc(retry int) time.Duration {
	switch {
	case retry <= 0:
		return 0
	case retry == 1:
		return time.Second
	default:
		return 3 * time.Second
	}
}

type AdtyTranslationView struct {
	Mode                 string `json:"mode"`
	Protocol             string `json:"protocol"`
	BaseURL              string `json:"base_url"`
	ModelName            string `json:"model_name"`
	BackupModel          string `json:"backup_model"`
	TokenMask            string `json:"token_mask"`
	TimeoutSec           int    `json:"timeout_sec"`
	Concurrency          int    `json:"concurrency"`
	MaxChars             int    `json:"max_chars"`
	DailyQuota           int    `json:"daily_quota"`
	RetryLimit           int    `json:"retry_limit"`
	AutoTranslateTickets bool   `json:"auto_translate_tickets"`
	Enabled              bool   `json:"enabled"`
	SavedAt              int64  `json:"saved_at"`
	TestedAt             int64  `json:"tested_at"`
	TranslatedAt         int64  `json:"translated_at"`
}

type AdtyTranslationInput struct {
	Mode                 string `json:"mode"`
	Protocol             string `json:"protocol"`
	BaseURL              string `json:"base_url"`
	ModelName            string `json:"model_name"`
	BackupModel          string `json:"backup_model"`
	Token                string `json:"token"`
	TimeoutSec           int    `json:"timeout_sec"`
	Concurrency          int    `json:"concurrency"`
	MaxChars             int    `json:"max_chars"`
	DailyQuota           int    `json:"daily_quota"`
	RetryLimit           int    `json:"retry_limit"`
	AutoTranslateTickets bool   `json:"auto_translate_tickets"`
	Enabled              bool   `json:"enabled"`
	RequestHost          string `json:"-"`
}

type AdtyTranslationResult struct {
	ObjectKey string `json:"object_key"`
	Source    string `json:"source"`
	English   string `json:"english"`
	Status    string `json:"status"`
	Notice    string `json:"notice"`
	Version   int    `json:"version"`
	Reused    bool   `json:"reused"`
}

type AdtyTranslationTaskView struct {
	Id          int64  `json:"id"`
	JobId       int64  `json:"job_id"`
	ObjectKey   string `json:"object_key"`
	SiteId      int    `json:"site_id"`
	Version     int    `json:"version"`
	SourceHash  string `json:"source_hash"`
	Source      string `json:"source"`
	English     string `json:"english"`
	Status      string `json:"status"`
	HumanEdited bool   `json:"human_edited"`
	ModelName   string `json:"model_name"`
	Notice      string `json:"notice"`
	UpdatedAt   int64  `json:"updated_at"`
	FinishedAt  int64  `json:"finished_at"`
}

func GetAdtyTranslationConfig() (*AdtyTranslationView, error) {
	row, found, err := model.GetAdtyTranslationConfigRow(model.DB)
	if err != nil {
		return nil, err
	}
	if !found || row == nil {
		return &AdtyTranslationView{}, nil
	}
	return adtyTranslationView(*row), nil
}

func (input *AdtyTranslationInput) NormalizeAndValidate() error {
	input.Mode = strings.TrimSpace(input.Mode)
	input.Protocol = strings.TrimSpace(input.Protocol)
	input.BaseURL = strings.TrimSpace(input.BaseURL)
	input.ModelName = strings.TrimSpace(input.ModelName)
	input.BackupModel = strings.TrimSpace(input.BackupModel)
	input.Token = strings.TrimSpace(input.Token)
	for _, r := range input.Token {
		if r < 0x20 || r == 0x7f {
			return ErrAdtyTranslationInvalid
		}
	}
	if input.Mode != model.AdtyTranslationModeOwn && input.Mode != model.AdtyTranslationModeSet {
		return ErrAdtyTranslationInvalid
	}
	if input.ModelName == "" ||
		utf8.RuneCountInString(input.BaseURL) > 256 || utf8.RuneCountInString(input.ModelName) > 80 || utf8.RuneCountInString(input.BackupModel) > 80 {
		return ErrAdtyTranslationInvalid
	}
	// GAP-P2-09: Enforce strict operational bounds on translation config.
	if input.MaxChars < 1 || input.MaxChars > 2500 {
		return common.NewMessage("Translation max characters must be between 1 and 2500")
	}
	if input.DailyQuota < 1 {
		return common.NewMessage("Translation daily quota must be at least 1")
	}
	if input.Concurrency < 1 {
		return common.NewMessage("Translation concurrency must be at least 1")
	}
	if input.RetryLimit < 0 || input.RetryLimit > 2 {
		return common.NewMessage("Translation retry limit must be between 0 and 2")
	}
	if input.TimeoutSec < 0 || input.TimeoutSec > 300 {
		return common.NewMessage("Translation timeout must be between 0 and 300 seconds")
	}

	return nil
}

func SaveAdtyTranslationConfig(input AdtyTranslationInput, audits ...model.AuditLog) (*AdtyTranslationView, error) {
	if err := input.NormalizeAndValidate(); err != nil {
		return nil, err
	}
	if input.Mode == model.AdtyTranslationModeOwn {
		protocol, err := adtyTranslationProtocolName(input.Protocol)
		if err != nil {
			return nil, err
		}
		input.Protocol = protocol
		if err := rejectAdtyTranslationSelf(input.BaseURL, input.RequestHost, input.Token); err != nil {
			return nil, err
		}
	} else {
		if input.Protocol != "" {
			protocol, err := adtyTranslationProtocolName(input.Protocol)
			if err != nil {
				return nil, err
			}
			input.Protocol = protocol
		}
		for _, candidateModel := range []string{input.ModelName, input.BackupModel} {
			if candidateModel == "" {
				continue
			}
			if _, _, _, _, _, err := resolveAdtyPlatformChannel(candidateModel, input.RequestHost); err != nil {
				if errors.Is(err, ErrAdtyTranslationUnsupportedChannel) || errors.Is(err, ErrAdtyTranslationSelf) {
					return nil, err
				}
			}
		}
	}
	var saved model.AdtyTranslationConfig
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		existing, found, err := model.LockAdtyTranslationConfigRow(tx)
		if err != nil {
			return err
		}
		if found && existing != nil {
			saved = *existing
		}
		if input.Mode == model.AdtyTranslationModeOwn && strings.TrimSpace(input.Token) == "" && strings.TrimSpace(saved.TokenCipher) == "" {
			return common.NewMessage("API key is required for independent translation mode")
		}
		snapshot := func(row model.AdtyTranslationConfig) map[string]any {
			return map[string]any{"mode": row.Mode, "protocol": row.Protocol, "model_name": row.ModelName, "backup_model": row.BackupModel, "timeout_sec": row.TimeoutSec, "concurrency": row.Concurrency, "max_chars": row.MaxChars, "daily_quota": row.DailyQuota, "retry_limit": row.RetryLimit, "auto_translate_tickets": row.AutoTranslateTickets, "enabled": row.Enabled, "configured": row.TokenCipher != ""}
		}
		before := snapshot(saved)
		saved.Id = 1
		saved.Mode = input.Mode
		if input.Mode == model.AdtyTranslationModeOwn {
			saved.Protocol = input.Protocol
			saved.BaseURL = input.BaseURL
		} else {
			if input.Protocol != "" {
				saved.Protocol = input.Protocol
			}
			// Platform mode derives endpoints from configured channels; never retain
			// unvalidated custom BaseURL values that could persist if switching back.
			saved.BaseURL = ""
		}
		saved.ModelName = input.ModelName
		saved.BackupModel = strings.TrimSpace(input.BackupModel)
		saved.TimeoutSec = input.TimeoutSec
		saved.Concurrency = input.Concurrency
		saved.MaxChars = input.MaxChars
		saved.DailyQuota = input.DailyQuota
		saved.RetryLimit = input.RetryLimit
		saved.AutoTranslateTickets = input.AutoTranslateTickets
		saved.Enabled = input.Enabled
		saved.SavedAt = time.Now().Unix()
		if strings.TrimSpace(input.Token) != "" {
			if err := rejectAdtyCustomerTokenWithDB(tx, input.Token); err != nil {
				return err
			}
			cipher, err := model.SealAdtyPurposeSecret("translation", input.Token)
			if err != nil {
				return err
			}
			saved.TokenCipher = cipher
			saved.TokenMask = adtyMaskTail(input.Token)
		}
		if err := model.SaveAdtyTranslationConfigRow(tx, saved); err != nil {
			return err
		}
		for _, event := range audits {
			event.BeforeValue = common.GetJsonString(before)
			event.AfterValue = common.GetJsonString(snapshot(saved))
			if err := model.AppendAuditIntentTx(tx, event); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(audits) > 0 {
		DeliverAdtyCommittedAudits(audits)
	}
	return adtyTranslationView(saved), nil
}

func TestAdtyTranslation(requestHost string) (*AdtyTranslationView, error) {
	cfg, err := loadAdtyTranslationConfig()
	if err != nil {
		return nil, err
	}
	switch cfg.Mode {
	case model.AdtyTranslationModeOwn:
		token, _ := model.OpenAdtyPurposeSecret("translation", cfg.TokenCipher)
		if err := rejectAdtyTranslationSelf(cfg.BaseURL, requestHost, token); err != nil {
			return nil, err
		}
	case model.AdtyTranslationModeSet:
		if _, _, _, _, _, err := resolveAdtyPlatformChannel(cfg.ModelName, requestHost); errors.Is(err, ErrAdtyTranslationSelf) || errors.Is(err, ErrAdtyTranslationUnsupportedChannel) {
			return nil, err
		}
	default:
		return nil, ErrAdtyTranslationInvalid
	}
	if _, err := callAdtyTranslatorForTest(cfg.ModelName, "连接测试"); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	if err := model.UpdateAdtyTranslationConfigTimestamp(model.DB, "tested_at", now); err != nil {
		return nil, err
	}
	cfg.TestedAt = now
	return adtyTranslationView(*cfg), nil
}

func AdtyTranslationUsageToday() (*model.AdtyTranslationUsage, error) {
	day := model.AdtyTranslationDay(time.Now())
	return model.GetAdtyTranslationUsage(day)
}

func adtyTranslationView(row model.AdtyTranslationConfig) *AdtyTranslationView {
	return &AdtyTranslationView{
		Mode: row.Mode, Protocol: row.Protocol, BaseURL: row.BaseURL, ModelName: row.ModelName, BackupModel: row.BackupModel,
		TokenMask: row.TokenMask, TimeoutSec: row.TimeoutSec, Concurrency: row.Concurrency, MaxChars: row.MaxChars,
		DailyQuota: row.DailyQuota, RetryLimit: row.RetryLimit, AutoTranslateTickets: row.AutoTranslateTickets,
		Enabled: row.Enabled, SavedAt: row.SavedAt, TestedAt: row.TestedAt, TranslatedAt: row.TranslatedAt,
	}
}

func loadAdtyTranslationConfig() (*model.AdtyTranslationConfig, error) {
	row, found, err := model.GetAdtyTranslationConfigRow(model.DB)
	if err != nil {
		return nil, err
	}
	if !found || row == nil {
		return nil, gorm.ErrRecordNotFound
	}
	return row, nil
}

func rejectAdtyTranslationSelf(baseURL, requestHost, token string) error {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Host == "" || parsed.User != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return ErrAdtyTranslationSelf
	}
	host := strings.Trim(AdtyNormalizeHost(parsed.Host), "[]")
	reqHost := strings.Trim(AdtyNormalizeHost(requestHost), "[]")
	if host == "" || (reqHost != "" && host == reqHost) {
		return ErrAdtyTranslationSelf
	}
	isSelf, err := adtyTranslationTargetIsSelf(parsed.Host)
	if err != nil {
		return err
	}
	if isSelf {
		return ErrAdtyTranslationSelf
	}
	if err := validateURLWithCurrentFetchSetting(parsed.String(), false); err != nil {
		return ErrAdtyTranslationSelf
	}
	return rejectAdtyCustomerToken(token)
}

func rejectAdtyCustomerToken(token string) error {
	return rejectAdtyCustomerTokenWithDB(model.DB, token)
}

func normalizeAdtyCustomerTokenCandidates(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	candidates := make([]string, 0, 4)
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		for _, existing := range candidates {
			if existing == v {
				return
			}
		}
		candidates = append(candidates, v)
	}
	stripChannelSuffix := func(v string) string {
		idx := strings.LastIndex(v, "-")
		if idx <= 0 || idx >= len(v)-1 {
			return v
		}
		suffix := v[idx+1:]
		for i := 0; i < len(suffix); i++ {
			if suffix[i] < '0' || suffix[i] > '9' {
				return v
			}
		}
		return v[:idx]
	}
	add(trimmed)
	add(stripChannelSuffix(trimmed))
	if len(trimmed) > 3 && strings.EqualFold(trimmed[:3], "sk-") {
		stripped := trimmed[3:]
		add(stripped)
		add(stripChannelSuffix(stripped))
	}
	return candidates
}

func rejectAdtyCustomerTokenWithDB(db *gorm.DB, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	if (len(token) >= 4 && strings.EqualFold(token[:4], "pat-")) ||
		(len(token) >= len(model.AccessTokenPrefix) && strings.EqualFold(token[:len(model.AccessTokenPrefix)], model.AccessTokenPrefix)) {
		return ErrAdtyTranslationSelf
	}
	if db == nil {
		return nil
	}
	hasTokenTable, err := model.AdtyTableExists(db, &model.Token{})
	if err != nil {
		return err
	}
	if !hasTokenTable {
		return nil
	}
	candidates := normalizeAdtyCustomerTokenCandidates(token)
	if len(candidates) == 0 {
		return nil
	}
	var count int64
	if err := db.Unscoped().Model(&model.Token{}).Where(map[string]any{"key": candidates}).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrAdtyTranslationSelf
	}
	return nil
}
