package common

import (
	_ "embed"
	"fmt"
	"strings"
	"sync/atomic"
)

// Server log lines are English. logTextZhCN holds the Chinese text of the
// lines that have one, keyed by their English format.
//
//go:embed log_text.zh-CN.json
var logTextZhCN []byte

// logTexts is the translation table DEFAULT_LANGUAGE selected; nil prints English.
var logTexts atomic.Pointer[map[string]string]

// SetLogLanguage selects the language of server log lines. A language that
// starts with "zh" prints the Chinese text; anything else prints English.
func SetLogLanguage(language string) {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(language)), "zh") {
		logTexts.Store(nil)
		return
	}
	var loaded map[string]string
	if err := Unmarshal(logTextZhCN, &loaded); err != nil || len(loaded) == 0 {
		logTexts.Store(nil)
		return
	}
	logTexts.Store(&loaded)
}

// LogText formats a server log line in the language of DEFAULT_LANGUAGE. format is
// the English text and the key of its translation in log_text.zh-CN.json.
func LogText(format string, args ...any) string {
	if table := logTexts.Load(); table != nil {
		if translated, ok := (*table)[format]; ok {
			return fmt.Sprintf(translated, args...)
		}
	}
	return fmt.Sprintf(format, args...)
}
