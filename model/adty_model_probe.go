package model

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/reasoning"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AdtyModelProbeStatusDown = 0
	AdtyModelProbeStatusUp   = 1

	adtyModelProbeMaxMessageBytes = 255

	adtyModelProbeRedisZSetKey = "adty:model_probes:zset"
	adtyModelProbeRedisSeqKey  = "adty:model_probes:seq"
	adtyModelProbeRedisTTL     = 48 * time.Hour
	adtyModelProbeSeqTTL       = 30 * 24 * time.Hour
)

// AdtyModelProbe records one lightweight built-in connectivity probe for a
// (group_id, model_name, probe_type) target. It stores no channel IDs, URLs, or secrets.
// Stored in Redis sorted set (or in-process TTL store when Redis is disabled).
type AdtyModelProbe struct {
	RunID         string  `json:"-"`
	ChannelWrite  string  `json:"-"`
	Id            int64   `json:"id"`
	RouteRevision string  `json:"route_revision,omitempty"`
	GroupId       string  `json:"group_id"`
	ModelName     string  `json:"model_name"`
	ProbeType     string  `json:"probe_type"`
	Status        int     `json:"status"`
	PingMs        float64 `json:"ping_ms"`
	Message       string  `json:"message"`
	CheckedAt     int64   `json:"checked_at"`
}

var (
	adtyModelProbeMemMu   sync.Mutex
	adtyModelProbeMemByDB = map[*gorm.DB][]AdtyModelProbe{}
	adtyModelProbeMemSeq  atomic.Int64
)

// AdtyProbeProtocol is the common support list for active configuration and dispatch.
func AdtyProbeProtocol(channelType int) string {
	switch channelType {
	case constant.ChannelTypeGemini:
		return "gemini"
	case constant.ChannelTypeAnthropic:
		return "anthropic"
	case constant.ChannelTypeOpenAI, constant.ChannelTypeCustom, constant.ChannelTypeOpenRouter,
		constant.ChannelTypeMoonshot, constant.ChannelTypeZhipu, constant.ChannelTypeDeepSeek,
		constant.ChannelTypeXai, constant.ChannelTypeSub2API, constant.ChannelTypeNewAPI,
		constant.ChannelTypeVLLM, constant.ChannelTypeSGLang, constant.ChannelTypeVolcEngine, constant.ChannelTypeAli:
		return "openai"
	}
	return ""
}

// AdtyProbeModelsByGroup includes all assigned models for status and traffic,
// even when every channel serving a model is temporarily disabled.
func AdtyProbeModelsByGroup(db *gorm.DB) (map[string][]string, error) {
	catalog, err := LoadAdtyProbeModelCatalog(db, false)
	if err != nil {
		return nil, err
	}
	return catalog.Assigned, nil
}

type AdtyProbeModelCatalog struct {
	Assigned map[string][]string `json:"assigned"`
	Active   map[string][]string `json:"active"`
}

// LoadAdtyProbeModelCatalog derives both lists from the same assignments. Only
// the active representative needs a supported protocol, not legacy secondaries.
func LoadAdtyProbeModelCatalog(db *gorm.DB, includeActive bool) (*AdtyProbeModelCatalog, error) {
	var channels []Channel
	if err := db.Select("Group", "Models", "Type").Find(&channels).Error; err != nil {
		return nil, err
	}
	groups, err := ActiveAdtyGroupIDsTx(db, false)
	if err != nil {
		return nil, err
	}
	catalog := &AdtyProbeModelCatalog{Assigned: make(map[string][]string, len(groups))}
	if includeActive {
		catalog.Active = make(map[string][]string, len(groups))
	}
	for id := range groups {
		catalog.Assigned[id] = []string{}
		if includeActive {
			catalog.Active[id] = []string{}
		}
	}
	for _, ch := range channels {
		supported := includeActive && AdtyProbeProtocol(ch.Type) != ""
		models := ch.GetModels()
		for _, groupID := range ch.GetGroups() {
			if _, ok := groups[groupID]; !ok {
				continue
			}
			for _, name := range models {
				name = strings.TrimSpace(name)
				if name == "" {
					continue
				}
				catalog.Assigned[groupID] = append(catalog.Assigned[groupID], name)
				if supported {
					catalog.Active[groupID] = append(catalog.Active[groupID], name)
				}
			}
		}
	}
	for _, byGroup := range []map[string][]string{catalog.Assigned, catalog.Active} {
		for groupID, names := range byGroup {
			slices.Sort(names)
			byGroup[groupID] = slices.Compact(names)
		}
	}
	return catalog, nil
}

