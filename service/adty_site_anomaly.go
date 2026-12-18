package service

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// CollectAdtyFundAnomalies compares wallet ledgers, open shortfall holds, and the margin cycle cap,
// and independently detects the remaining G.13.4 kinds. It records a new open disposition for
// each detected item and does not invent a tolerance, repair money, or apply a write restriction.
func CollectAdtyFundAnomalies(siteID int) ([]string, error) {
	items, err := detectAdtyFundAnomalies(siteID)
	if err != nil {
		return nil, err
	}
	kinds := make([]string, 0, len(items))
	seen := map[string]struct{}{}
	for _, item := range items {
		if err := upsertOpenAdtyAnomalyDisposition(item); err != nil {
			return nil, err
		}
		if _, ok := seen[item.Kind]; ok {
			continue
		}
		seen[item.Kind] = struct{}{}
		kinds = append(kinds, item.Kind)
	}
	return kinds, nil
}

func PageAdtyAnomalyDispositions(siteID int, status, order, kind string, offset, limit int) ([]model.AdtyAnomalyDisposition, int64, error) {
	if siteID < 0 || offset < 0 || limit < 1 || (status != "" && status != "open" && status != "reviewing" && status != "closed" && status != "resolved") {
		return nil, 0, common.NewMessage("Invalid parameters")
	}
	q := model.DB.Model(&model.AdtyAnomalyDisposition{})
	if siteID == 0 {
		q = q.Where("site_id = 0 AND (team_id > 0 OR ref LIKE ? OR order_ref <> '' OR account_id > 0)", "main:%")
	} else {
		q = q.Where("(site_id = ? OR (site_id = 0 AND team_id = 0 AND ref = ?))", siteID, strconv.Itoa(siteID))
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if order = strings.TrimSpace(order); order != "" {
		q = q.Where("order_ref = ?", order)
	}
	if kind = strings.TrimSpace(kind); kind != "" {
		q = q.Where("kind = ?", kind)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.AdtyAnomalyDisposition
	err := q.Order("CASE status WHEN 'open' THEN 0 WHEN 'reviewing' THEN 1 ELSE 2 END, CASE WHEN status IN ('closed', 'resolved') THEN -id ELSE id END").Offset(offset).Limit(min(limit, 100)).Find(&rows).Error
	return rows, total, err
}

func ReviewAdtyAnomalyDispositionWithAudit(id int64, operatorID int, status, note string, clientIP ...string) (string, error) {
	status, note = strings.TrimSpace(status), strings.TrimSpace(note)
	if id <= 0 || operatorID <= 0 || (status != "reviewing" && status != "closed") {
		return "", common.NewMessage("Invalid parameters")
	}
	if status == "closed" && note == "" {
		return "", common.NewMessage("Invalid parameters")
	}
	var auditEvent *model.AuditLog
	var closedRow model.AdtyAnomalyDisposition
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var row model.AdtyAnomalyDisposition
		if err := model.AdtyLockForUpdate(tx).First(&row, id).Error; err != nil {
			return err
		}
		if row.Status == "closed" || (row.Status == "reviewing" && status != "closed") || (row.Status != "open" && row.Status != "reviewing") {
			return common.NewMessage("Invalid parameters")
		}
		beforeStatus, beforeNote := row.Status, row.Note
		updates := map[string]any{
			"status":      status,
			"operator_id": operatorID,
		}
		if note != "" {
			updates["note"] = note
		}
		// Normalize pre-fix legacy batch_register rows so marking reviewing stays scoped
		// to the inviter account (never site-wide) and preserves inviter attribution.
		if row.Kind == "batch_register" && row.SiteId == 0 && row.AccountId == 0 && row.TeamId == 0 {
			if legacySiteID, parseErr := strconv.Atoi(strings.TrimSpace(row.Ref)); parseErr == nil && legacySiteID > 0 {
				row.SiteId = legacySiteID
				updates["site_id"] = legacySiteID
				trimmedNote := strings.TrimSpace(row.Note)
				if len(trimmedNote) > len("inviter ") && strings.EqualFold(trimmedNote[:len("inviter ")], "inviter ") {
					if inviterID, invErr := strconv.Atoi(strings.TrimSpace(trimmedNote[len("inviter "):])); invErr == nil && inviterID > 0 {
						row.AccountId = inviterID
						row.Ref = fmt.Sprintf("site:%d:inviter:%d", legacySiteID, inviterID)
						updates["account_id"] = inviterID
						updates["ref"] = row.Ref
						if strings.TrimSpace(row.Evidence) == "" {
							row.Evidence = common.GetJsonString(map[string]any{"site_id": legacySiteID, "inviter_id": inviterID})
							updates["evidence"] = row.Evidence
						}
					}
				}
			}
		}
		if err := tx.Model(&row).Updates(updates).Error; err != nil {
			return err
		}
		effectiveNote := note
		if effectiveNote == "" {
			effectiveNote = beforeNote
		}
		if err := notifyAdtyAnomalyDispositionTx(tx, row, operatorID, status, note); err != nil {
			return err
		}
		auditSiteID := row.SiteId
		if auditSiteID == 0 && row.TeamId == 0 && row.Kind == "batch_register" {
			if parsed, parseErr := strconv.Atoi(strings.TrimSpace(row.Ref)); parseErr == nil && parsed > 0 {
				auditSiteID = parsed
			}
		}
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, operatorID, auditSiteID, "anomaly_disposition", strconv.FormatInt(row.Id, 10),
			"adty.anomaly_disposition.review", note, "", firstAdtyAuditIP(clientIP...),
			map[string]any{"status": beforeStatus, "note": beforeNote},
			map[string]any{"status": status, "note": effectiveNote, "kind": row.Kind, "order_ref": row.OrderRef},
			model.AuditResultSuccess)
		if auditErr == nil && status == "closed" {
			closedRow = row
		}
		return auditErr
	})
	if err != nil {
		return "", err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if status == "closed" {
		reconcileDeferredPartnerAfterAnomalyClose(closedRow)
	}
	return eventID, nil
}

