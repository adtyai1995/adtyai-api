package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
)

// ConfigManager 统一管理所有配置
type ConfigManager struct {
	configs map[string]any
	mutex   sync.RWMutex
}

var GlobalConfig = NewConfigManager()

// configDataMu coordinates field-level reads and writes of registered config
// structs for legacy call paths (model/option.go) that invoke
// ExportAllConfigs/UpdateConfigFromMap/WithWriteLock while already holding
// common.OptionMapRWMutex.Lock().
//
// Global strict lock order (no cycles):
//
//	common.OptionMapRWMutex -> ConfigManager.mutex -> configDataMu.
//
// Once model/option.go switches to ExportAllConfigsLocked,
// UpdateConfigFromMapLocked, and LoadToolPricesFromJSONStringLocked,
// configDataMu can be retired completely in favor of common.OptionMapRWMutex.
var configDataMu sync.RWMutex

// WithReadLock runs fn while holding a shared read lock over config struct data.
func WithReadLock(fn func()) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	configDataMu.RLock()
	defer configDataMu.RUnlock()
	fn()
}

// WithWriteLock runs fn while holding an exclusive write lock over config struct data.
// Note: callers that already hold common.OptionMapRWMutex must use WithWriteLockLocked.
func WithWriteLock(fn func()) {
	configDataMu.Lock()
	defer configDataMu.Unlock()
	fn()
}

// WithWriteLockLocked runs fn assuming the caller already holds common.OptionMapRWMutex.Lock().
func WithWriteLockLocked(fn func()) {
	configDataMu.Lock()
	defer configDataMu.Unlock()
	fn()
}

func configJSONFieldName(fieldType reflect.StructField) (string, bool) {
	tag := fieldType.Tag.Get("json")
	if tag == "-" {
		return "", false
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		return fieldType.Name, true
	}
	return name, true
}

func NewConfigManager() *ConfigManager {
	return &ConfigManager{
		configs: make(map[string]any),
	}
}

// Register 注册一个配置模块
func (cm *ConfigManager) Register(name string, config any) {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()
	cm.configs[name] = config
}

// Get 获取指定配置模块
func (cm *ConfigManager) Get(name string) any {
	cm.mutex.RLock()
	defer cm.mutex.RUnlock()
	return cm.configs[name]
}

// LoadFromDB 从数据库加载配置
func (cm *ConfigManager) LoadFromDB(options map[string]string) error {
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	cm.mutex.Lock()
	defer cm.mutex.Unlock()
	configDataMu.Lock()
	defer configDataMu.Unlock()

	for name, config := range cm.configs {
		prefix := name + "."
		configMap := make(map[string]string)

		// 收集属于此配置的所有选项
		for key, value := range options {
			if after, ok := strings.CutPrefix(key, prefix); ok {
				configKey := after
				configMap[configKey] = value
			}
		}

		// 如果找到配置项，则更新配置
		if len(configMap) > 0 {
			if err := updateConfigFromMap(config, configMap); err != nil {
				common.SysError(common.LogText("failed to update config %s: %s", name, err.Error()))
				continue
			}
		}
	}

	return nil
}

// SaveToDB 将配置保存到数据库
func (cm *ConfigManager) SaveToDB(updateFunc func(key, value string) error) error {
	common.OptionMapRWMutex.RLock()
	cm.mutex.RLock()
	configDataMu.RLock()
	pending := make(map[string]string)
	for name, config := range cm.configs {
		configMap, err := configToMap(config)
		if err != nil {
			configDataMu.RUnlock()
			cm.mutex.RUnlock()
			common.OptionMapRWMutex.RUnlock()
			return err
		}
		for key, value := range configMap {
			pending[name+"."+key] = value
		}
	}
	configDataMu.RUnlock()
	cm.mutex.RUnlock()
	common.OptionMapRWMutex.RUnlock()

	for dbKey, value := range pending {
		if err := updateFunc(dbKey, value); err != nil {
			return err
		}
	}

	return nil
}

