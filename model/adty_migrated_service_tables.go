package model

// AdtyTodoItem persists the authoritative state of a severe todo item for a user,
// keeping the full lifecycle and completion history instead of hiding the notice.
type AdtyTodoItem struct {
	Id                int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId            int    `json:"user_id" gorm:"not null;uniqueIndex:idx_adty_todo_user_key,priority:1;index"`
	SiteId            int    `json:"site_id" gorm:"not null;default:0;index"`
	Key               string `json:"key" gorm:"type:varchar(128);not null;uniqueIndex:idx_adty_todo_user_key,priority:2;index"`
	PublicationId     int    `json:"publication_id" gorm:"not null;default:0;index"`
	Source            string `json:"source,omitempty" gorm:"-"`
	Title             string `json:"title" gorm:"type:varchar(200);not null;default:''"`
	TitleEn           string `json:"title_en,omitempty" gorm:"-"`
	Content           string `json:"content" gorm:"type:text"`
	ContentEn         string `json:"content_en,omitempty" gorm:"-"`
	TranslationStatus string `json:"translation_status,omitempty" gorm:"-"`
	TranslationNotice string `json:"translation_notice,omitempty" gorm:"-"`
	Business          string `json:"business" gorm:"type:varchar(200);not null;default:''"`
	Severity          string `json:"severity" gorm:"type:varchar(32);not null;default:'severe'"`
	Status            string `json:"status" gorm:"type:varchar(32);not null;default:'pending';index"`
	Revision          int64  `json:"revision" gorm:"not null;default:1"`
	ResolutionNote    string `json:"resolution_note" gorm:"type:varchar(500);not null;default:''"`
	CreatedAt         int64  `json:"created_at" gorm:"not null;default:0"`
	UpdatedAt         int64  `json:"updated_at" gorm:"not null;default:0"`
	CompletedAt       int64  `json:"completed_at" gorm:"not null;default:0"`
}

func (AdtyTodoItem) TableName() string {
	return "adty_todo_items"
}

// AdtyTodoStateHistory records every state transition on a severe todo item.
type AdtyTodoStateHistory struct {
	Id         int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	TodoId     int64  `json:"todo_id" gorm:"not null;index"`
	UserId     int    `json:"user_id" gorm:"not null;index"`
	Key        string `json:"key" gorm:"type:varchar(128);not null;index"`
	FromStatus string `json:"from_status" gorm:"type:varchar(32);not null;default:''"`
	ToStatus   string `json:"to_status" gorm:"type:varchar(32);not null"`
	ActorId    int    `json:"actor_id" gorm:"not null;default:0"`
	Note       string `json:"note" gorm:"type:varchar(500);not null;default:''"`
	CreatedAt  int64  `json:"created_at" gorm:"not null;default:0"`
}

