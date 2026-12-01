package model

import (
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	AdtyTranslationReady   = "ready"
	AdtyTranslationFailed  = "failed"
	AdtyTranslationPending = "pending"
	AdtyTranslationModeOwn = "independent"
	AdtyTranslationModeSet = "platform"

	adtyStoreTranslationConfigKey = AdtyStoreOptionPrefix + "translation_config"
	adtyStoreGlossaryTermsKey     = AdtyStoreOptionPrefix + "glossary_terms"
)

// AdtyTranslationConfig is the Root translator setting. The credential ciphertext is never returned.
type AdtyTranslationConfig struct {
	Id                   int    `json:"id"`
	Mode                 string `json:"mode"`
	Protocol             string `json:"protocol"`
	BaseURL              string `json:"base_url"`
	ModelName            string `json:"model_name"`
	BackupModel          string `json:"backup_model"`
	TokenCipher          string `json:"-"`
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

// adtyTranslationConfigStored preserves json:"-" fields (TokenCipher) in options JSON.
type adtyTranslationConfigStored struct {
	Id                   int    `json:"id"`
	Mode                 string `json:"mode"`
	Protocol             string `json:"protocol"`
	BaseURL              string `json:"base_url"`
	ModelName            string `json:"model_name"`
	BackupModel          string `json:"backup_model"`
	TokenCipher          string `json:"token_cipher"`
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

func (s adtyTranslationConfigStored) toConfig() AdtyTranslationConfig {
	return AdtyTranslationConfig{
		Id:                   s.Id,
		Mode:                 s.Mode,
		Protocol:             s.Protocol,
		BaseURL:              s.BaseURL,
		ModelName:            s.ModelName,
		BackupModel:          s.BackupModel,
		TokenCipher:          s.TokenCipher,
		TokenMask:            s.TokenMask,
		TimeoutSec:           s.TimeoutSec,
		Concurrency:          s.Concurrency,
		MaxChars:             s.MaxChars,
		DailyQuota:           s.DailyQuota,
		RetryLimit:           s.RetryLimit,
		AutoTranslateTickets: s.AutoTranslateTickets,
		Enabled:              s.Enabled,
		SavedAt:              s.SavedAt,
		TestedAt:             s.TestedAt,
		TranslatedAt:         s.TranslatedAt,
	}
}

func fromTranslationConfig(c AdtyTranslationConfig) adtyTranslationConfigStored {
	id := c.Id
	if id == 0 {
		id = 1
	}
	return adtyTranslationConfigStored{
		Id:                   id,
		Mode:                 c.Mode,
		Protocol:             c.Protocol,
		BaseURL:              c.BaseURL,
		ModelName:            c.ModelName,
		BackupModel:          c.BackupModel,
		TokenCipher:          c.TokenCipher,
		TokenMask:            c.TokenMask,
		TimeoutSec:           c.TimeoutSec,
		Concurrency:          c.Concurrency,
		MaxChars:             c.MaxChars,
		DailyQuota:           c.DailyQuota,
		RetryLimit:           c.RetryLimit,
		AutoTranslateTickets: c.AutoTranslateTickets,
		Enabled:              c.Enabled,
		SavedAt:              c.SavedAt,
		TestedAt:             c.TestedAt,
		TranslatedAt:         c.TranslatedAt,
	}
}

func GetAdtyTranslationConfigRow(db *gorm.DB) (*AdtyTranslationConfig, bool, error) {
	var stored adtyTranslationConfigStored
	found, err := ReadOptionStoreJSON(db, adtyStoreTranslationConfigKey, &stored)
	if err != nil || !found {
		return nil, false, err
	}
	cfg := stored.toConfig()
	if cfg.Id == 0 {
		cfg.Id = 1
	}
	return &cfg, true, nil
}

func LockAdtyTranslationConfigRow(tx *gorm.DB) (*AdtyTranslationConfig, bool, error) {
	var stored adtyTranslationConfigStored
	found, err := ReadOptionStoreJSONForUpdate(tx, adtyStoreTranslationConfigKey, &stored)
	if err != nil || !found {
		return nil, false, err
	}
	cfg := stored.toConfig()
	if cfg.Id == 0 {
		cfg.Id = 1
	}
	return &cfg, true, nil
}

func SaveAdtyTranslationConfigRow(db *gorm.DB, cfg AdtyTranslationConfig) error {
	return WriteOptionStoreJSON(db, adtyStoreTranslationConfigKey, fromTranslationConfig(cfg))
}

func UpdateAdtyTranslationConfigTimestamp(db *gorm.DB, field string, ts int64) error {
	conn := adtyStoreDB(db)
	return conn.Transaction(func(tx *gorm.DB) error {
		cfg, found, err := LockAdtyTranslationConfigRow(tx)
		if err != nil || !found {
			return err
		}
		switch field {
		case "tested_at":
			cfg.TestedAt = ts
		case "translated_at":
			cfg.TranslatedAt = ts
		}
		return SaveAdtyTranslationConfigRow(tx, *cfg)
	})
}

// AdtyTranslationHead is the current English for one dynamic object. A late job cannot overwrite a newer version.
type AdtyTranslationHead struct {
	LeaseUntil  int64  `json:"-" gorm:"not null;default:0"`
	Id          int64  `json:"id"`
	ObjectKey   string `json:"object_key" gorm:"uniqueIndex;type:varchar(160)"`
	SiteId      int    `json:"site_id" gorm:"index"`
	Version     int    `json:"version"`
	SourceHash  string `json:"source_hash" gorm:"type:varchar(64)"`
	Source      string `json:"source" gorm:"type:text"`
	English     string `json:"english" gorm:"type:text"`
	Status      string `json:"status" gorm:"type:varchar(16);index"`
	HumanEdited bool   `json:"human_edited"`
	ModelName   string `json:"model_name" gorm:"type:varchar(80)"`
	Notice      string `json:"notice" gorm:"type:varchar(80)"`
	FinishedAt  int64  `json:"finished_at" gorm:"not null;default:0"`
	UpdatedAt   int64  `json:"updated_at" gorm:"autoUpdateTime"`
}

func (AdtyTranslationHead) TableName() string { return "adty_translation_heads" }

// AdtyTranslationJob is an in-memory DTO for translation attempt metadata now inlined on adty_translation_heads.
type AdtyTranslationJob struct {
	Id         int64  `json:"id"`
	ObjectKey  string `json:"object_key"`
	Version    int    `json:"version"`
	SourceHash string `json:"source_hash"`
	Status     string `json:"status"`
	ModelName  string `json:"model_name"`
	CreatedAt  int64  `json:"created_at"`
	FinishedAt int64  `json:"finished_at"`
}

// AdtyTranslationUsage counts system-task calls. It is not a customer or site-owner debit.
// Stored in Redis Hash (TTL 72h) or in-process DB-scoped map when Redis is disabled.
type AdtyTranslationUsage struct {
	Id        int64  `json:"id"`
	Day       string `json:"day"`
	Calls     int    `json:"calls"`
	Failures  int    `json:"failures"`
	LatencyMs int64  `json:"latency_ms"`
	CostUSD   string `json:"cost_usd"`
}

type adtyTranslationUsageMem struct {
	calls      int
	failures   int
	latencyMs  int64
	costMicros int64
}

var (
	adtyTranslationUsageStoreMu   sync.Mutex
	adtyTranslationUsageStoreByDB = map[*gorm.DB]map[string]*adtyTranslationUsageMem{}
	adtyTranslationBeijingLoc     = loadAdtyTranslationBeijingLoc()
)

func loadAdtyTranslationBeijingLoc() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil && loc != nil {
		return loc
	}
	return time.FixedZone("Asia/Shanghai", 8*60*60)
}

// AdtyTranslationDay formats now as YYYY-MM-DD in fixed Beijing time (Asia/Shanghai).
func AdtyTranslationDay(now time.Time) string {
	return now.In(adtyTranslationBeijingLoc).Format("2006-01-02")
}

// AdtyTranslationDayBounds returns the Beijing (Asia/Shanghai) day label and [start, end) Unix seconds.
func AdtyTranslationDayBounds(now time.Time) (string, int64, int64) {
	bj := now.In(adtyTranslationBeijingLoc)
	start := time.Date(bj.Year(), bj.Month(), bj.Day(), 0, 0, 0, 0, adtyTranslationBeijingLoc)
	return start.Format("2006-01-02"), start.Unix(), start.Add(24 * time.Hour).Unix()
}

func adtyTranslationUsageRedisKey(day string) string {
	return "adty:translation_usage:" + day
}

func formatMicrosUSD(micros int64) string {
	return decimal.New(micros, -6).StringFixed(6)
}

func GetAdtyTranslationUsage(day string) (*AdtyTranslationUsage, error) {
	if day == "" {
		day = AdtyTranslationDay(time.Now())
	}
	out := &AdtyTranslationUsage{Day: day, CostUSD: "0"}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		vals, err := common.RDB.HGetAll(ctx, adtyTranslationUsageRedisKey(day)).Result()
		if err != nil {
			return out, err
		}
		if len(vals) == 0 {
			return out, nil
		}
		out.Calls, _ = strconv.Atoi(vals["calls"])
		out.Failures, _ = strconv.Atoi(vals["failures"])
		out.LatencyMs, _ = strconv.ParseInt(vals["latency_ms"], 10, 64)
		micros, _ := strconv.ParseInt(vals["cost_micros"], 10, 64)
		out.CostUSD = formatMicrosUSD(micros)
		return out, nil
	}
	adtyTranslationUsageStoreMu.Lock()
	defer adtyTranslationUsageStoreMu.Unlock()
	if days := adtyTranslationUsageStoreByDB[DB]; days != nil {
		if m := days[day]; m != nil {
			out.Calls = m.calls
			out.Failures = m.failures
			out.LatencyMs = m.latencyMs
			out.CostUSD = formatMicrosUSD(m.costMicros)
		}
	}
	return out, nil
}