// 辅助函数：将配置对象转换为map
func configToMap(config any) (map[string]string, error) {
	result := make(map[string]string)

	val := reflect.ValueOf(config)
	if val.Kind() == reflect.Pointer {
		val = val.Elem()
	}

	if val.Kind() != reflect.Struct {
		return nil, nil
	}

	typ := val.Type()
	for i := 0; i < val.NumField(); i++ {
		field := val.Field(i)
		fieldType := typ.Field(i)

		// 跳过未导出字段
		if !fieldType.IsExported() {
			continue
		}

		// 获取json标签作为键名（去除 ,omitempty 等附加选项）
		key, include := configJSONFieldName(fieldType)
		if !include {
			continue
		}

		// 处理不同类型的字段
		var strValue string
		switch field.Kind() {
		case reflect.String:
			strValue = field.String()
		case reflect.Bool:
			strValue = strconv.FormatBool(field.Bool())
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			strValue = strconv.FormatInt(field.Int(), 10)
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			strValue = strconv.FormatUint(field.Uint(), 10)
		case reflect.Float32, reflect.Float64:
			strValue = strconv.FormatFloat(field.Float(), 'f', -1, 64)
		case reflect.Pointer:
			// 处理指针类型：如果非 nil，序列化指向的值
			if !field.IsNil() {
				bytes, err := common.Marshal(field.Interface())
				if err != nil {
					return nil, err
				}
				strValue = string(bytes)
			} else {
				// nil 指针序列化为 "null"
				strValue = "null"
			}
		case reflect.Map, reflect.Slice, reflect.Struct:
			// 复杂类型使用JSON序列化
			bytes, err := common.Marshal(field.Interface())
			if err != nil {
				return nil, err
			}
			strValue = string(bytes)
		default:
			// 跳过不支持的类型
			continue
		}

		result[key] = strValue
	}

	return result, nil
}

// 辅助函数：从map更新配置对象
func updateConfigFromMap(config any, configMap map[string]string) error {
	val := reflect.ValueOf(config)
	if val.Kind() != reflect.Pointer {
		return nil
	}
	val = val.Elem()

	if val.Kind() != reflect.Struct {
		return nil
	}

	typ := val.Type()
	for i := 0; i < val.NumField(); i++ {
		field := val.Field(i)
		fieldType := typ.Field(i)

		// 跳过未导出字段
		if !fieldType.IsExported() {
			continue
		}

		// 获取json标签作为键名（去除 ,omitempty 等附加选项）
		key, include := configJSONFieldName(fieldType)
		if !include {
			continue
		}

		// 检查map中是否有对应的值
		strValue, ok := configMap[key]
		if !ok {
			continue
		}

		// 根据字段类型设置值
		if !field.CanSet() {
			continue
		}

		if err := assignConfigField(field, key, strValue); err != nil {
			return err
		}
	}

	return nil
}

func assignConfigField(field reflect.Value, key, strValue string) error {
	if !field.CanSet() {
		return nil
	}
	switch field.Kind() {
	case reflect.String:
		field.SetString(strValue)
	case reflect.Bool:
		boolValue, err := strconv.ParseBool(strValue)
		if err != nil {
			return fmt.Errorf("invalid %s: %w", key, err)
		}
		field.SetBool(boolValue)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		intValue, err := strconv.ParseInt(strValue, 10, 64)
		if err != nil {
			if errors.Is(err, strconv.ErrRange) {
				return fmt.Errorf("invalid %s: %w", key, err)
			}
			floatValue, fErr := strconv.ParseFloat(strValue, 64)
			if fErr != nil || math.IsNaN(floatValue) || math.IsInf(floatValue, 0) || floatValue < -0x1p63 || floatValue >= 0x1p63 {
				if fErr != nil {
					err = fErr
				}
				return fmt.Errorf("invalid %s: %w", key, err)
			}
			intValue = int64(floatValue)
		}
		if field.OverflowInt(intValue) {
			return fmt.Errorf("invalid %s: integer overflow", key)
		}
		field.SetInt(intValue)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		uintValue, err := strconv.ParseUint(strValue, 10, 64)
		if err != nil {
			if errors.Is(err, strconv.ErrRange) {
				return fmt.Errorf("invalid %s: %w", key, err)
			}
			floatValue, fErr := strconv.ParseFloat(strValue, 64)
			if fErr != nil || floatValue < 0 || math.IsNaN(floatValue) || math.IsInf(floatValue, 0) || floatValue >= 0x1p64 {
				if fErr != nil {
					err = fErr
				}
				return fmt.Errorf("invalid %s: %w", key, err)
			}
			uintValue = uint64(floatValue)
		}
		if field.OverflowUint(uintValue) {
			return fmt.Errorf("invalid %s: unsigned integer overflow", key)
		}
		field.SetUint(uintValue)
	case reflect.Float32, reflect.Float64:
		floatValue, err := strconv.ParseFloat(strValue, 64)
		if err != nil || math.IsNaN(floatValue) || math.IsInf(floatValue, 0) || field.OverflowFloat(floatValue) {
			if err == nil {
				err = fmt.Errorf("not a finite number")
			}
			return fmt.Errorf("invalid %s: %w", key, err)
		}
		field.SetFloat(floatValue)
	case reflect.Pointer:
		trimmed := strings.TrimSpace(strValue)
		if trimmed == "null" {
			if _, isUnmarshaler := reflect.New(field.Type().Elem()).Interface().(json.Unmarshaler); isUnmarshaler {
				return fmt.Errorf("invalid %s: null is not allowed", key)
			}
			field.Set(reflect.Zero(field.Type()))
			return nil
		}
		// Validate into a fresh candidate before mutating the live field so invalid
		// values never turn a nil pointer into a zero value or partially corrupt state.
		candidate := reflect.New(field.Type().Elem())
		if err := common.Unmarshal([]byte(trimmed), candidate.Interface()); err != nil {
			return fmt.Errorf("invalid %s: %w", key, err)
		}
		// Keep a non-nil pointer. Callers such as group ratio read the original
		// map variable, not a replacement pointer.
		if field.IsNil() {
			field.Set(candidate)
		} else if _, isUnmarshaler := field.Interface().(json.Unmarshaler); isUnmarshaler {
			if err := common.Unmarshal([]byte(trimmed), field.Interface()); err != nil {
				return fmt.Errorf("invalid %s: %w", key, err)
			}
		} else {
			field.Elem().Set(candidate.Elem())
		}
	case reflect.Map:
		fresh := reflect.New(field.Type())
		if err := common.Unmarshal([]byte(strValue), fresh.Interface()); err != nil {
			return fmt.Errorf("invalid %s: %w", key, err)
		}
		field.Set(fresh.Elem())
	case reflect.Slice, reflect.Struct:
		fresh := reflect.New(field.Type())
		if err := common.Unmarshal([]byte(strValue), fresh.Interface()); err != nil {
			return fmt.Errorf("invalid %s: %w", key, err)
		}
		field.Set(fresh.Elem())
	}
	return nil
}

