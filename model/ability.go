package model

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Ability struct {
	Group     string  `json:"group" gorm:"type:varchar(64);primaryKey;autoIncrement:false"`
	Model     string  `json:"model" gorm:"type:varchar(255);primaryKey;autoIncrement:false"`
	ChannelId int     `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
	Enabled   bool    `json:"enabled"`
	Tag       *string `json:"tag" gorm:"index"`
}

type AbilityWithChannel struct {
	Ability
	ChannelType int `json:"channel_type"`
}

func GetAllEnableAbilityWithChannels() ([]AbilityWithChannel, error) {
	var abilities []AbilityWithChannel
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type").
		Joins("left join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ?", true).
		Scan(&abilities).Error
	return abilities, err
}

// CachedModelAssignment uses the same generation as channel selection. A
// disabled assignment is still a valid target for outage reporting.
func CachedModelAssignment(group, name string) (assigned, known bool) {
	snap := loadChannelCacheSnapshot()
	if !common.MemoryCacheEnabled || snap == nil || snap.invalid || snap.assignedModels == nil {
		return false, false
	}
	names := snap.assignedModels[group]
	return names[name] || names[ratio_setting.RoutingMatchModelName(name)], true
}

func GroupModelAssigned(db *gorm.DB, group, name string) (bool, error) {
	names := []string{name}
	if normalized := ratio_setting.RoutingMatchModelName(name); normalized != "" && normalized != name {
		names = append(names, normalized)
	}
	var row Ability
	result := db.Select("channel_id").Where(commonGroupCol+" = ? AND model IN ?", group, names).Limit(1).Find(&row)
	return result.RowsAffected > 0, result.Error
}

func GetGroupEnabledModels(group string) []string {
	var models []string
	// Find distinct models
	DB.Table("abilities").Where(commonGroupCol+" = ? and enabled = ?", group, true).Distinct("model").Pluck("model", &models)
	return models
}

// GetGroupsEnabledModels returns distinct enabled model names across all given
// groups in a single query.
func GetGroupsEnabledModels(groups []string) []string {
	if len(groups) == 0 || DB == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(groups))
	clean := make([]string, 0, len(groups))
	for _, g := range groups {
		g = strings.TrimSpace(g)
		if g == "" {
			continue
		}
		if _, dup := seen[g]; dup {
			continue
		}
		seen[g] = struct{}{}
		clean = append(clean, g)
	}
	if len(clean) == 0 {
		return nil
	}
	var models []string
	DB.Table("abilities").Where(commonGroupCol+" IN ? and enabled = ?", clean, true).Distinct("model").Pluck("model", &models)
	return models
}

func GetEnabledModels() ([]string, error) {
	var models []string
	err := DB.Table("abilities").Where("enabled = ?", true).Distinct("model").Pluck("model", &models).Error
	return models, err
}

func GetChannel(
	group string,
	model string,
	_ int,
	filters []dto.ChannelFilter,
) (*Channel, error) {
	return SelectChannelFromDB(group, model, ChannelSelectOptions{
		Filters: filters,
	})
}

func SelectChannelFromDB(group string, modelName string, opts ChannelSelectOptions) (*Channel, error) {
	channels, err := SelectSatisfiedChannelsFromDB(group, modelName, opts.Filters)
	if err != nil {
		return nil, err
	}
	return selectFirstAvailableChannel(channels, opts), nil
}

func SelectSatisfiedChannelsFromDB(group string, modelName string, filters []dto.ChannelFilter) ([]*Channel, error) {
	if DB == nil {
		return nil, nil
	}
	modelNames := []string{modelName}
	if normalized := ratio_setting.RoutingMatchModelName(modelName); normalized != "" && normalized != modelName {
		modelNames = append(modelNames, normalized)
	}
	for _, candidateModel := range modelNames {
		var abilities []Ability
		if err := DB.Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, candidateModel, true).
			Order("channel_id ASC").Find(&abilities).Error; err != nil {
			return nil, err
		}
		if len(abilities) == 0 {
			continue
		}
		channelIDs := make([]int, 0, len(abilities))
		seenIDs := make(map[int]struct{}, len(abilities))
		for _, ability := range abilities {
			if _, seen := seenIDs[ability.ChannelId]; seen {
				continue
			}
			seenIDs[ability.ChannelId] = struct{}{}
			channelIDs = append(channelIDs, ability.ChannelId)
		}
		var channels []*Channel
		if err := DB.Where("id IN ?", channelIDs).Find(&channels).Error; err != nil {
			return nil, err
		}
		channelsByID := make(map[int]*Channel, len(channels))
		for _, channel := range channels {
			channelsByID[channel.Id] = channel
		}

		eligible := make([]*Channel, 0, len(channelIDs))
		for _, channelID := range channelIDs {
			channel := channelsByID[channelID]
			if channel == nil || channel.Status != common.ChannelStatusEnabled || channel.ValidateRoutingConfiguration() != nil {
				continue
			}
			if ok, _ := ChannelSatisfiesFilters(channel, modelName, filters); !ok {
				continue
			}
			eligible = append(eligible, channel)
		}
		if len(eligible) > 0 {
			return orderChannelsBySupplyCost(eligible), nil
		}
	}
	return nil, nil
}

func (channel *Channel) AddAbilities(tx *gorm.DB) error {
	models_ := channel.GetModels()
	groups_ := channel.GetGroups()
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		if model == "" {
			continue
		}
		for _, group := range groups_ {
			group = strings.TrimSpace(group)
			if group == "" {
				continue
			}
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}
	if len(abilities) == 0 {
		return nil
	}
	// choose DB or provided tx
	useDB := DB
	if tx != nil {
		useDB = tx
	}
	for _, chunk := range lo.Chunk(abilities, 50) {
		err := useDB.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
		if err != nil {
			return err
		}
	}
	return nil
}

// UpdateAbilities updates abilities of this channel.
// Make sure the channel is completed before calling this function.
func (channel *Channel) UpdateAbilities(tx *gorm.DB) error {
	if tx == nil {
		return DB.Transaction(func(tx *gorm.DB) error {
			return channel.updateAbilitiesTx(tx)
		})
	}
	return channel.updateAbilitiesTx(tx)
}

func (channel *Channel) updateAbilitiesTx(tx *gorm.DB) error {
	// First delete all abilities of this channel
	if err := tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error; err != nil {
		return err
	}

	// Then add new abilities
	models_ := channel.GetModels()
	groups_ := channel.GetGroups()
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		if model == "" {
			continue
		}
		for _, group := range groups_ {
			group = strings.TrimSpace(group)
			if group == "" {
				continue
			}
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}

	if len(abilities) > 0 {
		for _, chunk := range lo.Chunk(abilities, 50) {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func updateAbilityByChannelIDs(tx *gorm.DB, channelIDs []int, newTag *string) error {
	if len(channelIDs) == 0 {
		return nil
	}
	updates := map[string]any{}
	if newTag != nil {
		updates["tag"] = *newTag
	}
	if len(updates) == 0 {
		return nil
	}
	if tx == nil {
		tx = DB
	}
	return tx.Model(&Ability{}).Where("channel_id IN ?", channelIDs).Updates(updates).Error
}

var fixLock = sync.Mutex{}

func FixAbility() (int, int, error) {
	lock := fixLock.TryLock()
	if !lock {
		return 0, 0, common.NewMessage("A repair task is already running. Please try again later")
	}
	defer fixLock.Unlock()

	runRepair := func() (int, int, error) {
		var channelIDs []int
		if err := DB.Model(&Channel{}).Order("id ASC").Pluck("id", &channelIDs).Error; err != nil {
			return 0, 0, err
		}
		defer func() { _ = RefreshChannelCache() }()
		successCount := 0
		failCount := 0
		// R7-P2-01: Lock and re-read each fresh Channel inside its own transaction so
		// concurrent disable/edit/group-migration commits are never overwritten by a stale snapshot.
		for _, channelID := range channelIDs {
			err := DB.Transaction(func(tx *gorm.DB) error {
				var fresh Channel
				if err := lockForUpdate(tx).First(&fresh, "id = ?", channelID).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return tx.Where("channel_id = ?", channelID).Delete(&Ability{}).Error
					}
					return err
				}
				return fresh.UpdateAbilities(tx)
			})
			if err != nil {
				common.SysLog(common.LogText("Add abilities for channel %d failed: %s", channelID, err.Error()))
				failCount++
				continue
			}
			successCount++
		}
		if err := deleteAbilitiesForMissingChannels(); err != nil {
			return successCount, failCount, err
		}
		return successCount, failCount, nil
	}

	if DB.Dialector != nil && DB.Dialector.Name() == "postgres" {
		sqlDB, dbErr := DB.DB()
		if dbErr != nil {
			return 0, 0, dbErr
		}
		lockCtx, lockCancel := context.WithTimeout(context.Background(), 15*time.Second)
		conn, connErr := sqlDB.Conn(lockCtx)
		if connErr != nil {
			lockCancel()
			return 0, 0, connErr
		}
		var acquired bool
		lockErr := conn.QueryRowContext(lockCtx, "SELECT pg_try_advisory_lock(hashtext('adty:channel:fix_ability'))").Scan(&acquired)
		lockCancel()
		if lockErr != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			_ = conn.Close()
			return 0, 0, lockErr
		}
		if !acquired {
			_ = conn.Close()
			return 0, 0, common.NewMessage("A repair task is already running. Please try again later")
		}
		defer func() {
			unlockCtx, unlockCancel := context.WithTimeout(context.Background(), 5*time.Second)
			var unlocked bool
			unlockErr := conn.QueryRowContext(unlockCtx, "SELECT pg_advisory_unlock(hashtext('adty:channel:fix_ability'))").Scan(&unlocked)
			unlockCancel()
			if unlockErr != nil || !unlocked {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
			_ = conn.Close()
		}()
		return runRepair()
	}

	return runRepair()
}

// deleteAbilitiesForMissingChannels removes only orphan ability rows whose
// channel_id no longer exists in channels, using NOT EXISTS so channels
// concurrently created while FixAbility was running are never wiped.
func deleteAbilitiesForMissingChannels() error {
	return DB.Where("NOT EXISTS (SELECT 1 FROM channels WHERE channels.id = abilities.channel_id)").
		Delete(&Ability{}).Error
}