// ReserveAdtyTranslationUsageCall atomically checks global dailyQuota and increments daily calls.
// Returns (newCalls, allowed, error).
func ReserveAdtyTranslationUsageCall(day string, dailyQuota int) (int, bool, error) {
	if day == "" {
		day = AdtyTranslationDay(time.Now())
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		key := adtyTranslationUsageRedisKey(day)
		newVal, err := common.RDB.HIncrBy(ctx, key, "calls", 1).Result()
		if err != nil {
			return 0, false, err
		}
		_ = common.RDB.Expire(ctx, key, 72*time.Hour).Err()
		if dailyQuota > 0 && int(newVal) > dailyQuota {
			_ = common.RDB.HIncrBy(ctx, key, "calls", -1).Err()
			return int(newVal - 1), false, nil
		}
		return int(newVal), true, nil
	}
	adtyTranslationUsageStoreMu.Lock()
	defer adtyTranslationUsageStoreMu.Unlock()
	days := adtyTranslationUsageStoreByDB[DB]
	if days == nil {
		days = make(map[string]*adtyTranslationUsageMem)
		adtyTranslationUsageStoreByDB[DB] = days
	}
	m := days[day]
	if m == nil {
		m = &adtyTranslationUsageMem{}
		days[day] = m
	}
	if dailyQuota > 0 && m.calls >= dailyQuota {
		return m.calls, false, nil
	}
	m.calls++
	return m.calls, true, nil
}

