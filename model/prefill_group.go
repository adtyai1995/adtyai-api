package model

import (
	"cmp"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const adtyStorePrefillGroupsKey = AdtyStoreOptionPrefix + "prefill_groups"

// JSONValue 基于 json.RawMessage 实现，支持从数据库的 []byte 和 string 两种类型读取
type JSONValue json.RawMessage

// Value 实现 driver.Valuer 接口，用于数据库写入
// 必须返回 string 而非 []byte:PG simple protocol 下 []byte 按 bytea 编码,
// 写 json 列会触发 SQLSTATE 22P02。
func (j JSONValue) Value() (driver.Value, error) {
	if j == nil {
		return nil, nil
	}
	return string(j), nil
}

// Scan 实现 sql.Scanner 接口，兼容不同驱动返回的类型
func (j *JSONValue) Scan(value any) error {
	switch v := value.(type) {
	case nil:
		*j = nil
		return nil
	case []byte:
		b := make([]byte, len(v))
		copy(b, v)
		*j = JSONValue(b)
		return nil
	case string:
		*j = JSONValue([]byte(v))
		return nil
	default:
		b, err := common.Marshal(v)
		if err != nil {
			return err
		}
		*j = JSONValue(b)
		return nil
	}
}

func (j JSONValue) MarshalJSON() ([]byte, error) {
	if j == nil {
		return []byte("null"), nil
	}
	return j, nil
}

func (j *JSONValue) UnmarshalJSON(data []byte) error {
	if data == nil {
		*j = nil
		return nil
	}
	b := make([]byte, len(data))
	copy(b, data)
	*j = JSONValue(b)
	return nil
}

type PrefillGroup struct {
	Id          int            `json:"id"`
	Name        string         `json:"name"`
	Type        string         `json:"type"`
	Items       JSONValue      `json:"items"`
	Description string         `json:"description,omitempty"`
	CreatedTime int64          `json:"created_time"`
	UpdatedTime int64          `json:"updated_time"`
	DeletedAt   gorm.DeletedAt `json:"-"`
}

type prefillGroupStore struct {
	NextID int            `json:"next_id"`
	Items  []PrefillGroup `json:"items"`
}

func loadPrefillGroupStore(db *gorm.DB, lock bool) (prefillGroupStore, error) {
	var store prefillGroupStore
	var err error
	if lock {
		_, err = ReadOptionStoreJSONForUpdate(db, adtyStorePrefillGroupsKey, &store)
	} else {
		_, err = ReadOptionStoreJSON(db, adtyStorePrefillGroupsKey, &store)
	}
	if err != nil {
		return prefillGroupStore{}, err
	}
	if store.NextID <= 0 {
		maxID := 0
		for _, item := range store.Items {
			if item.Id > maxID {
				maxID = item.Id
			}
		}
		if maxID >= math.MaxInt {
			return prefillGroupStore{}, errors.New("prefill group id exhausted")
		}
		store.NextID = maxID + 1
	}
	return store, nil
}

// Insert 新建组
func (g *PrefillGroup) Insert() error {
	now := common.GetTimestamp()
	g.CreatedTime = now
	g.UpdatedTime = now
	return DB.Transaction(func(tx *gorm.DB) error {
		store, err := loadPrefillGroupStore(tx, true)
		if err != nil {
			return err
		}
		nextID := store.NextID
		for _, item := range store.Items {
			if item.Name == g.Name {
				return gorm.ErrDuplicatedKey
			}
			if item.Id >= nextID {
				if item.Id >= math.MaxInt {
					return errors.New("prefill group id exhausted")
				}
				nextID = item.Id + 1
			}
		}
		if nextID <= 0 {
			nextID = 1
		}
		g.Id = nextID
		if nextID == math.MaxInt {
			store.NextID = math.MaxInt
		} else {
			store.NextID = nextID + 1
		}
		store.Items = append(store.Items, *g)
		return WriteOptionStoreJSON(tx, adtyStorePrefillGroupsKey, &store)
	})
}

// IsPrefillGroupNameDuplicated 检查组名称是否重复（排除自身 ID）
func IsPrefillGroupNameDuplicated(id int, name string) (bool, error) {
	if name == "" {
		return false, nil
	}
	store, err := loadPrefillGroupStore(DB, false)
	if err != nil {
		return false, err
	}
	for _, item := range store.Items {
		if item.Name == name && item.Id != id {
			return true, nil
		}
	}
	return false, nil
}

// Update 更新组。created_time 保持插入时的值；不存在的 id 不插入新行。
func (g *PrefillGroup) Update() error {
	if g.Id <= 0 {
		return gorm.ErrRecordNotFound
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		store, err := loadPrefillGroupStore(tx, true)
		if err != nil {
			return err
		}
		idx := -1
		for i, item := range store.Items {
			if item.Id == g.Id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return gorm.ErrRecordNotFound
		}
		for _, item := range store.Items {
			if item.Id != g.Id && item.Name == g.Name {
				return gorm.ErrDuplicatedKey
			}
		}
		g.CreatedTime = store.Items[idx].CreatedTime
		g.UpdatedTime = common.GetTimestamp()
		store.Items[idx].Name = g.Name
		store.Items[idx].Type = g.Type
		store.Items[idx].Items = g.Items
		store.Items[idx].Description = g.Description
		store.Items[idx].UpdatedTime = g.UpdatedTime
		return WriteOptionStoreJSON(tx, adtyStorePrefillGroupsKey, &store)
	})
}

// DeletePrefillGroupByID 根据 ID 删除组
func DeletePrefillGroupByID(id int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		store, err := loadPrefillGroupStore(tx, true)
		if err != nil {
			return err
		}
		next := make([]PrefillGroup, 0, len(store.Items))
		for _, item := range store.Items {
			if item.Id != id {
				next = append(next, item)
			}
		}
		store.Items = next
		return WriteOptionStoreJSON(tx, adtyStorePrefillGroupsKey, &store)
	})
}

// GetAllPrefillGroups 获取全部组，可按类型过滤（为空则返回全部）
func GetAllPrefillGroups(groupType string) ([]*PrefillGroup, error) {
	store, err := loadPrefillGroupStore(DB, false)
	if err != nil {
		return nil, err
	}
	filterType := strings.TrimSpace(groupType)
	groups := make([]*PrefillGroup, 0, len(store.Items))
	for i := range store.Items {
		item := store.Items[i]
		if filterType != "" && item.Type != filterType {
			continue
		}
		groups = append(groups, &item)
	}
	slices.SortStableFunc(groups, func(a, b *PrefillGroup) int {
		if a.CreatedTime > b.CreatedTime {
			return -1
		}
		if a.CreatedTime < b.CreatedTime {
			return 1
		}
		return cmp.Compare(b.Id, a.Id)
	})
	return groups, nil
}