func legacyMonitorWithoutModel(g console_setting.UptimeKumaGroup) bool {
	if !g.IsEnabled() || g.EffectiveProbeModel() != "" {
		return false
	}
	return g.MonitorMode == "official" ||
		((g.MonitorMode == "traffic" || g.MonitorMode == "hybrid") && g.TrafficScope == "group")
}

func validateAdtyProbeModelAssignments(tx *gorm.DB, raw string) error {
	if err := console_setting.ValidateConsoleSettings(raw, "UptimeKumaGroups"); err != nil {
		return err
	}
	groups := console_setting.ParseUptimeKumaGroups(raw)
	// The save hook runs before the upsert. Use the stored groups in this
	// transaction so disabling a group or selecting a model ends its exemption.
	var legacy map[string]bool
	if slices.ContainsFunc(groups, legacyMonitorWithoutModel) {
		stored, _, err := ReadOptionInTx(tx, monitorGroupsKey)
		if err != nil {
			return err
		}
		legacy = make(map[string]bool)
		for _, old := range console_setting.ParseUptimeKumaGroups(stored) {
			legacy[monitorGroupID(old)] = legacyMonitorWithoutModel(old)
		}
	}
	var catalog *AdtyProbeModelCatalog
	var err error
	for _, group := range groups {
		if !group.IsEnabled() {
			continue
		}
		groupID := monitorGroupID(group)
		modelName := group.EffectiveProbeModel()
		if modelName == "" {
			if legacy[groupID] && legacyMonitorWithoutModel(group) {
				continue
			}
			return common.NewMessage("Select a model for this monitoring mode.")
		}
		if catalog == nil {
			catalog, err = LoadAdtyProbeModelCatalog(tx, true)
			if err != nil {
				return err
			}
		}
		assigned := catalog.Assigned[groupID]
		if len(assigned) == 0 {
			return common.NewMessage("Group {{group}} has no assigned models", map[string]any{"group": groupID})
		}
		if group.MonitorMode == "active" && !slices.Contains(catalog.Active[groupID], modelName) {
			return common.NewMessage("Model {{model}} is not supported by group {{group}}", map[string]any{"model": modelName, "group": groupID})
		}
		for _, name := range append(group.Models, group.ProbeModel) {
			if name != "" && !slices.Contains(assigned, name) {
				return common.NewMessage("Model {{model}} is not supported by group {{group}}", map[string]any{"model": name, "group": groupID})
			}
		}
	}
	return nil
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes || maxBytes <= 0 {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	return s[:cut]
}

// InsertAdtyModelProbe persists one model connectivity probe result.
func InsertAdtyModelProbe(row *AdtyModelProbe) error {
	if DB == nil {
		return gorm.ErrInvalidDB
	}
	if row == nil {
		return nil
	}
	entry := *row
	entry.GroupId = strings.TrimSpace(entry.GroupId)
	entry.ModelName = strings.TrimSpace(entry.ModelName)
	entry.Message = truncateUTF8Bytes(strings.TrimSpace(entry.Message), adtyModelProbeMaxMessageBytes)
	if entry.PingMs < 0 {
		entry.PingMs = 0
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		seq, err := common.RDB.Incr(ctx, adtyModelProbeRedisSeqKey).Result()
		if err != nil {
			return err
		}
		entry.Id = seq
		raw, err := common.Marshal(entry)
		if err != nil {
			return err
		}
		pipe := common.RDB.Pipeline()
		pipe.Expire(ctx, adtyModelProbeRedisSeqKey, adtyModelProbeSeqTTL)
		pipe.ZAdd(ctx, adtyModelProbeRedisZSetKey, redis.Z{
			Score:  float64(entry.CheckedAt),
			Member: string(raw),
		})
		pipe.Expire(ctx, adtyModelProbeRedisZSetKey, adtyModelProbeRedisTTL)
		if _, err := pipe.Exec(ctx); err != nil {
			return err
		}
		row.Id = entry.Id
		return nil
	}
	entry.Id = adtyModelProbeMemSeq.Add(1)
	adtyModelProbeMemMu.Lock()
	adtyModelProbeMemByDB[DB] = append(adtyModelProbeMemByDB[DB], entry)
	adtyModelProbeMemMu.Unlock()
	row.Id = entry.Id
	return nil
}

// PruneAdtyModelProbesBefore deletes probe records strictly older than cutoffUnix.
func PruneAdtyModelProbesBefore(cutoffUnix int64) error {
	if DB == nil {
		return nil
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		maxScore := "(" + strconv.FormatInt(cutoffUnix, 10)
		return common.RDB.ZRemRangeByScore(ctx, adtyModelProbeRedisZSetKey, "-inf", maxScore).Err()
	}
	adtyModelProbeMemMu.Lock()
	defer adtyModelProbeMemMu.Unlock()
	rows := adtyModelProbeMemByDB[DB]
	if len(rows) == 0 {
		return nil
	}
	kept := rows[:0]
	for _, r := range rows {
		if r.CheckedAt >= cutoffUnix {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		delete(adtyModelProbeMemByDB, DB)
	} else {
		adtyModelProbeMemByDB[DB] = kept
	}
	return nil
}

// DeleteAdtyModelProbesByGroup deletes all cached probe rows for one group ID.
func DeleteAdtyModelProbesByGroup(groupID string) error {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" || DB == nil {
		return nil
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		members, err := common.RDB.ZRange(ctx, adtyModelProbeRedisZSetKey, 0, -1).Result()
		if err != nil {
			if errors.Is(err, redis.Nil) {
				return nil
			}
			return err
		}
		var toRemove []any
		for _, m := range members {
			var row AdtyModelProbe
			if err := common.Unmarshal([]byte(m), &row); err == nil && row.GroupId == groupID {
				toRemove = append(toRemove, m)
			}
		}
		if len(toRemove) > 0 {
			return common.RDB.ZRem(ctx, adtyModelProbeRedisZSetKey, toRemove...).Err()
		}
		return nil
	}
	adtyModelProbeMemMu.Lock()
	defer adtyModelProbeMemMu.Unlock()
	rows := adtyModelProbeMemByDB[DB]
	if len(rows) == 0 {
		return nil
	}
	kept := rows[:0]
	for _, r := range rows {
		if r.GroupId != groupID {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		delete(adtyModelProbeMemByDB, DB)
	} else {
		adtyModelProbeMemByDB[DB] = kept
	}
	return nil
}

// ListAdtyModelProbesSince returns all probe records with checked_at >= sinceUnix
// ordered chronologically (checked_at ASC, id ASC). Never fabricates probe samples.
func ListAdtyModelProbesSince(sinceUnix int64) ([]AdtyModelProbe, error) {
	if DB == nil {
		return []AdtyModelProbe{}, nil
	}
	var rows []AdtyModelProbe
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		members, err := common.RDB.ZRangeByScore(ctx, adtyModelProbeRedisZSetKey, &redis.ZRangeBy{
			Min: strconv.FormatInt(sinceUnix, 10),
			Max: "+inf",
		}).Result()
		if err != nil {
			if errors.Is(err, redis.Nil) {
				return []AdtyModelProbe{}, nil
			}
			return nil, err
		}
		rows = make([]AdtyModelProbe, 0, len(members))
		for _, m := range members {
			var row AdtyModelProbe
			if err := common.Unmarshal([]byte(m), &row); err == nil {
				rows = append(rows, row)
			}
		}
	} else {
		adtyModelProbeMemMu.Lock()
		src := adtyModelProbeMemByDB[DB]
		rows = make([]AdtyModelProbe, 0, len(src))
		for _, r := range src {
			if r.CheckedAt >= sinceUnix {
				rows = append(rows, r)
			}
		}
		adtyModelProbeMemMu.Unlock()
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].CheckedAt != rows[j].CheckedAt {
			return rows[i].CheckedAt < rows[j].CheckedAt
		}
		return rows[i].Id < rows[j].Id
	})
	return rows, nil
}