// reconcileDeferredPartnerAfterAnomalyClose best-effort settles any deferred partner
// commission hours that were held back while a reviewing fund anomaly restricted writes
// on the referrer site, referrer owner, or partner order_ref (<slot>:<ref>:<child>).
func reconcileDeferredPartnerAfterAnomalyClose(row model.AdtyAnomalyDisposition) {
	if model.DB == nil {
		return
	}
	siteIDs := make([]int, 0, 4)
	addSiteID := func(id int) {
		if id > 0 && !slices.Contains(siteIDs, id) {
			siteIDs = append(siteIDs, id)
		}
	}
	addSiteID(row.SiteId)
	if row.AccountId > 0 {
		if hasSites, err := model.AdtyTableExists(model.DB, &model.AdtySite{}); err == nil && hasSites {
			var owned []int
			if err := model.DB.Model(&model.AdtySite{}).Where("owner_user_id = ?", row.AccountId).Pluck("id", &owned).Error; err == nil {
				for _, sid := range owned {
					addSiteID(sid)
				}
			}
		}
	}
	if parts := strings.Split(strings.TrimSpace(row.OrderRef), ":"); len(parts) == 3 {
		if refID, err := strconv.Atoi(parts[1]); err == nil && refID > 0 {
			addSiteID(refID)
		}
	}
	if len(siteIDs) == 0 {
		return
	}
	slices.Sort(siteIDs)
	now := time.Now().Unix()
	for _, sid := range siteIDs {
		if _, err := reconcileDeferredPartnerHoursForReferrer(sid, now); err != nil {
			common.SysError(common.LogText("anomaly close deferred partner reconciliation failed site=%d: %s", sid, err.Error()))
		}
	}
}

