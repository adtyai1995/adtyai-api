package model

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hostreasoning "github.com/QuantumNous/new-api/setting/reasoning"
	"gorm.io/gorm"
)

const catalogModelShelfCacheTTL = 60 * time.Second

type catalogModelShelfSnapshot struct {
	db       *gorm.DB
	exact    map[string]int // model_name -> status (exact match rows)
	rules    []Model        // non-exact rule rows ordered by id ASC
	loadedAt time.Time
}

var (
	catalogModelShelfCache atomic.Pointer[catalogModelShelfSnapshot]
	catalogModelShelfMu    sync.Mutex
)

// InvalidateCatalogModelShelfCache clears the in-process model shelf snapshot
// so model edits, deletes, and pricing refreshes become visible immediately (S03-P1-06).
func InvalidateCatalogModelShelfCache() {
	catalogModelShelfCache.Store(nil)
}

func loadCatalogModelShelfSnapshot(db *gorm.DB) (*catalogModelShelfSnapshot, error) {
	if db == nil {
		return nil, nil
	}
	if snap := catalogModelShelfCache.Load(); snap != nil && snap.db == db && time.Since(snap.loadedAt) < catalogModelShelfCacheTTL {
		return snap, nil
	}
	catalogModelShelfMu.Lock()
	defer catalogModelShelfMu.Unlock()
	if snap := catalogModelShelfCache.Load(); snap != nil && snap.db == db && time.Since(snap.loadedAt) < catalogModelShelfCacheTTL {
		return snap, nil
	}
	var rows []Model
	if err := db.Select("id", "model_name", "name_rule", "status").
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	exact := make(map[string]int, len(rows))
	rules := make([]Model, 0)
	for _, r := range rows {
		if r.NameRule == NameRuleExact {
			exact[r.ModelName] = r.Status
		} else {
			rules = append(rules, r)
		}
	}
	snap := &catalogModelShelfSnapshot{
		db:       db,
		exact:    exact,
		rules:    rules,
		loadedAt: time.Now(),
	}
	catalogModelShelfCache.Store(snap)
	return snap, nil
}

// CatalogModelCallable reports whether live catalog rows (exact and rule-based)
// allow new calls for name, including after stripping routing modifiers and
// reasoning suffixes (R5-06 / R6-08).
// Uses an atomic in-process snapshot refreshed on model writes and RefreshPricing
// to avoid per-request full table scans on models (S03-P1-06).
func CatalogModelCallable(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || DB == nil {
		return true
	}
	snap, err := loadCatalogModelShelfSnapshot(DB)
	if err != nil {
		return false
	}
	if snap == nil || (len(snap.exact) == 0 && len(snap.rules) == 0) {
		return true
	}
	candidates := make([]string, 0, 6)
	addCandidate := func(v string) {
		v = strings.TrimSpace(v)
		if v != "" && !slices.Contains(candidates, v) {
			candidates = append(candidates, v)
		}
	}
	addCandidate(name)
	addCandidate(kitreasoning.ParseModelModifiers(name).Base)
	for _, canonical := range hostreasoning.CanonicalBillingModelNames(name) {
		addCandidate(canonical)
	}
	base := hostreasoning.BaseModelName(name)
	addCandidate(base)
	if deepSeekBase, _, _, ok := kitreasoning.ParseDeepSeekV4ThinkingSuffix(base); ok && !model_setting.ShouldPreserveThinkingSuffix(base) {
		addCandidate(deepSeekBase)
	}
	addCandidate(ratio_setting.RoutingMatchModelName(name))

	for _, cand := range candidates {
		if status, ok := snap.exact[cand]; ok {
			if status != 1 {
				return false
			}
			continue
		}
		if len(snap.rules) == 0 {
			continue
		}
		// Match precedence: prefix -> suffix -> contains (first id ASC wins).
		matchedStatus := 1
		found := false
		for _, ruleType := range []int{NameRulePrefix, NameRuleSuffix, NameRuleContains} {
			for i := range snap.rules {
				r := &snap.rules[i]
				if r.NameRule == ruleType && r.MatchesName(cand) {
					matchedStatus = r.Status
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if found && matchedStatus != 1 {
			return false
		}
	}
	return true
}
