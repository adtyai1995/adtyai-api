package i18n

import (
	"bytes"
	"embed"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"text/template"

	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

const (
	LangZhCN    = "zh-CN"
	LangEn      = "en"
	DefaultLang = LangEn // Fallback to English if language not supported
)

//go:embed locales/*.json
var localeFS embed.FS

type compiledMessage struct {
	raw  string
	tmpl *template.Template
}

type localeCatalog map[string]map[string]compiledMessage

var (
	catalogs atomic.Pointer[localeCatalog]
	initOnce sync.Once
	initErr  error
)

// Init loads all embedded official translation catalogs and registers common.TranslateMessage.
func Init() error {
	initOnce.Do(func() {
		loaded, err := loadLocaleCatalogs()
		if err != nil {
			initErr = err
			return
		}
		catalogs.Store(&loaded)
		common.RegisterMessageTranslator(T)
	})
	return initErr
}

func loadLocaleCatalogs() (localeCatalog, error) {
	files := map[string]string{
		LangZhCN: "locales/zh-CN.json",
		LangEn:   "locales/en.json",
	}
	loaded := make(localeCatalog, len(files))
	for lang, path := range files {
		rawBytes, err := localeFS.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read locale %s: %w", path, err)
		}
		var entries map[string]string
		if err := common.Unmarshal(rawBytes, &entries); err != nil {
			return nil, fmt.Errorf("parse locale %s: %w", path, err)
		}
		compiled := make(map[string]compiledMessage, len(entries))
		for key, text := range entries {
			entry := compiledMessage{raw: text}
			if strings.Contains(text, "{{") {
				tmpl, err := template.New(key).Option("missingkey=error").Parse(text)
				if err != nil {
					return nil, fmt.Errorf("compile locale %s key %q: %w", path, key, err)
				}
				entry.tmpl = tmpl
			}
			compiled[key] = entry
		}
		loaded[lang] = compiled
	}
	return loaded, nil
}

// T translates a message key in the language the reader of the request stated.
func T(c *gin.Context, key string, args ...map[string]any) string {
	return Translate(StatedLang(c), key, args...)
}

// Fallback shown when neither official pack can localize a key. These are
// official-language strings, not message IDs, so a last-resort failure never
// leaks a raw key or an internal error (CHK-ERROR, A.20.2).
const (
	fallbackTranslationZhCN = "暂时无法显示该提示，请稍后重试。"
	fallbackTranslationEn   = "This message could not be displayed. Please try again later."
)

// Translate translates a message key for the specified language. An empty
// language means the reader stated none and gets common.DefaultLanguage.
// Official languages are only zh-CN and en (A.20.1). If the requested official
// pack cannot localize the key (missing translation or template error), the
// other official pack is tried. If both fail, a short human-readable fallback
// in the requested official language is returned. The raw MessageID and
// internal error text are never returned to users.
func Translate(lang, key string, args ...map[string]any) string {
	if lang == "" {
		lang = common.DefaultLanguage
	}
	requested := normalizeLang(lang)
	var data map[string]any
	if len(args) > 0 {
		data = args[0]
	}
	if msg, ok := localizeOfficial(requested, key, data); ok {
		return msg
	}
	if other := otherOfficialLanguage(requested); other != requested {
		if msg, ok := localizeOfficial(other, key, data); ok {
			return msg
		}
	}
	return safeTranslationFallback(requested)
}

func localizeOfficial(lang, key string, data map[string]any) (string, bool) {
	cat := catalogs.Load()
	if cat == nil {
		return "", false
	}
	entries, ok := (*cat)[lang]
	if !ok {
		return "", false
	}
	entry, ok := entries[key]
	if !ok || entry.raw == "" {
		return "", false
	}
	var rendered string
	if entry.tmpl == nil {
		rendered = entry.raw
	} else {
		execData := data
		if execData == nil {
			execData = map[string]any{}
		}
		var buf bytes.Buffer
		if err := entry.tmpl.Execute(&buf, execData); err != nil {
			return "", false
		}
		rendered = buf.String()
	}
	if rendered == "" || rendered == key {
		return "", false
	}
	return rendered, true
}

func otherOfficialLanguage(lang string) string {
	if lang == LangZhCN {
		return LangEn
	}
	return LangZhCN
}

func safeTranslationFallback(lang string) string {
	if lang == LangZhCN {
		return fallbackTranslationZhCN
	}
	return fallbackTranslationEn
}

// userLangLoaderFunc is a function that loads user language from database/cache
// It's set by the model package to avoid circular imports
var userLangLoaderFunc atomic.Pointer[func(userId int) string]

