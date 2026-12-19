package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ChannelSortOptions struct {
	SortBy    string
	SortOrder string
	IDSort    bool
}

var channelSortColumns = map[string]string{
	"id":                     "id",
	"name":                   "name",
	"balance":                "balance",
	"response_time":          "response_time",
	"test_time":              "test_time",
	"supply_cost_multiplier": "supply_cost_multiplier",
}

func NewChannelSortOptions(sortBy string, sortOrder string, idSort bool) ChannelSortOptions {
	normalizedSortBy := strings.ToLower(strings.TrimSpace(sortBy))
	normalizedSortOrder := strings.ToLower(strings.TrimSpace(sortOrder))
	if _, ok := channelSortColumns[normalizedSortBy]; !ok {
		normalizedSortBy = ""
		normalizedSortOrder = ""
	} else if normalizedSortOrder != "asc" {
		normalizedSortOrder = "desc"
	}

	return ChannelSortOptions{
		SortBy:    normalizedSortBy,
		SortOrder: normalizedSortOrder,
		IDSort:    idSort,
	}
}

func (options ChannelSortOptions) Apply(query *gorm.DB) *gorm.DB {
	if columnName, ok := channelSortColumns[options.SortBy]; ok {
		if columnName == "supply_cost_multiplier" {
			// A missing cost is distinct from zero and always sorts last.
			query = query.Order("supply_cost_multiplier IS NULL ASC")
		}
		query = query.Order(clause.OrderByColumn{
			Column: clause.Column{Name: columnName},
			Desc:   options.SortOrder != "asc",
		})
		if columnName == "id" {
			return query
		}
	}
	return query.Order(clause.OrderByColumn{Column: clause.Column{Name: "id"}, Desc: true})
}

func resolveChannelSortOptions(idSort bool, sortOptions []ChannelSortOptions) ChannelSortOptions {
	if len(sortOptions) == 0 {
		return NewChannelSortOptions("", "", idSort)
	}
	options := sortOptions[0]
	options.IDSort = options.IDSort || idSort
	return options
}

func NormalizeChannelGroupFilter(group string) string {
	group = strings.TrimSpace(group)
	if group == "" || strings.EqualFold(group, "all") || strings.EqualFold(group, "null") {
		return ""
	}
	return group
}

func channelGroupFilterCondition() string {
	return `(',' || ` + commonGroupCol + ` || ',') LIKE ? ESCAPE '!'`
}

func channelGroupFilterPattern(group string) string {
	group = strings.NewReplacer(
		"!", "!!",
		"%", "!%",
		"_", "!_",
	).Replace(group)
	return "%," + group + ",%"
}

func ApplyChannelGroupFilter(query *gorm.DB, group string) *gorm.DB {
	group = NormalizeChannelGroupFilter(group)
	if group == "" {
		return query
	}
	return query.Where(channelGroupFilterCondition(), channelGroupFilterPattern(group))
}

func GetAllChannels(startIdx int, num int, selectAll bool, idSort bool, sortOptions ...ChannelSortOptions) ([]*Channel, error) {
	var channels []*Channel
	var err error
	order := resolveChannelSortOptions(idSort, sortOptions)
	if selectAll {
		err = order.Apply(DB).Find(&channels).Error
	} else {
		err = order.Apply(DB).Limit(num).Offset(startIdx).Omit("key").Find(&channels).Error
	}
	return channels, err
}

func GetChannelsByTag(tag string, idSort bool, selectAll bool, sortOptions ...ChannelSortOptions) ([]*Channel, error) {
	var channels []*Channel
	order := resolveChannelSortOptions(idSort, sortOptions)
	query := order.Apply(DB.Where("tag = ?", tag))
	if !selectAll {
		query = query.Omit("key")
	}
	err := query.Find(&channels).Error
	return channels, err
}

func escapeChannelLikePattern(raw string) string {
	return "%" + strings.NewReplacer(
		"!", "!!",
		"%", "!%",
		"_", "!_",
	).Replace(raw) + "%"
}

