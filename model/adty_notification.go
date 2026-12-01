package model

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const adtySiteNotificationsCacheTTL = 15 * time.Second

type adtySiteNotificationsCacheKey struct {
	sqlDB  any
	siteID int
	limit  int
}

type adtySiteNotificationsCacheEntry struct {
	items     []AdtyNotificationPublication
	expiresAt time.Time
}

var (
	adtySiteNotificationsMu    sync.RWMutex
	adtySiteNotificationsCache = make(map[adtySiteNotificationsCacheKey]adtySiteNotificationsCacheEntry)
)

// InvalidateAdtySiteNotificationsCache clears the short-TTL public site
// notification cache after any create, edit, publish, withdraw, or delete (S03-P1-08).
func InvalidateAdtySiteNotificationsCache() {
	adtySiteNotificationsMu.Lock()
	clear(adtySiteNotificationsCache)
	adtySiteNotificationsMu.Unlock()
}

const (
	AdtyNoticeKindPublication = "publication"
	AdtyNoticeKindTicket      = "ticket"
	AdtyNoticeKindWatcher     = "watcher"
)

func (p AdtyNotificationPublication) TableName() string {
	return "adty_notifications"
}

func (p *AdtyNotificationPublication) BeforeCreate(_ *gorm.DB) error {
	if p.NoticeKind == "" {
		p.NoticeKind = AdtyNoticeKindPublication
	}
	if p.EventKey != nil && strings.TrimSpace(*p.EventKey) == "" {
		p.EventKey = nil
	}
	return nil
}

func (p AdtyNotificationPublication) AfterCreate(_ *gorm.DB) error {
	if p.NoticeKind == "" || p.NoticeKind == AdtyNoticeKindPublication {
		InvalidateAdtySiteNotificationsCache()
	}
	return nil
}

func (p AdtyNotificationPublication) AfterUpdate(_ *gorm.DB) error {
	if p.NoticeKind == "" || p.NoticeKind == AdtyNoticeKindPublication {
		InvalidateAdtySiteNotificationsCache()
	}
	return nil
}

func (p AdtyNotificationPublication) AfterDelete(_ *gorm.DB) error {
	if p.NoticeKind == "" || p.NoticeKind == AdtyNoticeKindPublication {
		InvalidateAdtySiteNotificationsCache()
	}
	return nil
}