// SetUserLangLoader sets the function to load user language (called from model package)
func SetUserLangLoader(loader func(userId int) string) {
	if loader == nil {
		userLangLoaderFunc.Store(nil)
		return
	}
	userLangLoaderFunc.Store(&loader)
}

type userLanguageProvider interface {
	GetLanguage() string
}

// StatedLang returns the language the reader of a request stated, or "" when
// there is none. It checks multiple sources in priority order:
// 1. User settings (ContextKeyUserSetting) - if already loaded (e.g., by TokenAuth)
// 2. Lazy load user language from cache/DB using user ID, when step 1 found no settings
// 3. Language set by middleware (ContextKeyLanguage) - from Accept-Language header
// 4. The Accept-Language header
func StatedLang(c *gin.Context) string {
	if c == nil {
		return ""
	}

	// 1. Try to get language from user settings (if already loaded by TokenAuth or other middleware)
	rawSetting, settingLoaded := common.GetContextKey(c, constant.ContextKeyUserSetting)
	if settingLoaded && rawSetting != nil {
		if provider, ok := rawSetting.(userLanguageProvider); ok {
			if lang := strings.TrimSpace(provider.GetLanguage()); lang != "" {
				return normalizeLang(lang)
			}
		}
	}

	// 2. Lazy load user language using user ID (for session-based auth where full settings aren't loaded).
	// Loaded settings without a language mean the user saved none; loading the user again would cost
	// a cache or database read on every relay request.
	if !settingLoaded {
		if loaderPtr := userLangLoaderFunc.Load(); loaderPtr != nil && *loaderPtr != nil {
			if userId, exists := c.Get("id"); exists {
				if uid, ok := userId.(int); ok && uid > 0 {
					lang := (*loaderPtr)(uid)
					if strings.TrimSpace(lang) != "" {
						return normalizeLang(lang)
					}
				}
			}
		}
	}

	// 3. Try to get language from context (set by I18n middleware from Accept-Language)
	if lang := strings.TrimSpace(c.GetString(string(constant.ContextKeyLanguage))); lang != "" {
		return normalizeLang(lang)
	}

	// 4. Try Accept-Language header directly (fallback if middleware didn't run)
	return ParseAcceptLanguage(c.GetHeader("Accept-Language"))
}

// ParseAcceptLanguage returns the first language of an Accept-Language header,
// or "" when the header is absent or states no preference ("*").
func ParseAcceptLanguage(header string) string {
	first, _, _ := strings.Cut(header, ",")
	first, _, _ = strings.Cut(first, ";")
	first = strings.TrimSpace(first)
	if first == "" || first == "*" {
		return ""
	}
	return normalizeLang(first)
}

// normalizeLang maps any input onto an official product language (A.20.1):
// Simplified Chinese for Chinese variants (including unofficial zh-TW / Hant /
// HK / MO), and English for every other leftover or unknown code.
func normalizeLang(lang string) string {
	lang = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(lang), "_", "-"))
	switch {
	case strings.HasPrefix(lang, "zh"):
		return LangZhCN
	case strings.HasPrefix(lang, "en"):
		return LangEn
	default:
		return DefaultLang
	}
}

// OfficialLanguage is the official product language for detection and saved
// preferences: zh-CN or en.
func OfficialLanguage(lang string) string {
	return normalizeLang(lang)
}

// OfficialPreferenceLanguage is the value stored for a user language
// preference. The web console uses zhCN / en; unofficial input is coerced
// rather than persisted as a new unofficial choice.
func OfficialPreferenceLanguage(lang string) string {
	if OfficialLanguage(lang) == LangZhCN {
		return "zhCN"
	}
	return LangEn
}

// SupportedLanguages returns the official product language list (A.20.1).
func SupportedLanguages() []string {
	return []string{LangZhCN, LangEn}
}

func parseSupportedLang(lang string) (string, bool) {
	lang = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(lang), "_", "-"))
	switch {
	case lang == "zh" || lang == "zh-cn" || lang == "zhcn" || strings.HasPrefix(lang, "zh-hans"):
		return LangZhCN, true
	case lang == "en" || strings.HasPrefix(lang, "en-"):
		return LangEn, true
	default:
		return "", false
	}
}

// IsSupported reports whether lang explicitly names one of the official product
// languages (Simplified Chinese or English) without fallback coercion.
func IsSupported(lang string) bool {
	_, ok := parseSupportedLang(lang)
	return ok
}
