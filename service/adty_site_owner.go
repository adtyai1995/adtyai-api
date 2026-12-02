package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 站长中心（任务 11.6）和站长能看到什么（任务 11.7）。
// 原则：站长对客户能看到的，不超过客户自己在控制台里看到的，再去掉个人信息；另外加上站长自己的经营数据。
// 每个查询都带 site_id = 本站，别的站和主站的数据一律看不到。

var (
	ErrAdtySiteNotOwner      = common.NewMessage("You do not have an open site")
	ErrAdtySiteHidden        = common.NewMessage("The platform does not show this information")
	ErrAdtySiteClosing       = common.NewMessage("This site is closing and can only be viewed")
)

// AdtyOwnerSite 取用户是站长的、对客户开放的站（active、closing）；不是站长返回 ErrAdtySiteNotOwner。
func AdtyOwnerSite(userId int) (*model.AdtySite, error) {
	var sites []model.AdtySite
	if err := model.DB.Where("owner_user_id = ? AND status IN ?", userId,
		[]string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).Limit(1).Find(&sites).Error; err != nil {
		return nil, err
	}
	if len(sites) == 0 {
		return nil, ErrAdtySiteNotOwner
	}
	return &sites[0], nil
}

var adtySiteOwnerStrictStatuses = []string{
	model.AdtySiteStatusActive,
	model.AdtySiteStatusClosing,
	model.AdtySiteStatusDeleting,
}

var adtySiteOwnerAnyStatuses = []string{
	model.AdtySiteStatusActive,
	model.AdtySiteStatusClosing,
	model.AdtySiteStatusClosed,
	model.AdtySiteStatusDeleting,
}

const (
	adtySiteOwnerCacheLocalTTL     = 5 * time.Second
	adtySiteOwnerCacheRedisTTL     = 30 * time.Second
	adtySiteOwnerCacheMaxEntries   = 4096
	adtySiteOwnerInvalidateChannel = "adty:site_owner:invalidate"
)

type adtySiteOwnerCacheKey struct {
	db     *gorm.DB
	userID int
	mode   string
}

type adtySiteOwnerCacheEntry struct {
	isOwner   bool
	expiresAt time.Time
}

var (
	adtySiteOwnerCacheMu        sync.RWMutex
	adtySiteOwnerCacheMap       = make(map[adtySiteOwnerCacheKey]adtySiteOwnerCacheEntry)
	adtySiteOwnerCacheForceTest atomic.Bool
)

func adtySiteOwnerCacheEnabled(db *gorm.DB) bool {
	if db == nil {
		return false
	}
	if adtySiteOwnerCacheForceTest.Load() {
		return true
	}
	return db.Dialector != nil && db.Dialector.Name() != "sqlite"
}

func adtySiteOwnerRedisKey(userID int, mode string) string {
	return "adty:site_owner:" + mode + ":" + strconv.Itoa(userID)
}

func getCachedAdtySiteOwner(db *gorm.DB, userID int, mode string) (bool, bool) {
	if !adtySiteOwnerCacheEnabled(db) {
		return false, false
	}
	key := adtySiteOwnerCacheKey{db: db, userID: userID, mode: mode}
	now := time.Now()
	adtySiteOwnerCacheMu.RLock()
	entry, ok := adtySiteOwnerCacheMap[key]
	adtySiteOwnerCacheMu.RUnlock()
	if ok && now.Before(entry.expiresAt) {
		return entry.isOwner, true
	}
	if common.RedisEnabled && common.RDB != nil {
		if raw, err := common.RedisGet(adtySiteOwnerRedisKey(userID, mode)); err == nil && (raw == "0" || raw == "1") {
			isOwner := raw == "1"
			setLocalAdtySiteOwnerCache(key, isOwner, now)
			return isOwner, true
		}
	}
	return false, false
}

func setLocalAdtySiteOwnerCache(key adtySiteOwnerCacheKey, isOwner bool, now time.Time) {
	adtySiteOwnerCacheMu.Lock()
	if len(adtySiteOwnerCacheMap) >= adtySiteOwnerCacheMaxEntries {
		clear(adtySiteOwnerCacheMap)
	}
	adtySiteOwnerCacheMap[key] = adtySiteOwnerCacheEntry{
		isOwner:   isOwner,
		expiresAt: now.Add(adtySiteOwnerCacheLocalTTL),
	}
	adtySiteOwnerCacheMu.Unlock()
}

func storeCachedAdtySiteOwner(db *gorm.DB, userID int, mode string, isOwner bool) {
	if !adtySiteOwnerCacheEnabled(db) {
		return
	}
	now := time.Now()
	setLocalAdtySiteOwnerCache(adtySiteOwnerCacheKey{db: db, userID: userID, mode: mode}, isOwner, now)
	if common.RedisEnabled && common.RDB != nil {
		val := "0"
		if isOwner {
			val = "1"
		}
		_ = common.RedisSet(adtySiteOwnerRedisKey(userID, mode), val, adtySiteOwnerCacheRedisTTL)
	}
}