func (AdtyTodoStateHistory) TableName() string {
	return "adty_todo_state_histories"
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

// AdtySystemEmailDelivery persists one transactional system email in the outbox
// so delivery failures never roll back committed business state, retain failure
// status and retry records, and survive process restarts without losing pending tasks.
// Plaintext tokens/codes are never stored in ContentRedacted; BodyCipher is encrypted
// and wiped once the row reaches a terminal state (sent, expired, dead).
type AdtySystemEmailDelivery struct {
	Id              int64  `json:"id" gorm:"primaryKey"`
	EventKey        string `json:"event_key" gorm:"type:varchar(128);index"`
	Category        string `json:"category" gorm:"type:varchar(40);not null;index"`
	SiteId          int    `json:"site_id" gorm:"index"`
	UserId          int    `json:"user_id" gorm:"index"`
	Language        string `json:"language" gorm:"type:varchar(16)"`
	Sender          string `json:"sender" gorm:"type:varchar(255)"`
	Recipient       string `json:"recipient" gorm:"type:varchar(255);not null;index"`
	Subject         string `json:"subject" gorm:"type:varchar(255);not null"`
	ContentRedacted string `json:"content_redacted" gorm:"type:text"`
	BodyCipher      string `json:"-" gorm:"type:text"`
	Status          string `json:"status" gorm:"type:varchar(24);not null;index"`
	Attempts        int    `json:"attempts"`
	LastError       string `json:"last_error" gorm:"type:text"`
	CreatedAt       int64  `json:"created_at" gorm:"index"`
	ExpiresAt       int64  `json:"expires_at" gorm:"index"`
	NextRetryAt     int64  `json:"next_retry_at" gorm:"index"`
	SentAt          int64  `json:"sent_at"`
	UpdatedAt       int64  `json:"updated_at" gorm:"autoUpdateTime"`
}

func (AdtySystemEmailDelivery) TableName() string {
	return "adty_system_email_deliveries"
}

// AdtyChannelWatcherNotice persists the authoritative in-site notification history
// for channel/model/group watcher events (A.18.1 / A.18.3 / ISS-R1-0179).
type AdtyChannelWatcherNotice struct {
	Id         int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	EventId    string `json:"event_id" gorm:"type:varchar(128);not null;uniqueIndex:idx_adty_watcher_notice_event_user,priority:1;index"`
	UserId     int    `json:"user_id" gorm:"not null;uniqueIndex:idx_adty_watcher_notice_event_user,priority:2;index"`
	NotifyType string `json:"notify_type" gorm:"type:varchar(128);not null;index"`
	Category   string `json:"category" gorm:"type:varchar(64);not null;default:'model_group_anomaly'"`
	Language   string `json:"language" gorm:"type:varchar(32);not null;default:''"`
	Title      string `json:"title" gorm:"type:varchar(500);not null"`
	Content    string `json:"content" gorm:"type:text"`
	ReadKey    string `json:"read_key" gorm:"type:varchar(128);not null;index"`
	CreatedAt  int64  `json:"created_at" gorm:"not null;default:0"`
}

func (AdtyChannelWatcherNotice) TableName() string {
	return "adty_channel_watcher_notices"
}

// AdtyChannelWatcherOutbox persists the per-recipient durable delivery state and
// failure queue for channel/model watcher events, keyed idempotently by (event_id, user_id).
type AdtyChannelWatcherOutbox struct {
	Id           int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	EventId      string `json:"event_id" gorm:"type:varchar(128);not null;uniqueIndex:idx_adty_watcher_outbox_event_user,priority:1;index"`
	UserId       int    `json:"user_id" gorm:"not null;uniqueIndex:idx_adty_watcher_outbox_event_user,priority:2;index"`
	NotifyType   string `json:"notify_type" gorm:"type:varchar(128);not null;index"`
	Category     string `json:"category" gorm:"type:varchar(64);not null;default:'model_group_anomaly'"`
	Language     string `json:"language" gorm:"type:varchar(32);not null;default:''"`
	Title        string `json:"title" gorm:"type:varchar(500);not null"`
	Content      string `json:"content" gorm:"type:text"`
	EmailTitle   string `json:"-" gorm:"type:text"`
	EmailContent string `json:"-" gorm:"type:text"`
	Status       string `json:"status" gorm:"type:varchar(32);not null;default:'pending';index"`
	AttemptCount int    `json:"attempt_count" gorm:"not null;default:0"`
	LastError    string `json:"last_error" gorm:"type:varchar(1000);not null;default:''"`
	NextRetryAt  int64  `json:"next_retry_at" gorm:"not null;default:0;index"`
	CreatedAt    int64  `json:"created_at" gorm:"not null;default:0"`
	UpdatedAt    int64  `json:"updated_at" gorm:"not null;default:0"`
	DeliveredAt  int64  `json:"delivered_at" gorm:"not null;default:0"`
}

func (AdtyChannelWatcherOutbox) TableName() string {
	return "adty_channel_watcher_outboxes"
}
