package model

import (
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	AdtyModelProbeStatusDown = 0
	AdtyModelProbeStatusUp   = 1

	adtyModelProbeMaxMessageBytes = 255
	adtyModelProbeMaxGroupBytes   = 64
	adtyModelProbeMaxModelBytes   = 128

	adtyModelProbeRedisZSetKey = "adty:model_probes:zset"
	adtyModelProbeRedisSeqKey  = "adty:model_probes:seq"
	adtyModelProbeRedisTTL     = 48 * time.Hour
	adtyModelProbeSeqTTL       = 30 * 24 * time.Hour
)

// AdtyModelProbe records one lightweight built-in connectivity probe for a
// (group_id, model_name) target. It stores no channel IDs, URLs, or secrets.
// Stored in Redis sorted set (or in-process TTL store when Redis is disabled).
type AdtyModelProbe struct {
	Id        int64   `json:"id"`
	GroupId   string  `json:"group_id"`
	ModelName string  `json:"model_name"`
	Status    int     `json:"status"`
	PingMs    float64 `json:"ping_ms"`
	Message   string  `json:"message"`
	CheckedAt int64   `json:"checked_at"`
}

var (
	adtyModelProbeMemMu   sync.Mutex
	adtyModelProbeMemByDB = map[*gorm.DB][]AdtyModelProbe{}
	adtyModelProbeMemSeq  atomic.Int64
)

// AdtyProbeModelsByGroup lists assigned model names even when every channel
// serving a model is temporarily disabled. It reads no upstream credentials.
func AdtyProbeModelsByGroup(db *gorm.DB) (map[string][]string, error) {
	var channels []Channel
	if err := db.Select(commonGroupCol, "models").Find(&channels).Error; err != nil {
		return nil, err
	}
	groups, err := ActiveAdtyGroupIDsTx(db, false)
	if err != nil {
		return nil, err
	}
	byGroup := make(map[string][]string)
	for id := range groups {
		byGroup[id] = []string{}
	}
	for _, ch := range channels {
		models := ch.GetModels()
		for _, groupID := range ch.GetGroups() {
			if _, active := groups[groupID]; !active {
				continue
			}
			for _, name := range models {
				if name = strings.TrimSpace(name); name != "" {
					byGroup[groupID] = append(byGroup[groupID], name)
				}
			}
		}
	}
	for groupID, names := range byGroup {
		slices.Sort(names)
		byGroup[groupID] = slices.Compact(names)
	}
	return byGroup, nil
}

func validateAdtyProbeModelAssignments(tx *gorm.DB, raw string) error {
	if err := console_setting.ValidateConsoleSettings(raw, "UptimeKumaGroups"); err != nil {
		return err
	}
	groups := console_setting.ParseUptimeKumaGroups(raw)
	if len(groups) == 0 {
		return nil
	}
	byGroup, err := AdtyProbeModelsByGroup(tx)
	if err != nil {
		return err
	}
	for _, group := range groups {
		groupID := group.GroupID
		if groupID == "" {
			groupID = group.CategoryName
		}
		for _, name := range append(group.Models, group.ProbeModel) {
			if name != "" && !slices.Contains(byGroup[groupID], name) {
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
	entry.GroupId = truncateUTF8Bytes(strings.TrimSpace(entry.GroupId), adtyModelProbeMaxGroupBytes)
	entry.ModelName = truncateUTF8Bytes(strings.TrimSpace(entry.ModelName), adtyModelProbeMaxModelBytes)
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

// LatestAdtyModelProbeCheckedAt returns the most recent probe timestamp, or 0 if none exist.
func LatestAdtyModelProbeCheckedAt() (int64, error) {
	if DB == nil {
		return 0, nil
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		zs, err := common.RDB.ZRevRangeWithScores(ctx, adtyModelProbeRedisZSetKey, 0, 0).Result()
		if err != nil {
			if errors.Is(err, redis.Nil) {
				return 0, nil
			}
			return 0, err
		}
		if len(zs) == 0 {
			return 0, nil
		}
		return int64(zs[0].Score), nil
	}
	adtyModelProbeMemMu.Lock()
	defer adtyModelProbeMemMu.Unlock()
	var latest int64
	for _, r := range adtyModelProbeMemByDB[DB] {
		if r.CheckedAt > latest {
			latest = r.CheckedAt
		}
	}
	return latest, nil
}
