package jsplugin

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	vertexcore "github.com/QuantumNous/new-api/relay/channel/vertex"
	"golang.org/x/sync/singleflight"
)

const maxPluginAuthCacheEntries = 256

type cachedAuth struct {
	header, projectID string
	expiresAt         time.Time
}

var (
	pluginAuthCacheMu sync.RWMutex
	pluginAuthCache   = make(map[string]cachedAuth)
	pluginAuthFlight  singleflight.Group
)

var acquireAccessToken = vertexcore.AcquireAccessToken

func pluginAuthCacheKey(apiKey, proxy string) string {
	sum := sha256.Sum256([]byte(apiKey + "\x00" + proxy))
	return hex.EncodeToString(sum[:])
}

func loadCachedPluginAuth(cacheKey string, now time.Time) (cachedAuth, bool) {
	pluginAuthCacheMu.RLock()
	entry, ok := pluginAuthCache[cacheKey]
	pluginAuthCacheMu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return cachedAuth{}, false
	}
	return entry, true
}

func storeCachedPluginAuth(cacheKey string, entry cachedAuth, now time.Time) {
	pluginAuthCacheMu.Lock()
	defer pluginAuthCacheMu.Unlock()
	for k, v := range pluginAuthCache {
		if !now.Before(v.expiresAt) {
			delete(pluginAuthCache, k)
		}
	}
	if _, exists := pluginAuthCache[cacheKey]; !exists && len(pluginAuthCache) >= maxPluginAuthCacheEntries {
		var oldestKey string
		var oldestExp time.Time
		for k, v := range pluginAuthCache {
			if oldestKey == "" || v.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = v.expiresAt
			}
		}
		if oldestKey != "" {
			delete(pluginAuthCache, oldestKey)
		}
	}
	pluginAuthCache[cacheKey] = entry
}

func resolveAuth(meta pluginruntime.AuthMeta, apiKey, proxy string) (map[string]any, error) {
	typeName := strings.TrimSpace(meta.Type)
	if typeName == "" || typeName == "none" || typeName == "api_key" {
		return map[string]any{"authHeader": apiKey}, nil
	}
	cacheKey := pluginAuthCacheKey(apiKey, proxy)
	if entry, ok := loadCachedPluginAuth(cacheKey, time.Now()); ok {
		return map[string]any{"authHeader": entry.header, "projectId": entry.projectID}, nil
	}
	value, err, _ := pluginAuthFlight.Do(cacheKey, func() (any, error) {
		now := time.Now()
		if entry, ok := loadCachedPluginAuth(cacheKey, now); ok {
			return entry, nil
		}
		var credentials vertexcore.Credentials
		if err := common.Unmarshal([]byte(apiKey), &credentials); err != nil {
			return nil, fmt.Errorf("decode oauth2_jwt credentials: %w", err)
		}
		token, err := acquireAccessToken(credentials, proxy)
		if err != nil {
			return nil, err
		}
		now = time.Now()
		entry := cachedAuth{header: "Bearer " + token, projectID: credentials.ProjectID, expiresAt: now.Add(25 * time.Minute)}
		storeCachedPluginAuth(cacheKey, entry, now)
		return entry, nil
	})
	if err != nil {
		return nil, err
	}
	entry := value.(cachedAuth)
	return map[string]any{"authHeader": entry.header, "projectId": entry.projectID}, nil
}