func evictLocalAdtySiteOwnerCache(userID int) {
	adtySiteOwnerCacheMu.Lock()
	if userID <= 0 {
		clear(adtySiteOwnerCacheMap)
	} else {
		for k := range adtySiteOwnerCacheMap {
			if k.userID == userID {
				delete(adtySiteOwnerCacheMap, k)
			}
		}
	}
	adtySiteOwnerCacheMu.Unlock()
}

// InvalidateAdtySiteOwnerCache evicts local + Redis cached ownership status
// for userID (or all users when userID <= 0) and notifies peer nodes.
func InvalidateAdtySiteOwnerCache(userID int) {
	evictLocalAdtySiteOwnerCache(userID)
	if common.RedisEnabled && common.RDB != nil {
		if userID > 0 {
			_ = common.RedisDel(adtySiteOwnerRedisKey(userID, "strict"))
			_ = common.RedisDel(adtySiteOwnerRedisKey(userID, "active"))
			_ = common.RedisDel(adtySiteOwnerRedisKey(userID, "any"))
		} else {
			scanCtx, scanCancel := context.WithTimeout(context.Background(), 5*time.Second)
			var cursor uint64
			for {
				keys, nextCursor, err := common.RDB.Scan(scanCtx, cursor, "adty:site_owner:*", 200).Result()
				if err != nil {
					break
				}
				if len(keys) > 0 {
					_ = common.RDB.Unlink(scanCtx, keys...).Err()
				}
				cursor = nextCursor
				if cursor == 0 {
					break
				}
			}
			scanCancel()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = common.RDB.Publish(ctx, common.RedisPubSubTopic(adtySiteOwnerInvalidateChannel), strconv.Itoa(userID)).Err()
		cancel()
	}
}

// StartAdtySiteOwnerCacheSubscriber subscribes to cross-node site-owner cache
// invalidation broadcasts with exponential backoff reconnect and exits cleanly
// when ctx is canceled.
func StartAdtySiteOwnerCacheSubscriber(ctx context.Context) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	const (
		minBackoff = time.Second
		maxBackoff = 30 * time.Second
	)
	backoff := minBackoff
	topic := common.RedisPubSubTopic(adtySiteOwnerInvalidateChannel)
	for {
		if ctx.Err() != nil {
			return
		}
		pubsub := common.RDB.Subscribe(ctx, topic)
		if _, err := pubsub.Receive(ctx); err != nil {
			_ = pubsub.Close()
			if ctx.Err() != nil {
				return
			}
			common.SysError(common.LogText("site-owner cache subscriber connect failed, retrying in %v: %v", backoff, err))
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		// Evict local cache after (re)subscribing so no stale state survives a disconnect window.
		evictLocalAdtySiteOwnerCache(0)
		backoff = minBackoff

		ch := pubsub.Channel()
		disconnected := false
		for !disconnected {
			select {
			case <-ctx.Done():
				_ = pubsub.Close()
				return
			case msg, ok := <-ch:
				if !ok {
					disconnected = true
					break
				}
				uid, _ := strconv.Atoi(strings.TrimSpace(msg.Payload))
				evictLocalAdtySiteOwnerCache(uid)
			}
		}
		_ = pubsub.Close()
		if ctx.Err() != nil {
			return
		}
		common.SysError(common.LogText("site-owner cache subscriber disconnected, reconnecting in %v", backoff))
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// AdtyIsSiteOwnerStrict reports whether userId owns an open or hard-deleting
// subsite (active, paused, closing, or deleting) independently of the global
// reseller switch. Security/isolation callers MUST use this and fail closed
// when err != nil (R4-05).
func AdtyIsSiteOwnerStrict(userId int) (bool, error) {
	if userId <= 0 {
		return false, nil
	}
	if model.DB == nil {
		return false, errors.New("database is unavailable")
	}
	if cached, hit := getCachedAdtySiteOwner(model.DB, userId, "strict"); hit {
		return cached, nil
	}
	var count int64
	if err := model.DB.Model(&model.AdtySite{}).Where("owner_user_id = ? AND status IN ?", userId, adtySiteOwnerStrictStatuses).Count(&count).Error; err != nil {
		return false, err
	}
	isOwner := count > 0
	storeCachedAdtySiteOwner(model.DB, userId, "strict", isOwner)
	return isOwner, nil
}

// AdtyIsAnySiteOwnerStrict reports whether userId owns ANY subsite (including
// archived closed subsites) for permanent pure-admin isolation (GAP-P1-12 / A.16.6).
func AdtyIsAnySiteOwnerStrict(userId int) (bool, error) {
	if userId <= 0 {
		return false, nil
	}
	if model.DB == nil {
		return false, errors.New("database is unavailable")
	}
	if cached, hit := getCachedAdtySiteOwner(model.DB, userId, "any"); hit {
		return cached, nil
	}
	hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
	if err != nil {
		return false, err
	}
	if !hasSiteTable {
		return false, nil
	}
	var count int64
	if err := model.DB.Model(&model.AdtySite{}).Where("owner_user_id = ? AND status IN ?", userId, adtySiteOwnerAnyStatuses).Count(&count).Error; err != nil {
		return false, err
	}
	isOwner := count > 0
	storeCachedAdtySiteOwner(model.DB, userId, "any", isOwner)
	return isOwner, nil
}

// AdtyIsArchivedSiteOwnerOnlyStrict reports whether userId owns at least one
// closed (archived) subsite and NO active/closing/deleting subsite (GAP-P1-12).
func AdtyIsArchivedSiteOwnerOnlyStrict(userId int) (bool, error) {
	if userId <= 0 {
		return false, nil
	}
	if model.DB == nil {
		return false, errors.New("database is unavailable")
	}
	hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
	if err != nil {
		return false, err
	}
	if !hasSiteTable {
		return false, nil
	}
	var openCount int64
	if err := model.DB.Model(&model.AdtySite{}).Where("owner_user_id = ? AND status IN ?", userId, adtySiteOwnerStrictStatuses).Count(&openCount).Error; err != nil {
		return false, err
	}
	if openCount > 0 {
		return false, nil
	}
	var closedCount int64
	if err := model.DB.Model(&model.AdtySite{}).Where("owner_user_id = ? AND status = ?", userId, model.AdtySiteStatusClosed).Count(&closedCount).Error; err != nil {
		return false, err
	}
	return closedCount > 0, nil
}

// AdtySiteOwnerIDSet returns the set of userIDs that currently own an open or
// hard-deleting subsite using the same authoritative status list as
// AdtyIsSiteOwnerStrict.
func AdtySiteOwnerIDSet(userIDs []int) (map[int]bool, error) {
	result := map[int]bool{}
	if len(userIDs) == 0 || model.DB == nil {
		return result, nil
	}
	hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
	if err != nil || !hasSiteTable {
		return result, err
	}
	var ownerIDs []int
	if err := model.DB.Model(&model.AdtySite{}).
		Where("owner_user_id IN ? AND status IN ?", userIDs, adtySiteOwnerStrictStatuses).
		Distinct("owner_user_id").
		Pluck("owner_user_id", &ownerIDs).Error; err != nil {
		return nil, err
	}
	for _, oid := range ownerIDs {
		result[oid] = true
	}
	return result, nil
}

// AdtyArchivedSiteOwnerIDSet returns the set of userIDs that own any archived (closed)
// subsite so admin user listings prevent promoting archived owners to admin.
func AdtyArchivedSiteOwnerIDSet(userIDs []int) (map[int]bool, error) {
	result := map[int]bool{}
	if len(userIDs) == 0 || model.DB == nil {
		return result, nil
	}
	hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
	if err != nil || !hasSiteTable {
		return result, err
	}
	var ownerIDs []int
	if err := model.DB.Model(&model.AdtySite{}).
		Where("owner_user_id IN ? AND status = ?", userIDs, model.AdtySiteStatusClosed).
		Distinct("owner_user_id").
		Pluck("owner_user_id", &ownerIDs).Error; err != nil {
		return nil, err
	}
	for _, oid := range ownerIDs {
		result[oid] = true
	}
	return result, nil
}

// AdtyIsActiveSiteOwnerStrict reports whether userId currently owns an active
// or closing subsite eligible to grant owner management scopes/navigation.
func AdtyIsActiveSiteOwnerStrict(userId int) (bool, error) {
	if userId <= 0 {
		return false, nil
	}
	if model.DB == nil {
		return false, errors.New("database is unavailable")
	}
	if cached, hit := getCachedAdtySiteOwner(model.DB, userId, "active"); hit {
		return cached, nil
	}
	var count int64
	if err := model.DB.Model(&model.AdtySite{}).Where("owner_user_id = ? AND status IN ?", userId,
		[]string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).Count(&count).Error; err != nil {
		return false, err
	}
	isOwner := count > 0
	storeCachedAdtySiteOwner(model.DB, userId, "active", isOwner)
	return isOwner, nil
}

// AdtyIsSiteOwnerStrictTx is the transactional variant of AdtyIsSiteOwnerStrict.
func AdtyIsSiteOwnerStrictTx(tx *gorm.DB, userId int) (bool, error) {
	if userId <= 0 {
		return false, nil
	}
	if tx == nil {
		tx = model.DB
	}
	if tx == nil {
		return false, errors.New("database is unavailable")
	}
	var count int64
	if err := tx.Model(&model.AdtySite{}).Where("owner_user_id = ? AND status IN ?", userId,
		[]string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing, model.AdtySiteStatusDeleting}).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// AdtyIsSiteOwner 说明用户现在有没有对客户开放的站（站长中心入口与纯管理隔离判定）。
// 不依赖全局分站总开关，避免总开关临时关闭时在营站长绕过纯管理端隔离。
func AdtyIsSiteOwner(userId int) bool {
	isOwner, err := AdtyIsSiteOwnerStrict(userId)
	if err != nil {
		return false
	}
	return isOwner
}

// ArchivedAdtyOwnerSites limits the accounting selector to the caller's closed
// sites. It never grants management access.
func ArchivedAdtyOwnerSites(tx *gorm.DB, ownerID int) *gorm.DB {
	return tx.Model(&model.AdtySite{}).Where("owner_user_id = ? AND status = ?", ownerID, model.AdtySiteStatusClosed)
}

// AdtyHasArchivedSite controls the historical finance entry independently of new site enrollment.
func AdtyHasArchivedSite(userID int) bool {
	var count int64
	return userID > 0 && ArchivedAdtyOwnerSites(model.DB, userID).Count(&count).Error == nil && count > 0
}

// AdtySiteVisibility 是这个站长能看到的范围：全局默认 adty_reseller_setting.visibility，站点的 Visibility 逐项覆盖（只有管理员能改）。
// 没设的项用 11.7 的初始值。
func AdtySiteVisibility(site *model.AdtySite) map[string]string {
	result := make(map[string]string, len(adty_setting.ResellerVisibilityKeys))
	for key, value := range adty_setting.ResellerVisibilityKeys {
		result[key] = value
	}
	for key, value := range resellerSetting().Visibility {
		if _, ok := result[key]; ok {
			result[key] = value
		}
	}
	if site != nil && strings.TrimSpace(site.Visibility) != "" {
		override := map[string]string{}
		if err := common.UnmarshalJsonStr(site.Visibility, &override); err == nil {
			for key, value := range override {
				if _, ok := result[key]; ok {
					result[key] = value
				}
			}
		}
	}
	return result
}

// adtyVisible 说明这一项是不是对站长打开。
func adtyVisible(visibility map[string]string, key string) bool {
	return visibility[key] == "on"
}

// AdtyMaskEmail 把邮箱打码成 a***@gmail.com：本地部分只留第一个字符；不是邮箱时只留第一个字符。
func AdtyMaskEmail(email string) string {
	email = strings.TrimSpace(email)
	if email == "" {
		return ""
	}
	local, domain, ok := strings.Cut(email, "@")
	first := []rune(local)
	head := ""
	if len(first) > 0 {
		head = string(first[0])
	}
	if !ok {
		return head + "***"
	}
	return head + "***@" + domain
}

// adtyOwnerEmail follows customer_email: full only when that visibility is explicitly full.
// AdtyOwnerVisibleEmail is the email a site owner may see under the current visibility map.
func AdtyOwnerVisibleEmail(email string, visibility map[string]string) string {
	if visibility["customer_email"] == "full" {
		return email
	}
	return AdtyMaskEmail(email)
}

func adtyOwnerEmail(email string, visibility map[string]string) string {
	return AdtyOwnerVisibleEmail(email, visibility)
}

// AdtyOwnerCustomer 是站长看到的一个客户：没有 IP、设备、第三方登录、手机号、风控依据。
type AdtyOwnerCustomer struct {
	Id                  int                  `json:"id"`
	Username            string               `json:"username"`
	Email               string               `json:"email"`
	Status              int                  `json:"status"`
	Group               string               `json:"group"`
	CreatedAt           int64                `json:"created_at"`
	Balance             *int                 `json:"balance,omitempty"`    // customer_balance 关着时不返回
	UsedQuota           *int                 `json:"used_quota,omitempty"` // customer_usage 关着时不返回
	WalletLotProjection *WalletLotProjection `json:"wallet_lot_projection,omitempty"`
	RiskFlag            string               `json:"risk_flag,omitempty"` // 只给类别（self_use | migration），不给判断依据
	Reviewed            bool                 `json:"reviewed"`
	LastActive          int64                `json:"last_active,omitempty"`
}

func adtyOwnerCustomerView(visibility map[string]string, user model.User, customer model.AdtySiteCustomer) (AdtyOwnerCustomer, error) {
	var projMap map[int]WalletLotProjection
	if adtyVisible(visibility, "customer_balance") {
		if proj, ok, err := ProjectWalletLotsForUser(&user); err != nil {
			return AdtyOwnerCustomer{}, err
		} else if ok {
			projMap = map[int]WalletLotProjection{user.Id: proj}
		}
	}
	var usageMap map[int]int
	if adtyVisible(visibility, "customer_usage") {
		used, err := adtyUsageSinceJoin(user.Id, customer.JoinedAt, user.UsedQuota)
		if err != nil {
			return AdtyOwnerCustomer{}, err
		}
		usageMap = map[int]int{user.Id: used}
	}
	return adtyOwnerCustomerViewWithPreload(visibility, user, customer, projMap, usageMap), nil
}

// AdtyOwnerVisibleCustomerRiskFlag whitelists risk flags that may be shown to
// site owners/staff (self_use and migration only), stripping platform-internal
// partner_overlap and any unknown flags so referrer-site relationships never leak.
func AdtyOwnerVisibleCustomerRiskFlag(flag string) string {
	switch flag {
	case model.AdtySiteRiskSelfUse, model.AdtySiteRiskMigration:
		return flag
	default:
		return ""
	}
}

func adtyOwnerVisibleCustomerRiskFlag(flag string) string {
	return AdtyOwnerVisibleCustomerRiskFlag(flag)
}

func adtyOwnerCustomerViewWithPreload(visibility map[string]string, user model.User, customer model.AdtySiteCustomer, projMap map[int]WalletLotProjection, usageMap map[int]int) AdtyOwnerCustomer {
	view := AdtyOwnerCustomer{
		Id: user.Id, Username: user.Username, Email: adtyOwnerEmail(user.Email, visibility), Status: user.Status,
		Group: user.Group, CreatedAt: user.CreatedAt, RiskFlag: adtyOwnerVisibleCustomerRiskFlag(customer.RiskFlag), Reviewed: customer.Reviewed,
	}
	if adtyVisible(visibility, "customer_balance") {
		balance := user.ToBaseUser().Quota
		view.Balance = &balance
		if proj, ok := projMap[user.Id]; ok {
			p := proj
			view.WalletLotProjection = &p
		}
	}
	if adtyVisible(visibility, "customer_usage") {
		if used, ok := usageMap[user.Id]; ok {
			u := used
			view.UsedQuota = &u
		}
	}
	return view
}

// adtyUsageSinceJoinBatch computes joined-since usage for a page of customers using at most one LOG_DB query.
func adtyUsageSinceJoinBatch(users []model.User, rows map[int]model.AdtySiteCustomer) (map[int]int, error) {
	result := make(map[int]int, len(users))
	if len(users) == 0 {
		return result, nil
	}
	type joinFilter struct {
		userID   int
		joinedAt int64
	}
	needQuery := make([]joinFilter, 0, len(users))
	for _, user := range users {
		joinedAt := rows[user.Id].JoinedAt
		if joinedAt <= 0 {
			result[user.Id] = user.UsedQuota
			continue
		}
		result[user.Id] = 0
		needQuery = append(needQuery, joinFilter{userID: user.Id, joinedAt: joinedAt})
	}
	if len(needQuery) == 0 || model.LOG_DB == nil {
		return result, nil
	}
	var conds []string
	args := make([]any, 0, len(needQuery)*2)
	for _, f := range needQuery {
		conds = append(conds, "(user_id = ? AND created_at >= ?)")
		args = append(args, f.userID, f.joinedAt)
	}
	type usageRow struct {
		UserId int
		Type   int
		Total  int64
	}
	var agg []usageRow
	if err := model.LOG_DB.Model(&model.Log{}).
		Select("user_id, type, COALESCE(SUM(quota), 0) AS total").
		Where("type IN ?", []int{model.LogTypeConsume, model.LogTypeRefund}).
		Where("("+strings.Join(conds, " OR ")+")", args...).
		Group("user_id, type").
		Scan(&agg).Error; err != nil {
		return nil, err
	}
	consumeByUser := make(map[int]int64, len(needQuery))
	refundByUser := make(map[int]int64, len(needQuery))
	for _, row := range agg {
		switch row.Type {
		case model.LogTypeConsume:
			consumeByUser[row.UserId] = row.Total
		case model.LogTypeRefund:
			refundByUser[row.UserId] = row.Total
		}
	}
	for _, f := range needQuery {
		used := consumeByUser[f.userID] - refundByUser[f.userID]
		if used < 0 {
			used = 0
		}
		result[f.userID] = int(used)
	}
	return result, nil
}

// adtyUsageSinceJoin 只统计客户加入本站之后的用量。转站会把 JoinedAt 改成转站时间，
// users.used_quota 含转入前的累计，不能直接给新站长。
func adtyOwnerJoinedAt(userId int) (int64, error) {
	rows, err := adtySiteCustomerRows([]int{userId})
	if err != nil {
		return 0, err
	}
	return rows[userId].JoinedAt, nil
}

func adtyUsageSinceJoin(userId int, joinedAt int64, fallback int) (int, error) {
	if joinedAt <= 0 {
		return fallback, nil
	}
	if model.LOG_DB == nil {
		return 0, nil
	}
	var consume, refund int64
	base := model.LOG_DB.Model(&model.Log{}).Where("user_id = ? AND created_at >= ?", userId, joinedAt)
	if err := base.Where("type = ?", model.LogTypeConsume).Select("COALESCE(SUM(quota),0)").Scan(&consume).Error; err != nil {
		return 0, err
	}
	if err := model.LOG_DB.Model(&model.Log{}).Where("user_id = ? AND created_at >= ? AND type = ?", userId, joinedAt, model.LogTypeRefund).
		Select("COALESCE(SUM(quota),0)").Scan(&refund).Error; err != nil {
		return 0, err
	}
	used := consume - refund
	if used < 0 {
		return 0, nil
	}
	return int(used), nil
}

var adtyOwnerCustomerColumns = []string{"id", "username", "email", "status", "group", "created_at", "quota", "quota_pending", "used_quota"}

func adtySiteCustomerRows(userIds []int) (map[int]model.AdtySiteCustomer, error) {
	rows := map[int]model.AdtySiteCustomer{}
	if len(userIds) == 0 {
		return rows, nil
	}
	var customers []model.AdtySiteCustomer
	if err := model.DB.Where("user_id IN ?", userIds).Find(&customers).Error; err != nil {
		return nil, err
	}
	for _, customer := range customers {
		rows[customer.UserId] = customer
	}
	return rows, nil
}

func adtyExcludeIndependentTeamEmployees(query *gorm.DB) (*gorm.DB, error) {
	if query == nil || model.DB == nil {
		return query, nil
	}
	ready, err := adtyTeamTableReadyForStrict(model.DB, &model.AdtyTeamMember{})
	if err != nil {
		return nil, err
	}
	if !ready {
		return query, nil
	}
	return query.Where("NOT EXISTS (SELECT 1 FROM adty_team_members m WHERE m.user_id = users.id AND m.independent_employee = ?)", true), nil
}

// ListAdtyOwnerCustomers 按注册时间分页列出本站客户（不支持模糊搜索，11.7）。
func ListAdtyOwnerCustomers(site *model.AdtySite, offset, limit int) ([]AdtyOwnerCustomer, int64, error) {
	query, err := adtyExcludeIndependentTeamEmployees(model.DB.Model(&model.User{}).Where("site_id = ? AND staff_site_id = 0", site.Id))
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var users []model.User
	if err := query.Select(adtyOwnerCustomerColumns).Order("id DESC").Offset(offset).Limit(limit).Find(&users).Error; err != nil {
		return nil, 0, err
	}
	ids := make([]int, 0, len(users))
	for _, user := range users {
		ids = append(ids, user.Id)
	}
	rows, err := adtySiteCustomerRows(ids)
	if err != nil {
		return nil, 0, err
	}
	visibility := AdtySiteVisibility(site)
	var projMap map[int]WalletLotProjection
	if adtyVisible(visibility, "customer_balance") && len(users) > 0 {
		var projErr error
		projMap, projErr = ProjectWalletLotsForUsers(users)
		if projErr != nil {
			return nil, 0, projErr
		}
	}
	var usageMap map[int]int
	if adtyVisible(visibility, "customer_usage") && len(users) > 0 {
		var usageErr error
		usageMap, usageErr = adtyUsageSinceJoinBatch(users, rows)
		if usageErr != nil {
			return nil, 0, usageErr
		}
	}
	items := make([]AdtyOwnerCustomer, 0, len(users))
	for _, user := range users {
		items = append(items, adtyOwnerCustomerViewWithPreload(visibility, user, rows[user.Id], projMap, usageMap))
	}
	return items, total, nil
}

// GetAdtyOwnerCustomer 取本站的一个客户；别的站和主站的用户当作不存在。
func GetAdtyOwnerCustomer(site *model.AdtySite, userId int) (*AdtyOwnerCustomer, error) {
	q, err := adtyExcludeIndependentTeamEmployees(model.DB.Model(&model.User{}))
	if err != nil {
		return nil, err
	}
	var users []model.User
	if err := q.Select(adtyOwnerCustomerColumns).Where("id = ? AND site_id = ? AND staff_site_id = 0", userId, site.Id).Limit(1).Find(&users).Error; err != nil {
		return nil, err
	}
	if len(users) == 0 {
		return nil, common.NewMessage("Customer not found")
	}
	rows, err := adtySiteCustomerRows([]int{userId})
	if err != nil {
		return nil, err
	}
	view, err := adtyOwnerCustomerView(AdtySiteVisibility(site), users[0], rows[userId])
	if err != nil {
		return nil, err
	}
	return &view, nil
}

// LookupAdtyOwnerCustomer 精确查找客户（11.7）：q 必须是完整的用户名或完整邮箱，完全匹配本站客户才返回。
func LookupAdtyOwnerCustomer(site *model.AdtySite, ownerId int, q string) (*AdtyOwnerCustomer, error) {
	q = strings.TrimSpace(q)
	if q == "" || len(q) > 255 {
		return nil, common.NewMessage("Enter the full username or email")
	}
	var users []model.User
	email := model.NormalizeEmail(q)
	userQ, qErr := adtyExcludeIndependentTeamEmployees(model.DB.Model(&model.User{}))
	if qErr != nil {
		return nil, qErr
	}
	if err := userQ.Select(adtyOwnerCustomerColumns).Where("site_id = ? AND staff_site_id = 0 AND (username = ? OR email = ?)", site.Id, q, email).
		Order("id").Limit(1).Find(&users).Error; err != nil {
		return nil, err
	}
	model.RecordAdtySiteLookupAudit(site.Id, ownerId, truncateText(q, 255), len(users) > 0)
	if len(users) == 0 {
		return nil, common.NewMessage("Customer not found")
	}
	rows, err := adtySiteCustomerRows([]int{users[0].Id})
	if err != nil {
		return nil, err
	}
	view, err := adtyOwnerCustomerView(AdtySiteVisibility(site), users[0], rows[users[0].Id])
	if err != nil {
		return nil, err
	}
	return &view, nil
}

// AdtyOwnerLog 是站长看到的一条请求记录（request_logs 打开时）：走 7.1 的客户投影，
// 再去掉客户 IP、请求 ID 和 Other 里的明细。扣费是客户价（日志里的额度本来就是客户扣的）。
type AdtyOwnerLog struct {
	Id               int    `json:"id"`
	CreatedAt        int64  `json:"created_at"`
	Type             int    `json:"type"`
	ModelName        string `json:"model_name"`
	TokenName        string `json:"token_name"`
	Quota            int    `json:"quota"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	UseTime          int    `json:"use_time"`
	IsStream         bool   `json:"is_stream"`
	Content          string `json:"content"`
	Other            string `json:"other"`
}

// ListAdtyOwnerCustomerLogs 列出本站一个客户的消费、错误和退款记录（11.7）。
func ListAdtyOwnerCustomerLogs(site *model.AdtySite, userId, offset, limit int) ([]AdtyOwnerLog, int64, error) {
	if !adtyVisible(AdtySiteVisibility(site), "request_logs") {
		return nil, 0, ErrAdtySiteHidden
	}
	if _, err := GetAdtyOwnerCustomer(site, userId); err != nil {
		return nil, 0, err
	}
	query := model.LOG_DB.Model(&model.Log{}).Where("user_id = ? AND type IN ?", userId, []int{model.LogTypeConsume, model.LogTypeError, model.LogTypeRefund})
	since, err := adtyOwnerJoinedAt(userId)
	if err != nil {
		return nil, 0, err
	}
	if since > 0 {
		query = query.Where("created_at >= ?", since)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var logs []model.Log
	if err := query.Order("id DESC").Offset(offset).Limit(limit).Find(&logs).Error; err != nil {
		return nil, 0, err
	}
	items := make([]AdtyOwnerLog, 0, len(logs))
	for i := range logs {
		model.AdtyProjectUserLog(&logs[i])
		log := logs[i]
		items = append(items, AdtyOwnerLog{
			Id: log.Id, CreatedAt: log.CreatedAt, Type: log.Type, ModelName: log.ModelName, TokenName: log.TokenName,
			Quota: log.Quota, PromptTokens: log.PromptTokens, CompletionTokens: log.CompletionTokens,
			UseTime: log.UseTime, IsStream: log.IsStream, Content: log.Content, Other: log.Other,
		})
	}
	return items, total, nil
}

// AdtyOwnerTopUp 是站长看到的一笔充值（customer_topups 打开时）：不含支付平台订单号、付款账户、钱包地址。
type AdtyOwnerTopUp struct {
	TradeNo     string          `json:"trade_no"`
	FaceUSD     decimal.Decimal `json:"face_usd"`
	BonusRate   decimal.Decimal `json:"bonus_rate"`
	BonusUSD    decimal.Decimal `json:"bonus_usd"`
	CreditQuota int64           `json:"credit_quota"`
	Method      string          `json:"method"`
	Status      string          `json:"status"`
	CreatedAt   int64           `json:"created_at"`
}

// ListAdtyOwnerCustomerTopUps 列出本站一个客户的充值。
func ListAdtyOwnerCustomerTopUps(site *model.AdtySite, userId, offset, limit int) ([]AdtyOwnerTopUp, int64, error) {
	if !adtyVisible(AdtySiteVisibility(site), "customer_topups") {
		return nil, 0, ErrAdtySiteHidden
	}
	if _, err := GetAdtyOwnerCustomer(site, userId); err != nil {
		return nil, 0, err
	}
	query := model.DB.Model(&model.PaymentOrder{}).Where("user_id = ?", userId).Scopes(model.AdtyFinancialOwnerScope(site.Id, site.OwnerUserId))
	since, err := adtyOwnerJoinedAt(userId)
	if err != nil {
		return nil, 0, err
	}
	if since > 0 {
		query = query.Where("created_at >= ?", since)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var orders []model.PaymentOrder
	if err := query.Order("id DESC").Offset(offset).Limit(limit).Find(&orders).Error; err != nil {
		return nil, 0, err
	}
	items := make([]AdtyOwnerTopUp, 0, len(orders))
	for _, order := range orders {
		status := order.Status
		if status == model.TopUpStatusRefunded {
			status = "closed"
		}
		items = append(items, AdtyOwnerTopUp{
			TradeNo: order.TradeNo, FaceUSD: order.FaceUSD, BonusRate: order.BonusRate, BonusUSD: order.BonusUSD, CreditQuota: order.CreditQuota,
			Method: order.Method, Status: status, CreatedAt: order.CreatedAt,
		})
	}
	return items, total, nil
}

// AdtyOwnerToken 是站长看到的一个客户密钥（customer_tokens 打开时）：看不到密钥本身。
type AdtyOwnerToken struct {
	Id           int    `json:"id"`
	Name         string `json:"name"`
	Status       int    `json:"status"`
	AccessedTime int64  `json:"accessed_time"`
	CreatedTime  int64  `json:"created_time"`
}

// ListAdtyOwnerCustomerTokens 列出本站一个客户的密钥。
func ListAdtyOwnerCustomerTokens(site *model.AdtySite, userId int) ([]AdtyOwnerToken, error) {
	if !adtyVisible(AdtySiteVisibility(site), "customer_tokens") {
		return nil, ErrAdtySiteHidden
	}
	if _, err := GetAdtyOwnerCustomer(site, userId); err != nil {
		return nil, err
	}
	joined, err := adtyOwnerJoinedAt(userId)
	if err != nil {
		return nil, err
	}
	var tokens []model.Token
	query := model.DB.Select("id", "name", "status", "accessed_time", "created_time").Where("user_id = ?", userId)
	if joined > 0 {
		query = query.Where("created_time = 0 OR created_time >= ?", joined)
	}
	if err := query.Order("id").Find(&tokens).Error; err != nil {
		return nil, err
	}
	items := make([]AdtyOwnerToken, 0, len(tokens))
	for _, token := range tokens {
		items = append(items, AdtyOwnerToken{Id: token.Id, Name: token.Name, Status: token.Status, AccessedTime: token.AccessedTime, CreatedTime: token.CreatedTime})
	}
	return items, nil
}

// ReportAdtySiteCustomer 站长举报本站客户，进入主站分站管理的待处理（11.9）。
// Stored in adty_tickets with kind='site_report'.
func ReportAdtySiteCustomer(site *model.AdtySite, ownerId, userId int, reason string) (*model.AdtySiteReport, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, common.NewMessage("Enter a reason")
	}
	if _, err := GetAdtyOwnerCustomer(site, userId); err != nil {
		return nil, err
	}
	mainSite := 0
	row := model.AdtyTicket{
		Kind:           model.AdtyTicketKindSiteReport,
		SiteId:         site.Id,
		HandlingSiteId: &mainSite,
		UserId:         userId,
		ContactId:      ownerId,
		ReportBody:     truncateText(reason, 1000),
		Status:         model.AdtySiteReportPending,
	}
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var current model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Select("id", "status").Where("id = ?", site.Id).First(&current).Error; err != nil {
			return err
		}
		if current.Status == model.AdtySiteStatusClosing {
			return ErrAdtySiteClosing
		}
		if current.Status != model.AdtySiteStatusActive {
			return ErrAdtySiteStatus
		}
		return tx.Create(&row).Error
	})
	if err != nil {
		return nil, err
	}
	report := row.ToAdtySiteReport()
	return &report, nil
}

func HandleAdtySiteReportWithAuditForActor(reportId, adminId, actorRole int, denyAdminTarget bool, status, note string) (*model.AdtySiteReport, string, error) {
	if status != model.AdtySiteReportResolved && status != model.AdtySiteReportDismissed {
		return nil, "", common.NewMessage("Invalid parameters")
	}
	var report model.AdtySiteReport
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var hint model.AdtyTicket
		if err := tx.Select("id", "site_id").Where("id = ? AND kind = ?", reportId, model.AdtyTicketKindSiteReport).First(&hint).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Report not found")
			}
			return err
		}
		if (actorRole > 0 || denyAdminTarget) && hint.SiteId > 0 {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Select("id", "owner_user_id").Where("id = ?", hint.SiteId).First(&site).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtySiteNotFound
				}
				return err
			}
			if err := checkAdtySiteTargetActorTx(tx, &site, adminId, actorRole, denyAdminTarget); err != nil {
				return err
			}
		}
		var row model.AdtyTicket
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND kind = ?", reportId, model.AdtyTicketKindSiteReport).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Report not found")
			}
			return err
		}
		if row.SiteId != hint.SiteId {
			return model.ErrBillingOperationConflict
		}
		if row.Status != model.AdtySiteReportPending {
			return common.NewMessage("This report has already been handled")
		}
		now := time.Now().Unix()
		cleanNote := truncateText(note, 1000)
		if err := tx.Model(&model.AdtyTicket{}).Where("id = ?", row.Id).Updates(map[string]any{
			"status": status, "assignee_id": adminId, "handle_note": cleanNote, "handled_at": now,
		}).Error; err != nil {
			return err
		}
		row.Status, row.AssigneeId, row.HandleNote, row.HandledAt = status, adminId, cleanNote, now
		report = row.ToAdtySiteReport()
		var auditErr error
		auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, report.SiteId, "report_"+status, adminId, map[string]any{"report_id": report.Id, "user_id": report.UserId}, nil, note)
		return auditErr
	})
	if err != nil {
		return nil, "", err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	return &report, eventID, nil
}
