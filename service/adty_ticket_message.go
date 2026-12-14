package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	_ "golang.org/x/image/webp"
	"gorm.io/gorm"
)

func adtyTicketImageFilePath(storage string) (string, error) {
	storage = strings.TrimSpace(storage)
	if storage == "" {
		return "", nil
	}
	if strings.Contains(storage, "..") || strings.ContainsAny(storage, `/\`) {
		return "", ErrAdtyTicketInvalid
	}
	return filepath.Join(adtyTicketImageDir(), storage), nil
}

func adtyTicketImageStoragePath(imageRow model.AdtyTicketImage) (string, error) {
	storage := strings.TrimSpace(imageRow.Storage)
	if storage == "" && strings.TrimSpace(imageRow.ObjectId) != "" {
		storage = strings.TrimSpace(imageRow.ObjectId) + adtyTicketExt(imageRow.Mime)
	}
	if storage == "" {
		return "", os.ErrNotExist
	}
	path, err := adtyTicketImageFilePath(storage)
	if err != nil || path == "" {
		return "", os.ErrNotExist
	}
	return path, nil
}

func newAdtyTicketImageObjectID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func ReplyAdtyTicket(userId, ticketId int64, body, idempotency string, workspace ...string) (*model.AdtyTicketMessage, error) {
	return writeAdtyTicketMessage(int(userId), ticketId, body, idempotency, model.AdtyTicketVisibilityPublic, workspace...)
}

func NoteAdtyTicket(userId int, ticketId int64, body, idempotency string, workspace ...string) (*model.AdtyTicketMessage, error) {
	return writeAdtyTicketMessage(userId, ticketId, body, idempotency, model.AdtyTicketVisibilityNote, workspace...)
}

var adtyTicketImageDecodeSem = make(chan struct{}, 6)

// sanitizeAdtyTicketImageBounded acquires the image decode semaphore with
// context cancellation and defer-based release so panics or canceled callers
// can never permanently leak decode slots (B2-P2-01).
func sanitizeAdtyTicketImageBounded(ctx context.Context, data []byte, policy model.AdtyTicketPolicy) ([]byte, string, int, int, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
	}
	select {
	case adtyTicketImageDecodeSem <- struct{}{}:
		defer func() { <-adtyTicketImageDecodeSem }()
	case <-ctx.Done():
		return nil, "", 0, 0, ctx.Err()
	}
	return sanitizeAdtyTicketImage(data, policy)
}

// The limit applies to the whole ticket. Expose only available capacity, not
// the identities, metadata or storage keys of another workspace's attachments.
func ticketImageCapacity(db *gorm.DB, ticketID int64, policy model.AdtyTicketPolicy) (AdtyTicketImageCapacity, error) {
	var usage struct{ Files, Bytes int }
	err := db.Model(&model.AdtyTicketImage{}).
		Where("ticket_id = ? AND COALESCE(delete_pending,false)=false", ticketID).
		Select("COUNT(*) AS files, COALESCE(SUM(size),0) AS bytes").Scan(&usage).Error
	if err != nil {
		return AdtyTicketImageCapacity{}, err
	}
	return AdtyTicketImageCapacity{
		RemainingCount: max(0, policy.MaxCount-usage.Files),
		RemainingBytes: max(0, policy.MaxTotal-usage.Bytes),
	}, nil
}

func AttachAdtyTicketImageWithOptions(userId int, ticketId, messageID int64, visibility string, data []byte, opts AdtyTicketImageAttachOptions, workspace ...string) (*model.AdtyTicketImage, error) {
	key := strings.TrimSpace(opts.IdempotencyKey)
	if visibility != model.AdtyTicketVisibilityPublic && visibility != model.AdtyTicketVisibilityNote {
		return nil, ErrAdtyTicketInvalid
	}
	policy := adtyTicketPolicy()
	// P0-09: Authenticate caller, verify ticket existence/ownership/visibility/status,
	// and check quotas BEFORE decoding/re-encoding image bytes or writing to disk.
	preActor, err := loadAdtyTicketWorkspace(model.DB, userId, workspace...)
	if err != nil {
		return nil, err
	}
	var preTicket model.AdtyTicket
	if err := scopedAdtyTickets(model.DB, preActor).First(&preTicket, ticketId).Error; err != nil {
		return nil, err
	}
	if visibility == model.AdtyTicketVisibilityNote && !preActor.isHandling() {
		return nil, ErrAdtyTicketForbidden
	}
	if messageID != 0 {
		var message model.AdtyTicketMessage
		if err := model.DB.Where("id = ? AND ticket_id = ? AND message_type <> ? AND author_id = ? AND visibility = ?", messageID, preTicket.Id, model.AdtyTicketMsgTypeSystemEvent, preActor.User.Id, visibility).First(&message).Error; err != nil {
			return nil, err
		}
	}
	if len(data) == 0 {
		return nil, ErrAdtyTicketImage
	}
	if len(data) > policy.MaxBytes {
		return nil, ErrAdtyTicketImageSize
	}
	hasPriorKey := false
	if key != "" {
		digest := sha256.Sum256([]byte(strconv.FormatInt(ticketId, 10) + ":" + strconv.Itoa(userId) + ":" + key))
		uploadKey := hex.EncodeToString(digest[:])
		var existingCount int64
		if err := model.DB.Model(&model.AdtyTicketImage{}).Where("upload_key=? AND COALESCE(delete_pending,false)=false", uploadKey).Count(&existingCount).Error; err != nil {
			return nil, err
		}
		hasPriorKey = existingCount > 0
	}
	if !hasPriorKey {
		if preTicket.Status == model.AdtyTicketClosed || preTicket.Status == model.AdtyTicketResolved {
			return nil, ErrAdtyTicketInvalid
		}
		capacity, err := ticketImageCapacity(model.DB, preTicket.Id, policy)
		if err != nil {
			return nil, err
		}
		if capacity.RemainingCount == 0 {
			return nil, common.NewMessage("Image count exceeds the limit ({{limit}})", map[string]any{"limit": policy.MaxCount})
		}
	}

	stripped, mime, width, height, sanitizeErr := sanitizeAdtyTicketImageBounded(opts.Context, data, policy)
	if sanitizeErr != nil {
		return nil, sanitizeErr
	}
	sum := sha256.Sum256(stripped)
	objectID, err := newAdtyTicketImageObjectID()
	if err != nil {
		return nil, err
	}
	dir := adtyTicketImageDir()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	name := objectID + adtyTicketExt(mime)
	// S05-P2-08: Write sanitized image bytes after auth precheck and before starting the DB transaction
	// so disk I/O does not hold ticket row locks; remove on error or idempotent replay.
	stagedFilePath := filepath.Join(dir, name)
	if err := os.WriteFile(stagedFilePath, stripped, 0o640); err != nil {
		return nil, err
	}
	var row model.AdtyTicketImage
	var committedAudits []model.AuditLog
	createdNewRow := false
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		actor, err := loadAdtyTicketWorkspace(tx, userId, workspace...)
		if err != nil {
			return err
		}
		var ticket model.AdtyTicket
		if err := scopedAdtyTickets(model.AdtyLockForUpdate(tx), actor).First(&ticket, ticketId).Error; err != nil {
			return err
		}
		if visibility == model.AdtyTicketVisibilityNote && !actor.isHandling() {
			return ErrAdtyTicketForbidden
		}
		if messageID != 0 {
			var message model.AdtyTicketMessage
			if err := tx.Where("id = ? AND ticket_id = ? AND message_type <> ? AND author_id = ? AND visibility = ?", messageID, ticket.Id, model.AdtyTicketMsgTypeSystemEvent, actor.User.Id, visibility).First(&message).Error; err != nil {
				return err
			}
		}
		if key == "" {
			// Legacy clients do not send a key. Reattaching the same image
			// to the same message after a lost response reuses that object.
			key = "content:" + strconv.FormatInt(messageID, 10) + ":" + visibility + ":" + hex.EncodeToString(sum[:])
		}
		digest := sha256.Sum256([]byte(strconv.FormatInt(ticketId, 10) + ":" + strconv.Itoa(userId) + ":" + key))
		uploadKey := hex.EncodeToString(digest[:])
		prior := tx.Where("upload_key=? AND COALESCE(delete_pending,false)=false", uploadKey).Limit(1).Find(&row)
		if prior.Error != nil {
			return prior.Error
		}
		if prior.RowsAffected > 0 {
			if row.MessageId != messageID || row.Visibility != visibility || row.SHA256 != hex.EncodeToString(sum[:]) {
				return ErrAdtyTicketInvalid
			}
			return nil
		}
		if ticket.Status == model.AdtyTicketClosed || ticket.Status == model.AdtyTicketResolved {
			return ErrAdtyTicketInvalid
		}
		capacity, err := ticketImageCapacity(tx, ticket.Id, policy)
		if err != nil {
			return err
		}
		if capacity.RemainingCount == 0 {
			return common.NewMessage("Image count exceeds the limit ({{limit}})", map[string]any{"limit": policy.MaxCount})
		}
		if len(stripped) > capacity.RemainingBytes {
			return common.NewMessage("Total image size exceeds the limit")
		}
		uploaderRole := "customer"
		if actor.isHandling() {
			uploaderRole = "support"
		}
		row = model.AdtyTicketImage{
			UploadKey: &uploadKey, ObjectId: objectID, TicketId: ticket.Id, MessageId: messageID,
			UploaderId: actor.User.Id, UploaderRole: uploaderRole, Visibility: visibility, Mime: mime,
			Size: len(stripped), Width: width, Height: height, SHA256: hex.EncodeToString(sum[:]), Storage: name,
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		createdNewRow = true
		event := model.AdtyTicketEvent{TicketId: ticket.Id, ActorId: actor.User.Id, Action: "image_upload", Detail: mime}
		if err := model.CreateAdtyTicketEventTx(tx, &event); err != nil {
			return err
		}
		if visibility != model.AdtyTicketVisibilityPublic {
			return nil
		}
		now := time.Now().Unix()
		if actor.isHandling() {
			if err := tx.Model(&ticket).UpdateColumn("updated_at", now).Error; err != nil {
				return err
			}
			ticket.UpdatedAt = now
			return nil
		}
		releaseAudit, err := releaseInvalidTicketAssigneeTx(tx, &ticket, userId)
		if err != nil {
			return err
		}
		if releaseAudit != nil {
			committedAudits = append(committedAudits, *releaseAudit)
		}
		if ticket.Status == model.AdtyTicketWaitingUser {
			next := reopenAdtyTicketLanding(ticket.AssigneeId)
			if err := tx.Model(&ticket).Updates(map[string]any{"status": next, "updated_at": now}).Error; err != nil {
				return err
			}
			ticket.Status = next
			ticket.UpdatedAt = now
			if err := model.CreateAdtyTicketEventTx(tx, &model.AdtyTicketEvent{TicketId: ticket.Id, ActorId: userId, Action: "status", Detail: next}); err != nil {
				return err
			}
		} else {
			if err := tx.Model(&ticket).UpdateColumn("updated_at", now).Error; err != nil {
				return err
			}
			ticket.UpdatedAt = now
		}
		if opts.SilentInitial {
			eligible, err := isAdtyTicketInitialUploadEligibleTx(tx, ticket, actor.User.Id, now)
			if err != nil {
				return err
			}
			if eligible {
				return nil
			}
		}
		id := strconv.FormatInt(ticketId, 10)
		return notifyTicketHandlersTx(tx, ticket, event.Id, userId, event.Action, "ticket:"+id+":image:"+strconv.FormatInt(row.Id, 10),
			"工单 #"+id+" 已补图 / Ticket #"+id+" attachment", "客户已补充图片，可在工单中查看。\n\nThe customer added an attachment.")
	})
	if err != nil {
		if stagedFilePath != "" {
			_ = os.Remove(stagedFilePath)
		}
		return nil, err
	}
	if !createdNewRow && stagedFilePath != "" {
		_ = os.Remove(stagedFilePath)
	}
	if len(committedAudits) > 0 {
		DeliverAdtyCommittedAudits(committedAudits)
	}
	return &row, nil
}

func isAdtyTicketInitialUploadEligibleTx(tx *gorm.DB, ticket model.AdtyTicket, uploaderID int, now int64) (bool, error) {
	if uploaderID <= 0 || uploaderID != ticket.UserId {
		return false, nil
	}
	if ticket.AssigneeId != 0 || model.NormalizeAdtyTicketStatus(ticket.Status, ticket.AssigneeId) != model.AdtyTicketNew {
		return false, nil
	}
	if ticket.CreatedAt <= 0 || now < ticket.CreatedAt || now-ticket.CreatedAt > adtyTicketInitialUploadWindowSeconds {
		return false, nil
	}
	var msgCount int64
	if err := tx.Model(&model.AdtyTicketMessage{}).Where("ticket_id = ? AND message_type <> ?", ticket.Id, model.AdtyTicketMsgTypeSystemEvent).Count(&msgCount).Error; err != nil {
		return false, err
	}
	return msgCount <= 1, nil
}

func authorizedAdtyTicketImageContext(userId int, ticketId, imageId int64, workspace ...string) (adtyTicketActor, model.AdtyTicket, *model.AdtyTicketImage, error) {
	actor, err := loadAdtyTicketWorkspace(model.DB, userId, workspace...)
	if err != nil {
		return adtyTicketActor{}, model.AdtyTicket{}, nil, err
	}
	var ticket model.AdtyTicket
	if err := scopedAdtyTickets(model.DB, actor).First(&ticket, ticketId).Error; err != nil {
		return adtyTicketActor{}, model.AdtyTicket{}, nil, err
	}
	var imageRow model.AdtyTicketImage
	if err := model.DB.Where("id = ? AND ticket_id = ? AND COALESCE(delete_pending,false)=false", imageId, ticket.Id).First(&imageRow).Error; err != nil {
		return adtyTicketActor{}, model.AdtyTicket{}, nil, err
	}
	// Same gate as the message list. Anything that is not explicitly public is
	// treated as internal, so a row that skipped the backfill still fails closed.
	if imageRow.Visibility != model.AdtyTicketVisibilityPublic && !actor.isHandling() {
		return adtyTicketActor{}, model.AdtyTicket{}, nil, ErrAdtyTicketForbidden
	}
	return actor, ticket, &imageRow, nil
}

func AuthorizedAdtyTicketImage(userId int, ticketId, imageId int64, workspace ...string) (*model.AdtyTicketImage, error) {
	_, _, imageRow, err := authorizedAdtyTicketImageContext(userId, ticketId, imageId, workspace...)
	return imageRow, err
}

const (
	adtyTicketImageViewAuditWindow     = 5 * time.Minute
	adtyTicketImageViewAuditMaxEntries = 4096
)

var (
	adtyTicketImageViewAuditMu   sync.Mutex
	adtyTicketImageViewAuditSeen = map[string]time.Time{}
)

func shouldRecordAdtyTicketImageView(db *gorm.DB, userId int, imageId int64, now time.Time) bool {
	key := fmt.Sprintf("%p:%d:%d", db, userId, imageId)
	adtyTicketImageViewAuditMu.Lock()
	defer adtyTicketImageViewAuditMu.Unlock()
	if prev, ok := adtyTicketImageViewAuditSeen[key]; ok && now.Sub(prev) < adtyTicketImageViewAuditWindow {
		return false
	}
	if len(adtyTicketImageViewAuditSeen) >= adtyTicketImageViewAuditMaxEntries {
		for k, ts := range adtyTicketImageViewAuditSeen {
			if now.Sub(ts) >= adtyTicketImageViewAuditWindow {
				delete(adtyTicketImageViewAuditSeen, k)
			}
		}
		if len(adtyTicketImageViewAuditSeen) >= adtyTicketImageViewAuditMaxEntries {
			adtyTicketImageViewAuditSeen = make(map[string]time.Time, 256)
		}
	}
	adtyTicketImageViewAuditSeen[key] = now
	return true
}

func OpenAdtyTicketImage(userId int, ticketId, imageId int64, workspace ...string) (string, string, error) {
	actor, ticket, imageRow, err := authorizedAdtyTicketImageContext(userId, ticketId, imageId, workspace...)
	if err != nil {
		return "", "", err
	}
	path, err := adtyTicketImageStoragePath(*imageRow)
	if err != nil {
		return "", "", os.ErrNotExist
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return "", "", os.ErrNotExist
	}
	if !shouldRecordAdtyTicketImageView(model.DB, userId, imageRow.Id, time.Now()) {
		return path, imageRow.Mime, nil
	}
	auditAfter := map[string]any{
		"ticket_id":   ticket.Id,
		"image_id":    imageRow.Id,
		"site_id":     ticket.SiteId,
		"visibility":  imageRow.Visibility,
		"actor_scope": actor.Scope,
	}
	var viewAudit *model.AuditLog
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.CreateAdtyTicketEventTx(tx, &model.AdtyTicketEvent{
			TicketId: ticket.Id,
			ActorId:  userId,
			Action:   "image_view",
			Detail:   strconv.FormatInt(imageRow.Id, 10),
		}); err != nil {
			return err
		}
		var auditErr error
		viewAudit, auditErr = appendAdtyOfficialAuditTx(tx, userId, ticket.SiteId, "ticket_image", strconv.FormatInt(imageRow.Id, 10), "adty.ticket.image.view", "", "",
			nil, auditAfter, model.AuditResultSuccess)
		return auditErr
	}); err != nil {
		return "", "", err
	}
	if viewAudit != nil {
		deliverAdtyCommittedAudit(*viewAudit)
	} else {
		writeAdtyOfficialAudit(userId, ticket.SiteId, "ticket_image", strconv.FormatInt(imageRow.Id, 10), "adty.ticket.image.view", "", "",
			nil, auditAfter, model.AuditResultSuccess)
	}
	return path, imageRow.Mime, nil
}

// canDeleteAdtyTicketImage is the single source of truth for image deletion
// permissions, shared between GetAdtyTicket (can_delete) and DeleteAdtyTicketImage.
func canDeleteAdtyTicketImage(actor adtyTicketActor, ticket model.AdtyTicket, target model.AdtyTicketImage, msg *model.AdtyTicketMessage) bool {
	status := model.NormalizeAdtyTicketStatus(ticket.Status, ticket.AssigneeId)
	if status == model.AdtyTicketClosed || status == model.AdtyTicketResolved {
		return false
	}
	if target.Visibility != model.AdtyTicketVisibilityPublic {
		return actor.isHandling()
	}
	if actor.isHandling() {
		return true
	}
	if target.MessageId > 0 {
		if msg == nil {
			return false
		}
		if ticketSupportAuthor(msg.AuthorRole) || (msg.AuthorRole != "customer" && msg.AuthorId != actor.User.Id) {
			return false
		}
		if msg.AuthorId != actor.User.Id && !isAdtyTicketCustomerController(actor, ticket) {
			return false
		}
		return true
	}
	// R10-037: Fail closed for legacy/empty UploaderRole rows on non-handler
	// delete requests so customers cannot delete pre-upgrade support images.
	if target.UploaderRole != "customer" {
		return false
	}
	if target.UploaderId != actor.User.Id && !isAdtyTicketCustomerController(actor, ticket) {
		return false
	}
	return true
}

// DeleteAdtyTicketImage hides an image atomically inside a transaction, records
// both a ticket event and an official audit log, and removes the backing file
// after commit so a crash or disk failure never leaves a dangling visible image.
func DeleteAdtyTicketImage(userId int, ticketId, imageId int64, workspace ...string) error {
	var target model.AdtyTicketImage
	var ticketSiteID int
	var deleteAudit *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		actor, err := loadAdtyTicketWorkspace(tx, userId, workspace...)
		if err != nil {
			return err
		}
		var ticket model.AdtyTicket
		if err := scopedAdtyTickets(model.AdtyLockForUpdate(tx), actor).First(&ticket, ticketId).Error; err != nil {
			return err
		}
		if ticket.Status == model.AdtyTicketClosed || ticket.Status == model.AdtyTicketResolved {
			return ErrAdtyTicketInvalid
		}
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND ticket_id = ? AND COALESCE(delete_pending,false)=false", imageId, ticket.Id).First(&target).Error; err != nil {
			return err
		}
		var msgPtr *model.AdtyTicketMessage
		if target.Visibility == model.AdtyTicketVisibilityPublic && !actor.isHandling() && target.MessageId > 0 {
			var msg model.AdtyTicketMessage
			if err := tx.Select("author_id", "author_role").Where("id = ? AND ticket_id = ? AND message_type <> ?", target.MessageId, ticket.Id, model.AdtyTicketMsgTypeSystemEvent).First(&msg).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtyTicketForbidden
				}
				return err
			}
			msgPtr = &msg
		}
		if !canDeleteAdtyTicketImage(actor, ticket, target, msgPtr) {
			return ErrAdtyTicketForbidden
		}
		if err := tx.Model(&target).Updates(map[string]any{"delete_pending": true, "upload_key": nil}).Error; err != nil {
			return err
		}
		ticketSiteID = ticket.SiteId
		if err := model.CreateAdtyTicketEventTx(tx, &model.AdtyTicketEvent{
			TicketId: ticket.Id, ActorId: actor.User.Id, Action: "image_delete", Detail: strconv.FormatInt(target.Id, 10),
		}); err != nil {
			return err
		}
		var auditErr error
		deleteAudit, auditErr = appendAdtyOfficialAuditTx(tx, userId, ticketSiteID, "ticket_image", strconv.FormatInt(target.Id, 10), "adty.ticket.image.delete", "", "",
			map[string]any{"ticket_id": ticketId, "image_id": target.Id, "object_id": target.ObjectId, "visibility": target.Visibility},
			map[string]any{"deleted": true},
			model.AuditResultSuccess)
		return auditErr
	})
	if err != nil {
		return err
	}
	if path, pathErr := adtyTicketImageStoragePath(target); pathErr == nil {
		if rmErr := os.Remove(path); rmErr == nil || errors.Is(rmErr, os.ErrNotExist) {
			_ = model.DB.Where("id = ? AND COALESCE(delete_pending,false)=true", target.Id).Delete(&model.AdtyTicketImage{}).Error
		}
	}
	if deleteAudit != nil {
		deliverAdtyCommittedAudit(*deleteAudit)
	} else {
		writeAdtyOfficialAudit(userId, ticketSiteID, "ticket_image", strconv.FormatInt(target.Id, 10), "adty.ticket.image.delete", "", "",
			map[string]any{"ticket_id": ticketId, "image_id": target.Id, "object_id": target.ObjectId, "visibility": target.Visibility},
			map[string]any{"deleted": true},
			model.AuditResultSuccess)
	}
	return nil
}

func writeAdtyTicketMessage(userId int, ticketId int64, body, idempotency, visibility string, workspace ...string) (*model.AdtyTicketMessage, error) {
	body = strings.TrimSpace(redactAdtySecrets(body))
	if body == "" || utf8.RuneCountInString(body) > 10000 {
		return nil, ErrAdtyTicketInvalid
	}
	var err error
	var saved *model.AdtyTicketMessage
	createdNew := false
	var ticketSiteID int
	var replyAudit *model.AuditLog
	var committedAudits []model.AuditLog
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		actor, err := loadAdtyTicketWorkspace(tx, userId, workspace...)
		if err != nil {
			return err
		}
		var ticket model.AdtyTicket
		if err := scopedAdtyTickets(model.AdtyLockForUpdate(tx), actor).First(&ticket, ticketId).Error; err != nil {
			return err
		}
		if visibility == model.AdtyTicketVisibilityNote && !actor.isHandling() {
			return ErrAdtyTicketForbidden
		}
		dedupe := ticketMessageDedupe(ticket.Id, actor.User.Id, visibility, idempotency)
		if strings.TrimSpace(idempotency) != "" {
			var prior model.AdtyTicketMessage
			lookup := tx.Where("dedupe = ?", dedupe).Limit(1).Find(&prior)
			if lookup.Error != nil {
				return lookup.Error
			}
			if lookup.RowsAffected > 0 {
				if prior.TicketId != ticket.Id || prior.AuthorId != actor.User.Id || prior.Visibility != visibility {
					return ErrAdtyTicketForbidden
				}
				if prior.Visibility != model.AdtyTicketVisibilityPublic && !actor.isHandling() {
					return ErrAdtyTicketForbidden
				}
				saved = &prior
				return nil
			}
		}
		releaseAudit, err := releaseInvalidTicketAssigneeTx(tx, &ticket, userId)
		if err != nil {
			return err
		}
		if releaseAudit != nil {
			committedAudits = append(committedAudits, *releaseAudit)
		}
		current := model.NormalizeAdtyTicketStatus(ticket.Status, ticket.AssigneeId)
		if current == model.AdtyTicketClosed || current == model.AdtyTicketResolved {
			return ErrAdtyTicketInvalid
		}
		authorRole := "customer"
		if actor.isHandling() {
			authorRole = actor.Scope
		}
		row := model.AdtyTicketMessage{TicketId: ticket.Id, MessageType: model.AdtyTicketMsgTypeMessage, AuthorId: actor.User.Id, AuthorRole: authorRole, Visibility: visibility, Body: body, Dedupe: &dedupe}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		if err := reserveTicketTranslationTx(tx, row, ticket.HandlingSite()); err != nil {
			return err
		}
		action := "reply"
		if visibility == model.AdtyTicketVisibilityNote {
			action = "note"
		}
		eventRow := model.AdtyTicketEvent{TicketId: ticket.Id, ActorId: actor.User.Id, Action: action}
		if err := model.CreateAdtyTicketEventTx(tx, &eventRow); err != nil {
			return err
		}
		saved = &row
		createdNew = true
		ticketSiteID = ticket.SiteId
		if visibility == model.AdtyTicketVisibilityPublic {
			next := current
			if actor.isHandling() {
				next = model.AdtyTicketWaitingUser
			} else if current == model.AdtyTicketWaitingUser {
				next = reopenAdtyTicketLanding(ticket.AssigneeId)
			}
			now := time.Now().Unix()
			if next != current {
				if err := tx.Model(&ticket).Updates(map[string]any{"status": next, "updated_at": now}).Error; err != nil {
					return err
				}
				ticket.Status = next
				ticket.UpdatedAt = now
				if err := model.CreateAdtyTicketEventTx(tx, &model.AdtyTicketEvent{TicketId: ticket.Id, ActorId: actor.User.Id, Action: "status", Detail: next}); err != nil {
					return err
				}
			} else {
				if err := tx.Model(&ticket).UpdateColumn("updated_at", now).Error; err != nil {
					return err
				}
				ticket.UpdatedAt = now
			}
			if err := emitAdtyTicketReplyNoticesTx(tx, ticket, row, eventRow.Id, actor.User.Id); err != nil {
				return err
			}
			var auditErr error
			replyAudit, auditErr = appendAdtyOfficialAuditTx(tx, userId, ticketSiteID, "ticket", strconv.FormatInt(ticketId, 10), "adty.ticket.reply", "", "",
				nil,
				map[string]any{
					"ticket_id": ticketId, "message_id": row.Id, "author_id": row.AuthorId,
					"visibility": row.Visibility, "site_id": ticketSiteID,
				},
				model.AuditResultSuccess)
			if auditErr != nil {
				return auditErr
			}
			if replyAudit != nil {
				committedAudits = append(committedAudits, *replyAudit)
			}
		}
		return nil
	})
	if err == nil {
		if len(committedAudits) > 0 {
			DeliverAdtyCommittedAudits(committedAudits)
		}
		if createdNew && saved != nil && visibility == model.AdtyTicketVisibilityPublic && replyAudit == nil {
			writeAdtyOfficialAudit(userId, ticketSiteID, "ticket", strconv.FormatInt(ticketId, 10), "adty.ticket.reply", "", "",
				nil,
				map[string]any{
					"ticket_id": ticketId, "message_id": saved.Id, "author_id": saved.AuthorId,
					"visibility": saved.Visibility, "site_id": ticketSiteID,
				},
				model.AuditResultSuccess)
		}
	}
	return saved, err
}

func ticketCreateDedupe(siteId, userId int, key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ticketDedupe(0, "")
	}
	prefix := "create:" + strconv.Itoa(siteId) + ":" + strconv.Itoa(userId) + ":"
	if siteId < 0 {
		prefix = "create-user:" + strconv.Itoa(userId) + ":"
	}
	raw := prefix + key
	if len(raw) > 160 {
		sum := sha256.Sum256([]byte(raw))
		return prefix + "sha256:" + hex.EncodeToString(sum[:])
	}
	return raw
}

func ticketMessageDedupe(ticketId int64, userId int, visibility, key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ticketDedupe(ticketId, "")
	}
	action := "reply"
	if visibility == model.AdtyTicketVisibilityNote {
		action = "note"
	}
	prefix := strconv.FormatInt(ticketId, 10) + ":" + strconv.Itoa(userId) + ":" + action + ":"
	raw := prefix + key
	if len(raw) > 160 {
		sum := sha256.Sum256([]byte(raw))
		return prefix + "sha256:" + hex.EncodeToString(sum[:])
	}
	return raw
}

func ticketDedupe(ticketId int64, key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		var rnd [16]byte
		_, _ = rand.Read(rnd[:])
		raw := strconv.FormatInt(time.Now().UnixNano(), 10) + ":" + strconv.FormatInt(ticketId, 10) + ":" + hex.EncodeToString(rnd[:])
		sum := sha256.Sum256([]byte(raw))
		return "auto:" + hex.EncodeToString(sum[:])
	}
	return strconv.FormatInt(ticketId, 10) + ":" + key
}

func ticketTranslationKey(messageID int64) string {
	return "ticket-reply:" + strconv.FormatInt(messageID, 10)
}

const adtyTicketMaxFileBytes = 16 << 20
const adtyTicketMaxImagePixels = 16_000_000

const adtyStoreTicketPolicyKey = model.AdtyStoreOptionPrefix + "ticket_policy"

func SaveAdtyTicketImagePolicy(policy model.AdtyTicketPolicy, audits ...model.AuditLog) error {
	if policy.MaxBytes < 1 || policy.MaxBytes > adtyTicketMaxFileBytes || policy.MaxCount < 1 || policy.MaxCount > 100 ||
		policy.MaxTotal < policy.MaxBytes || policy.MaxTotal > 256<<20 || policy.MaxSide < 1 || policy.MaxSide > 16000 ||
		policy.MaxPixels < 1 || policy.MaxPixels > adtyTicketMaxImagePixels {
		return ErrAdtyTicketInvalid
	}
	policy.Id = 1
	policy.UpdatedAt = time.Now().Unix()
	return model.DB.Transaction(func(tx *gorm.DB) error {
		var existing model.AdtyTicketPolicy
		if _, err := model.ReadOptionStoreJSONForUpdate(tx, adtyStoreTicketPolicyKey, &existing); err != nil {
			return err
		}
		before := map[string]any{
			"max_bytes":  existing.MaxBytes,
			"max_count":  existing.MaxCount,
			"max_total":  existing.MaxTotal,
			"max_side":   existing.MaxSide,
			"max_pixels": existing.MaxPixels,
		}
		after := map[string]any{
			"max_bytes":  policy.MaxBytes,
			"max_count":  policy.MaxCount,
			"max_total":  policy.MaxTotal,
			"max_side":   policy.MaxSide,
			"max_pixels": policy.MaxPixels,
		}
		if err := model.WriteOptionStoreJSON(tx, adtyStoreTicketPolicyKey, &policy); err != nil {
			return err
		}
		if len(audits) > 0 {
			hasAuditIntentTable, err := model.AdtyTableExists(tx, &model.AuditIntent{})
			if err != nil {
				return err
			}
			if hasAuditIntentTable {
				for _, event := range audits {
					event.BeforeValue = common.GetJsonString(before)
					event.AfterValue = common.GetJsonString(after)
					if err := model.AppendAuditIntentTx(tx, event); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

func AdtyTicketImageMaxBytes() int { return adtyTicketPolicy().MaxBytes }

func adtyTicketPolicy() model.AdtyTicketPolicy {
	policy := model.AdtyTicketPolicy{MaxBytes: 5 << 20, MaxCount: 6, MaxTotal: 20 << 20, MaxSide: 8000, MaxPixels: 16_000_000}
	if model.DB != nil {
		var row model.AdtyTicketPolicy
		if found, err := model.ReadOptionStoreJSON(model.DB, adtyStoreTicketPolicyKey, &row); err == nil && found {
			if row.MaxBytes > 0 {
				policy.MaxBytes = min(row.MaxBytes, adtyTicketMaxFileBytes)
			}
			if row.MaxCount > 0 {
				policy.MaxCount = row.MaxCount
			}
			if row.MaxTotal > 0 {
				policy.MaxTotal = row.MaxTotal
			}
			if row.MaxSide > 0 {
				policy.MaxSide = row.MaxSide
			}
			if row.MaxPixels > 0 {
				policy.MaxPixels = min(row.MaxPixels, adtyTicketMaxImagePixels)
			}
		}
	}
	if policy.MaxTotal < policy.MaxBytes {
		policy.MaxTotal = policy.MaxBytes
	}
	return policy
}

func sanitizeAdtyTicketImage(data []byte, policy model.AdtyTicketPolicy) ([]byte, string, int, int, error) {
	kind := http.DetectContentType(data)
	if bytes.HasPrefix(data, []byte("%PDF")) || bytes.HasPrefix(data, []byte("GIF8")) || strings.EqualFold(kind, "image/gif") || strings.Contains(kind, "pdf") || strings.Contains(kind, "zip") {
		return nil, "", 0, 0, ErrAdtyTicketImage
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 || config.Width > policy.MaxSide || config.Height > policy.MaxSide || config.Width*config.Height > policy.MaxPixels {
		return nil, "", 0, 0, ErrAdtyTicketImage
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", 0, 0, ErrAdtyTicketImage
	}
	var buf bytes.Buffer
	defaultPNG := png.Encoder{CompressionLevel: png.DefaultCompression}
	switch strings.ToLower(format) {
	case "jpeg", "jpg":
		if err := jpeg.Encode(&buf, decoded, &jpeg.Options{Quality: 85}); err != nil {
			return nil, "", 0, 0, ErrAdtyTicketImage
		}
		if buf.Len() > policy.MaxBytes {
			return nil, "", 0, 0, ErrAdtyTicketImageSize
		}
		return buf.Bytes(), "image/jpeg", config.Width, config.Height, nil
	case "png":
		if err := defaultPNG.Encode(&buf, decoded); err != nil {
			return nil, "", 0, 0, ErrAdtyTicketImage
		}
		if buf.Len() <= policy.MaxBytes {
			return buf.Bytes(), "image/png", config.Width, config.Height, nil
		}
		if len(data) <= policy.MaxBytes {
			buf.Reset()
			if err := jpeg.Encode(&buf, decoded, &jpeg.Options{Quality: 88}); err != nil {
				return nil, "", 0, 0, ErrAdtyTicketImage
			}
			if buf.Len() <= policy.MaxBytes {
				return buf.Bytes(), "image/jpeg", config.Width, config.Height, nil
			}
		}
		return nil, "", 0, 0, ErrAdtyTicketImageSize
	case "webp":
		// Go 只有 WebP 解码器、没有编码器，先尝试重编码为 PNG；若 PNG 超过单图上限，
		// 回退为高质量 JPEG（Quality: 88），仍超限时明确返回尺寸超限错误。
		if err := defaultPNG.Encode(&buf, decoded); err != nil {
			return nil, "", 0, 0, ErrAdtyTicketImage
		}
		if buf.Len() <= policy.MaxBytes {
			return buf.Bytes(), "image/png", config.Width, config.Height, nil
		}
		buf.Reset()
		if err := jpeg.Encode(&buf, decoded, &jpeg.Options{Quality: 88}); err != nil {
			return nil, "", 0, 0, ErrAdtyTicketImage
		}
		if buf.Len() > policy.MaxBytes {
			return nil, "", 0, 0, ErrAdtyTicketImageSize
		}
		return buf.Bytes(), "image/jpeg", config.Width, config.Height, nil
	default:
		return nil, "", 0, 0, ErrAdtyTicketImage
	}
}

func adtyTicketExt(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	default:
		return ".png"
	}
}