// AdtyNotificationPublication is the unified in-site notification table (`adty_notifications`)
// storing broadcast publications (notice_kind='publication'), ticket notices (notice_kind='ticket'),
// and channel/model watcher notices (notice_kind='watcher').
// IssuerSiteId=0 is the Root publishing domain, never a recipient.
type AdtyNotificationPublication struct {
	Id                     int     `json:"id" gorm:"primaryKey"`
	NoticeKind             string  `json:"-" gorm:"type:varchar(16);not null;default:'publication';index"`
	IssuerSiteId           int     `json:"issuer_site_id" gorm:"not null;index"`
	PublisherId            int     `json:"publisher_id" gorm:"not null"`
	PublisherName          string  `json:"publisher_name" gorm:"type:varchar(80);not null"`
	Audience               string  `json:"audience" gorm:"type:varchar(16);not null"`
	TargetAudiences        string  `json:"target_audiences" gorm:"type:text"`
	TargetSiteIDs          string  `json:"target_site_ids" gorm:"type:text"`
	TargetSiteId           int     `json:"target_site_id" gorm:"not null;index"`
	TargetSiteName         string  `json:"target_site_name" gorm:"type:varchar(255);not null"`
	Kind                   string  `json:"kind" gorm:"type:varchar(16);not null"`
	Title                  string  `json:"title" gorm:"type:varchar(500);not null"`
	Content                string  `json:"content" gorm:"type:text;not null"`
	ContentFormat          string  `json:"content_format" gorm:"type:varchar(16);default:markdown"`
	Business               string  `json:"business" gorm:"type:varchar(200);not null"`
	Status                 string  `json:"status" gorm:"type:varchar(16);not null;index"`
	ShowOnPublic           bool    `json:"show_on_public" gorm:"not null;default:false"`
	Revision               int64   `json:"revision" gorm:"not null"`
	ReadKey                string  `json:"-" gorm:"type:varchar(128);not null;uniqueIndex"`
	PublishedAt            int64   `json:"published_at" gorm:"not null"`
	UpdatedAt              int64   `json:"updated_at" gorm:"not null"`
	UpdatedBy              int     `json:"updated_by" gorm:"not null"`
	TelegramChannel        string  `json:"telegram_channel" gorm:"type:varchar(128);not null;default:''"`
	TelegramAt             int64   `json:"telegram_at" gorm:"not null;default:0"`
	TelegramOutboxSeededAt *int64  `json:"-" gorm:"index"`
	UserId                 int     `json:"-" gorm:"not null;default:0;index"`
	SiteId                 int     `json:"-" gorm:"not null;default:0;index"`
	TicketId               int64   `json:"-" gorm:"not null;default:0;index"`
	EventId                int64   `json:"-" gorm:"not null;default:0;index"`
	EventKey               *string `json:"-" gorm:"type:varchar(128);uniqueIndex"`
	WatcherEventId         string  `json:"-" gorm:"type:varchar(128);not null;default:'';index"`
	ActorId                int     `json:"-" gorm:"not null;default:0"`
	Action                 string  `json:"-" gorm:"type:varchar(32);not null;default:'';index"`
	Purpose                string  `json:"-" gorm:"type:varchar(16);not null;default:''"`
	NotifyType             string  `json:"-" gorm:"type:varchar(128);not null;default:'';index"`
	Language               string  `json:"-" gorm:"type:varchar(32);not null;default:''"`
	Category               string  `json:"-" gorm:"type:varchar(64);not null;default:''"`
	TelegramPending        bool    `json:"-" gorm:"not null;default:false"`
	ExpiredAt              int64   `json:"-" gorm:"not null;default:0"`
	SnapshotTeamId         int64   `json:"-" gorm:"not null;default:0"`
	CreatedAt              int64   `json:"-" gorm:"autoCreateTime;index"`
	TicketTeamShared       bool    `json:"-" gorm:"column:ticket_team_shared;->;-:migration"`
	TicketOwnerID          int     `json:"-" gorm:"column:ticket_owner_id;->;-:migration"`
}

func (p AdtyNotificationPublication) ToAdtyTicketNotice() AdtyTicketNotice {
	evKey := ""
	if p.EventKey != nil {
		evKey = *p.EventKey
	}
	return AdtyTicketNotice{
		ExpiredAt:        p.ExpiredAt,
		SnapshotTeamId:   p.SnapshotTeamId,
		TelegramPending:  p.TelegramPending,
		TicketTeamShared: p.TicketTeamShared,
		TicketOwnerID:    p.TicketOwnerID,
		Id:               int64(p.Id),
		Purpose:          p.Purpose,
		EventKey:         evKey,
		TicketId:         p.TicketId,
		EventId:          p.EventId,
		SiteId:           p.SiteId,
		UserId:           p.UserId,
		ActorId:          p.ActorId,
		Action:           p.Action,
		Title:            p.Title,
		Content:          p.Content,
		ReadKey:          p.ReadKey,
		CreatedAt:        p.CreatedAt,
	}
}

func FromAdtyTicketNotice(n AdtyTicketNotice) AdtyNotificationPublication {
	var evKey *string
	if k := strings.TrimSpace(n.EventKey); k != "" {
		evKey = &k
	}
	return AdtyNotificationPublication{
		Id:              int(n.Id),
		NoticeKind:      AdtyNoticeKindTicket,
		ExpiredAt:       n.ExpiredAt,
		SnapshotTeamId:  n.SnapshotTeamId,
		TelegramPending: n.TelegramPending,
		Purpose:         n.Purpose,
		EventKey:        evKey,
		TicketId:        n.TicketId,
		EventId:         n.EventId,
		SiteId:          n.SiteId,
		UserId:          n.UserId,
		ActorId:         n.ActorId,
		Action:          n.Action,
		Title:           n.Title,
		Content:         n.Content,
		ReadKey:         n.ReadKey,
		CreatedAt:       n.CreatedAt,
	}
}

