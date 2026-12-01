package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func ticketSupportAuthor(role string) bool {
	switch role {
	case "owner", "staff", "platform", "platform_main", "support":
		return true
	}
	return false
}

func adtyAutoTranslateTicketsEnabled(db *gorm.DB) (bool, error) {
	if db == nil {
		return false, nil
	}
	hasOptions, err := model.AdtyTableExists(db, &model.Option{})
	if err != nil {
		return false, err
	}
	if !hasOptions {
		return false, nil
	}
	cfg, found, err := model.GetAdtyTranslationConfigRow(db)
	if err != nil {
		return false, err
	}
	return found && cfg != nil && cfg.AutoTranslateTickets, nil
}

func reserveTicketTranslationTx(tx *gorm.DB, msg model.AdtyTicketMessage, siteID int) error {
	if msg.Visibility != model.AdtyTicketVisibilityPublic || !ticketSupportAuthor(msg.AuthorRole) || !adtyContainsChinese(msg.Body) {
		return nil
	}
	autoEnabled, err := adtyAutoTranslateTicketsEnabled(tx)
	if err != nil || !autoEnabled {
		return err
	}
	sum := sha256.Sum256([]byte(msg.Body))
	head := model.AdtyTranslationHead{ObjectKey: ticketTranslationKey(msg.Id), SiteId: siteID, Source: msg.Body,
		SourceHash: hex.EncodeToString(sum[:]), Version: 1, Status: model.AdtyTranslationPending, Notice: AdtyTranslationNotReady}
	inserted := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "object_key"}}, DoNothing: true}).Create(&head)
	if inserted.Error != nil || inserted.RowsAffected == 0 {
		return inserted.Error
	}
	return upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{ObjectKey: head.ObjectKey, SourceHash: head.SourceHash,
		Version: head.Version, Status: head.Status})
}

func processPendingTicketTranslations(now time.Time) error {
	autoEnabled, err := adtyAutoTranslateTicketsEnabled(model.DB)
	if err != nil || !autoEnabled {
		return err
	}
	var heads []model.AdtyTranslationHead
	eligible := model.DB.Where("status=? AND lease_until <= ? AND object_key LIKE ?", model.AdtyTranslationPending, now.Unix(), "ticket-reply:%")
	if err := eligible.Session(&gorm.Session{}).Order("id").Limit(32).Find(&heads).Error; err != nil {
		return err
	}
	var batchError error
	for _, head := range heads {
		// A crashed worker gives up its lease automatically. Claim each row
		// atomically with a strictly monotonic fencing lease_until token.
		nextLease := nextAdtyTranslationLeaseUntil(head.LeaseUntil)
		claimed := eligible.Session(&gorm.Session{}).Model(&model.AdtyTranslationHead{}).
			Where("id=? AND version=? AND lease_until=?", head.Id, head.Version, head.LeaseUntil).
			UpdateColumn("lease_until", nextLease)
		if claimed.Error != nil {
			return claimed.Error
		}
		if claimed.RowsAffected == 0 {
			continue
		}
		_, err := executeAdtyReservedTranslation(head.ObjectKey, head.Source, head.SiteId, head.Version, head.SourceHash, nextLease)
		batchError = errors.Join(batchError, err)
	}
	return batchError
}

func startTicketTranslationWorker() {
	runAdtyTickerTaskWithOptions("ticket_translation", 0, 15*time.Second, true, func(ctx context.Context) {
		if ctx.Err() != nil {
			return
		}
		if err := processPendingTicketTranslations(time.Now()); err != nil && ctx.Err() == nil {
			common.SysError(common.LogText("ticket translation worker: %s", err.Error()))
		}
	})
}
