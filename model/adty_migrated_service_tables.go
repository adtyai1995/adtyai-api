package model

import (
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

// AdtyTodoItem persists the authoritative state of a severe todo item for a user,
// keeping the full lifecycle and completion history instead of hiding the notice.
type AdtyTodoItem struct {
	Id                int64                               `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId            int                                 `json:"user_id" gorm:"not null;uniqueIndex:idx_adty_todo_user_key,priority:1"`
	SiteId            int                                 `json:"site_id" gorm:"not null;default:0;index"`
	Key               string                              `json:"key" gorm:"type:varchar(128);not null;uniqueIndex:idx_adty_todo_user_key,priority:2;index"`
	PublicationId     int                                 `json:"publication_id" gorm:"not null;default:0;index"`
	Source            string                              `json:"source,omitempty" gorm:"-"`
	Title             string                              `json:"title" gorm:"type:varchar(200);not null;default:''"`
	TitleEn           string                              `json:"title_en,omitempty" gorm:"-"`
	Content           string                              `json:"content" gorm:"type:text"`
	ContentEn         string                              `json:"content_en,omitempty" gorm:"-"`
	TranslationStatus string                              `json:"translation_status,omitempty" gorm:"-"`
	TranslationNotice string                              `json:"translation_notice,omitempty" gorm:"-"`
	Business          string                              `json:"business" gorm:"type:varchar(200);not null;default:''"`
	Severity          string                              `json:"severity" gorm:"type:varchar(32);not null;default:'severe'"`
	Status            string                              `json:"status" gorm:"type:varchar(32);not null;default:'pending';index"`
	Revision          int64                               `json:"revision" gorm:"not null;default:1"`
	ResolutionNote    string                              `json:"resolution_note" gorm:"type:varchar(500);not null;default:''"`
	StateHistory      AdtyJSONSlice[AdtyTodoStateHistory] `json:"-" gorm:"column:state_history"`
	CreatedAt         int64                               `json:"created_at" gorm:"not null;default:0"`
	UpdatedAt         int64                               `json:"updated_at" gorm:"not null;default:0"`
	CompletedAt       int64                               `json:"completed_at" gorm:"not null;default:0"`
}

func (AdtyTodoItem) TableName() string {
	return "adty_todo_items"
}

// AdtyTodoStateHistory records every state transition on a severe todo item.
// Stored inline inside adty_todo_items.state_history.
type AdtyTodoStateHistory struct {
	Id         int64  `json:"id"`
	TodoId     int64  `json:"todo_id"`
	UserId     int    `json:"user_id"`
	Key        string `json:"key"`
	FromStatus string `json:"from_status"`
	ToStatus   string `json:"to_status"`
	ActorId    int    `json:"actor_id"`
	Note       string `json:"note"`
	CreatedAt  int64  `json:"created_at"`
}

// AdtyBilingualNoticeTemplate stores fixed Chinese/English system notice templates
// maintained by Root (G.11.4 / A.18.4 / ISS-R1-0151).
type AdtyBilingualNoticeTemplate struct {
	Id        int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	Key       string `json:"key" gorm:"type:varchar(128);not null;uniqueIndex"`
	Category  string `json:"category" gorm:"type:varchar(64);not null;default:'system'"`
	TitleZh   string `json:"title_zh" gorm:"type:varchar(255);not null;default:''"`
	ContentZh string `json:"content_zh" gorm:"type:text"`
	TitleEn   string `json:"title_en" gorm:"type:varchar(255);not null;default:''"`
	ContentEn string `json:"content_en" gorm:"type:text"`
	Revision  int64  `json:"revision" gorm:"not null;default:1"`
	UpdatedBy int    `json:"updated_by" gorm:"not null;default:0"`
	UpdatedAt int64  `json:"updated_at" gorm:"not null;default:0"`
}

func (AdtyBilingualNoticeTemplate) TableName() string {
	return "adty_bilingual_notice_templates"
}

const (
	AdtyOutboxChannelEmail              = "email"
	AdtyOutboxChannelTelegram           = "telegram"
	AdtyOutboxChannelWatcher            = "watcher"
	AdtyOutboxChannelSiteCloseBatch     = "site_close_batch"
	AdtyOutboxChannelSiteCloseRecipient = "site_close_recipient"
)

// AdtyOutboxMeta holds low-frequency channel-specific metadata stored inline as JSON.
type AdtyOutboxMeta struct {
	EmailTitle     string                     `json:"email_title,omitempty"`
	EmailContent   string                     `json:"email_content,omitempty"`
	RecipientCount int                        `json:"recipient_count,omitempty"`
	SuccessCount   int                        `json:"success_count,omitempty"`
	FailCount      int                        `json:"fail_count,omitempty"`
	Username       string                     `json:"username,omitempty"`
	RetryAllowance int                        `json:"retry_allowance,omitempty"`
	Provider       string                     `json:"provider,omitempty"`
	LeaseUntil     int64                      `json:"lease_until,omitempty"`
	FirstAttemptAt int64                      `json:"first_attempt_at,omitempty"`
	LastAttemptAt  int64                      `json:"last_attempt_at,omitempty"`
	CloseAttempts  []AdtySiteCloseMailAttempt `json:"close_attempts,omitempty"`
}

// AdtyOutboxDelivery is the unified outbound delivery & close-mail queue (`adty_outbox_deliveries`),
// consolidating system emails, Telegram deliveries, channel watcher outbox, and site close-mail batches/recipients.
type AdtyOutboxDelivery = AdtySystemEmailDelivery

// AdtySystemEmailDelivery persists one outbound delivery record in `adty_outbox_deliveries`.
// Plaintext tokens/codes are never stored in ContentRedacted; BodyCipher is encrypted
// and wiped once the row reaches a terminal state (sent, expired, dead).
type AdtySystemEmailDelivery struct {
	Id                int64                          `json:"id" gorm:"primaryKey"`
	Channel           string                         `json:"-" gorm:"type:varchar(24);not null;default:'email';index"`
	EventKey          string                         `json:"event_key" gorm:"type:varchar(191)"`
	Category          string                         `json:"category" gorm:"type:varchar(64);not null;default:'';index"`
	SiteId            int                            `json:"site_id" gorm:"index"`
	UserId            int                            `json:"user_id" gorm:"index"`
	Language          string                         `json:"language" gorm:"type:varchar(32)"`
	Sender            string                         `json:"sender" gorm:"type:varchar(255)"`
	Recipient         string                         `json:"recipient" gorm:"type:varchar(255);not null;default:'';index"`
	Subject           string                         `json:"subject" gorm:"type:varchar(500);not null;default:''"`
	ContentRedacted   string                         `json:"content_redacted" gorm:"type:text"`
	BodyCipher        string                         `json:"-" gorm:"type:text"`
	Status            string                         `json:"status" gorm:"type:varchar(32);not null;default:'pending';index"`
	Attempts          int                            `json:"attempts" gorm:"not null;default:0"`
	LastError         string                         `json:"last_error" gorm:"type:text"`
	CreatedAt         int64                          `json:"created_at" gorm:"index"`
	ExpiresAt         int64                          `json:"expires_at" gorm:"index"`
	NextRetryAt       int64                          `json:"next_retry_at" gorm:"not null;default:0;index"`
	SentAt            int64                          `json:"sent_at" gorm:"not null;default:0"`
	UpdatedAt         int64                          `json:"updated_at" gorm:"autoUpdateTime"`
	Purpose           string                         `json:"-" gorm:"type:varchar(16);not null;default:''"`
	BindingId         int64                          `json:"-" gorm:"not null;default:0;index"`
	Public            bool                           `json:"-" gorm:"not null;default:false"`
	TargetChannel     string                         `json:"-" gorm:"type:varchar(128);not null;default:''"`
	NotifyType        string                         `json:"-" gorm:"type:varchar(128);not null;default:'';index"`
	WatcherEventId    string                         `json:"-" gorm:"type:varchar(128);not null;default:'';index"`
	BatchId           int64                          `json:"-" gorm:"not null;default:0;index"`
	Revision          int                            `json:"-" gorm:"not null;default:0"`
	ExecuteAt         int64                          `json:"-" gorm:"not null;default:0"`
	PreviousExecuteAt int64                          `json:"-" gorm:"not null;default:0"`
	Meta              AdtyJSONObject[AdtyOutboxMeta] `json:"-" gorm:"column:meta"`
}

func (AdtySystemEmailDelivery) TableName() string {
	return "adty_outbox_deliveries"
}

func (d *AdtySystemEmailDelivery) BeforeCreate(_ *gorm.DB) error {
	if d.Channel == "" {
		d.Channel = AdtyOutboxChannelEmail
	}
	if d.Channel == AdtyOutboxChannelSiteCloseBatch {
		if d.Revision <= 0 {
			d.Revision = 1
		}
		if strings.TrimSpace(d.EventKey) == "" && d.SiteId > 0 {
			d.EventKey = fmt.Sprintf("close_batch:%d:%d", d.SiteId, d.Revision)
		}
	}
	return nil
}

func FromAdtyTelegramDelivery(d AdtyTelegramDelivery) AdtyOutboxDelivery {
	return AdtyOutboxDelivery{
		Id:              d.Id,
		Channel:         AdtyOutboxChannelTelegram,
		EventKey:        d.EventKey,
		UserId:          d.UserId,
		Purpose:         d.Purpose,
		SiteId:          d.SiteId,
		BindingId:       d.BindingId,
		Status:          d.Status,
		Attempts:        d.Attempts,
		NextRetryAt:     d.NextRetryAt,
		ContentRedacted: d.Body,
		LastError:       d.LastError,
		Public:          d.Public,
		TargetChannel:   d.Channel,
		CreatedAt:       d.CreatedAt,
	}
}

func (d AdtyOutboxDelivery) ToAdtyTelegramDelivery() AdtyTelegramDelivery {
	return AdtyTelegramDelivery{
		Id:          d.Id,
		EventKey:    d.EventKey,
		UserId:      d.UserId,
		Purpose:     d.Purpose,
		SiteId:      d.SiteId,
		BindingId:   d.BindingId,
		Status:      d.Status,
		Attempts:    d.Attempts,
		NextRetryAt: d.NextRetryAt,
		Body:        d.ContentRedacted,
		LastError:   d.LastError,
		Public:      d.Public,
		Channel:     d.TargetChannel,
		CreatedAt:   d.CreatedAt,
	}
}

func FromAdtyChannelWatcherOutbox(o AdtyChannelWatcherOutbox) AdtyOutboxDelivery {
	evKey := ""
	if eid := strings.TrimSpace(o.EventId); eid != "" {
		evKey = "watcher_outbox:" + eid + ":" + strconv.Itoa(o.UserId)
	}
	return AdtyOutboxDelivery{
		Id:              o.Id,
		Channel:         AdtyOutboxChannelWatcher,
		EventKey:        evKey,
		WatcherEventId:  o.EventId,
		UserId:          o.UserId,
		NotifyType:      o.NotifyType,
		Category:        o.Category,
		Language:        o.Language,
		Subject:         o.Title,
		ContentRedacted: o.Content,
		Status:          o.Status,
		Attempts:        o.AttemptCount,
		LastError:       o.LastError,
		NextRetryAt:     o.NextRetryAt,
		CreatedAt:       o.CreatedAt,
		UpdatedAt:       o.UpdatedAt,
		SentAt:          o.DeliveredAt,
		Meta: AdtyJSONObject[AdtyOutboxMeta]{Data: &AdtyOutboxMeta{
			EmailTitle:   o.EmailTitle,
			EmailContent: o.EmailContent,
		}},
	}
}

func (d AdtyOutboxDelivery) ToAdtyChannelWatcherOutbox() AdtyChannelWatcherOutbox {
	var meta AdtyOutboxMeta
	if d.Meta.Data != nil {
		meta = *d.Meta.Data
	}
	return AdtyChannelWatcherOutbox{
		Id:           d.Id,
		EventId:      d.WatcherEventId,
		UserId:       d.UserId,
		NotifyType:   d.NotifyType,
		Category:     d.Category,
		Language:     d.Language,
		Title:        d.Subject,
		Content:      d.ContentRedacted,
		EmailTitle:   meta.EmailTitle,
		EmailContent: meta.EmailContent,
		Status:       d.Status,
		AttemptCount: d.Attempts,
		LastError:    d.LastError,
		NextRetryAt:  d.NextRetryAt,
		CreatedAt:    d.CreatedAt,
		UpdatedAt:    d.UpdatedAt,
		DeliveredAt:  d.SentAt,
	}
}

func FromAdtySiteCloseMailBatch(b AdtySiteCloseMailBatch) AdtyOutboxDelivery {
	rev := b.Revision
	if rev <= 0 {
		rev = 1
	}
	status := b.RetryStatus
	if status == "" {
		status = AdtySiteCloseMailRetryNone
	}
	return AdtyOutboxDelivery{
		Id:                b.Id,
		Channel:           AdtyOutboxChannelSiteCloseBatch,
		EventKey:          fmt.Sprintf("close_batch:%d:%d", b.SiteId, rev),
		SiteId:            b.SiteId,
		Revision:          rev,
		PreviousExecuteAt: b.PreviousExecuteAt,
		ExecuteAt:         b.ExecuteAt,
		SentAt:            b.SentAt,
		Status:            status,
		CreatedAt:         b.CreatedAt,
		UpdatedAt:         b.UpdatedAt,
		Meta: AdtyJSONObject[AdtyOutboxMeta]{Data: &AdtyOutboxMeta{
			RecipientCount: b.RecipientCount,
			SuccessCount:   b.SuccessCount,
			FailCount:      b.FailCount,
		}},
	}
}

func (d AdtyOutboxDelivery) ToAdtySiteCloseMailBatch() AdtySiteCloseMailBatch {
	var meta AdtyOutboxMeta
	if d.Meta.Data != nil {
		meta = *d.Meta.Data
	}
	return AdtySiteCloseMailBatch{
		Id:                d.Id,
		SiteId:            d.SiteId,
		Revision:          d.Revision,
		PreviousExecuteAt: d.PreviousExecuteAt,
		ExecuteAt:         d.ExecuteAt,
		RecipientCount:    meta.RecipientCount,
		SuccessCount:      meta.SuccessCount,
		FailCount:         meta.FailCount,
		SentAt:            d.SentAt,
		RetryStatus:       d.Status,
		CreatedAt:         d.CreatedAt,
		UpdatedAt:         d.UpdatedAt,
	}
}

func FromAdtySiteCloseMailRecipient(r AdtySiteCloseMailRecipient) AdtyOutboxDelivery {
	status := r.Status
	if status == "" {
		status = AdtySiteCloseMailPending
	}
	evKey := ""
	if r.BatchId > 0 && r.UserId > 0 {
		evKey = fmt.Sprintf("close_rcpt:%d:%d", r.BatchId, r.UserId)
	}
	return AdtyOutboxDelivery{
		Id:        r.Id,
		Channel:   AdtyOutboxChannelSiteCloseRecipient,
		EventKey:  evKey,
		BatchId:   r.BatchId,
		SiteId:    r.SiteId,
		UserId:    r.UserId,
		Recipient: r.Email,
		Status:    status,
		LastError: r.LastError,
		Attempts:  r.AttemptCount,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
		Meta: AdtyJSONObject[AdtyOutboxMeta]{Data: &AdtyOutboxMeta{
			Username:       r.Username,
			RetryAllowance: r.RetryAllowance,
			Provider:       r.Provider,
			LeaseUntil:     r.LeaseUntil,
			FirstAttemptAt: r.FirstAttemptAt,
			LastAttemptAt:  r.LastAttemptAt,
			CloseAttempts:  []AdtySiteCloseMailAttempt(r.Attempts),
		}},
	}
}

func (d AdtyOutboxDelivery) ToAdtySiteCloseMailRecipient() AdtySiteCloseMailRecipient {
	var meta AdtyOutboxMeta
	if d.Meta.Data != nil {
		meta = *d.Meta.Data
	}
	return AdtySiteCloseMailRecipient{
		Attempts:       AdtyJSONSlice[AdtySiteCloseMailAttempt](meta.CloseAttempts),
		Id:             d.Id,
		BatchId:        d.BatchId,
		SiteId:         d.SiteId,
		UserId:         d.UserId,
		Username:       meta.Username,
		Email:          d.Recipient,
		Status:         d.Status,
		RetryAllowance: meta.RetryAllowance,
		Provider:       meta.Provider,
		LeaseUntil:     meta.LeaseUntil,
		FirstAttemptAt: meta.FirstAttemptAt,
		LastError:      d.LastError,
		AttemptCount:   d.Attempts,
		LastAttemptAt:  meta.LastAttemptAt,
		CreatedAt:      d.CreatedAt,
		UpdatedAt:      d.UpdatedAt,
	}
}

func (d AdtyOutboxDelivery) CloneMeta() AdtyJSONObject[AdtyOutboxMeta] {
	var copyMeta AdtyOutboxMeta
	if d.Meta.Data != nil {
		copyMeta = *d.Meta.Data
		if len(d.Meta.Data.CloseAttempts) > 0 {
			copyMeta.CloseAttempts = append([]AdtySiteCloseMailAttempt(nil), d.Meta.Data.CloseAttempts...)
		}
	}
	return AdtyJSONObject[AdtyOutboxMeta]{Data: &copyMeta}
}

// AdtyChannelWatcherNotice is a projection of a watcher in-site notification
// stored in unified adty_notifications with notice_kind='watcher'.
type AdtyChannelWatcherNotice struct {
	Id         int64  `json:"id"`
	EventId    string `json:"event_id"`
	UserId     int    `json:"user_id"`
	NotifyType string `json:"notify_type"`
	Category   string `json:"category"`
	Language   string `json:"language"`
	Title      string `json:"title"`
	Content    string `json:"content"`
	ReadKey    string `json:"read_key"`
	CreatedAt  int64  `json:"created_at"`
}

// AdtyChannelWatcherOutbox is a projection of a watcher delivery row stored in
// unified adty_outbox_deliveries with channel='watcher'.
type AdtyChannelWatcherOutbox struct {
	Id           int64  `json:"id"`
	EventId      string `json:"event_id"`
	UserId       int    `json:"user_id"`
	NotifyType   string `json:"notify_type"`
	Category     string `json:"category"`
	Language     string `json:"language"`
	Title        string `json:"title"`
	Content      string `json:"content"`
	EmailTitle   string `json:"-"`
	EmailContent string `json:"-"`
	Status       string `json:"status"`
	AttemptCount int    `json:"attempt_count"`
	LastError    string `json:"last_error"`
	NextRetryAt  int64  `json:"next_retry_at"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
	DeliveredAt  int64  `json:"delivered_at"`
}