// ConfigToMap 将配置对象转换为map（导出函数）
func ConfigToMap(config any) (map[string]string, error) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	configDataMu.RLock()
	defer configDataMu.RUnlock()
	return configToMap(config)
}

// UpdateConfigFromMap 从map更新配置对象（导出函数）
func UpdateConfigFromMap(config any, configMap map[string]string) error {
	configDataMu.Lock()
	defer configDataMu.Unlock()
	return updateConfigFromMap(config, configMap)
}

// UpdateConfigFromMapLocked updates a config struct when the caller already
// holds common.OptionMapRWMutex.Lock().
func UpdateConfigFromMapLocked(config any, configMap map[string]string) error {
	configDataMu.Lock()
	defer configDataMu.Unlock()
	return updateConfigFromMap(config, configMap)
}

// ValidateConfigValue reports whether one field can be assigned without
// changing the live config. Illegal scalars must not be stored as success.
func ValidateConfigValue(config any, key, value string) error {
	val := reflect.ValueOf(config)
	if val.Kind() != reflect.Pointer || val.IsNil() {
		return nil
	}
	val = val.Elem()
	if val.Kind() != reflect.Struct {
		return nil
	}
	typ := val.Type()
	for i := range val.NumField() {
		fieldType := typ.Field(i)
		if !fieldType.IsExported() {
			continue
		}
		jsonKey, include := configJSONFieldName(fieldType)
		if !include {
			continue
		}
		if jsonKey != key {
			continue
		}
		scratch := reflect.New(fieldType.Type).Elem()
		return assignConfigField(scratch, jsonKey, value)
	}
	return nil
}

// ExportAllConfigs 导出所有已注册的配置为扁平结构
func (cm *ConfigManager) ExportAllConfigs() map[string]string {
	return cm.ExportAllConfigsLocked()
}

// ExportAllConfigsLocked exports all registered configs when the caller already
// holds common.OptionMapRWMutex (read or write).
func (cm *ConfigManager) ExportAllConfigsLocked() map[string]string {
	cm.mutex.RLock()
	defer cm.mutex.RUnlock()
	configDataMu.RLock()
	defer configDataMu.RUnlock()

	result := make(map[string]string)

	for name, cfg := range cm.configs {
		configMap, err := configToMap(cfg)
		if err != nil {
			continue
		}

		// 使用 "模块名.配置项" 的格式添加到结果中
		for key, value := range configMap {
			result[name+"."+key] = value
		}
	}

	return result
}
