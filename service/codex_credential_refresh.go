package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type CodexCredentialRefreshOptions struct {
	ResetCaches bool
}

type CodexOAuthKey struct {
	IDToken      string `json:"id_token,omitempty"`
	AccessToken  string `json:"access_token,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`

	AccountID   string `json:"account_id,omitempty"`
	LastRefresh string `json:"last_refresh,omitempty"`
	Email       string `json:"email,omitempty"`
	Type        string `json:"type,omitempty"`
	Expired     string `json:"expired,omitempty"`
}

// ErrCodexChannelKeyChanged 表示保存前渠道密钥已经被别的刷新写过，不能再用旧密钥覆盖。
var ErrCodexChannelKeyChanged = errors.New("codex channel key changed before it could be saved")

func SaveCodexChannelKeyContext(ctx context.Context, channelID int, oldKey, newKey string) error {
	return saveCodexChannelKeyWithDB(ctx, model.DB, channelID, oldKey, newKey)
}

func saveCodexChannelKeyWithDB(ctx context.Context, db *gorm.DB, channelID int, oldKey, newKey string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if db == nil {
		db = model.DB
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.Channel{}).Where(map[string]any{"id": channelID, "key": oldKey}).Update("key", newKey)
		if result.Error != nil {
			return result.Error
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if result.RowsAffected == 0 {
			return ErrCodexChannelKeyChanged
		}
		return nil
	})
}

func getCodexChannelByID(ctx context.Context, db *gorm.DB, channelID int) (*model.Channel, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if db == nil {
		db = model.DB
	}
	var ch model.Channel
	if err := db.WithContext(ctx).First(&ch, "id = ?", channelID).Error; err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &ch, nil
}

func parseCodexOAuthKey(raw string) (*CodexOAuthKey, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("codex channel: empty oauth key")
	}
	var key CodexOAuthKey
	if err := common.Unmarshal([]byte(raw), &key); err != nil {
		return nil, errors.New("codex channel: invalid oauth key json")
	}
	return &key, nil
}

const codexChannelRefreshSlotCount = 256

var codexChannelRefreshSlots [codexChannelRefreshSlotCount]chan struct{}

func init() {
	for i := range codexChannelRefreshSlots {
		codexChannelRefreshSlots[i] = make(chan struct{}, 1)
	}
}

func codexChannelRefreshSemaphore(channelID int) chan struct{} {
	idx := uint(channelID) % codexChannelRefreshSlotCount
	return codexChannelRefreshSlots[idx]
}

func lockCodexRefreshInProcess(ctx context.Context, channelID int) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("codex channel %d: wait for local credential refresh lock: %w", channelID, err)
	}
	sem := codexChannelRefreshSemaphore(channelID)
	select {
	case sem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-sem })
		}, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("codex channel %d: wait for local credential refresh lock: %w", channelID, ctx.Err())
	}
}

func codexRefreshLockKey(channelID int) int64 {
	return 0x434f440000000000 + int64(channelID)
}

const (
	// codexRefreshLockPollInterval 是抢跨进程 advisory lock 的重试间隔。
	codexRefreshLockPollInterval = 200 * time.Millisecond
	// codexRefreshUnlockTimeout 是解锁自己的上限。解锁不能跟着调用方的 ctx 走：
	// 走到这一步时它多半已经到期了，那样解锁必然失败，锁只能靠丢连接回收。
	codexRefreshUnlockTimeout = 5 * time.Second
	// codexRefreshSaveTimeout 是单次轮换 refresh_token 换取成功后的独立落库上限。
	codexRefreshSaveTimeout = 5 * time.Second
)

// lockCodexRefreshAcrossProcesses 挡住另一个主进程同时换同一渠道的票，并返回绑定在该会话连接上的 *gorm.DB。
//
// 拿锁用 pg_try_advisory_lock 而不是 pg_advisory_lock：阻塞型拿锁没有超时，
// 对方进程卡死但连接还在（锁一直不放）时，本次刷新就永久阻塞在 DB 上。
// 拿到锁后，后续渠道读取和 CAS 保存直接复用同一条 sql.Conn，避免在单连接池或 N 渠道占满 N 连接时
// 因再次向全局连接池借连接而自等待死锁。
func lockCodexRefreshAcrossProcesses(ctx context.Context, channelID int) (*gorm.DB, func(), error) {
	if !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		sessionDB := model.DB.Session(&gorm.Session{NewDB: true, Context: ctx})
		return sessionDB, func() {}, nil
	}
	sqlDB, err := model.DB.DB()
	if err != nil {
		return nil, nil, err
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	lockKey := codexRefreshLockKey(channelID)
	for {
		var locked bool
		if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", lockKey).Scan(&locked); err != nil {
			discardCodexRefreshConn(conn)
			return nil, nil, err
		}
		if locked {
			break
		}
		select {
		case <-ctx.Done():
			_ = conn.Close()
			return nil, nil, fmt.Errorf("codex channel %d: wait for credential refresh lock: %w", channelID, ctx.Err())
		case <-time.After(codexRefreshLockPollInterval):
		}
	}
	sessionDB := model.DB.Session(&gorm.Session{NewDB: true, Context: ctx})
	sessionDB.ConnPool, sessionDB.Statement.ConnPool = conn, conn
	var once sync.Once
	unlock := func() {
		once.Do(func() {
			unlockCtx, cancel := context.WithTimeout(context.Background(), codexRefreshUnlockTimeout)
			defer cancel()
			var unlocked bool
			if err := conn.QueryRowContext(unlockCtx, "SELECT pg_advisory_unlock($1)", lockKey).Scan(&unlocked); err != nil || !unlocked {
				if err != nil {
					common.SysError(common.LogText("codex refresh: advisory unlock failed for channel %d: %s", channelID, err.Error()))
				}
				discardCodexRefreshConn(conn)
				return
			}
			_ = conn.Close()
		})
	}
	return sessionDB, unlock, nil
}