func (p AdtyNotificationPublication) ToAdtyChannelWatcherNotice() AdtyChannelWatcherNotice {
	return AdtyChannelWatcherNotice{
		Id:         int64(p.Id),
		EventId:    p.WatcherEventId,
		UserId:     p.UserId,
		NotifyType: p.NotifyType,
		Category:   p.Category,
		Language:   p.Language,
		Title:      p.Title,
		Content:    p.Content,
		ReadKey:    p.ReadKey,
		CreatedAt:  p.CreatedAt,
	}
}

func FromAdtyChannelWatcherNotice(n AdtyChannelWatcherNotice) AdtyNotificationPublication {
	var evKey *string
	if eid := strings.TrimSpace(n.EventId); eid != "" {
		k := "watcher:" + eid + ":" + strconv.Itoa(n.UserId)
		evKey = &k
	}
	return AdtyNotificationPublication{
		Id:             int(n.Id),
		NoticeKind:     AdtyNoticeKindWatcher,
		EventKey:       evKey,
		WatcherEventId: n.EventId,
		UserId:         n.UserId,
		NotifyType:     n.NotifyType,
		Category:       n.Category,
		Language:       n.Language,
		Title:          n.Title,
		Content:        n.Content,
		ReadKey:        n.ReadKey,
		CreatedAt:      n.CreatedAt,
	}
}