func ApplyChannelSearch(query *gorm.DB, keyword, model string) *gorm.DB {
	if keyword != "" {
		pattern := escapeChannelLikePattern(keyword)
		query = query.Where(`(id = ? OR name LIKE ? ESCAPE '!' OR base_url LIKE ? ESCAPE '!')`, common.String2Int(keyword), pattern, pattern)
	}
	if model != "" {
		query = query.Where(`models LIKE ? ESCAPE '!'`, escapeChannelLikePattern(model))
	}
	return query
}

func SearchChannels(keyword string, group string, model string, idSort bool, sortOptions ...ChannelSortOptions) ([]*Channel, error) {
	var channels []*Channel
	order := resolveChannelSortOptions(idSort, sortOptions)
	query := ApplyChannelGroupFilter(DB.Model(&Channel{}), group)
	query = ApplyChannelSearch(query, keyword, model)
	err := order.Apply(query).Omit("key").Find(&channels).Error
	return channels, err
}

// LockChannelSources reads only the fields needed to backfill missing sources.
// Lock in ID order so overlapping batches acquire rows in the same order.
func LockChannelSources(tx *gorm.DB, ids []int) ([]Channel, error) {
	var channels []Channel
	err := lockForUpdate(tx).Select("id", "type", "setting", "channel_source").Where("id IN ?", ids).Order("id").Find(&channels).Error
	return channels, err
}

// GetChannelById loads a channel directly from the database, bypassing the
// in-memory channel cache.
//
// WARNING: do NOT call this on request hot paths (middleware, distribution,
// relay submit/retry, polling). Every call is a synchronous DB query and will
// not see cache-only state. Use CacheGetChannel instead: it serves from the
// in-memory cache and falls back to this function automatically when
// MemoryCacheEnabled is false. Direct use is appropriate only where fresh DB
// state is required, e.g. admin CRUD, channel testing, or cache (re)building.
func GetChannelById(id int, selectAll bool) (*Channel, error) {
	channel := &Channel{Id: id}
	var err error = nil
	if selectAll {
		err = DB.First(channel, "id = ?", id).Error
	} else {
		err = DB.Omit("key").First(channel, "id = ?", id).Error
	}
	if err != nil {
		return nil, err
	}
	if selectAll {
		// The starting point of a multi-key action: see SaveMultiKeyManagement.
		channel.multiKeyBase = newMultiKeyManagementBase(channel.Key, channel.ChannelInfo)
	}
	return channel, nil
}

func GetPaginatedChannelTags(query *gorm.DB, offset int, limit int, sortOptions ...ChannelSortOptions) ([]*string, error) {
	// Page by tag, ordered by its lowest/highest matching value. Use only
	// allowlisted column names here, never a request value as SQL.
	order := resolveChannelSortOptions(false, sortOptions)
	orderExpr := "MAX(id) DESC"
	if column, ok := channelSortColumns[order.SortBy]; ok {
		if order.SortOrder == "asc" {
			orderExpr = "MIN(" + column + ") ASC NULLS LAST, MAX(id) DESC"
		} else if column != "id" {
			orderExpr = "MAX(" + column + ") DESC NULLS LAST, MAX(id) DESC"
		}
	}
	var tags []*string
	err := query.Where("tag IS NOT NULL AND tag != ''").Group("tag").
		Order(orderExpr).Offset(offset).Limit(limit).Pluck("tag", &tags).Error
	return tags, err
}

func SearchTags(keyword string, group string, model string, idSort bool) ([]*string, error) {
	query := ApplyChannelGroupFilter(DB.Model(&Channel{}), group)
	return GetPaginatedChannelTags(ApplyChannelSearch(query, keyword, model), 0, -1)
}

func GetChannelsByIds(ids []int) ([]*Channel, error) {
	var channels []*Channel
	err := DB.Where("id in (?)", ids).Find(&channels).Error
	return channels, err
}

// CountAllChannels returns total channels in DB
func CountAllChannels() (int64, error) {
	var total int64
	err := DB.Model(&Channel{}).Count(&total).Error
	return total, err
}

// CountAllTags returns number of non-empty distinct tags
func CountAllTags() (int64, error) {
	return CountChannelTags(DB.Model(&Channel{}))
}

func CountChannelTags(query *gorm.DB) (int64, error) {
	var total int64
	err := query.Where("tag is not null AND tag != ''").Distinct("tag").Count(&total).Error
	return total, err
}