const adtyProbeDispatchKey = AdtyStoreOptionPrefix + "model_probe_dispatch"

// The same ordered, enabled ability is used for confirmation, dispatch and
// history. PostgreSQL rewrites abilities on channel stops and route edits, but
// not on usage counter updates. Its row revision distinguishes disable/enable
// and delete/recreate cycles even when the visible configuration is identical.
type AdtyProbeRoute struct {
	Key          string   `json:"-"`
	ChannelWrite string   `json:"-"`
	Channel      *Channel `json:"-"`
	Model        string
	Upstream     string
	Revision     string
}

// A monitor must never advance the multi-key cursor shared by customer relays.
func adtyProbeChannelKey(ch *Channel) string {
	if !ch.ChannelInfo.IsMultiKey {
		return strings.TrimSpace(ch.Key)
	}
	for i, key := range ch.GetKeys() {
		if status, ok := ch.ChannelInfo.MultiKeyStatusList[i]; ok && status != common.ChannelStatusEnabled {
			continue
		}
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func AdtyProbeUpstreamModel(ch *Channel, name string) (string, error) {
	raw := strings.TrimSpace(ch.GetModelMapping())
	if raw == "" || raw == "{}" {
		return name, nil
	}
	var mapping map[string]string
	if err := common.UnmarshalJsonStr(raw, &mapping); err != nil {
		return "", err
	}
	seen := make(map[string]bool)
	for !seen[name] {
		seen[name] = true
		next := mapping[name]
		if next == "" {
			next = mapping[reasoning.BaseModelName(name)]
		}
		if next == "" || next == name {
			return name, nil
		}
		name = next
	}
	return "", ErrMonitorConflict
}

type adtyProbeTarget struct {
	groupID    string
	probeModel string
}

func collectAdtyProbeTargets(groups []console_setting.UptimeKumaGroup) []adtyProbeTarget {
	var targets []adtyProbeTarget
	seen := make(map[adtyProbeTarget]struct{}, len(groups))
	for _, g := range groups {
		if !g.IsEnabled() || g.MonitorMode != "active" || g.EffectiveProbeModel() == "" {
			continue
		}
		target := adtyProbeTarget{
			groupID:    monitorGroupID(g),
			probeModel: g.EffectiveProbeModel(),
		}
		if _, dup := seen[target]; dup {
			continue
		}
		seen[target] = struct{}{}
		targets = append(targets, target)
	}
	return targets
}

func projectAdtyProbeRoutes(groups []console_setting.UptimeKumaGroup, all map[adtyProbeTarget]AdtyProbeRoute) map[string]AdtyProbeRoute {
	if len(all) == 0 {
		return nil
	}
	routes := make(map[string]AdtyProbeRoute, len(groups))
	for _, g := range groups {
		if !g.IsEnabled() || g.MonitorMode != "active" || g.EffectiveProbeModel() == "" {
			continue
		}
		gid := monitorGroupID(g)
		if _, exists := routes[gid]; exists {
			continue
		}
		if route, ok := all[adtyProbeTarget{groupID: gid, probeModel: g.EffectiveProbeModel()}]; ok {
			routes[gid] = route
		}
	}
	if len(routes) == 0 {
		return nil
	}
	return routes
}

func adtyProbeRoutes(db *gorm.DB, groups []console_setting.UptimeKumaGroup, lock bool) (map[string]AdtyProbeRoute, error) {
	all, err := adtyProbeRoutesByTarget(db, collectAdtyProbeTargets(groups), lock)
	if err != nil {
		return nil, err
	}
	return projectAdtyProbeRoutes(groups, all), nil
}

func adtyProbeRoutesByTarget(db *gorm.DB, targets []adtyProbeTarget, lock bool) (map[adtyProbeTarget]AdtyProbeRoute, error) {
	var pairs [][]any
	seen := make(map[adtyProbeTarget]struct{}, len(targets))
	for _, target := range targets {
		if target.groupID == "" || target.probeModel == "" {
			continue
		}
		if _, dup := seen[target]; dup {
			continue
		}
		seen[target] = struct{}{}
		pairs = append(pairs, []any{target.groupID, target.probeModel})
	}
	if len(pairs) == 0 {
		return nil, nil
	}
	hasAbilities, err := AdtyTableExists(db, &Ability{})
	if err != nil || !hasAbilities {
		return nil, err
	}
	type candidate struct {
		Channel         `gorm:"embedded"`
		GroupID         string
		ProbeModel      string
		AbilityRevision string
		ChannelWrite    string
		GroupCreated    int64
		GroupNanos      int32
	}
	var candidates []candidate
	cols := `channels.*, a."group" AS group_id, a.model AS probe_model, g.created_at AS group_created, g.created_at_nanos AS group_nanos`
	isPostgres := db.Dialector != nil && db.Dialector.Name() == "postgres"
	if isPostgres {
		cols += `, a.xmin::text AS ability_revision, channels.xmin::text AS channel_write`
	}
	if !lock {
		q := db.Table("channels").Select(cols).
			Joins(`JOIN abilities a ON a.channel_id = channels.id JOIN adty_groups g ON g.id = a."group" AND g.deleted_at IS NULL`).
			Where(`(a."group",a.model) IN ? AND a.enabled = ? AND channels.status = ?`, pairs, true, common.ChannelStatusEnabled).
			Where("channels.channel_source IN ? AND channels.supply_cost_multiplier IS NOT NULL", []ChannelSource{ChannelSourceOfficialPool, ChannelSourceUpstreamRelay}).
			Order("CASE channels.channel_source WHEN 'official_pool' THEN 0 ELSE 1 END, channels.supply_cost_multiplier, channels.id")
		if err := q.Find(&candidates).Error; err != nil {
			return nil, err
		}
	} else {
		// Canonical lock order (LOCKS_AND_INVARIANTS §1.1):
		// adty_groups(id ASC) -> channels(id ASC) -> abilities(channel_id ASC, group ASC, model ASC).
		// Never run an unqualified FOR SHARE over a priority-sorted 3-table join.
		groupIDs := make([]string, 0, len(pairs))
		for _, pair := range pairs {
			if gid, ok := pair[0].(string); ok && gid != "" {
				groupIDs = append(groupIDs, gid)
			}
		}
		slices.Sort(groupIDs)
		groupIDs = slices.Compact(groupIDs)
		if len(groupIDs) == 0 {
			return nil, nil
		}
		var lockedGroups []string
		if err := lockForShare(db).Table("adty_groups").
			Select("id").
			Where("id IN ? AND deleted_at IS NULL", groupIDs).
			Order("id ASC").
			Pluck("id", &lockedGroups).Error; err != nil {
			return nil, err
		}
		if len(lockedGroups) == 0 {
			return nil, nil
		}
		var channelIDs []int
		if err := db.Table("channels").
			Distinct("channels.id").
			Joins(`JOIN abilities a ON a.channel_id = channels.id JOIN adty_groups g ON g.id = a."group" AND g.deleted_at IS NULL`).
			Where(`g.id IN ? AND (a."group",a.model) IN ? AND a.enabled = ? AND channels.status = ?`, lockedGroups, pairs, true, common.ChannelStatusEnabled).
			Where("channels.channel_source IN ? AND channels.supply_cost_multiplier IS NOT NULL", []ChannelSource{ChannelSourceOfficialPool, ChannelSourceUpstreamRelay}).
			Order("channels.id ASC").
			Pluck("channels.id", &channelIDs).Error; err != nil {
			return nil, err
		}
		if len(channelIDs) == 0 {
			return nil, nil
		}
		slices.Sort(channelIDs)
		channelIDs = slices.Compact(channelIDs)
		var lockedChannelIDs []int
		if err := lockForShare(db).Table("channels").
			Select("id").
			Where("id IN ?", channelIDs).
			Order("id ASC").
			Pluck("id", &lockedChannelIDs).Error; err != nil {
			return nil, err
		}
		if len(lockedChannelIDs) == 0 {
			return nil, nil
		}
		q := db.Table("channels").Select(cols).
			Joins(`JOIN abilities a ON a.channel_id = channels.id JOIN adty_groups g ON g.id = a."group" AND g.deleted_at IS NULL`).
			Where(`channels.id IN ? AND g.id IN ? AND (a."group",a.model) IN ? AND a.enabled = ? AND channels.status = ?`, lockedChannelIDs, lockedGroups, pairs, true, common.ChannelStatusEnabled).
			Where("channels.channel_source IN ? AND channels.supply_cost_multiplier IS NOT NULL", []ChannelSource{ChannelSourceOfficialPool, ChannelSourceUpstreamRelay}).
			Order(`channels.id ASC, a."group" ASC, a.model ASC`)
		if isPostgres {
			q = q.Clauses(clause.Locking{Strength: "SHARE", Table: clause.Table{Name: "a"}})
		}
		if err := q.Find(&candidates).Error; err != nil {
			return nil, err
		}
		sourceRank := func(src ChannelSource) int {
			if src == ChannelSourceOfficialPool {
				return 0
			}
			return 1
		}
		slices.SortFunc(candidates, func(a, b candidate) int {
			if c := cmp.Compare(sourceRank(a.ChannelSource), sourceRank(b.ChannelSource)); c != 0 {
				return c
			}
			var ma, mb float64
			if a.SupplyCostMultiplier != nil {
				ma = *a.SupplyCostMultiplier
			}
			if b.SupplyCostMultiplier != nil {
				mb = *b.SupplyCostMultiplier
			}
			if c := cmp.Compare(ma, mb); c != 0 {
				return c
			}
			return cmp.Compare(a.Channel.Id, b.Channel.Id)
		})
	}
	routes := make(map[adtyProbeTarget]AdtyProbeRoute)
	for i := range candidates {
		c := &candidates[i]
		target := adtyProbeTarget{groupID: c.GroupID, probeModel: c.ProbeModel}
		if _, ok := routes[target]; ok {
			continue
		}
		ch := &c.Channel
		if ch.ValidateRoutingConfiguration() != nil || AdtyProbeProtocol(ch.Type) == "" || !slices.Contains(ch.GetGroups(), c.GroupID) || !slices.ContainsFunc(ch.GetModels(), func(name string) bool { return strings.TrimSpace(name) == c.ProbeModel }) {
			continue
		}
		key := adtyProbeChannelKey(ch)
		if key == "" {
			continue
		}
		upstream, err := AdtyProbeUpstreamModel(ch, c.ProbeModel)
		if err != nil || strings.TrimSpace(upstream) == "" {
			continue
		}
		var version string
		if ch.Type == constant.ChannelTypeGemini {
			version = model_setting.GetGeminiVersionSetting(upstream)
		}
		// Never hash quota, latency, balance, or the multi-key polling cursor into
		// the monitoring version. They change independently of the paid target.
		raw, err := common.Marshal([]any{c.GroupID, c.GroupCreated, c.GroupNanos, c.ProbeModel, c.AbilityRevision,
			ch.Id, ch.Type, ch.ChannelSource, ch.SupplyCostMultiplier, ch.GetBaseURL(), ch.GetModelMapping(), upstream, version,
			ch.OpenAIOrganization, ch.HeaderOverride, ch.Setting, ch.Key, ch.ChannelInfo.IsMultiKey, ch.ChannelInfo.MultiKeyStatusList})
		if err != nil {
			return nil, err
		}
		routes[target] = AdtyProbeRoute{Key: key, ChannelWrite: c.ChannelWrite, Channel: ch, Model: c.ProbeModel, Upstream: upstream, Revision: fmt.Sprintf("%x", sha256.Sum256(raw))}
	}
	return routes, nil
}

// Never hold row locks across inference. Recheck the complete target under
// the monitor anchor on both sides of the HTTP request.
func lockAdtyProbeTarget(tx *gorm.DB, version string, target AdtyModelProbe, channel *Channel) (MonitorOptions, error) {
	if err := preLockOptionKeysTx(tx, []string{monitorVersionKey}); err != nil {
		return MonitorOptions{}, err
	}
	snap, err := readMonitorConfig(tx)
	if err != nil {
		return MonitorOptions{}, err
	}
	if snap.configVersion != version || snap.Values["console_setting.active_probe_enabled"] != "true" || snap.Values["console_setting.uptime_kuma_enabled"] != "true" {
		return MonitorOptions{}, ErrMonitorConflict
	}
	index := slices.IndexFunc(snap.Groups, func(g console_setting.UptimeKumaGroup) bool { return monitorGroupID(g) == target.GroupId })
	if index < 0 {
		return MonitorOptions{}, ErrMonitorConflict
	}
	g := snap.Groups[index]
	if g.ProbeType != "" && g.ProbeType != "auto" && g.ProbeType != target.ProbeType {
		return MonitorOptions{}, ErrMonitorConflict
	}
	routes, err := adtyProbeRoutes(tx, snap.Groups[index:index+1], true)
	if err != nil {
		return MonitorOptions{}, err
	}
	route, ok := routes[target.GroupId]
	if !ok || route.Model != target.ModelName || route.Channel.Id != channel.Id || route.Revision != target.RouteRevision {
		return MonitorOptions{}, ErrMonitorConflict
	}
	// A direct status edit can change only the channel row, without the
	// normal ability rewrite. Fence otherwise invisible changes while in flight.
	// Ordinary accounting and measurement writes do not change the route.
	if target.ChannelWrite != "" && target.ChannelWrite != route.ChannelWrite &&
		channel.UsedQuota == route.Channel.UsedQuota && channel.TestTime == route.Channel.TestTime &&
		channel.ResponseTime == route.Channel.ResponseTime && channel.BalanceUpdatedTime == route.Channel.BalanceUpdatedTime && channel.Balance == route.Channel.Balance {
		return MonitorOptions{}, ErrMonitorConflict
	}
	return snap, nil
}

// The per-run journal exists only until the controller's replay receipt is
// committed. A crash may leave a reserved request uncertain, never safe to resend.
type AdtyModelProbeResult struct {
	GroupID string `json:"groupId"`
	Model   string `json:"model"`
	Sent    bool   `json:"sent"`
	Status  string `json:"status"`
}

type AdtyProbeJournal struct {
	Results   []AdtyModelProbeResult `json:"results"`
	CheckedAt int64                  `json:"checked_at"`
	Finished  bool                   `json:"finished"`
}

func ProbeJournalKey(runID string) string { return AdtyStoreOptionPrefix + "model_probe_run." + runID }

func recordProbeAttempt(tx *gorm.DB, target AdtyModelProbe, status string) error {
	if target.RunID == "" {
		return nil
	}
	key := ProbeJournalKey(target.RunID)
	var journal AdtyProbeJournal
	found, err := ReadOptionStoreJSONForUpdate(tx, key, &journal)
	if err != nil {
		return err
	}
	if !found || journal.Finished {
		return ErrMonitorConflict
	}
	for i := range journal.Results {
		r := &journal.Results[i]
		if r.GroupID != target.GroupId || r.Model != target.ModelName {
			continue
		}
		if status == "unconfirmed" && r.Sent {
			return ErrMonitorConflict
		}
		r.Sent, r.Status = true, status
		journal.CheckedAt = time.Now().Unix()
		return WriteOptionStoreJSON(tx, key, journal)
	}
	return ErrMonitorConflict
}

// PublishAdtyModelProbe discards late replies if the route no longer matches.
func PublishAdtyModelProbe(db *gorm.DB, version string, row *AdtyModelProbe, channel *Channel) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if _, err := lockAdtyProbeTarget(tx, version, *row, channel); err != nil {
			return err
		}
		status := "down"
		if row.Status == AdtyModelProbeStatusUp {
			status = "up"
		}
		if err := recordProbeAttempt(tx, *row, status); err != nil {
			return err
		}
		return InsertAdtyModelProbe(row)
	})
}