func RollbackAdtyTranslationUsageCall(day string) {
	if day == "" {
		day = AdtyTranslationDay(time.Now())
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		_ = common.RDB.HIncrBy(ctx, adtyTranslationUsageRedisKey(day), "calls", -1).Err()
		return
	}
	adtyTranslationUsageStoreMu.Lock()
	defer adtyTranslationUsageStoreMu.Unlock()
	if days := adtyTranslationUsageStoreByDB[DB]; days != nil {
		if m := days[day]; m != nil && m.calls > 0 {
			m.calls--
		}
	}
}

func FinishAdtyTranslationUsageCall(day string, failed bool, latency int64, callCost decimal.Decimal) error {
	if day == "" {
		day = AdtyTranslationDay(time.Now())
	}
	var micros int64
	if callCost.GreaterThan(decimal.Zero) {
		micros = callCost.Shift(6).Round(0).IntPart()
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		key := adtyTranslationUsageRedisKey(day)
		pipe := common.RDB.Pipeline()
		if latency != 0 {
			pipe.HIncrBy(ctx, key, "latency_ms", latency)
		}
		if failed {
			pipe.HIncrBy(ctx, key, "failures", 1)
		}
		if micros > 0 {
			pipe.HIncrBy(ctx, key, "cost_micros", micros)
		}
		pipe.Expire(ctx, key, 72*time.Hour)
		_, err := pipe.Exec(ctx)
		return err
	}
	adtyTranslationUsageStoreMu.Lock()
	defer adtyTranslationUsageStoreMu.Unlock()
	days := adtyTranslationUsageStoreByDB[DB]
	if days == nil {
		days = make(map[string]*adtyTranslationUsageMem)
		adtyTranslationUsageStoreByDB[DB] = days
	}
	m := days[day]
	if m == nil {
		m = &adtyTranslationUsageMem{calls: 1}
		days[day] = m
	}
	m.latencyMs += latency
	if failed {
		m.failures++
	}
	if micros > 0 {
		m.costMicros += micros
	}
	return nil
}

// AdtyGlossaryTerm is one protected translation pair. Placeholders and amounts stay unchanged.
type AdtyGlossaryTerm struct {
	Id        int64  `json:"id"`
	Source    string `json:"source"`
	Locale    string `json:"locale"`
	Target    string `json:"target"`
	CreatedAt int64  `json:"created_at"`
}

type AdtyGlossaryStore struct {
	NextID int64              `json:"next_id"`
	Items  []AdtyGlossaryTerm `json:"items"`
}

func LoadAdtyGlossaryStore(db *gorm.DB, lock bool) (AdtyGlossaryStore, error) {
	var store AdtyGlossaryStore
	var err error
	if lock {
		_, err = ReadOptionStoreJSONForUpdate(db, adtyStoreGlossaryTermsKey, &store)
	} else {
		_, err = ReadOptionStoreJSON(db, adtyStoreGlossaryTermsKey, &store)
	}
	if err != nil {
		return AdtyGlossaryStore{}, err
	}
	if store.NextID <= 0 {
		for _, item := range store.Items {
			if item.Id >= store.NextID {
				store.NextID = item.Id
			}
		}
		store.NextID++
	}
	return store, nil
}

func SaveAdtyGlossaryStore(db *gorm.DB, store AdtyGlossaryStore) error {
	return WriteOptionStoreJSON(db, adtyStoreGlossaryTermsKey, &store)
}
