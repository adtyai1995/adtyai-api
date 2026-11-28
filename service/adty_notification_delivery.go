package service

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 公告入队的 EventKey 绑公告 id，不绑正文。正文一改哈希就变，
// 「队列里有没有这条公告」会被误判成没有，编辑就再推一条。
func adtyPublicNotificationEventKey(id int) string {
	return fmt.Sprintf("pub:%d:public", id)
}

func adtyNotificationIsPrivateTelegram(row *model.AdtyNotificationPublication) bool {
	if row == nil {
		return false
	}
	if row.Audience == "team" || row.Audience == "user" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(row.TelegramChannel), adtyPrivateTelegramMarker)
}

const adtyNotificationRecipientBatchSize = 2000

func adtyActiveTeamUserIDsForSitesTx(tx *gorm.DB, siteIDs []int, staffSet map[int]bool) ([]int, error) {
	if tx == nil || len(siteIDs) == 0 {
		return nil, nil
	}
	hasTeamTable, err := model.AdtyTableExists(tx, &model.AdtyTeam{})
	if err != nil {
		return nil, err
	}
	if !hasTeamTable {
		return nil, nil
	}
	var teams []model.AdtyTeam
	if err := tx.Select("id", "leader_user_id").
		Where("site_id IN ? AND status = ?", siteIDs, model.AdtyTeamStatusActive).
		Find(&teams).Error; err != nil {
		return nil, err
	}
	if len(teams) == 0 {
		return nil, nil
	}
	teamIDs := make([]int64, 0, len(teams))
	candidates := map[int]bool{}
	for _, team := range teams {
		teamIDs = append(teamIDs, team.Id)
		if team.LeaderUserId > 0 {
			candidates[team.LeaderUserId] = true
		}
	}
	hasMemberTable, err := model.AdtyTableExists(tx, &model.AdtyTeamMember{})
	if err != nil {
		return nil, err
	}
	if hasMemberTable {
		for start := 0; start < len(teamIDs); start += adtyNotificationRecipientBatchSize {
			end := min(start+adtyNotificationRecipientBatchSize, len(teamIDs))
			var memberIDs []int
			if err := tx.Model(&model.AdtyTeamMember{}).
				Where("team_id IN ? AND status = ?", teamIDs[start:end], model.AdtyTeamMemberActive).
				Pluck("user_id", &memberIDs).Error; err != nil {
				return nil, err
			}
			for _, uid := range memberIDs {
				if uid > 0 {
					candidates[uid] = true
				}
			}
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	candList := make([]int, 0, len(candidates))
	for uid := range candidates {
		if !staffSet[uid] {
			candList = append(candList, uid)
		}
	}
	if len(candList) == 0 {
		return nil, nil
	}
	slices.Sort(candList)
	var validIDs []int
	for start := 0; start < len(candList); start += adtyNotificationRecipientBatchSize {
		end := min(start+adtyNotificationRecipientBatchSize, len(candList))
		var chunk []int
		if err := tx.Model(&model.User{}).
			Where("id IN ? AND status = ? AND site_id IN ? AND staff_site_id = 0", candList[start:end], common.UserStatusEnabled, siteIDs).
			Order("id ASC").
			Pluck("id", &chunk).Error; err != nil {
			return nil, err
		}
		validIDs = append(validIDs, chunk...)
	}
	return validIDs, nil
}

// forEachAdtyNotificationTargetedRecipientBatchTx streams targeted broadcast recipients
// in cursor-paginated batches of at most adtyNotificationRecipientBatchSize (2000) users
// ordered by id ASC to avoid unbounded memory allocation and PG 65535 parameter limits.
func forEachAdtyNotificationTargetedRecipientBatchTx(
	tx *gorm.DB,
	row *model.AdtyNotificationPublication,
	audiences []string,
	onBatch func(purpose, eventPrefix string, recipientIDs []int) error,
) error {
	staffSet := map[int]bool{}
	hasStaffTable, err := model.AdtyTableExists(tx, &model.AdtySiteStaff{})
	if err != nil {
		return err
	}
	if hasStaffTable {
		var staffIDs []int
		if err := tx.Model(&model.AdtySiteStaff{}).Distinct("user_id").Pluck("user_id", &staffIDs).Error; err != nil {
			return err
		}
		for _, uid := range staffIDs {
			if uid > 0 {
				staffSet[uid] = true
			}
		}
	}

	ownerSet := map[int]bool{}
	if slices.Contains(audiences, "main_users") || slices.Contains(audiences, "all_site_owners") {
		hasSiteTable, err := model.AdtyTableExists(tx, &model.AdtySite{})
		if err != nil {
			return err
		}
		if hasSiteTable {
			var ownerIDs []int
			if err := tx.Model(&model.AdtySite{}).
				Where("status IN ? AND owner_user_id > 0", adtyOpenSiteStatuses).
				Distinct("owner_user_id").
				Pluck("owner_user_id", &ownerIDs).Error; err != nil {
				return err
			}
			for _, uid := range ownerIDs {
				if uid > 0 {
					ownerSet[uid] = true
				}
			}
		}
	}

	seenUsers := map[int]struct{}{}
	seenAdmins := map[int]struct{}{}
	emitDeduped := func(purpose, prefix string, seen map[int]struct{}, ids []int) error {
		batch := make([]int, 0, len(ids))
		for _, uid := range ids {
			if uid <= 0 {
				continue
			}
			if _, dup := seen[uid]; dup {
				continue
			}
			seen[uid] = struct{}{}
			batch = append(batch, uid)
		}
		if len(batch) == 0 {
			return nil
		}
		for start := 0; start < len(batch); start += adtyNotificationRecipientBatchSize {
			end := min(start+adtyNotificationRecipientBatchSize, len(batch))
			if err := onBatch(purpose, prefix, batch[start:end]); err != nil {
				return err
			}
		}
		return nil
	}

	for _, aud := range audiences {
		switch aud {
		case "main_users":
			lastID := 0
			for {
				var ids []int
				if err := tx.Model(&model.User{}).
					Where("id > ? AND status = ? AND site_id = 0 AND staff_site_id = 0", lastID, common.UserStatusEnabled).
					Order("id ASC").
					Limit(adtyNotificationRecipientBatchSize).
					Pluck("id", &ids).Error; err != nil {
					return err
				}
				if len(ids) == 0 {
					break
				}
				lastID = ids[len(ids)-1]
				filtered := make([]int, 0, len(ids))
				for _, uid := range ids {
					if uid > 0 && !staffSet[uid] && !ownerSet[uid] {
						filtered = append(filtered, uid)
					}
				}
				if err := emitDeduped(model.AdtyTelegramPurposeUser, "user", seenUsers, filtered); err != nil {
					return err
				}
				if len(ids) < adtyNotificationRecipientBatchSize {
					break
				}
			}
		case "all_site_owners":
			if len(ownerSet) == 0 {
				continue
			}
			ownerList := make([]int, 0, len(ownerSet))
			for uid := range ownerSet {
				ownerList = append(ownerList, uid)
			}
			slices.Sort(ownerList)
			for start := 0; start < len(ownerList); start += adtyNotificationRecipientBatchSize {
				end := min(start+adtyNotificationRecipientBatchSize, len(ownerList))
				var enabledOwners []int
				if err := tx.Model(&model.User{}).
					Where("id IN ? AND status = ?", ownerList[start:end], common.UserStatusEnabled).
					Order("id ASC").
					Pluck("id", &enabledOwners).Error; err != nil {
					return err
				}
				if err := emitDeduped(model.AdtyTelegramPurposeAdmin, "admin", seenAdmins, enabledOwners); err != nil {
					return err
				}
			}
		case "site_users":
			siteIDs := row.EffectiveTargetSiteIDs()
			if len(siteIDs) == 0 {
				continue
			}
			lastID := 0
			for {
				var ids []int
				if err := tx.Model(&model.User{}).
					Where("id > ? AND status = ? AND site_id IN ? AND staff_site_id = 0", lastID, common.UserStatusEnabled, siteIDs).
					Order("id ASC").
					Limit(adtyNotificationRecipientBatchSize).
					Pluck("id", &ids).Error; err != nil {
					return err
				}
				if len(ids) == 0 {
					break
				}
				lastID = ids[len(ids)-1]
				filtered := make([]int, 0, len(ids))
				for _, uid := range ids {
					if uid > 0 && !staffSet[uid] {
						filtered = append(filtered, uid)
					}
				}
				if err := emitDeduped(model.AdtyTelegramPurposeUser, "user", seenUsers, filtered); err != nil {
					return err
				}
				if len(ids) < adtyNotificationRecipientBatchSize {
					break
				}
			}
		case "main_teams":
			ids, err := adtyActiveTeamUserIDsForSitesTx(tx, []int{0}, staffSet)
			if err != nil {
				return err
			}
			if err := emitDeduped(model.AdtyTelegramPurposeUser, "user", seenUsers, ids); err != nil {
				return err
			}
		case "site_teams":
			siteIDs := row.EffectiveTargetSiteIDs()
			if len(siteIDs) == 0 {
				continue
			}
			ids, err := adtyActiveTeamUserIDsForSitesTx(tx, siteIDs, staffSet)
			if err != nil {
				return err
			}
			if err := emitDeduped(model.AdtyTelegramPurposeUser, "user", seenUsers, ids); err != nil {
				return err
			}
		}
	}
	return nil
}

func forEachAdtyNotificationPrivateRecipientBatchTx(
	tx *gorm.DB,
	row *model.AdtyNotificationPublication,
	onBatch func(purpose, eventPrefix string, recipientIDs []int) error,
) error {
	if tx == nil || row == nil {
		return nil
	}
	if audiences := row.ParsedTargetAudiences(); len(audiences) > 0 {
		return forEachAdtyNotificationTargetedRecipientBatchTx(tx, row, audiences, onBatch)
	}
	userIDs, adminIDs, err := adtyNotificationPrivateRecipientSets(tx, row)
	if err != nil {
		return err
	}
	for start := 0; start < len(userIDs); start += adtyNotificationRecipientBatchSize {
		end := min(start+adtyNotificationRecipientBatchSize, len(userIDs))
		if err := onBatch(model.AdtyTelegramPurposeUser, "user", userIDs[start:end]); err != nil {
			return err
		}
	}
	for start := 0; start < len(adminIDs); start += adtyNotificationRecipientBatchSize {
		end := min(start+adtyNotificationRecipientBatchSize, len(adminIDs))
		if err := onBatch(model.AdtyTelegramPurposeAdmin, "admin", adminIDs[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func adtyNotificationPrivateRecipientSets(tx *gorm.DB, row *model.AdtyNotificationPublication) ([]int, []int, error) {
	if tx == nil || row == nil {
		return nil, nil, nil
	}
	if audiences := row.ParsedTargetAudiences(); len(audiences) > 0 {
		var userIDs, adminIDs []int
		err := forEachAdtyNotificationTargetedRecipientBatchTx(tx, row, audiences, func(purpose, _ string, batch []int) error {
			if purpose == model.AdtyTelegramPurposeAdmin {
				adminIDs = append(adminIDs, batch...)
			} else {
				userIDs = append(userIDs, batch...)
			}
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
		slices.Sort(userIDs)
		slices.Sort(adminIDs)
		return userIDs, adminIDs, nil
	}
	if row.IssuerSiteId > 0 && row.TargetSiteId != row.IssuerSiteId {
		return nil, nil, nil
	}
	switch row.Audience {
	case "user":
		uidStr, ok := strings.CutPrefix(row.TargetSiteName, "user:")
		if !ok {
			return nil, nil, nil
		}
		uid, err := strconv.Atoi(uidStr)
		if err != nil || uid <= 0 {
			return nil, nil, nil
		}
		var user model.User
		lookup := tx.Select("id", "site_id", "staff_site_id", "status").
			Where("id = ? AND status = ? AND staff_site_id = 0", uid, common.UserStatusEnabled).
			Limit(1).Find(&user)
		if lookup.Error != nil {
			return nil, nil, lookup.Error
		}
		if lookup.RowsAffected == 0 {
			return nil, nil, nil
		}
		if user.SiteId != row.TargetSiteId {
			// Site owner accounts always have users.site_id = 0; allow Root-issued
			// historical user notices that recorded the owned open site ID.
			ownerMatch := false
			if row.IssuerSiteId == 0 && row.TargetSiteId > 0 && user.SiteId == 0 {
				hasSiteTable, err := model.AdtyTableExists(tx, &model.AdtySite{})
				if err != nil {
					return nil, nil, err
				}
				if hasSiteTable {
					var ownedCount int64
					if err := tx.Model(&model.AdtySite{}).
						Where("id = ? AND owner_user_id = ? AND status IN ?", row.TargetSiteId, user.Id, adtyOpenSiteStatuses).
						Count(&ownedCount).Error; err != nil {
						return nil, nil, err
					}
					ownerMatch = ownedCount > 0
				}
			}
			if !ownerMatch {
				return nil, nil, nil
			}
		}
		isStaff, err := adtyUserIsStaffWithDB(tx, &user)
		if err != nil {
			return nil, nil, err
		}
		if isStaff {
			return nil, nil, nil
		}
		return []int{user.Id}, nil, nil
	case "team":
		tidStr, ok := strings.CutPrefix(row.TargetSiteName, "team:")
		if !ok {
			return nil, nil, nil
		}
		tid, err := strconv.ParseInt(tidStr, 10, 64)
		if err != nil || tid <= 0 {
			return nil, nil, nil
		}
		hasTeamTable, err := model.AdtyTableExists(tx, &model.AdtyTeam{})
		if err != nil {
			return nil, nil, err
		}
		hasMemberTable, err := model.AdtyTableExists(tx, &model.AdtyTeamMember{})
		if err != nil {
			return nil, nil, err
		}
		if !hasTeamTable || !hasMemberTable {
			return nil, nil, nil
		}
		var team model.AdtyTeam
		teamLookup := tx.Select("id").
			Where("id = ? AND status = ? AND site_id = ?", tid, model.AdtyTeamStatusActive, row.TargetSiteId).
			Limit(1).Find(&team)
		if teamLookup.Error != nil {
			return nil, nil, teamLookup.Error
		}
		if teamLookup.RowsAffected == 0 {
			return nil, nil, nil
		}
		var memberIDs []int
		if err := tx.Model(&model.AdtyTeamMember{}).
			Where("team_id = ? AND status = ?", tid, model.AdtyTeamMemberActive).
			Order("user_id ASC").Pluck("user_id", &memberIDs).Error; err != nil {
			return nil, nil, err
		}
		if len(memberIDs) == 0 {
			return nil, nil, nil
		}
		staffSet := map[int]bool{}
		hasStaffTable, err := model.AdtyTableExists(tx, &model.AdtySiteStaff{})
		if err != nil {
			return nil, nil, err
		}
		if hasStaffTable {
			var staffIDs []int
			if err := tx.Model(&model.AdtySiteStaff{}).
				Where("user_id IN ?", memberIDs).
				Distinct("user_id").Pluck("user_id", &staffIDs).Error; err != nil {
				return nil, nil, err
			}
			for _, sid := range staffIDs {
				if sid > 0 {
					staffSet[sid] = true
				}
			}
		}
		candidates := make([]int, 0, len(memberIDs))
		for _, uid := range memberIDs {
			if uid > 0 && !staffSet[uid] {
				candidates = append(candidates, uid)
			}
		}
		if len(candidates) == 0 {
			return nil, nil, nil
		}
		var userIDs []int
		if err := tx.Model(&model.User{}).
			Where("id IN ? AND status = ? AND site_id = ? AND staff_site_id = 0", candidates, common.UserStatusEnabled, row.TargetSiteId).
			Order("id ASC").Pluck("id", &userIDs).Error; err != nil {
			return nil, nil, err
		}
		return userIDs, nil, nil
	default:
		return nil, nil, nil
	}
}

func queueAdtyPrivatePublicationTelegramTx(tx *gorm.DB, row *model.AdtyNotificationPublication) error {
	rawBody, err := announceTelegramBodyWithDB(tx, *row)
	if err != nil {
		return err
	}
	body := adtyEnsureTelegramBilingualFallback(redactAdtySecrets(rawBody))
	if body == "" {
		return nil
	}

	botByPurpose := map[string]*model.AdtyTelegramBot{}
	loadBot := func(purpose string) (*model.AdtyTelegramBot, error) {
		if bot, cached := botByPurpose[purpose]; cached {
			return bot, nil
		}
		var bot model.AdtyTelegramBot
		if err := tx.Where("purpose = ? AND enabled = ?", purpose, true).Limit(1).Find(&bot).Error; err != nil {
			return nil, err
		}
		if bot.Id == 0 {
			botByPurpose[purpose] = nil
			return nil, nil
		}
		cp := bot
		botByPurpose[purpose] = &cp
		return &cp, nil
	}
	siteOpenCache := map[int]bool{}
	checkSiteOpen := func(siteID int) (bool, error) {
		if open, cached := siteOpenCache[siteID]; cached {
			return open, nil
		}
		open, err := adtyTelegramSiteAccess(tx, siteID)
		if err != nil {
			return false, err
		}
		siteOpenCache[siteID] = open
		return open, nil
	}

	return forEachAdtyNotificationPrivateRecipientBatchTx(tx, row, func(purpose, eventPrefix string, recipientIDs []int) error {
		if len(recipientIDs) == 0 {
			return nil
		}
		bot, err := loadBot(purpose)
		if err != nil {
			return err
		}
		if bot == nil {
			return nil
		}

		// S05-P1-06: Only load recipients that actually hold an active Telegram binding
		// for this bot and purpose; never write Status=skip junk rows for unbound users.
		var bindings []model.AdtyTelegramBinding
		if err := tx.Where("user_id IN ? AND purpose = ? AND status = ? AND bot_identity = ? AND telegram_user_id > 0",
			recipientIDs, purpose, model.AdtyTelegramBindActive, bot.IdentityHash).
			Find(&bindings).Error; err != nil {
			return err
		}
		if len(bindings) == 0 {
			return nil
		}
		bindingByUID := make(map[int]model.AdtyTelegramBinding, len(bindings))
		boundUIDs := make([]int, 0, len(bindings))
		for _, b := range bindings {
			if _, ok := bindingByUID[b.UserId]; !ok {
				bindingByUID[b.UserId] = b
				boundUIDs = append(boundUIDs, b.UserId)
			}
		}

		eventKeys := make([]string, 0, len(boundUIDs))
		for _, uid := range boundUIDs {
			eventKeys = append(eventKeys, fmt.Sprintf("pub:%d:%s:%d", row.Id, eventPrefix, uid))
		}
		var existingKeys []string
		if err := tx.Model(&model.AdtyTelegramDelivery{}).
			Where("event_key IN ?", eventKeys).
			Pluck("event_key", &existingKeys).Error; err != nil {
			return err
		}
		existingSet := make(map[string]struct{}, len(existingKeys))
		for _, k := range existingKeys {
			existingSet[k] = struct{}{}
		}
		missingUIDs := make([]int, 0, len(boundUIDs))
		for _, uid := range boundUIDs {
			k := fmt.Sprintf("pub:%d:%s:%d", row.Id, eventPrefix, uid)
			if _, exists := existingSet[k]; !exists {
				missingUIDs = append(missingUIDs, uid)
			}
		}
		if len(missingUIDs) == 0 {
			return nil
		}

		var users []model.User
		if err := tx.Select("id", "site_id", "staff_site_id", "status", "role").
			Where("id IN ? AND status = ?", missingUIDs, common.UserStatusEnabled).
			Find(&users).Error; err != nil {
			return err
		}
		userByID := make(map[int]model.User, len(users))
		for _, u := range users {
			userByID[u.Id] = u
		}

		deliveries := make([]model.AdtyTelegramDelivery, 0, len(missingUIDs))
		for _, uid := range missingUIDs {
			user, ok := userByID[uid]
			if !ok || user.Id <= 0 || user.Status != common.UserStatusEnabled {
				continue
			}
			binding := bindingByUID[uid]
			if user.SiteId != binding.SiteId {
				continue
			}
			if purpose == model.AdtyTelegramPurposeUser && user.StaffSiteId > 0 {
				continue
			}
			if purpose == model.AdtyTelegramPurposeAdmin {
				adminOK, err := adtyTelegramAdminAccess(tx, &user)
				if err != nil {
					return err
				}
				if !adminOK {
					continue
				}
			}
			siteOpen, err := checkSiteOpen(binding.SiteId)
			if err != nil {
				return err
			}
			if !siteOpen {
				continue
			}
			deliveries = append(deliveries, model.AdtyTelegramDelivery{
				EventKey:  fmt.Sprintf("pub:%d:%s:%d", row.Id, eventPrefix, uid),
				UserId:    uid,
				Purpose:   purpose,
				BindingId: binding.Id,
				SiteId:    binding.SiteId,
				Body:      body,
				Status:    model.AdtyTelegramDeliveryWait,
			})
		}
		if len(deliveries) == 0 {
			return nil
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "event_key"}},
			DoNothing: true,
		}).CreateInBatches(deliveries, 500).Error
	})
}

var errAdtyNotificationOutboxMissing = errors.New("adty notification telegram outbox missing")

func adtyNotificationHasTelegramOutbox(tx *gorm.DB, row *model.AdtyNotificationPublication) (bool, error) {
	if row == nil || row.Id <= 0 {
		return true, nil
	}
	if adtyNotificationIsPrivateTelegram(row) {
		err := forEachAdtyNotificationPrivateRecipientBatchTx(tx, row, func(purpose, eventPrefix string, recipientIDs []int) error {
			if len(recipientIDs) == 0 {
				return nil
			}
			var bot model.AdtyTelegramBot
			if err := tx.Where("purpose = ? AND enabled = ?", purpose, true).Limit(1).Find(&bot).Error; err != nil {
				return err
			}
			if bot.Id == 0 {
				return nil
			}
			var bindings []model.AdtyTelegramBinding
			if err := tx.Where("user_id IN ? AND purpose = ? AND status = ? AND bot_identity = ? AND telegram_user_id > 0",
				recipientIDs, purpose, model.AdtyTelegramBindActive, bot.IdentityHash).
				Find(&bindings).Error; err != nil {
				return err
			}
			if len(bindings) == 0 {
				return nil
			}
			bindingByUID := make(map[int]model.AdtyTelegramBinding, len(bindings))
			boundUIDs := make([]int, 0, len(bindings))
			for _, b := range bindings {
				if _, ok := bindingByUID[b.UserId]; !ok {
					bindingByUID[b.UserId] = b
					boundUIDs = append(boundUIDs, b.UserId)
				}
			}
			var users []model.User
			if err := tx.Select("id", "site_id", "staff_site_id", "status", "role").
				Where("id IN ? AND status = ?", boundUIDs, common.UserStatusEnabled).
				Find(&users).Error; err != nil {
				return err
			}
			userByID := make(map[int]model.User, len(users))
			for _, u := range users {
				userByID[u.Id] = u
			}
			siteOpenCache := map[int]bool{}
			eventKeys := make([]string, 0, len(boundUIDs))
			for _, uid := range boundUIDs {
				user, ok := userByID[uid]
				if !ok || user.Id <= 0 || user.Status != common.UserStatusEnabled {
					continue
				}
				binding := bindingByUID[uid]
				if user.SiteId != binding.SiteId {
					continue
				}
				if purpose == model.AdtyTelegramPurposeUser && user.StaffSiteId > 0 {
					continue
				}
				if purpose == model.AdtyTelegramPurposeAdmin {
					adminOK, err := adtyTelegramAdminAccess(tx, &user)
					if err != nil {
						return err
					}
					if !adminOK {
						continue
					}
				}
				open, cached := siteOpenCache[binding.SiteId]
				if !cached {
					var openErr error
					open, openErr = adtyTelegramSiteAccess(tx, binding.SiteId)
					if openErr != nil {
						return openErr
					}
					siteOpenCache[binding.SiteId] = open
				}
				if !open {
					continue
				}
				eventKeys = append(eventKeys, fmt.Sprintf("pub:%d:%s:%d", row.Id, eventPrefix, uid))
			}
			if len(eventKeys) == 0 {
				return nil
			}
			var existingKeys []string
			if err := tx.Model(&model.AdtyTelegramDelivery{}).
				Distinct("event_key").
				Where("event_key IN ?", eventKeys).
				Pluck("event_key", &existingKeys).Error; err != nil {
				return err
			}
			if len(existingKeys) < len(eventKeys) {
				return errAdtyNotificationOutboxMissing
			}
			return nil
		})
		if errors.Is(err, errAdtyNotificationOutboxMissing) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, nil
	}
	channel := strings.TrimSpace(row.TelegramChannel)
	if channel == "" {
		return true, nil
	}
	var count int64
	if err := tx.Model(&model.AdtyTelegramDelivery{}).Where("event_key = ?", adtyPublicNotificationEventKey(row.Id)).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// RecoverAdtyNotificationTelegramOutbox inspects recent published notifications
// that requested Telegram sync and have not yet finished outbox seeding, using
// a bounded 7-day window and cursor pagination so it neither full-scans old
// history nor retroactively pushes historical team notices to new members.
func RecoverAdtyNotificationTelegramOutbox() {
	if model.DB == nil {
		return
	}
	hasPubTable, err := model.AdtyTableExists(model.DB, &model.AdtyNotificationPublication{})
	if err != nil {
		common.SysError(common.LogText("recover notification telegram outbox table check failed: %s", err.Error()))
		return
	}
	hasDeliveryTable, err := model.AdtyTableExists(model.DB, &model.AdtyTelegramDelivery{})
	if err != nil {
		common.SysError(common.LogText("recover notification telegram delivery table check failed: %s", err.Error()))
		return
	}
	if !hasPubTable || !hasDeliveryTable {
		return
	}
	hasSeededCol, err := model.AdtyColumnExists(model.DB, &model.AdtyNotificationPublication{}, "telegram_outbox_seeded_at")
	if err != nil {
		common.SysError(common.LogText("recover notification telegram outbox column check failed: %s", err.Error()))
		return
	}
	hasTranslationTable, err := model.AdtyTableExists(model.DB, &model.AdtyTranslationHead{})
	if err != nil {
		common.SysError(common.LogText("recover notification translation table check failed: %s", err.Error()))
		return
	}
	now := time.Now()
	cutoff := now.Add(-7 * 24 * time.Hour).Unix()
	graceCutoff := now.Add(-2 * time.Minute).Unix()
	const batchSize = 50
	const maxPerTick = 200
	after := 0
	processed := 0
	for processed < maxPerTick {
		q := model.DB.Where("status = ? AND telegram_channel <> ? AND published_at >= ? AND updated_at <= ? AND id > ?", "published", "", cutoff, graceCutoff, after)
		if hasSeededCol {
			q = q.Where("telegram_outbox_seeded_at IS NULL")
		}
		var pubs []model.AdtyNotificationPublication
		if err := q.Order("id ASC").Limit(batchSize).Find(&pubs).Error; err != nil || len(pubs) == 0 {
			return
		}
		for i := range pubs {
			pub := &pubs[i]
			after = pub.Id
			processed++
			hasOutbox, outboxErr := adtyNotificationHasTelegramOutbox(model.DB, pub)
			if outboxErr != nil {
				common.SysError(common.LogText("check notification %d telegram outbox failed: %s", pub.Id, outboxErr.Error()))
				continue
			}
			if hasOutbox {
				if hasSeededCol {
					seedNow := time.Now().Unix()
					_ = model.DB.Model(&model.AdtyNotificationPublication{}).
						Where("id = ? AND telegram_outbox_seeded_at IS NULL", pub.Id).
						Update("telegram_outbox_seeded_at", seedNow).Error
				}
				continue
			}
			// R12-037: Skip publications whose initial translation is actively leased so
			// recovery does not race ahead and enqueue untranslated Chinese content.
			if hasTranslationTable && (adtyContainsChinese(pub.Content) || adtyContainsChinese(pub.Title)) {
				var pendingCount int64
				keys := []string{adtyNotificationTranslationKey(pub.Id), adtyNotificationTitleTranslationKey(pub.Id)}
				if model.DB.Model(&model.AdtyTranslationHead{}).
					Where("object_key IN ? AND status = ? AND lease_until > ?", keys, model.AdtyTranslationPending, time.Now().Unix()).
					Count(&pendingCount).Error == nil && pendingCount > 0 {
					continue
				}
			}
			var issuer *model.AdtySite
			if pub.IssuerSiteId > 0 {
				var site model.AdtySite
				if model.DB.Where("id = ?", pub.IssuerSiteId).Limit(1).Find(&site).RowsAffected > 0 {
					issuer = &site
				} else {
					issuer = &model.AdtySite{Id: pub.IssuerSiteId}
				}
			}
			if err := enqueueAdtyNotificationToTelegram(pub, issuer, true); err != nil {
				common.SysError(common.LogText("recover notification %d telegram outbox failed: %s", pub.Id, err.Error()))
			}
			if processed >= maxPerTick {
				return
			}
		}
		if len(pubs) < batchSize {
			return
		}
	}
}

// pushAdtyNotificationToTelegram 尝试把公告推一次到频道（或私聊队列），并保证
// `telegram_at` 占位、投递队列写入与 `telegram_outbox_seeded_at` 置位在同一个数据库事务内原子提交。
func pushAdtyNotificationToTelegram(row *model.AdtyNotificationPublication, issuer *model.AdtySite) error {
	return enqueueAdtyNotificationToTelegram(row, issuer, false)
}

func enqueueAdtyNotificationToTelegram(row *model.AdtyNotificationPublication, issuer *model.AdtySite, allowRecovery bool) error {
	if row == nil || model.DB == nil {
		return nil
	}
	at := time.Now().Unix()
	hasSeededCol, err := model.AdtyColumnExists(model.DB, &model.AdtyNotificationPublication{}, "telegram_outbox_seeded_at")
	if err != nil {
		row.TelegramAt = 0
		common.SysError(common.LogText("queue announcement %d for telegram failed: %s", row.Id, err.Error()))
		return err
	}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		var current model.AdtyNotificationPublication
		q := model.AdtyLockForUpdate(tx)
		if !hasSeededCol {
			q = q.Omit("telegram_outbox_seeded_at")
		}
		if err := q.Where("id = ?", row.Id).First(&current).Error; err != nil {
			return err
		}
		if current.Status != "published" {
			return nil
		}
		if !allowRecovery && row.Revision > 0 && current.Revision != row.Revision {
			return nil
		}
		if hasSeededCol && current.TelegramOutboxSeededAt != nil {
			return nil
		}
		channel := strings.TrimSpace(current.TelegramChannel)
		if channel == "" {
			return nil
		}
		res := tx.Model(&model.AdtyNotificationPublication{}).
			Where("id = ? AND telegram_at = 0 AND status = ?", current.Id, "published").
			Update("telegram_at", at)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			// The slot is already taken. Later edits must not enqueue another
			// message just because the body changed. Recovery may fill a missing
			// outbox row, and only that.
			hasOutbox := true
			if allowRecovery {
				var outboxErr error
				hasOutbox, outboxErr = adtyNotificationHasTelegramOutbox(tx, &current)
				if outboxErr != nil {
					return outboxErr
				}
			}
			if !allowRecovery || hasOutbox {
				if hasSeededCol {
					_ = tx.Model(&model.AdtyNotificationPublication{}).
						Where("id = ? AND telegram_outbox_seeded_at IS NULL", current.Id).
						Update("telegram_outbox_seeded_at", at).Error
				}
				return nil
			}
		}
		if adtyNotificationIsPrivateTelegram(&current) {
			if err := queueAdtyPrivatePublicationTelegramTx(tx, &current); err != nil {
				return err
			}
		} else if current.IssuerSiteId > 0 {
			// Subsites cannot push announcements to shared public Telegram channels.
			skipRow := model.AdtyTelegramDelivery{
				Public:    true,
				Purpose:   model.AdtyTelegramPurposeAdmin,
				Channel:   truncateAdtyRunes(channel, 128),
				EventKey:  adtyPublicNotificationEventKey(current.Id),
				Body:      "",
				Status:    model.AdtyTelegramDeliverySkip,
				LastError: "subsite public channel unsupported",
			}
			_ = tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_key"}}, DoNothing: true}).Create(&skipRow).Error
		} else {
			publicBody, err := announceTelegramBodyWithDB(tx, current)
			if err != nil {
				return err
			}
			if err := queueAdtyPublicTelegramTx(tx, channel, model.AdtyTelegramPurposeAdmin, publicBody, adtyPublicNotificationEventKey(current.Id)); err != nil {
				// R2-055: Permanent content/configuration rejections must persist a skipped
				// outbox row and mark telegram_outbox_seeded_at instead of retrying every minute for 7 days.
				if errors.Is(err, ErrAdtyTelegramPrivate) || errors.Is(err, ErrAdtyTelegramInvalid) {
					lastErr := truncateAdtyRunes(err.Error(), 128)
					skipRow := model.AdtyTelegramDelivery{
						Public:    true,
						Purpose:   model.AdtyTelegramPurposeAdmin,
						Channel:   truncateAdtyRunes(channel, 128),
						EventKey:  adtyPublicNotificationEventKey(current.Id),
						Body:      "",
						Status:    model.AdtyTelegramDeliverySkip,
						LastError: lastErr,
					}
					_ = tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_key"}}, DoNothing: true}).Create(&skipRow).Error
				} else {
					return err
				}
			}
		}
		if hasSeededCol {
			if err := tx.Model(&model.AdtyNotificationPublication{}).
				Where("id = ? AND telegram_outbox_seeded_at IS NULL", current.Id).
				Update("telegram_outbox_seeded_at", at).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		row.TelegramAt = 0
		common.SysError(common.LogText("queue announcement %d for telegram failed: %s", row.Id, err.Error()))
		return err
	}
	var refreshed model.AdtyNotificationPublication
	if model.DB.Select("telegram_at").Where("id = ?", row.Id).Limit(1).Find(&refreshed).RowsAffected > 0 {
		row.TelegramAt = refreshed.TelegramAt
	}
	return nil
}
