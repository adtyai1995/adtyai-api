package model

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	AdtyTelegramPurposeUser  = "user"
	AdtyTelegramPurposeAdmin = "admin"
	AdtyTelegramBindActive   = "active"
	AdtyTelegramBindConfirm  = "needs_reconfirm"
	AdtyTelegramDeliveryWait = "pending"
	AdtyTelegramDeliverySent = "sent"
	AdtyTelegramDeliveryFail = "failed"
	AdtyTelegramDeliveryDead = "dead"
	AdtyTelegramDeliverySkip = "skipped"

	adtyStoreTelegramBotPrefix = AdtyStoreOptionPrefix + "telegram_bot."
)

// AdtyTelegramBot is one of the two notification bots. The token ciphertext is never returned.
type AdtyTelegramBot struct {
	Id               int64  `json:"id"`
	Purpose          string `json:"purpose"`
	BotId            int64  `json:"bot_id"`
	Username         string `json:"username"`
	TokenCipher      string `json:"-"`
	TokenMask        string `json:"token_mask"`
	WebhookHash      string `json:"-"`
	IdentityHash     string `json:"-"`
	Enabled          bool   `json:"enabled"`
	IdentityVerified bool   `json:"identity_verified"`
	SavedAt          int64  `json:"saved_at"`
	TestedAt         int64  `json:"tested_at"`
}

type adtyTelegramBotStored struct {
	Id               int64  `json:"id"`
	Purpose          string `json:"purpose"`
	BotId            int64  `json:"bot_id"`
	Username         string `json:"username"`
	TokenCipher      string `json:"token_cipher"`
	TokenMask        string `json:"token_mask"`
	WebhookHash      string `json:"webhook_hash"`
	IdentityHash     string `json:"identity_hash"`
	Enabled          bool   `json:"enabled"`
	IdentityVerified bool   `json:"identity_verified"`
	SavedAt          int64  `json:"saved_at"`
	TestedAt         int64  `json:"tested_at"`
}

func (s adtyTelegramBotStored) toModel() AdtyTelegramBot {
	id := s.Id
	if id == 0 {
		if s.Purpose == AdtyTelegramPurposeAdmin {
			id = 2
		} else {
			id = 1
		}
	}
	return AdtyTelegramBot{
		Id:               id,
		Purpose:          s.Purpose,
		BotId:            s.BotId,
		Username:         s.Username,
		TokenCipher:      s.TokenCipher,
		TokenMask:        s.TokenMask,
		WebhookHash:      s.WebhookHash,
		IdentityHash:     s.IdentityHash,
		Enabled:          s.Enabled,
		IdentityVerified: s.IdentityVerified,
		SavedAt:          s.SavedAt,
		TestedAt:         s.TestedAt,
	}
}

func fromTelegramBot(b AdtyTelegramBot) adtyTelegramBotStored {
	id := b.Id
	if id == 0 {
		if b.Purpose == AdtyTelegramPurposeAdmin {
			id = 2
		} else {
			id = 1
		}
	}
	return adtyTelegramBotStored{
		Id:               id,
		Purpose:          b.Purpose,
		BotId:            b.BotId,
		Username:         b.Username,
		TokenCipher:      b.TokenCipher,
		TokenMask:        b.TokenMask,
		WebhookHash:      b.WebhookHash,
		IdentityHash:     b.IdentityHash,
		Enabled:          b.Enabled,
		IdentityVerified: b.IdentityVerified,
		SavedAt:          b.SavedAt,
		TestedAt:         b.TestedAt,
	}
}

func adtyTelegramBotKey(purpose string) string {
	return adtyStoreTelegramBotPrefix + strings.TrimSpace(purpose)
}

func GetAdtyTelegramBot(db *gorm.DB, purpose string) (*AdtyTelegramBot, bool, error) {
	var stored adtyTelegramBotStored
	found, err := ReadOptionStoreJSON(db, adtyTelegramBotKey(purpose), &stored)
	if err != nil || !found {
		return nil, false, err
	}
	row := stored.toModel()
	return &row, true, nil
}

func GetEnabledAdtyTelegramBot(db *gorm.DB, purpose string) (*AdtyTelegramBot, bool, error) {
	row, found, err := GetAdtyTelegramBot(db, purpose)
	if err != nil || !found || row == nil || !row.Enabled {
		return nil, false, err
	}
	return row, true, nil
}