func (s MonitorOptions) ProbeInterval(kind string) (time.Duration, error) {
	key := "console_setting.model_probe_interval_minutes"
	if kind == "image" {
		key = "console_setting.image_probe_interval_minutes"
	}
	raw := s.Values[key]
	if err := console_setting.ValidateConsoleSettings(raw, key); err != nil {
		return 0, err
	}
	minutes, err := strconv.Atoi(raw)
	return time.Duration(minutes) * time.Minute, err
}

// A missing row is the first run. An existing blank, null or corrupt ledger
// is never a free first run, even after a process restart.
func readProbeDispatch(tx *gorm.DB, lock bool) (map[string]int64, error) {
	raw, found, err := readOption(tx, adtyProbeDispatchKey, lock)
	if err != nil {
		return nil, err
	}
	last := make(map[string]int64)
	if !found {
		return last, nil
	}
	if err := common.UnmarshalJsonStr(raw, &last); err != nil || len(last) == 0 {
		return nil, errors.New("invalid model probe dispatch state")
	}
	for _, at := range last {
		if at <= 0 {
			return nil, errors.New("invalid model probe dispatch time")
		}
	}
	return last, nil
}

// Check the shared ledger and the complete version after preparing every
// request. Concurrent changes are checked again by each reservation.
func PreflightAdtyModelProbes(db *gorm.DB, version string) error {
	snap, err := ReadMonitorOptions(db)
	if err != nil {
		return err
	}
	if snap.Version != version {
		return ErrMonitorConflict
	}
	_, err = readProbeDispatch(db, false)
	return err
}

