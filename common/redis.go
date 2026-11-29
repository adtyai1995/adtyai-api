package common

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const defaultRedisOpTimeout = 3 * time.Second

func redisOpContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), defaultRedisOpTimeout)
}

// RedisOpContext returns a context bounded by defaultRedisOpTimeout for Redis cache and Pub/Sub operations.
func RedisOpContext() (context.Context, context.CancelFunc) {
	return redisOpContext()
}

// RedisPubSubTopic scopes a Redis Pub/Sub topic to the active logical database of RDB.
// Redis Pub/Sub crosses logical databases, so deployments sharing one Redis instance
// on different DB numbers should not broadcast invalidations across each other.
func RedisPubSubTopic(base string) string {
	if base == "" || RDB == nil {
		return base
	}
	opt := RDB.Options()
	if opt == nil {
		return base
	}
	return fmt.Sprintf("%s:db:%d", base, opt.DB)
}

var RDB *redis.Client
var RedisEnabled = true

func RedisKeyCacheSeconds() int {
	return SyncFrequency
}

// InitRedisClient This function is called after init()
func InitRedisClient() (err error) {
	if os.Getenv("REDIS_CONN_STRING") == "" {
		RedisEnabled = false
		SysLog(LogText("REDIS_CONN_STRING not set, Redis is not enabled"))
		return nil
	}
	if os.Getenv("SYNC_FREQUENCY") == "" {
		SysLog(LogText("SYNC_FREQUENCY not set, use default value 60"))
		SyncFrequency = 60
	}
	SysLog(LogText("Redis is enabled"))
	opt, err := redis.ParseURL(os.Getenv("REDIS_CONN_STRING"))
	if err != nil {
		return fmt.Errorf("failed to parse Redis connection string: %w", err)
	}
	opt.PoolSize = GetEnvOrDefault("REDIS_POOL_SIZE", 10)
	client := redis.NewClient(opt)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err = client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return fmt.Errorf("Redis ping test failed: %w", err)
	}
	RDB = client
	if DebugEnabled {
		SysLog(LogText("Redis connected to %s", opt.Addr))
		SysLog(LogText("Redis database: %d", opt.DB))
	}
	return nil
}

var errRedisNotReady = errors.New("redis is not ready")

// PingRedis checks a configured Redis. Readiness uses it when Redis is enabled.
func PingRedis() error {
	if !RedisEnabled || RDB == nil {
		return errRedisNotReady
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return RDB.Ping(ctx).Err()
}

func RedisSet(key string, value string, expiration time.Duration) error {
	if RDB == nil {
		return errRedisNotReady
	}
	if DebugEnabled {
		SysLog(LogText("Redis SET: key=%s, value_len=%d, expiration=%v", key, len(value), expiration))
	}
	ctx, cancel := redisOpContext()
	defer cancel()
	return RDB.Set(ctx, key, value, expiration).Err()
}

func RedisGet(key string) (string, error) {
	if RDB == nil {
		return "", errRedisNotReady
	}
	if DebugEnabled {
		SysLog(LogText("Redis GET: key=%s", key))
	}
	ctx, cancel := redisOpContext()
	defer cancel()
	val, err := RDB.Get(ctx, key).Result()
	return val, err
}

func RedisDel(key string) error {
	if RDB == nil {
		return errRedisNotReady
	}
	if DebugEnabled {
		SysLog(LogText("Redis DEL: key=%s", key))
	}
	ctx, cancel := redisOpContext()
	defer cancel()
	return RDB.Del(ctx, key).Err()
}

func RedisHGetObj(key string, obj any) error {
	if RDB == nil {
		return errRedisNotReady
	}
	if DebugEnabled {
		SysLog(LogText("Redis HGETALL: key=%s", key))
	}
	ctx, cancel := redisOpContext()
	defer cancel()

	result, err := RDB.HGetAll(ctx, key).Result()
	if err != nil {
		return fmt.Errorf("failed to load hash from Redis: %w", err)
	}

	if len(result) == 0 {
		return fmt.Errorf("key %s not found in Redis", key)
	}

	return RedisDecodeHashMap(result, obj)
}

// RedisDecodeHashMap populates a struct pointer from a Redis HGETALL result map.
func RedisDecodeHashMap(result map[string]string, obj any) error {
	if len(result) == 0 {
		return errors.New("redis hash not found")
	}

	// Handle both pointer and non-pointer values
	val := reflect.ValueOf(obj)
	if val.Kind() != reflect.Pointer || val.IsNil() {
		return fmt.Errorf("obj must be a non-nil pointer to a struct, got %T", obj)
	}

	v := val.Elem()
	if v.Kind() != reflect.Struct {
		return fmt.Errorf("obj must be a pointer to a struct, got pointer to %T", v.Interface())
	}

	t := v.Type()
	for i := range v.NumField() {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		fieldName := field.Name
		if value, ok := result[fieldName]; ok {
			fieldValue := v.Field(i)
			if !fieldValue.CanSet() {
				continue
			}

			// Handle pointer types
			if fieldValue.Kind() == reflect.Pointer {
				if value == "" {
					continue
				}
				if fieldValue.IsNil() {
					fieldValue.Set(reflect.New(fieldValue.Type().Elem()))
				}
				fieldValue = fieldValue.Elem()
			}

			// Enhanced type handling for Token struct
			switch fieldValue.Kind() {
			case reflect.String:
				fieldValue.SetString(value)
			case reflect.Int, reflect.Int64:
				intValue, err := strconv.ParseInt(value, 10, 64)
				if err != nil {
					return fmt.Errorf("failed to parse int field %s: %w", fieldName, err)
				}
				fieldValue.SetInt(intValue)
			case reflect.Bool:
				boolValue, err := strconv.ParseBool(value)
				if err != nil {
					return fmt.Errorf("failed to parse bool field %s: %w", fieldName, err)
				}
				fieldValue.SetBool(boolValue)
			case reflect.Struct:
				// Support nullable timestamp structs such as sql.NullTime / gorm.DeletedAt
				// via database/sql.Scanner without importing ORM packages into common.
				if value != "" {
					if scanner, ok := fieldValue.Addr().Interface().(sql.Scanner); ok {
						timeValue, err := time.Parse(time.RFC3339, value)
						if err != nil {
							return fmt.Errorf("failed to parse time field %s: %w", fieldName, err)
						}
						if err := scanner.Scan(timeValue); err != nil {
							return fmt.Errorf("failed to scan time field %s: %w", fieldName, err)
						}
					}
				}
			default:
				return fmt.Errorf("unsupported field type: %s for field %s", fieldValue.Kind(), fieldName)
			}
		}
	}

	return nil
}