func notifyAdtyAnomalyDispositionTx(tx *gorm.DB, row model.AdtyAnomalyDisposition, operatorID int, status, note string) error {
	recipientID, targetSiteID, includeInternalNote, err := resolveAdtyAnomalyDispositionRecipientTx(tx, row, operatorID)
	if err != nil {
		return err
	}
	if recipientID <= 0 {
		return nil
	}
	publisher := "root"
	var operator model.User
	if err := tx.Select("username").First(&operator, operatorID).Error; err == nil && operator.Username != "" {
		publisher = operator.Username
	}
	zhLine := "资金异常处置已记录（状态：" + status + "）。"
	enLine := "Fund anomaly review recorded. Status: " + status + "."
	if includeInternalNote && note != "" {
		zhLine += " 备注：" + note
		if !adtyContainsChinese(note) {
			enLine += " Note: " + note
		}
	}
	content := zhLine + "\n\n" + enLine
	now := time.Now().Unix()
	telegramEnabled := adtyTelegramNetworkEnabled()
	telegramChannel := ""
	if telegramEnabled {
		telegramChannel = adtyPrivateTelegramMarker
	}
	notice := model.AdtyNotificationPublication{
		IssuerSiteId:    0,
		PublisherId:     operatorID,
		PublisherName:   publisher,
		Title:           "资金异常处置 / Fund anomaly review",
		Content:         content,
		Kind:            "system",
		Audience:        "user",
		TargetSiteId:    targetSiteID,
		TargetSiteName:  "user:" + strconv.Itoa(recipientID),
		Business:        "fund_anomaly",
		TelegramChannel: telegramChannel,
		Status:          "published",
		Revision:        1,
		PublishedAt:     now,
		UpdatedAt:       now,
		UpdatedBy:       operatorID,
		ReadKey:         adtyNotificationVersion("anomaly:" + strconv.FormatInt(row.Id, 10) + ":" + status + ":user:" + strconv.Itoa(recipientID)),
	}
	if err := tx.Create(&notice).Error; err != nil {
		return err
	}
	if telegramEnabled {
		hasTgDelivery, err := model.AdtyTableExists(tx, &model.AdtyOutboxDelivery{})
		if err != nil {
			return err
		}
		hasTgBinding, err := model.AdtyTableExists(tx, &model.AdtyTelegramBinding{})
		if err != nil {
			return err
		}
		if hasTgDelivery && hasTgBinding {
			if err := queueAdtyPrivatePublicationTelegramTx(tx, &notice); err != nil {
				return err
			}
		}
	}
	return nil
}

func resolveAdtyAnomalyDispositionRecipientTx(tx *gorm.DB, row model.AdtyAnomalyDisposition, operatorID int) (recipientID, targetSiteID int, includeInternalNote bool, err error) {
	siteID := row.SiteId
	if siteID <= 0 && row.TeamId == 0 {
		if parsed, parseErr := strconv.Atoi(strings.TrimSpace(row.Ref)); parseErr == nil && parsed > 0 {
			siteID = parsed
		}
	}
	if siteID <= 0 {
		hasOrderTable, tblErr := model.AdtyTableExists(tx, &model.PaymentOrder{})
		if tblErr != nil {
			return 0, 0, false, tblErr
		}
		if hasOrderTable {
			for _, candidate := range []string{strings.TrimSpace(row.OrderRef), strings.TrimSpace(row.Ref)} {
				if candidate == "" {
					continue
				}
				var orders []model.PaymentOrder
				if qErr := tx.Select("site_id", "user_id").Where("trade_no = ?", candidate).Limit(1).Find(&orders).Error; qErr != nil {
					return 0, 0, false, qErr
				}
				if len(orders) > 0 {
					if orders[0].SiteId > 0 {
						siteID = orders[0].SiteId
					}
					if row.AccountId <= 0 && orders[0].UserId > 0 {
						row.AccountId = orders[0].UserId
					}
					break
				}
			}
		}
	}
	siteOwnerResolved := false
	siteOpenForOwner := false
	if siteID > 0 {
		var sites []model.AdtySite
		if qErr := tx.Select("id", "owner_user_id", "status").Where("id = ?", siteID).Limit(1).Find(&sites).Error; qErr != nil {
			return 0, 0, false, qErr
		}
		if len(sites) > 0 && sites[0].OwnerUserId > 0 {
			recipientID = sites[0].OwnerUserId
			siteOwnerResolved = true
			siteOpenForOwner = sites[0].Status != model.AdtySiteStatusClosed && sites[0].Status != model.AdtySiteStatusDeleting
		}
	}
	if recipientID <= 0 && row.AccountId > 0 {
		recipientID = row.AccountId
	}
	if recipientID <= 0 && operatorID > 0 {
		recipientID = operatorID
		includeInternalNote = true
	}
	if recipientID <= 0 {
		return 0, 0, false, nil
	}
	var users []model.User
	if qErr := tx.Select("id", "site_id", "staff_site_id", "role").Where("id = ?", recipientID).Limit(1).Find(&users).Error; qErr != nil {
		return 0, 0, false, qErr
	}
	if len(users) > 0 {
		if users[0].StaffSiteId > 0 {
			return 0, 0, false, nil
		}
		targetSiteID = users[0].SiteId
		if siteOwnerResolved && siteID > 0 && siteOpenForOwner {
			targetSiteID = siteID
		}
		if users[0].Role >= common.RoleAdminUser {
			includeInternalNote = true
		}
	}
	return recipientID, targetSiteID, includeInternalNote, nil
}
