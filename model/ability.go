package model

import (
	"errors"
	"sort"
	"strings"
	"sync"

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
	Priority  *int64  `json:"priority" gorm:"bigint;default:0;index"`
	Weight    uint    `json:"weight" gorm:"default:0;index"`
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
	retry int,
	filters []dto.ChannelFilter,
) (*Channel, error) {
	return SelectChannelFromDB(group, model, ChannelSelectOptions{
		Retry:   retry,
		Filters: filters,
	})
}

func SelectChannelFromDB(
	group string,
	model string,
	opts ChannelSelectOptions,
) (*Channel, error) {
	var abilities []Ability
	err := DB.Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true).Order("priority DESC, weight DESC").Find(&abilities).Error
	if err != nil {
		return nil, err
	}
	abilities = filterAbilitiesByConstraints(abilities, model, opts.Filters)
	// Like the memory cache, retry with the routing name (for example without
	// @ modifiers) when no channel serves the exact name.
	if normalized := ratio_setting.RoutingMatchModelName(model); len(abilities) == 0 && normalized != "" && normalized != model {
		err = DB.Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, normalized, true).Order("priority DESC, weight DESC").Find(&abilities).Error
		if err != nil {
			return nil, err
		}
		abilities = filterAbilitiesByConstraints(abilities, model, opts.Filters)
	}
	if len(opts.ExcludeIDs) > 0 && len(abilities) > 0 {
		remaining := make([]Ability, 0, len(abilities))
		for _, ability := range abilities {
			if _, excluded := opts.ExcludeIDs[ability.ChannelId]; !excluded {
				remaining = append(remaining, ability)
			}
		}
		abilities = remaining
	}
	if len(opts.CoolingIDs) > 0 && len(abilities) > 1 {
		healthy := make([]Ability, 0, len(abilities))
		for _, ability := range abilities {
			if _, cooling := opts.CoolingIDs[ability.ChannelId]; !cooling {
				healthy = append(healthy, ability)
			}
		}
		if len(healthy) > 0 {
			abilities = healthy
		}
	}
	if len(abilities) > 0 {
		priorities := make([]int64, 0)
		seen := make(map[int64]bool)
		for _, ability := range abilities {
			priority := int64(0)
			if ability.Priority != nil {
				priority = *ability.Priority
			}
			if !seen[priority] {
				seen[priority] = true
				priorities = append(priorities, priority)
			}
		}
		sort.Slice(priorities, func(i, j int) bool { return priorities[i] > priorities[j] })
		tierIdx := max(opts.Retry, 0)
		if opts.PreferMaxWeight || len(opts.ExcludeIDs) > 0 {
			tierIdx = 0
		}
		if tierIdx >= len(priorities) {
			tierIdx = len(priorities) - 1
		}
		targetPriority := priorities[tierIdx]
		abilities = lo.Filter(abilities, func(ability Ability, _ int) bool {
			return ability.Priority == nil && targetPriority == 0 || ability.Priority != nil && *ability.Priority == targetPriority
		})
	}
	channel := Channel{}
	if len(abilities) > 0 {
		if opts.PreferMaxWeight {
			var maxWeight uint
			top := make([]Ability, 0, len(abilities))
			for i, ability := range abilities {
				if i == 0 || ability.Weight > maxWeight {
					maxWeight = ability.Weight
					top = append(top[:0], ability)
				} else if ability.Weight == maxWeight {
					top = append(top, ability)
				}
			}
			picked := top[0]
			if len(top) > 1 {
				picked = top[common.GetRandomInt(len(top))]
			}
			channel.Id = picked.ChannelId
		} else {
			// Randomly choose one
			weightSum := uint(0)
			for _, ability_ := range abilities {
				weightSum += ability_.Weight + 10
			}
			// Randomly choose one
			weight := common.GetRandomInt(int(weightSum))
			for _, ability_ := range abilities {
				weight -= int(ability_.Weight) + 10
				//log.Printf("weight: %d, ability weight: %d", weight, *ability_.Weight)
				if weight <= 0 {
					channel.Id = ability_.ChannelId
					break
				}
			}
		}
	} else {
		return nil, nil
	}
	err = DB.First(&channel, "id = ?", channel.Id).Error
	if err == nil && channel.Status != common.ChannelStatusEnabled {
		return nil, nil
	}
	return &channel, err
}

// filterAbilitiesByConstraints applies the same ChannelSatisfiesFilters
// predicate used by the memory-cache path. A failed lookup cannot authorize a
// channel, including while a revoked cache is falling back to the database.
func filterAbilitiesByConstraints(abilities []Ability, modelName string, filters []dto.ChannelFilter) []Ability {
	if len(abilities) == 0 {
		return nil
	}

	channelIds := make([]int, 0, len(abilities))
	seen := make(map[int]struct{}, len(abilities))
	for _, ability := range abilities {
		if _, ok := seen[ability.ChannelId]; ok {
			continue
		}
		seen[ability.ChannelId] = struct{}{}
		channelIds = append(channelIds, ability.ChannelId)
	}

	var channels []*Channel
	if err := DB.Where("id IN ?", channelIds).Find(&channels).Error; err != nil {
		return nil
	}

	channelsByID := make(map[int]*Channel, len(channels))
	for _, channel := range channels {
		channelsByID[channel.Id] = channel
	}

	filtered := make([]Ability, 0, len(abilities))
	for _, ability := range abilities {
		channel := channelsByID[ability.ChannelId]
		if channel == nil || channel.Status != common.ChannelStatusEnabled {
			continue
		}
		if ok, _ := ChannelSatisfiesFilters(channel, modelName, filters); ok {
			filtered = append(filtered, ability)
		}
	}
	return filtered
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
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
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
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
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

func updateAbilityByChannelIDs(tx *gorm.DB, channelIDs []int, newTag *string, priority *int64, weight *uint) error {
	if len(channelIDs) == 0 {
		return nil
	}
	updates := map[string]any{}
	if newTag != nil {
		updates["tag"] = *newTag
	}
	if priority != nil {
		updates["priority"] = *priority
	}
	if weight != nil {
		updates["weight"] = *weight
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
		var successCount, failCount int
		err := DB.Connection(func(conn *gorm.DB) error {
			var acquired bool
			if err := conn.Raw("SELECT pg_try_advisory_lock(hashtext('adty:channel:fix_ability'))").Scan(&acquired).Error; err != nil {
				return err
			}
			if !acquired {
				return common.NewMessage("A repair task is already running. Please try again later")
			}
			defer func() {
				_ = conn.Exec("SELECT pg_advisory_unlock(hashtext('adty:channel:fix_ability'))").Error
			}()
			var runErr error
			successCount, failCount, runErr = runRepair()
			return runErr
		})
		return successCount, failCount, err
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
