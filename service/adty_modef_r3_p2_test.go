package service

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

func TestModeF_R3_P2_01_ProbeBaseURLResolvesZhipuSpecialBases(t *testing.T) {
	if got := normalizeAdtyProbeBaseURL(constant.ChannelTypeZhipu, "glm-coding-plan", adtyTranslationProtocolOpenAI); got != "https://open.bigmodel.cn/api/coding/paas/v4" {
		t.Fatalf("glm-coding-plan OpenAI probe base = %q", got)
	}
	if got := normalizeAdtyProbeBaseURL(constant.ChannelTypeZhipu, "glm-coding-plan", adtyTranslationProtocolAnthropic); got != "https://open.bigmodel.cn/api/anthropic" {
		t.Fatalf("glm-coding-plan Anthropic probe base = %q", got)
	}
	if got := normalizeAdtyProbeBaseURL(constant.ChannelTypeZhipu, "glm-coding-plan-international", adtyTranslationProtocolOpenAI); got != "https://api.z.ai/api/coding/paas/v4" {
		t.Fatalf("glm-coding-plan-international OpenAI probe base = %q", got)
	}
	if got := normalizeAdtyProbeBaseURL(constant.ChannelTypeZhipu, "glm-coding-plan-international", adtyTranslationProtocolAnthropic); got != "https://api.z.ai/api/anthropic" {
		t.Fatalf("glm-coding-plan-international Anthropic probe base = %q", got)
	}
}

func TestModeF_R3_P2_02_ClosedSiteAnomalyNoteUTF8SafeTruncation(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.AdtyAnomalyDisposition{})

	ref := fmt.Sprintf("site:%d:comm:%d", 99101, 99201)
	if err := db.Create(&model.AdtyAnomalyDisposition{
		Kind:   "closed_site_commission_shortfall",
		Ref:    ref,
		Status: "open",
	}).Error; err != nil {
		t.Fatalf("seed anomaly: %v", err)
	}

	// 90 runes, 264 UTF-8 bytes — byte 255 previously fell inside a 3-byte CJK rune.
	chineseReason := "工单123：" + strings.Repeat("核", 84) + strings.Repeat("验", 200)
	if err := resolveClosedSiteCommissionShortfallAnomalyTx(db, 99101, 99201, 1, chineseReason); err != nil {
		t.Fatalf("resolveClosedSiteCommissionShortfallAnomalyTx: %v", err)
	}
	var got model.AdtyAnomalyDisposition
	if err := db.Where("ref = ?", ref).First(&got).Error; err != nil {
		t.Fatalf("reload anomaly: %v", err)
	}
	if got.Status != "resolved" {
		t.Fatalf("expected status=resolved, got %q", got.Status)
	}
	if !utf8.ValidString(got.Note) {
		t.Fatalf("R3-P2-02: saved note is invalid UTF-8: %x", []byte(got.Note))
	}
	if len(got.Note) == 0 || len(got.Note) > 255 {
		t.Fatalf("expected valid UTF-8 note within 255 bytes, got len=%d", len(got.Note))
	}
}
