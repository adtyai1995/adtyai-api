package common

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"time"

	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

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
		FatalLog(LogText("failed to parse Redis connection string: %s", err.Error()))
	}
	opt.PoolSize = GetEnvOrDefault("REDIS_POOL_SIZE", 10)
	RDB = redis.NewClient(opt)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err = RDB.Ping(ctx).Result()
	if err != nil {
		FatalLog(LogText("Redis ping test failed: %s", err.Error()))
	}
	if DebugEnabled {
		SysLog(LogText("Redis connected to %s", opt.Addr))
		SysLog(LogText("Redis database: %d", opt.DB))
	}
	return err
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
	ctx := context.Background()
	return RDB.Set(ctx, key, value, expiration).Err()
}

func RedisGet(key string) (string, error) {
	if RDB == nil {
		return "", errRedisNotReady
	}
	if DebugEnabled {
		SysLog(LogText("Redis GET: key=%s", key))
	}
	ctx := context.Background()
	val, err := RDB.Get(ctx, key).Result()
	return val, err
}

//func RedisExpire(key string, expiration time.Duration) error {
//	ctx := context.Background()
//	return RDB.Expire(ctx, key, expiration).Err()
//}
//
//func RedisGetEx(key string, expiration time.Duration) (string, error) {
//	ctx := context.Background()
//	return RDB.GetSet(ctx, key, expiration).Result()
//}

func RedisDel(key string) error {
	if RDB == nil {
		return errRedisNotReady
	}
	if DebugEnabled {
		SysLog(LogText("Redis DEL: key=%s", key))
	}
	ctx := context.Background()
	return RDB.Del(ctx, key).Err()
}

func RedisDelKey(key string) error {
	if RDB == nil {
		return errRedisNotReady
	}
	if DebugEnabled {
		SysLog(LogText("Redis DEL Key: key=%s", key))
	}
	ctx := context.Background()
	return RDB.Del(ctx, key).Err()
}

func RedisHSetObj(key string, obj any, expiration time.Duration) error {
	if RDB == nil {
		return errRedisNotReady
	}
	if DebugEnabled {
		SysLog(LogText("Redis HSET: key=%s, type=%T, expiration=%v", key, obj, expiration))
	}
	val := reflect.ValueOf(obj)
	if val.Kind() != reflect.Pointer || val.IsNil() || val.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("obj must be a non-nil pointer to a struct, got %T", obj)
	}
	ctx := context.Background()

	data := make(map[string]any)

	// 使用反射遍历结构体字段
	v := val.Elem()
	t := v.Type()
	for i := range v.NumField() {
		field := t.Field(i)
		value := v.Field(i)

		// Skip DeletedAt field
		if field.Type.String() == "gorm.DeletedAt" {
			continue
		}

		// 处理指针类型
		if value.Kind() == reflect.Pointer {
			if value.IsNil() {
				data[field.Name] = ""
				continue
			}
			value = value.Elem()
		}

		// 处理布尔类型
		if value.Kind() == reflect.Bool {
			data[field.Name] = strconv.FormatBool(value.Bool())
			continue
		}

		// 其他类型直接转换为字符串
		data[field.Name] = fmt.Sprintf("%v", value.Interface())
	}

	txn := RDB.TxPipeline()
	hsetCmd := txn.HSet(ctx, key, data)

	// 只有在 expiration 大于 0 时才设置过期时间
	var expireCmd *redis.BoolCmd
	if expiration > 0 {
		expireCmd = txn.Expire(ctx, key, expiration)
	}

	if _, err := txn.Exec(ctx); err != nil {
		return fmt.Errorf("failed to execute transaction: %w", err)
	}
	if err := hsetCmd.Err(); err != nil {
		return fmt.Errorf("failed to execute HSET: %w", err)
	}
	if expireCmd != nil {
		if err := expireCmd.Err(); err != nil {
			return fmt.Errorf("failed to execute EXPIRE: %w", err)
		}
	}
	return nil
}