// ReserveAdtyModelProbe commits before HTTP so cancellation, lost history and
// restarts cannot erase a paid attempt.
func ReserveAdtyModelProbe(db *gorm.DB, version string, target AdtyModelProbe, channel *Channel, scheduled bool) (bool, error) {
	reserved := false
	err := db.Transaction(func(tx *gorm.DB) error {
		snap, err := lockAdtyProbeTarget(tx, version, target, channel)
		if err != nil {
			return err
		}
		interval, err := snap.ProbeInterval(target.ProbeType)
		if err != nil {
			return err
		}
		// lockAdtyProbeTarget already holds the common monitor anchor, including
		// while the dispatch row is being initialized for the first time.
		last, err := readProbeDispatch(tx, true)
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Raw("SELECT (EXTRACT(EPOCH FROM clock_timestamp()) * 1000)::bigint").Scan(&now).Error; err != nil {
				return err
			}
		}
		key := target.GroupId + "\x00" + target.ModelName + "\x00" + target.ProbeType
		if scheduled && now-last[key] < interval.Milliseconds() {
			return nil
		}
		for k, at := range last {
			if now-at >= console_setting.MaxImageProbeIntervalMinutes*time.Minute.Milliseconds() {
				delete(last, k)
			}
		}
		last[key] = now
		if err := WriteOptionStoreJSON(tx, adtyProbeDispatchKey, last); err != nil {
			return err
		}
		if err := recordProbeAttempt(tx, target, "unconfirmed"); err != nil {
			return err
		}
		reserved = true
		return nil
	})
	return reserved && err == nil, err
}