// ParsedTargetAudiences decodes the JSON array stored in TargetAudiences.
// Empty/legacy rows return nil so callers fall back to Audience/TargetSiteId.
func (p AdtyNotificationPublication) ParsedTargetAudiences() []string {
	raw := strings.TrimSpace(p.TargetAudiences)
	if raw == "" {
		return nil
	}
	var list []string
	if err := common.UnmarshalJsonStr(raw, &list); err != nil {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		item = strings.TrimSpace(item)
		if item != "" && !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ParsedTargetSiteIDs decodes the positive site IDs stored in TargetSiteIDs.
func (p AdtyNotificationPublication) ParsedTargetSiteIDs() []int {
	raw := strings.TrimSpace(p.TargetSiteIDs)
	if raw == "" {
		return nil
	}
	var list []int
	if err := common.UnmarshalJsonStr(raw, &list); err != nil {
		return nil
	}
	out := make([]int, 0, len(list))
	for _, id := range list {
		if id > 0 && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// EffectiveTargetSiteIDs resolves the authoritative target site IDs for
// site_users/site_teams. Subsite-issued publications can only target their own issuer site.
func (p AdtyNotificationPublication) EffectiveTargetSiteIDs() []int {
	if p.IssuerSiteId > 0 {
		return []int{p.IssuerSiteId}
	}
	if ids := p.ParsedTargetSiteIDs(); len(ids) > 0 {
		return ids
	}
	if p.TargetSiteId > 0 {
		return []int{p.TargetSiteId}
	}
	return nil
}

// AdtyNotificationTargetSiteMatchSQL builds a cross-DB SQL predicate matching
// a targeted site ID inside the JSON integer array target_site_ids (or issuer_site_id
// for subsite-issued rows, with fallback to target_site_id when target_site_ids is empty).
func AdtyNotificationTargetSiteMatchSQL(siteID int, hasTargetSiteIDs bool) (string, []any) {
	if !hasTargetSiteIDs {
		return "issuer_site_id = ? OR (issuer_site_id = 0 AND target_site_id = ?)", []any{siteID, siteID}
	}
	idStr := strconv.Itoa(siteID)
	norm := "REPLACE(COALESCE(target_site_ids, ''), ' ', '')"
	sql := fmt.Sprintf(
		"issuer_site_id = ? OR (issuer_site_id = 0 AND (%s = ? OR %s LIKE ? OR %s LIKE ? OR %s LIKE ? OR (COALESCE(target_site_ids, '') IN ('', '[]') AND target_site_id = ?)))",
		norm, norm, norm, norm,
	)
	return sql, []any{
		siteID,
		"[" + idStr + "]",
		"[" + idStr + ",%",
		"%," + idStr + ",%",
		"%," + idStr + "]",
		siteID,
	}
}

var ErrAdtyNotificationConflict = common.NewMessage("This notification was changed elsewhere. Reload and try again")

// UpdateAdtyNotificationPublication uses a conditional write so a stale editor
// cannot overwrite a revision or restore a withdrawn publication.
func UpdateAdtyNotificationPublication(row *AdtyNotificationPublication, revision int64) error {
	return UpdateAdtyNotificationPublicationTx(DB, row, revision)
}

func UpdateAdtyNotificationPublicationTx(tx *gorm.DB, row *AdtyNotificationPublication, revision int64) error {
	format := row.ContentFormat
	if format == "" {
		format = "markdown"
	}
	updates := map[string]any{
		"audience": row.Audience, "target_site_id": row.TargetSiteId, "target_site_name": row.TargetSiteName,
		"target_audiences": row.TargetAudiences, "target_site_ids": row.TargetSiteIDs,
		"kind": row.Kind, "title": row.Title, "content": row.Content, "content_format": format, "business": row.Business,
		"status": row.Status, "show_on_public": row.ShowOnPublic, "revision": revision + 1, "updated_at": row.UpdatedAt, "updated_by": row.UpdatedBy,
		"read_key": row.ReadKey, "telegram_channel": row.TelegramChannel,
		// A draft gets its publish time when it is first published through this update;
		// later edits carry the stored value forward unchanged.
		"published_at": row.PublishedAt,
	}
	result := tx.Model(&AdtyNotificationPublication{}).
		// 草稿也能编辑：`draft` 存在的意义就是「还没发出去、随便改」。
		// 已撤回的不能编辑——那不是编辑对象，是历史记录。
		Where("id = ? AND issuer_site_id = ? AND revision = ? AND status IN ?", row.Id, row.IssuerSiteId, revision, []string{"published", "draft"}).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAdtyNotificationConflict
	}
	row.Revision = revision + 1
	InvalidateAdtySiteNotificationsCache()
	return nil
}

func GetAdtyNotificationReadKeys(userID, siteID int, keys []string) ([]string, error) {
	read := []string{}
	if len(keys) == 0 {
		return read, nil
	}
	err := DB.Model(&AdtyUserInboxState{}).
		Where("user_id = ? AND scope = ? AND site_id = ? AND item_key IN ?", userID, AdtyInboxScopeRead, siteID, keys).
		Order("item_key").Pluck("item_key", &read).Error
	return read, err
}

func MarkAdtyNotificationsRead(userID, siteID int, keys []string, now int64) error {
	if len(keys) == 0 {
		return nil
	}
	rows := make([]AdtyUserInboxState, 0, len(keys))
	for _, key := range keys {
		rows = append(rows, AdtyUserInboxState{
			UserId:  userID,
			Scope:   AdtyInboxScopeRead,
			SiteId:  siteID,
			ItemKey: key,
			SeenAt:  now,
		})
	}
	return DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}

// ClaimAdtyNotificationTelegramSlot 原子地抢下这条公告的 TG 推送权。
//
// 条件写在 SQL 里（`telegram_at = 0`）而不是「先读再判断再写」：并发保存同一条
// 公告时只有一个能拿到 RowsAffected=1，另一个直接跳过。应用层 check-then-write
// 在这里会漏——两个请求都能读到 0。
func ClaimAdtyNotificationTelegramSlot(id int, at int64) (bool, error) {
	result := DB.Model(&AdtyNotificationPublication{}).
		Where("id = ? AND telegram_at = 0", id).
		Update("telegram_at", at)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// ReleaseAdtyNotificationTelegramSlot 在入队失败后把推送权还回去，
// 否则这条公告会被永久标成「推过」，而实际一条都没发出去。
func ReleaseAdtyNotificationTelegramSlot(id int) error {
	return DB.Model(&AdtyNotificationPublication{}).
		Where("id = ?", id).
		Update("telegram_at", 0).Error
}

// ImportLegacyAnnouncement 把一条旧 `console_setting.announcements` 落成一条
// IssuerSiteId=0、Audience=all_users 的发布记录，返回是否真的插入了一行。
//
// 幂等靠 ReadKey 的唯一索引，不靠「先查一遍再插」：重复导入会撞索引，
// OnConflict DoNothing 让它安静跳过，row 数不变。这条属性是可重跑的前提——
// 启动时每次都会调，不能每次多一批。
func ImportLegacyAnnouncement(row *AdtyNotificationPublication) (bool, error) {
	result := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(row)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 1 {
		InvalidateAdtySiteNotificationsCache()
		return true, nil
	}
	return false, nil
}

// ListAdtyNotificationsForSite 返回某个站点上「已发布且显式允许公开展示（show_on_public=true）」的公告，供匿名公开面板读（10.2 #1）。
//
// siteID=0 是主站。匿名公开接口绝不隐式透出仅定向给登录用户的 main_users / site_users 公告；
// 只有 show_on_public=true 且受众落在当前站点公开范围内时才返回：
//   - 旧平台受众（all_users / all_sites / all 且无 target_audiences）：主站和分站均可见；
//   - 旧 site 受众：仅指向自己的分站可见；
//   - 新 target_audiences：
//   - main_users 仅主站（siteID=0）可见，绝不出现在分站；
//   - site_users 仅在 target_site_ids 命中该分站（或该分站自发）时可见；
//   - all_site_owners / main_teams / site_teams / 旧 team / 旧 user 仅出现在登录收件箱，永不进匿名公开列表。
func ListAdtyNotificationsForSite(siteID int, limit int) ([]AdtyNotificationPublication, error) {
	items := []AdtyNotificationPublication{}
	// 调用方是 `/api/status`——那条路由在服务启动的最前面就会被访问。
	// 库还没初始化时这里是 nil，直接解引用会把整份 status 打成 panic，
	// 而公告只是 status 里的一个可选字段，不能拖垮站点开关和支付方式。
	if DB == nil {
		return items, nil
	}
	var cacheKey adtySiteNotificationsCacheKey
	hasCacheKey := false
	if sqlDB, err := DB.DB(); err == nil && sqlDB != nil {
		cacheKey = adtySiteNotificationsCacheKey{sqlDB: sqlDB, siteID: siteID, limit: limit}
		hasCacheKey = true
		now := time.Now()
		adtySiteNotificationsMu.RLock()
		entry, ok := adtySiteNotificationsCache[cacheKey]
		adtySiteNotificationsMu.RUnlock()
		if ok && now.Before(entry.expiresAt) {
			cloned := make([]AdtyNotificationPublication, len(entry.items))
			copy(cloned, entry.items)
			return cloned, nil
		}
	}
	query := DB.Model(&AdtyNotificationPublication{}).Where(
		"notice_kind IN ? AND status = ? AND show_on_public = ?",
		[]string{"", AdtyNoticeKindPublication}, "published", true,
	)
	// 与登录收件箱的 platformAudiences 对齐。两处规则必须一起改。
	platformAudiences := []string{"all_users", "all_sites", "all"}
	if siteID == 0 {
		query = query.Where(
			"(COALESCE(target_audiences, '') IN ('', '[]') AND audience IN ?) OR target_audiences LIKE ?",
			platformAudiences, `%"main_users"%`,
		)
	} else {
		siteMatchSQL, siteMatchArgs := AdtyNotificationTargetSiteMatchSQL(siteID, true)
		args := make([]any, 0, 4+len(siteMatchArgs))
		args = append(args, platformAudiences, "site", siteID, `%"site_users"%`)
		args = append(args, siteMatchArgs...)
		query = query.Where(
			"(COALESCE(target_audiences, '') IN ('', '[]') AND (audience IN ? OR (audience = ? AND target_site_id = ?))) OR (target_audiences LIKE ? AND ("+siteMatchSQL+"))",
			args...,
		)
	}
	if err := query.Order("published_at DESC, id DESC").Limit(limit).Find(&items).Error; err != nil {
		return nil, err
	}
	if hasCacheKey {
		stored := make([]AdtyNotificationPublication, len(items))
		copy(stored, items)
		adtySiteNotificationsMu.Lock()
		adtySiteNotificationsCache[cacheKey] = adtySiteNotificationsCacheEntry{
			items:     stored,
			expiresAt: time.Now().Add(adtySiteNotificationsCacheTTL),
		}
		adtySiteNotificationsMu.Unlock()
	}
	return items, nil
}

var _ = gorm.ErrRecordNotFound