// discardCodexRefreshConn 让 database/sql 丢掉这条物理连接，而不是还回池里。
//
// conn.Close() 只是把连接还池，session 级 advisory lock 跟着物理连接走：一次
// 解锁失败就会把锁留在一条会被别的刷新复用的池化连接上。在 Raw 里返回
// driver.ErrBadConn 是 database/sql 标记「这条连接不可再复用」的手段（文档：
// 返回 ErrBadConn 后 Conn 不再可用），物理连接随 Close 一起关掉，锁随之释放。
func discardCodexRefreshConn(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

func RefreshCodexChannelCredential(ctx context.Context, channelID int, opts CodexCredentialRefreshOptions) (*CodexOAuthKey, *model.Channel, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	unlockLocal, err := lockCodexRefreshInProcess(ctx, channelID)
	if err != nil {
		return nil, nil, err
	}
	defer unlockLocal()

	sessionDB, unlockDB, err := lockCodexRefreshAcrossProcesses(ctx, channelID)
	if err != nil {
		return nil, nil, err
	}
	defer unlockDB()

	ch, err := getCodexChannelByID(ctx, sessionDB, channelID)
	if err != nil {
		return nil, nil, err
	}
	if ch == nil {
		return nil, nil, fmt.Errorf("channel not found")
	}
	if ch.Type != constant.ChannelTypeCodex {
		return nil, nil, fmt.Errorf("channel type is not Codex")
	}

	oauthKey, err := parseCodexOAuthKey(strings.TrimSpace(ch.Key))
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(oauthKey.RefreshToken) == "" {
		return nil, nil, fmt.Errorf("codex channel: refresh_token is required to refresh credential")
	}

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	// Once we enter the single-use upstream refresh_token exchange, detach from
	// caller cancellation/tight deadlines so a mid-flight disconnect or depleted
	// request budget cannot discard the rotated refresh_token and brick the channel.
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	res, err := RefreshCodexOAuthTokenWithProxy(refreshCtx, oauthKey.RefreshToken, ch.GetSetting().Proxy)
	if err != nil {
		return nil, nil, err
	}

	oauthKey.AccessToken = res.AccessToken
	oauthKey.RefreshToken = res.RefreshToken
	oauthKey.LastRefresh = time.Now().Format(time.RFC3339)
	oauthKey.Expired = res.ExpiresAt.Format(time.RFC3339)
	if strings.TrimSpace(oauthKey.Type) == "" {
		oauthKey.Type = "codex"
	}

	if strings.TrimSpace(oauthKey.AccountID) == "" {
		if accountID, ok := ExtractCodexAccountIDFromJWT(oauthKey.AccessToken); ok {
			oauthKey.AccountID = accountID
		}
	}
	if strings.TrimSpace(oauthKey.Email) == "" {
		if email, ok := ExtractEmailFromJWT(oauthKey.AccessToken); ok {
			oauthKey.Email = email
		}
	}

	encoded, err := common.Marshal(oauthKey)
	if err != nil {
		return nil, nil, err
	}

	saveCtx, saveCancel := context.WithTimeout(context.WithoutCancel(ctx), codexRefreshSaveTimeout)
	defer saveCancel()
	if err := saveCodexChannelKeyWithDB(saveCtx, sessionDB, ch.Id, ch.Key, string(encoded)); err != nil {
		return nil, nil, err
	}
	ch.Key = string(encoded)

	// Release the session advisory lock and return its connection to the pool
	// before refreshing channel caches, which queries model.DB.
	unlockDB()
	unlockLocal()

	if opts.ResetCaches {
		_ = model.RefreshChannelCache()
	}

	return oauthKey, ch, nil
}