func LockAdtyTelegramBotTx(tx *gorm.DB, purpose string) (*AdtyTelegramBot, bool, error) {
	var stored adtyTelegramBotStored
	found, err := ReadOptionStoreJSONForUpdate(tx, adtyTelegramBotKey(purpose), &stored)
	if err != nil || !found {
		return nil, false, err
	}
	row := stored.toModel()
	return &row, true, nil
}

func SaveAdtyTelegramBotRow(db *gorm.DB, bot AdtyTelegramBot) error {
	return WriteOptionStoreJSON(db, adtyTelegramBotKey(bot.Purpose), fromTelegramBot(bot))
}

func HasConfiguredAdtyTelegramBots(db *gorm.DB) bool {
	if db == nil {
		return false
	}
	for _, purpose := range []string{AdtyTelegramPurposeUser, AdtyTelegramPurposeAdmin} {
		row, found, err := GetAdtyTelegramBot(db, purpose)
		if err == nil && found && row != nil && row.Enabled && row.TokenCipher != "" {
			return true
		}
	}
	return false
}

// AdtyTelegramChallenge is a one-time website bind credential. The plaintext is not stored.
// Stored in Redis with TTL (or in-process DB-scoped TTL map when Redis is disabled).
type AdtyTelegramChallenge struct {
	Id               int64  `json:"id"`
	UserId           int    `json:"user_id"`
	SiteId           int    `json:"site_id"`
	Purpose          string `json:"purpose"`
	CodeHash         string `json:"code_hash"`
	BotIdentity      string `json:"bot_identity"`
	TelegramUserId   int64  `json:"telegram_user_id"`
	TelegramUsername string `json:"telegram_username"`
	ExpiresAt        int64  `json:"expires_at"`
	SeenAt           int64  `json:"seen_at"`
	UsedAt           int64  `json:"used_at"`
	CreatedAt        int64  `json:"created_at"`
}

const (
	adtyTelegramChallengeRedisPrefix = "adty:tg_challenge:"
	adtyTelegramChallengeUserPrefix  = "adty:tg_challenge_user:"
)

var (
	adtyTelegramChallengeMu   sync.Mutex
	adtyTelegramChallengeByDB = map[*gorm.DB]map[string]AdtyTelegramChallenge{}
)

func adtyTelegramChallengeRedisKey(codeHash string) string {
	return adtyTelegramChallengeRedisPrefix + codeHash
}

func adtyTelegramChallengeUserKey(userID int, purpose string) string {
	return fmt.Sprintf("%s%d:%s", adtyTelegramChallengeUserPrefix, userID, purpose)
}

func adtyTelegramChallengeSiteKey(siteID int) string {
	return fmt.Sprintf("adty:tg:chal:site:%d", siteID)
}

const adtyTelegramStageCASScript = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
	redis.call('SET', KEYS[1], ARGV[2], 'PX', ARGV[3])
	return 1
