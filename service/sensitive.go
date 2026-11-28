package service

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting"
)

func CheckSensitiveMessages(messages []dto.Message) ([]string, error) {
	if len(messages) == 0 {
		return nil, nil
	}

	for _, message := range messages {
		arrayContent := message.ParseContent()
		for _, m := range arrayContent {
			if m.Type == "image_url" {
				// TODO: check image url
				continue
			}
			// 检查 text 是否为空
			if m.Text == "" {
				continue
			}
			if ok, words := SensitiveWordContains(m.Text); ok {
				return words, errors.New("sensitive words detected")
			}
		}
	}
	return nil, nil
}

func CheckSensitiveText(text string) (bool, []string) {
	return SensitiveWordContains(text)
}

// SensitiveWordContains 是否包含敏感词，返回是否包含敏感词和敏感词列表
func SensitiveWordContains(text string) (bool, []string) {
	words := setting.GetSensitiveWords()
	if len(words) == 0 {
		return false, nil
	}
	if len(text) == 0 {
		return false, nil
	}
	checkText := strings.ToLower(text)
	return AcSearch(checkText, words, true)
}

// SensitiveWordReplace 敏感词替换，返回是否包含敏感词和替换后的文本
func SensitiveWordReplace(text string, returnImmediately bool) (bool, []string, string) {
	sensitiveWords := setting.GetSensitiveWords()
	if len(sensitiveWords) == 0 || len(text) == 0 {
		return false, nil, text
	}
	m := getOrBuildAC(sensitiveWords)
	if m == nil {
		return false, nil, text
	}
	origRunes := []rune(text)
	lowerRunes := make([]rune, len(origRunes))
	for i, r := range origRunes {
		lowerRunes[i] = unicode.ToLower(r)
	}
	hits := m.MultiPatternSearch(lowerRunes, returnImmediately)
	if len(hits) == 0 {
		return false, nil, text
	}

	type runeSpan struct {
		start int
		end   int
	}
	words := make([]string, 0, len(hits))
	spans := make([]runeSpan, 0, len(hits))
	for _, hit := range hits {
		if hit == nil || len(hit.Word) == 0 {
			continue
		}
		start := max(hit.Pos, 0)
		end := min(hit.Pos+len(hit.Word), len(origRunes))
		if start >= end {
			continue
		}
		words = append(words, string(hit.Word))
		spans = append(spans, runeSpan{start: start, end: end})
	}
	if len(spans) == 0 {
		return false, nil, text
	}

	slices.SortFunc(spans, func(a, b runeSpan) int {
		if a.start != b.start {
			return cmp.Compare(a.start, b.start)
		}
		return cmp.Compare(a.end, b.end)
	})
	merged := make([]runeSpan, 0, len(spans))
	for _, span := range spans {
		if len(merged) == 0 || span.start >= merged[len(merged)-1].end {
			merged = append(merged, span)
		} else if span.end > merged[len(merged)-1].end {
			merged[len(merged)-1].end = span.end
		}
	}

	var builder strings.Builder
	builder.Grow(len(text))
	lastPos := 0
	for _, span := range merged {
		if span.start > lastPos {
			builder.WriteString(string(origRunes[lastPos:span.start]))
		}
		builder.WriteString("**###**")
		lastPos = span.end
	}
	if lastPos < len(origRunes) {
		builder.WriteString(string(origRunes[lastPos:]))
	}
	return true, words, builder.String()
}