func monitorGroupID(g console_setting.UptimeKumaGroup) string {
	if g.GroupID != "" {
		return g.GroupID
	}
	return g.CategoryName
}

func validateMonitorReferences(before, after MonitorOptions) error {
	previous := make(map[string]console_setting.UptimeKumaGroup)
	for _, g := range before.Groups {
		if g.MonitorMode == "official" || g.MonitorMode == "hybrid" {
			previous[monitorGroupID(g)] = g
		}
	}
	catalog := make(map[string]console_setting.OfficialSource)
	for _, src := range after.Sources {
		catalog[src.ID] = src
	}
	for _, g := range after.Groups {
		if g.MonitorMode != "official" && g.MonitorMode != "hybrid" {
			continue
		}
		src, ok := catalog[g.SourceID]
		if !ok {
			return common.NewMessage("A monitoring group still references a missing official source")
		}
		old, exists := previous[monitorGroupID(g)]
		// Stopping a source or group must remain possible. Resuming a group,
		// or assigning the source to another group, creates a new binding.
		retained := exists && old.SourceID == g.SourceID && (old.IsEnabled() || !g.IsEnabled())
		if retained && (!g.IsEnabled() || !src.Enabled) {
			continue
		}
		if !src.Enabled {
			return common.NewMessage("This official source is disabled.")
		}
		if src.RequiresRegion() && strings.TrimSpace(src.Region) == "" {
			return common.NewMessage("Set a region on this source before binding it.")
		}
	}
	return nil
}
