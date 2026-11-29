package model

import (
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AdtyInboxScopeRead  = "read"
	AdtyInboxScopeHide  = "hide"
	AdtyInboxScopeBadge = "badge"
)

// AdtyUserInboxState unifies per-user inbox read receipts, hidden items, and
// sidebar badge seen timestamps into one composite-keyed state table.
type AdtyUserInboxState struct {
	UserId    int    `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	Scope     string `json:"scope" gorm:"primaryKey;type:varchar(16)"`
	SiteId    int    `json:"site_id" gorm:"primaryKey;autoIncrement:false"`
	ItemKey   string `json:"item_key" gorm:"primaryKey;type:varchar(128)"`
	SeenAt    int64  `json:"seen_at" gorm:"not null;default:0"`
	CreatedAt int64  `json:"created_at" gorm:"autoCreateTime"`
}

func (AdtyUserInboxState) TableName() string { return "adty_user_inbox_states" }

func GetAdtyBadgeSeenMap(userID int) (map[string]int64, error) {
	result := map[string]int64{}
	if userID <= 0 || DB == nil {
		return result, nil
	}
	hasTable, err := AdtyTableExists(DB, &AdtyUserInboxState{})
	if err != nil {
		return nil, err
	}
	if !hasTable {
		return result, nil
	}
	var rows []AdtyUserInboxState
	if err := DB.Where("user_id = ? AND scope = ? AND site_id = 0", userID, AdtyInboxScopeBadge).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		result[row.ItemKey] = row.SeenAt
	}
	return result, nil
}

func MarkAdtyBadgeSeen(userID int, keys []string, seenAt int64) error {
	if userID <= 0 || len(keys) == 0 || DB == nil {
		return nil
	}
	rows := make([]AdtyUserInboxState, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, raw := range keys {
		key := strings.TrimSpace(raw)
		if key == "" || len(key) > 64 {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		rows = append(rows, AdtyUserInboxState{
			UserId:  userID,
			Scope:   AdtyInboxScopeBadge,
			SiteId:  0,
			ItemKey: key,
			SeenAt:  seenAt,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return DB.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}, {Name: "scope"}, {Name: "site_id"}, {Name: "item_key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"seen_at": gorm.Expr("CASE WHEN adty_user_inbox_states.seen_at < ? THEN ? ELSE adty_user_inbox_states.seen_at END", seenAt, seenAt),
		}),
	}).Create(&rows).Error
}
