package middleware

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/adtylimit"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting"

	"github.com/gin-gonic/gin"
)

const (
	ModelRequestRateLimitCountMark        = "MRRL"
	ModelRequestRateLimitSuccessCountMark = "MRRLS"
)

var modelInMemoryRateLimiter adtylimit.SlidingWindowLimiter

func initModelInMemoryRateLimiter() {
	modelInMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
}

// handleRedisModelRateLimit enforces model rate limits backed by Redis.
func handleRedisModelRateLimit(c *gin.Context, subject string, durationMinutes int, duration int64, totalMaxCount, successMaxCount int) {
	reqCtx := context.Background()
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}
	rdb := common.RDB
	if rdb == nil && (totalMaxCount > 0 || successMaxCount > 0) {
		abortWithOpenAiMessage(c, http.StatusInternalServerError, "rate_limit_check_failed")
		return
	}

	// 1. 检查总请求数限制并记录总请求（当totalMaxCount为0时会自动跳过，使用令牌桶限流器）
	if totalMaxCount > 0 {
		totalKey := fmt.Sprintf("rateLimit:%s", subject)
		allowed, err := adtylimit.AllowTokenBucketRedis(
			reqCtx,
			rdb,
			totalKey,
			rateLimitCapacity(totalMaxCount, duration),
			int64(totalMaxCount),
			duration,
		)
		if err != nil {
			logger.LogError(reqCtx, common.LogText("failed to check the total request limit: %s", err.Error()))
			abortWithOpenAiMessage(c, http.StatusInternalServerError, "rate_limit_check_failed")
			return
		}

		if !allowed {
			abortWithOpenAiMessage(c, http.StatusTooManyRequests, i18n.T(c, i18n.MsgRateLimitTotalReached, map[string]any{"Minutes": durationMinutes, "Max": totalMaxCount}))
			return
		}
	}

	// 2. 检查并原子预占成功请求数槽位（防止高并发流式突发绕过 — R13-007）
	winKey := fmt.Sprintf("rateLimit:%s:{%s}:win", ModelRequestRateLimitSuccessCountMark, subject)
	inflightKey := fmt.Sprintf("rateLimit:%s:{%s}:inflight", ModelRequestRateLimitSuccessCountMark, subject)
	var reqID string
	var completeOnce sync.Once
	completeSlot := func(succeeded bool) {
		if reqID == "" {
			return
		}
		completeOnce.Do(func() {
			completeCtx := context.WithoutCancel(reqCtx)
			if err := adtylimit.CompleteSlidingWindowRedis(completeCtx, rdb, winKey, inflightKey, duration, reqID, succeeded); err != nil {
				logger.LogError(completeCtx, common.LogText("failed to complete redis success rate-limit reservation: %s", err.Error()))
			}
		})
	}
	if successMaxCount > 0 {
		reqID = common.GetUUID()
		allowed, err := adtylimit.ReserveSlidingWindowRedis(reqCtx, rdb, winKey, inflightKey, successMaxCount, duration, reqID)
		if err != nil {
			logger.LogError(reqCtx, common.LogText("failed to check the successful request limit: %s", err.Error()))
			abortWithOpenAiMessage(c, http.StatusInternalServerError, "rate_limit_check_failed")
			return
		}
		if !allowed {
			abortWithOpenAiMessage(c, http.StatusTooManyRequests, i18n.T(c, i18n.MsgRateLimitReached, map[string]any{"Minutes": durationMinutes, "Max": successMaxCount}))
			return
		}
		defer completeSlot(false)
	}

	// 3. 处理请求
	c.Next()

	// 4. 请求结束时转正为窗口成功计数或释放占位
	completeSlot(modelRequestSucceeded(c))
}

// handleMemoryModelRateLimit enforces model rate limits in process memory.
func handleMemoryModelRateLimit(c *gin.Context, subject string, durationMinutes int, duration int64, totalMaxCount, successMaxCount int) {
	initModelInMemoryRateLimiter()
	totalKey := ModelRequestRateLimitCountMark + subject
	successKey := ModelRequestRateLimitSuccessCountMark + subject

	// 1. 检查总请求数限制（当totalMaxCount为0时跳过）
	if totalMaxCount > 0 && !modelInMemoryRateLimiter.Request(totalKey, totalMaxCount, duration) {
		abortWithOpenAiMessage(c, http.StatusTooManyRequests, i18n.T(c, i18n.MsgRateLimitTotalReached, map[string]any{"Minutes": durationMinutes, "Max": totalMaxCount}))
		return
	}

	var reservation *adtylimit.SlidingWindowReservation
	if successMaxCount > 0 {
		reservation = modelInMemoryRateLimiter.Reserve(successKey, successMaxCount, duration)
		if reservation == nil {
			abortWithOpenAiMessage(c, http.StatusTooManyRequests, i18n.T(c, i18n.MsgRateLimitReached, map[string]any{"Minutes": durationMinutes, "Max": successMaxCount}))
			return
		}
		defer reservation.Complete(false)
	}

	// 3. 处理请求
	c.Next()

	// 4. 如果请求成功，记录到实际的成功请求计数中
	reservation.Complete(modelRequestSucceeded(c))
}

func modelRequestSucceeded(c *gin.Context) bool {
	status, _ := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
	return c.Writer.Status() < 400 && !status.ResponseFailed()
}

// ModelRequestRateLimit 模型请求限流中间件
func ModelRequestRateLimit() func(c *gin.Context) {
	if !common.RedisEnabled {
		initModelInMemoryRateLimiter()
	}
	return func(c *gin.Context) {
		// 在每个请求时快照限流配置（并发安全 — R11-009）
		enabled, durationMinutes, totalMaxCount, successMaxCount := setting.GetModelRequestRateLimitConfig()
		if !enabled {
			c.Next()
			return
		}

		// 计算限流参数（防旧库/异常配置 0 分钟绕过限流 — R13-021）
		if durationMinutes < 1 {
			durationMinutes = 1
		}
		duration := rateLimitDurationSeconds(durationMinutes)

		// 获取分组
		group := common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
		if group == "" {
			group = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
		}

		// 获取分组的限流配置。配置了独立限流的分组按用户和分组单独计数，
		// 其余分组共用该用户的全局计数
		subject := strconv.Itoa(c.GetInt("id"))
		groupTotalCount, groupSuccessCount, found := setting.GetGroupRateLimit(group)
		if found {
			totalMaxCount = groupTotalCount
			successMaxCount = groupSuccessCount
			subject += ":" + group
		}

		// 根据存储类型选择并执行限流处理器
		if common.RedisEnabled {
			handleRedisModelRateLimit(c, subject, durationMinutes, duration, totalMaxCount, successMaxCount)
		} else {
			handleMemoryModelRateLimit(c, subject, durationMinutes, duration, totalMaxCount, successMaxCount)
		}
	}
}

func rateLimitDurationSeconds(durationMinutes int) int64 {
	if durationMinutes <= 0 {
		return 0
	}
	minutes := int64(durationMinutes)
	if minutes > math.MaxInt64/60 {
		return math.MaxInt64
	}
	return minutes * 60
}

func rateLimitCapacity(count int, durationSeconds int64) int64 {
	if count <= 0 || durationSeconds <= 0 {
		return 0
	}
	c := int64(count)
	if c > math.MaxInt64/durationSeconds {
		return math.MaxInt64
	}
	return c * durationSeconds
}
