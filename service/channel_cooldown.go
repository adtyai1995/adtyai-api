package service

import (
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

var (
	channelCooldownMu  sync.RWMutex
	channelCooldownMap = make(map[int]time.Time)
	channelCooldownNow = time.Now
)

// ChannelFailureCooldownDuration returns the configured short-term cooldown
// window for failed channels. Zero disables cooldown avoidance.
func ChannelFailureCooldownDuration() time.Duration {
	setting := operation_setting.GetChannelAffinitySetting()
	if setting == nil || setting.FailureCooldownSeconds <= 0 {
		return 0
	}
	return time.Duration(setting.FailureCooldownSeconds) * time.Second
}

// ShouldCooldownChannelOnError decides whether an error indicates a channel or
// upstream health problem worth temporarily avoiding for subsequent requests.
// Local rejections, client cancellations, and upstream 400 responses do not
// trigger global cooldown so a single bad client request cannot poison healthy
// channels for other users (upstream 400 still triggers per-request failover).
func ShouldCooldownChannelOnError(c *gin.Context, err *types.NewAPIError) bool {
	if err == nil || isClientCancellationError(c, err) || IsViolationFeeCode(err.GetErrorCode()) || err.GetErrorCode() == types.ErrorCodeChannelEndpointUnsupported {
		return false
	}
	switch RelayErrorSource(err) {
	case "channel", "transport":
		return true
	case "local":
		return false
	}
	code := err.StatusCode
	if code == http.StatusBadRequest {
		return false
	}
	if code >= 500 ||
		code == http.StatusTooManyRequests ||
		code == http.StatusUnauthorized ||
		code == http.StatusForbidden ||
		code == http.StatusRequestTimeout ||
		code == http.StatusNotFound ||
		code < 100 || code > 599 {
		return true
	}
	switch err.GetErrorCode() {
	case types.ErrorCodeBadResponseBody, types.ErrorCodeEmptyResponse, types.ErrorCodeBadResponse:
		return true
	}
	return false
}

// RecordChannelFailureCooldown places channelID into temporary cooldown when
// err reflects a channel/upstream failure and cooldown is enabled.
func RecordChannelFailureCooldown(c *gin.Context, channelID int, err *types.NewAPIError) {
	if channelID <= 0 || !ShouldCooldownChannelOnError(c, err) {
		return
	}
	duration := ChannelFailureCooldownDuration()
	if duration <= 0 {
		return
	}
	SetChannelCooldown(channelID, duration)
}

// SetChannelCooldown marks channelID as cooling down for duration.
func SetChannelCooldown(channelID int, duration time.Duration) {
	if channelID <= 0 || duration <= 0 {
		return
	}
	now := channelCooldownNow()
	expiresAt := now.Add(duration)

	channelCooldownMu.Lock()
	if len(channelCooldownMap) > 64 {
		for id, exp := range channelCooldownMap {
			if !now.Before(exp) {
				delete(channelCooldownMap, id)
			}
		}
	}
	if existing, ok := channelCooldownMap[channelID]; !ok || expiresAt.After(existing) {
		channelCooldownMap[channelID] = expiresAt
	}
	channelCooldownMu.Unlock()
}

// ClearChannelCooldown immediately restores channelID to healthy status (for
// example after a successful response on a fallback attempt).
func ClearChannelCooldown(channelID int) {
	if channelID <= 0 {
		return
	}
	channelCooldownMu.RLock()
	_, exists := channelCooldownMap[channelID]
	channelCooldownMu.RUnlock()
	if !exists {
		return
	}
	channelCooldownMu.Lock()
	delete(channelCooldownMap, channelID)
	channelCooldownMu.Unlock()
}

// IsChannelCoolingDown reports whether channelID is currently in its temporary
// failure cooldown window.
func IsChannelCoolingDown(channelID int) bool {
	if channelID <= 0 || ChannelFailureCooldownDuration() <= 0 {
		return false
	}
	now := channelCooldownNow()
	channelCooldownMu.RLock()
	exp, exists := channelCooldownMap[channelID]
	channelCooldownMu.RUnlock()
	return exists && now.Before(exp)
}

// GetCoolingChannelIDs returns a snapshot of channel IDs currently in cooldown,
// or nil when cooldown is disabled or no channels are cooling.
func GetCoolingChannelIDs() map[int]struct{} {
	if ChannelFailureCooldownDuration() <= 0 {
		return nil
	}
	now := channelCooldownNow()
	channelCooldownMu.RLock()
	if len(channelCooldownMap) == 0 {
		channelCooldownMu.RUnlock()
		return nil
	}
	var active map[int]struct{}
	expiredCount := 0
	for id, exp := range channelCooldownMap {
		if now.Before(exp) {
			if active == nil {
				active = make(map[int]struct{}, len(channelCooldownMap))
			}
			active[id] = struct{}{}
		} else {
			expiredCount++
		}
	}
	channelCooldownMu.RUnlock()

	if expiredCount > 0 {
		channelCooldownMu.Lock()
		for id, exp := range channelCooldownMap {
			if !now.Before(exp) {
				delete(channelCooldownMap, id)
			}
		}
		channelCooldownMu.Unlock()
	}
	return active
}

// ResetChannelCooldowns clears all in-memory cooldown entries (used in tests).
func ResetChannelCooldowns() {
	channelCooldownMu.Lock()
	clear(channelCooldownMap)
	channelCooldownMu.Unlock()
}
