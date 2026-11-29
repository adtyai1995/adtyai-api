package model

import "gorm.io/gorm"

// BackfillAdtyCloseMailDeadline preserves an unknown deadline when neither
// the first reschedule nor an unrevised site supplies the original value.
func BackfillAdtyCloseMailDeadline(db *gorm.DB, siteID int) error {
	q := db.Model(&AdtyOutboxDelivery{}).Where("channel = ? AND revision = 1 AND COALESCE(execute_at,0) = 0", AdtyOutboxChannelSiteCloseBatch)
	if siteID > 0 {
		q = q.Where("site_id = ?", siteID)
	}
	return q.UpdateColumn("execute_at", gorm.Expr(`COALESCE(
 (SELECT NULLIF(b.previous_execute_at,0) FROM adty_outbox_deliveries b WHERE b.channel = 'site_close_batch' AND b.site_id = adty_outbox_deliveries.site_id AND b.revision = 2),
 (SELECT s.close_execute_at FROM adty_sites s WHERE s.id = adty_outbox_deliveries.site_id AND s.status IN ('closing','closed') AND NOT EXISTS (SELECT 1 FROM adty_outbox_deliveries r WHERE r.channel = 'site_close_batch' AND r.site_id = s.id AND r.revision > 1)), 0)`)).Error
}

// Official close-migration batch mail inventory (A.16.2).
// One campaign is recorded per closing site in adty_outbox_deliveries (channel='site_close_batch').
// Recipient rows live in adty_outbox_deliveries (channel='site_close_recipient').
const (
	AdtySiteCloseMailPending        = "pending"
	AdtySiteCloseMailSuccess        = "success"
	AdtySiteCloseMailFailed         = "failed"
	AdtySiteCloseMailRetryNone      = "none"
	AdtySiteCloseMailRetryRetryable = "retryable"
	AdtySiteCloseMailRetryComplete  = "complete"
)

// AdtySiteCloseMailBatch is a projection of one official close-migration mail campaign
// stored in adty_outbox_deliveries with channel='site_close_batch'.
type AdtySiteCloseMailBatch struct {
	Id                int64  `json:"id"`
	SiteId            int    `json:"site_id"`
	Revision          int    `json:"revision"`
	PreviousExecuteAt int64  `json:"previous_execute_at"`
	ExecuteAt         int64  `json:"execute_at"`
	RecipientCount    int    `json:"recipient_count"`
	SuccessCount      int    `json:"success_count"`
	FailCount         int    `json:"fail_count"`
	SentAt            int64  `json:"sent_at"`
	RetryStatus       string `json:"retry_status"`
	CreatedAt         int64  `json:"created_at"`
	UpdatedAt         int64  `json:"updated_at"`
}

// AdtySiteCloseMailRecipient is a projection of one close-migration recipient
// stored in adty_outbox_deliveries with channel='site_close_recipient'.
type AdtySiteCloseMailRecipient struct {
	Attempts       AdtyJSONSlice[AdtySiteCloseMailAttempt] `json:"attempts,omitempty"`
	Id             int64                                   `json:"id"`
	BatchId        int64                                   `json:"batch_id"`
	SiteId         int                                     `json:"site_id"`
	UserId         int                                     `json:"user_id"`
	Username       string                                  `json:"username"`
	Email          string                                  `json:"email"`
	Status         string                                  `json:"status"`
	RetryAllowance int                                     `json:"-"`
	Provider       string                                  `json:"provider"`
	LeaseUntil     int64                                   `json:"lease_until"`
	FirstAttemptAt int64                                   `json:"first_attempt_at"`
	LastError      string                                  `json:"last_error"`
	AttemptCount   int                                     `json:"attempt_count"`
	LastAttemptAt  int64                                   `json:"last_attempt_at"`
	CreatedAt      int64                                   `json:"created_at"`
	UpdatedAt      int64                                   `json:"updated_at"`
}

// One entry per provider call. A process loss leaves an identifiable sending attempt.
// Stored inline inside adty_site_close_mail_recipients.attempts.
type AdtySiteCloseMailAttempt struct {
	Id                int64  `json:"-"`
	RecipientID       int64  `json:"-"`
	Number            int    `json:"number"`
	Provider          string `json:"provider"`
	Outcome           string `json:"outcome"`
	ProviderMessageID string `json:"provider_message_id,omitempty"`
	StartedAt         int64  `json:"started_at"`
	FinishedAt        int64  `json:"finished_at"`
}
