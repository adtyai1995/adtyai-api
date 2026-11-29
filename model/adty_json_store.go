package model

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

// AdtyStoreOptionPrefix marks structured JSON rows persisted inside the options
// table for low-cardinality configuration and state. Keys with this prefix are
// excluded from generic option APIs and OptionMap broadcasts.
const AdtyStoreOptionPrefix = "adty_store."

func adtyStoreDB(db *gorm.DB) *gorm.DB {
	if db != nil {
		return db
	}
	return DB
}

// ReadOptionStoreRaw reads an adty_store.* row directly from the options table.
func ReadOptionStoreRaw(db *gorm.DB, key string, lock bool) (string, bool, error) {
	conn := adtyStoreDB(db)
	if conn == nil {
		return "", false, errors.New("database is not ready")
	}
	return readOption(conn, key, lock)
}

// ReadOptionStoreJSON reads and decodes a JSON payload stored in the options table.
func ReadOptionStoreJSON[T any](db *gorm.DB, key string, dest *T) (bool, error) {
	raw, found, err := ReadOptionStoreRaw(db, key, false)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return false, err
	}
	if err := common.Unmarshal([]byte(raw), dest); err != nil {
		return false, err
	}
	return true, nil
}

// LockOptionStoreRow ensures the option key exists (with empty placeholder if absent)
// and locks the row FOR UPDATE inside tx, returning the existing value and whether it
// had non-empty content.
func LockOptionStoreRow(tx *gorm.DB, key string) (string, bool, error) {
	conn := adtyStoreDB(tx)
	if conn == nil {
		return "", false, errors.New("database is not ready")
	}
	raw, found, err := readOption(conn, key, true)
	if err != nil {
		return "", false, err
	}
	if found {
		return raw, strings.TrimSpace(raw) != "", nil
	}
	if err := conn.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoNothing: true,
	}).Create(&Option{Key: key, Value: ""}).Error; err != nil {
		return "", false, err
	}
	raw, found, err = readOption(conn, key, true)
	if err != nil {
		return "", false, err
	}
	return raw, found && strings.TrimSpace(raw) != "", nil
}

// ReadOptionStoreJSONForUpdate locks the option key row FOR UPDATE inside tx and
// decodes its JSON value if present and non-empty.
func ReadOptionStoreJSONForUpdate[T any](tx *gorm.DB, key string, dest *T) (bool, error) {
	raw, hasVal, err := LockOptionStoreRow(tx, key)
	if err != nil || !hasVal {
		return false, err
	}
	if err := common.Unmarshal([]byte(raw), dest); err != nil {
		return false, err
	}
	return true, nil
}

// WriteOptionStoreRaw atomically upserts a raw string value into the options table.
func WriteOptionStoreRaw(db *gorm.DB, key string, raw string) error {
	conn := adtyStoreDB(db)
	if conn == nil {
		return errors.New("database is not ready")
	}
	return conn.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&Option{Key: key, Value: raw}).Error
}

// WriteOptionStoreJSON marshals val and atomically upserts it into the options table.
func WriteOptionStoreJSON(db *gorm.DB, key string, val any) error {
	encoded, err := common.Marshal(val)
	if err != nil {
		return err
	}
	return WriteOptionStoreRaw(db, key, string(encoded))
}

// InsertOptionStoreRawIfAbsent inserts key/raw only when key does not already exist
// or has an empty value. Returns true if a new row was inserted.
func InsertOptionStoreRawIfAbsent(db *gorm.DB, key string, raw string) (bool, error) {
	conn := adtyStoreDB(db)
	if conn == nil {
		return false, errors.New("database is not ready")
	}
	res := conn.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoNothing: true,
	}).Create(&Option{Key: key, Value: raw})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// InsertOptionStoreJSONIfAbsent marshals val and inserts it only if key is absent.
func InsertOptionStoreJSONIfAbsent(db *gorm.DB, key string, val any) (bool, error) {
	encoded, err := common.Marshal(val)
	if err != nil {
		return false, err
	}
	return InsertOptionStoreRawIfAbsent(db, key, string(encoded))
}

// DeleteOptionStoreKey removes a key from the options table.
func DeleteOptionStoreKey(db *gorm.DB, key string) error {
	conn := adtyStoreDB(db)
	if conn == nil {
		return errors.New("database is not ready")
	}
	return conn.Where(conn.Statement.Quote("key")+" = ?", key).Delete(&Option{}).Error
}

// ListOptionStorePrefix loads all options matching prefix (ordered by key).
func ListOptionStorePrefix(db *gorm.DB, prefix string) ([]Option, error) {
	conn := adtyStoreDB(db)
	if conn == nil {
		return nil, errors.New("database is not ready")
	}
	var rows []Option
	err := conn.Where(conn.Statement.Quote("key")+" LIKE ?", prefix+"%").
		Order(conn.Statement.Quote("key") + " ASC").
		Find(&rows).Error
	return rows, err
}

// AdtyJSONSlice persists a Go slice in a PostgreSQL JSONB column (and TEXT in
// offline SQLite unit tests). Value() always returns a string (never []byte) so
// PostgreSQL simple protocol does not encode it as bytea (SQLSTATE 22P02).
type AdtyJSONSlice[T any] []T

func (s AdtyJSONSlice[T]) Value() (driver.Value, error) {
	if len(s) == 0 {
		return "[]", nil
	}
	b, err := common.Marshal([]T(s))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

func (s *AdtyJSONSlice[T]) Scan(value any) error {
	if value == nil {
		*s = nil
		return nil
	}
	var raw string
	switch v := value.(type) {
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return fmt.Errorf("AdtyJSONSlice.Scan: unsupported type %T", value)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		*s = nil
		return nil
	}
	var out []T
	if err := common.Unmarshal([]byte(trimmed), &out); err != nil {
		return err
	}
	*s = AdtyJSONSlice[T](out)
	return nil
}

func (AdtyJSONSlice[T]) GormDataType() string {
	return "jsonb"
}

func (AdtyJSONSlice[T]) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == "postgres" {
		return "jsonb"
	}
	return "text"
}

// AdtyJSONObject persists a Go struct/pointer payload in a PostgreSQL JSONB column
// (TEXT in SQLite unit tests). A zero/nil pointer encodes as SQL NULL or "{}" cleanly.
type AdtyJSONObject[T any] struct {
	Data *T
}

func (o AdtyJSONObject[T]) Value() (driver.Value, error) {
	if o.Data == nil {
		return nil, nil
	}
	b, err := common.Marshal(o.Data)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

func (o *AdtyJSONObject[T]) Scan(value any) error {
	if value == nil {
		o.Data = nil
		return nil
	}
	var raw string
	switch v := value.(type) {
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return fmt.Errorf("AdtyJSONObject.Scan: unsupported type %T", value)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		o.Data = nil
		return nil
	}
	var out T
	if err := common.Unmarshal([]byte(trimmed), &out); err != nil {
		return err
	}
	o.Data = &out
	return nil
}

func (AdtyJSONObject[T]) GormDataType() string {
	return "jsonb"
}

func (AdtyJSONObject[T]) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == "postgres" {
		return "jsonb"
	}
	return "text"
}
