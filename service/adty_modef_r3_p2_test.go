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

func TestModeF_R4_P2_02_PageAnomalyDispositionsSupportsResolvedStatusAndSort(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.AdtyAnomalyDisposition{})

	rows := []model.AdtyAnomalyDisposition{
		{Id: 10, SiteId: 501, Kind: "balance_ledger_gap", Ref: "site:501:a", Status: "resolved"},
		{Id: 20, SiteId: 501, Kind: "balance_ledger_gap", Ref: "site:501:b", Status: "closed"},
		{Id: 30, SiteId: 501, Kind: "balance_ledger_gap", Ref: "site:501:c", Status: "resolved"},
		{Id: 40, SiteId: 501, Kind: "balance_ledger_gap", Ref: "site:501:d", Status: "open"},
		{Id: 50, SiteId: 501, Kind: "balance_ledger_gap", Ref: "site:501:e", Status: "reviewing"},
	}
	for i := range rows {
		if err := db.Create(&rows[i]).Error; err != nil {
			t.Fatalf("seed row %d: %v", rows[i].Id, err)
		}
	}

	resolvedRows, total, err := PageAdtyAnomalyDispositions(501, "resolved", "", "", 0, 20)
	if err != nil {
		t.Fatalf("PageAdtyAnomalyDispositions(resolved): %v", err)
	}
	if total != 2 || len(resolvedRows) != 2 || resolvedRows[0].Id != 30 || resolvedRows[1].Id != 10 {
		t.Fatalf("expected 2 resolved rows sorted newest first [30, 10], got total=%d rows=%+v", total, resolvedRows)
	}

	allRows, allTotal, err := PageAdtyAnomalyDispositions(501, "", "", "", 0, 20)
	if err != nil {
		t.Fatalf("PageAdtyAnomalyDispositions(all): %v", err)
	}
	if allTotal != 5 || len(allRows) != 5 {
		t.Fatalf("expected 5 rows, got total=%d len=%d", allTotal, len(allRows))
	}
	// Expected order: open (40) -> reviewing (50) -> terminal closed/resolved newest first (30, 20, 10).
	gotIDs := []int64{allRows[0].Id, allRows[1].Id, allRows[2].Id, allRows[3].Id, allRows[4].Id}
	wantIDs := []int64{40, 50, 30, 20, 10}
	for i := range wantIDs {
		if gotIDs[i] != wantIDs[i] {
			t.Fatalf("unexpected sort order: got %v, want %v", gotIDs, wantIDs)
		}
	}
}