func RedisHGetObj(key string, obj any) error {
	if RDB == nil {
		return errors.New("redis is not ready")
	}
	if DebugEnabled {
		SysLog(LogText("Redis HGETALL: key=%s", key))
	}
	ctx := context.Background()

	result, err := RDB.HGetAll(ctx, key).Result()
	if err != nil {
		return fmt.Errorf("failed to load hash from Redis: %w", err)
	}

	if len(result) == 0 {
		return fmt.Errorf("key %s not found in Redis", key)
	}

	// Handle both pointer and non-pointer values
	val := reflect.ValueOf(obj)
	if val.Kind() != reflect.Pointer {
		return fmt.Errorf("obj must be a pointer to a struct, got %T", obj)
	}

	v := val.Elem()
	if v.Kind() != reflect.Struct {
		return fmt.Errorf("obj must be a pointer to a struct, got pointer to %T", v.Interface())
	}

	t := v.Type()
	for i := 0; i < v.NumField(); i++ {
		field := t.Field(i)
		fieldName := field.Name
		if value, ok := result[fieldName]; ok {
			fieldValue := v.Field(i)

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
				// Special handling for gorm.DeletedAt
				if fieldValue.Type().String() == "gorm.DeletedAt" {
					if value != "" {
						timeValue, err := time.Parse(time.RFC3339, value)
						if err != nil {
							return fmt.Errorf("failed to parse DeletedAt field %s: %w", fieldName, err)
						}
						fieldValue.Set(reflect.ValueOf(gorm.DeletedAt{Time: timeValue, Valid: true}))
					}
				}
			default:
				return fmt.Errorf("unsupported field type: %s for field %s", fieldValue.Kind(), fieldName)
			}
		}
	}

	return nil
}

// RedisIncr Add this function to handle atomic increments
func RedisIncr(key string, delta int64) error {
	if RDB == nil {
		return errRedisNotReady
	}
	if DebugEnabled {
		SysLog(LogText("Redis INCR: key=%s, delta=%d", key, delta))
	}
	// 检查键的剩余生存时间
	ttlCmd := RDB.TTL(context.Background(), key)
	ttl, err := ttlCmd.Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("failed to get TTL: %w", err)
	}

	// 只有在 key 存在且有 TTL 时才需要特殊处理
	if ttl > 0 {
		ctx := context.Background()
		txn := RDB.TxPipeline()
		incrCmd := txn.IncrBy(ctx, key, delta)
		expireCmd := txn.Expire(ctx, key, ttl)
		if _, err = txn.Exec(ctx); err != nil {
			return err
		}
		if err = incrCmd.Err(); err != nil {
			return err
		}
		return expireCmd.Err()
	}
	return nil
}

func RedisHIncrBy(key, field string, delta int64) error {
	if RDB == nil {
		return errRedisNotReady
	}
	if DebugEnabled {
		SysLog(LogText("Redis HINCRBY: key=%s, field=%s, delta=%d", key, field, delta))
	}
	ttlCmd := RDB.TTL(context.Background(), key)
	ttl, err := ttlCmd.Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("failed to get TTL: %w", err)
	}

	if ttl > 0 {
		ctx := context.Background()
		txn := RDB.TxPipeline()
		incrCmd := txn.HIncrBy(ctx, key, field, delta)
		expireCmd := txn.Expire(ctx, key, ttl)
		if _, err = txn.Exec(ctx); err != nil {
			return err
		}
		if err = incrCmd.Err(); err != nil {
			return err
		}
		return expireCmd.Err()
	}
	return nil
}

func RedisHSetField(key, field string, value any) error {
	if RDB == nil {
		return errRedisNotReady
	}
	if DebugEnabled {
		SysLog(LogText("Redis HSET field: key=%s, field=%s", key, field))
	}
	ttlCmd := RDB.TTL(context.Background(), key)
	ttl, err := ttlCmd.Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("failed to get TTL: %w", err)
	}

	if ttl > 0 {
		ctx := context.Background()
		txn := RDB.TxPipeline()
		hsetCmd := txn.HSet(ctx, key, field, value)
		expireCmd := txn.Expire(ctx, key, ttl)
		if _, err = txn.Exec(ctx); err != nil {
			return err
		}
		if err = hsetCmd.Err(); err != nil {
			return err
		}
		return expireCmd.Err()
	}
	return nil
}