end
return 0
`

func CreateAdtyTelegramChallenge(row AdtyTelegramChallenge) error {
	now := time.Now().Unix()
	if row.CreatedAt == 0 {
		row.CreatedAt = now
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		userKey := adtyTelegramChallengeUserKey(row.UserId, row.Purpose)
		if prevHash, err := common.RDB.Get(ctx, userKey).Result(); err == nil && prevHash != "" {
			_ = common.RDB.Del(ctx, adtyTelegramChallengeRedisKey(prevHash)).Err()
		}
		ttl := time.Duration(row.ExpiresAt-now) * time.Second
		if ttl < time.Minute {
			ttl = 15 * time.Minute
		}
		raw, err := common.Marshal(row)
		if err != nil {
			return err
		}
		pipe := common.RDB.Pipeline()
		pipe.Set(ctx, adtyTelegramChallengeRedisKey(row.CodeHash), string(raw), ttl)
		pipe.Set(ctx, userKey, row.CodeHash, ttl)
		if row.SiteId > 0 {
			siteKey := adtyTelegramChallengeSiteKey(row.SiteId)
			pipe.SAdd(ctx, siteKey, row.CodeHash)
			pipe.Expire(ctx, siteKey, max(ttl, time.Hour))
		}
		_, err = pipe.Exec(ctx)
		return err
	}
	adtyTelegramChallengeMu.Lock()
	defer adtyTelegramChallengeMu.Unlock()
	store := adtyTelegramChallengeByDB[DB]
	if store == nil {
		store = make(map[string]AdtyTelegramChallenge)
		adtyTelegramChallengeByDB[DB] = store
	}
	for k, existing := range store {
		if existing.ExpiresAt < now-3600 || (existing.UserId == row.UserId && existing.Purpose == row.Purpose && existing.UsedAt == 0) {
			delete(store, k)
		}
	}
	store[row.CodeHash] = row
	return nil
}

func GetAdtyTelegramChallenge(codeHash string) (AdtyTelegramChallenge, bool, error) {
	if codeHash == "" {
		return AdtyTelegramChallenge{}, false, nil
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		raw, err := common.RDB.Get(ctx, adtyTelegramChallengeRedisKey(codeHash)).Result()
		if err != nil {
			if err == redis.Nil {
				return AdtyTelegramChallenge{}, false, nil
			}
			return AdtyTelegramChallenge{}, false, err
		}
		var row AdtyTelegramChallenge
		if err := common.Unmarshal([]byte(raw), &row); err != nil {
			return AdtyTelegramChallenge{}, false, err
		}
		return row, true, nil
	}
	adtyTelegramChallengeMu.Lock()
	defer adtyTelegramChallengeMu.Unlock()
	store := adtyTelegramChallengeByDB[DB]
	if store == nil {
		return AdtyTelegramChallenge{}, false, nil
	}
	row, ok := store[codeHash]
	return row, ok, nil
}

func StageAdtyTelegramChallenge(codeHash, purpose, botIdentity string, tgUserID int64, tgUsername string, validate func(AdtyTelegramChallenge) error) (bool, error) {
	now := time.Now().Unix()
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		origRaw, err := common.RDB.Get(ctx, adtyTelegramChallengeRedisKey(codeHash)).Result()
		cancel()
		if err != nil {
			if err == redis.Nil {
				return false, nil
			}
			return false, err
		}
		var row AdtyTelegramChallenge
		if err := common.Unmarshal([]byte(origRaw), &row); err != nil {
			return false, err
		}
		if row.Purpose != purpose || row.UsedAt != 0 || row.SeenAt != 0 || row.ExpiresAt < now || row.BotIdentity != botIdentity {
			return false, nil
		}
		if validate != nil {
			if err := validate(row); err != nil {
				return false, err
			}
		}
		row.TelegramUserId = tgUserID
		row.TelegramUsername = tgUsername
		row.SeenAt = now
		ttl := time.Duration(row.ExpiresAt-now) * time.Second
		if ttl < time.Second {
			ttl = time.Second
		}
		nextRaw, err := common.Marshal(row)
		if err != nil {
			return false, err
		}
		casCtx, casCancel := common.RedisOpContext()
		defer casCancel()
		res, err := common.RDB.Eval(casCtx, adtyTelegramStageCASScript,
			[]string{adtyTelegramChallengeRedisKey(codeHash)}, origRaw, string(nextRaw), ttl.Milliseconds()).Int()
		if err != nil {
			return false, err
		}
		return res == 1, nil
	}
	adtyTelegramChallengeMu.Lock()
	var row AdtyTelegramChallenge
	var found bool
	if store := adtyTelegramChallengeByDB[DB]; store != nil {
		row, found = store[codeHash]
	}
	adtyTelegramChallengeMu.Unlock()
	if !found || row.Purpose != purpose || row.UsedAt != 0 || row.SeenAt != 0 || row.ExpiresAt < now || row.BotIdentity != botIdentity {
		return false, nil
	}
	if validate != nil {
		if err := validate(row); err != nil {
			return false, err
		}
	}
	adtyTelegramChallengeMu.Lock()
	defer adtyTelegramChallengeMu.Unlock()
	store := adtyTelegramChallengeByDB[DB]
	if store == nil {
		return false, nil
	}
	cur, ok := store[codeHash]
	if !ok || cur.Purpose != purpose || cur.UsedAt != 0 || cur.SeenAt != 0 || cur.ExpiresAt < now || cur.BotIdentity != botIdentity {
		return false, nil
	}
	cur.TelegramUserId = tgUserID
	cur.TelegramUsername = tgUsername
	cur.SeenAt = now
	store[codeHash] = cur
	return true, nil
}

func MarkAdtyTelegramChallengeUsed(codeHash string) error {
	if codeHash == "" {
		return nil
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		return common.RDB.Del(ctx, adtyTelegramChallengeRedisKey(codeHash)).Err()
	}
	adtyTelegramChallengeMu.Lock()
	defer adtyTelegramChallengeMu.Unlock()
	if store := adtyTelegramChallengeByDB[DB]; store != nil {
		if row, ok := store[codeHash]; ok {
			row.UsedAt = time.Now().Unix()
			store[codeHash] = row
		}
	}
	return nil
}

func InvalidateAdtyTelegramChallenges(userID int, purpose string) error {
	if userID <= 0 {
		return nil
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		purposes := []string{purpose}
		if purpose == "" {
			purposes = []string{AdtyTelegramPurposeUser, AdtyTelegramPurposeAdmin}
		}
		for _, p := range purposes {
			uKey := adtyTelegramChallengeUserKey(userID, p)
			if hash, err := common.RDB.Get(ctx, uKey).Result(); err == nil && hash != "" {
				_ = common.RDB.Del(ctx, adtyTelegramChallengeRedisKey(hash), uKey).Err()
			}
		}
		return nil
	}
	adtyTelegramChallengeMu.Lock()
	defer adtyTelegramChallengeMu.Unlock()
	store := adtyTelegramChallengeByDB[DB]
	if store == nil {
		return nil
	}
	for k, row := range store {
		if row.UserId == userID && (purpose == "" || row.Purpose == purpose) {
			delete(store, k)
		}
	}
	return nil
}

func InvalidateAdtyTelegramChallengesBySite(siteID int) {
	if siteID <= 0 {
		return
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := common.RedisOpContext()
		siteKey := adtyTelegramChallengeSiteKey(siteID)
		hashes, err := common.RDB.SMembers(ctx, siteKey).Result()
		if err == nil {
			keys := make([]string, 0, len(hashes)+1)
			keys = append(keys, siteKey)
			for _, hash := range hashes {
				if hash != "" {
					keys = append(keys, adtyTelegramChallengeRedisKey(hash))
				}
			}
			if len(keys) > 0 {
				_ = common.RDB.Del(ctx, keys...).Err()
			}
		}
		cancel()
	}
	adtyTelegramChallengeMu.Lock()
	defer adtyTelegramChallengeMu.Unlock()
	store := adtyTelegramChallengeByDB[DB]
	for k, row := range store {
		if row.SiteId == siteID {
			delete(store, k)
		}
	}
}

// AdtyTelegramBinding stores a notification relationship. It is not a login identity.
type AdtyTelegramBinding struct {
	Id             int64  `json:"id"`
	UserId         int    `json:"user_id" gorm:"uniqueIndex:idx_adty_tg_bind,priority:1"`
	Purpose        string `json:"purpose" gorm:"uniqueIndex:idx_adty_tg_bind,priority:2;type:varchar(16)"`
	SiteId         int    `json:"site_id" gorm:"index"`
	TelegramUserId int64  `json:"telegram_user_id" gorm:"index"`
	BotIdentity    string `json:"-" gorm:"type:varchar(64)"`
	Status         string `json:"status" gorm:"type:varchar(24);index"`
	CreatedAt      int64  `json:"created_at" gorm:"autoCreateTime"`
}

func (AdtyTelegramBinding) TableName() string { return "adty_telegram_bindings" }

// AdtyTelegramDelivery is a projection of a Telegram outbound notice stored in
// unified adty_outbox_deliveries with channel='telegram'.
type AdtyTelegramDelivery struct {
	Id          int64  `json:"id"`
	EventKey    string `json:"event_key"`
	UserId      int    `json:"user_id"`
	Purpose     string `json:"purpose"`
	SiteId      int    `json:"site_id"`
	BindingId   int64  `json:"binding_id"`
	Status      string `json:"status"`
	Attempts    int    `json:"attempts"`
	NextRetryAt int64  `json:"next_retry_at"`
	Body        string `json:"body"`
	LastError   string `json:"last_error"`
	Public      bool   `json:"public"`
	Channel     string `json:"channel"`
	CreatedAt   int64  `json:"created_at"`
}
