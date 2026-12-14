package service

import (
	"context"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var (
	ErrAdtyTicketInvalid          = common.NewMessage("Invalid parameters")
	ErrAdtyTicketForbidden        = common.NewMessage("No permission to perform this action")
	ErrAdtyTicketImage            = common.NewMessage("Only images are accepted")
	ErrAdtyTicketImageSize        = common.NewMessage("Image exceeds the size limit")
	ErrAdtyTicketTerminalPriority = common.NewMessage("Cannot update priority of a resolved or closed ticket")
	adtyTicketImageDir            = func() string { return filepath.Join("uploads", "adty-ticket-images") }
)

const (
	adtyTicketInitialUploadWindowSeconds int64 = 120
	adtyTicketTypeComplaint                    = "complaint"
)

type AdtyTicketImageAttachOptions struct {
	IdempotencyKey string
	SilentInitial  bool
	Context        context.Context
}

type AdtyTicketInput struct {
	ExpectedTeamID *int64 `json:"expected_team_id,omitempty"`
	Audience       string `json:"audience"`
	Type           string `json:"type"`
	Title          string `json:"title"`
	Body           string `json:"body"`
	Priority       string `json:"priority"`
	RelatedKind    string `json:"related_kind"`
	RelatedRef     string `json:"related_ref"`
	RelatedModel   string `json:"related_model"`
	RelatedGroup   string `json:"related_group"`
	RelatedError   string `json:"related_error"`
	Idempotency    string `json:"-"`
}

type AdtyTicketAssignee struct {
	Id          int    `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type AdtyTicketImageCapacity struct {
	RemainingCount int `json:"remaining_count"`
	RemainingBytes int `json:"remaining_bytes"`
}

type AdtyTicketDetail struct {
	ImageCapacity AdtyTicketImageCapacity   `json:"image_capacity"`
	Actions       []string                  `json:"actions"`
	Assignees     []AdtyTicketAssignee      `json:"assignees,omitempty"`
	Ticket        model.AdtyTicket          `json:"ticket"`
	Messages      []model.AdtyTicketMessage `json:"messages"`
	Images        []model.AdtyTicketImage   `json:"images"`
	Events        []model.AdtyTicketEvent   `json:"events"`
	CanNote       bool                      `json:"can_note"`
	CanManage     bool                      `json:"can_manage"`
	CanControl    bool                      `json:"can_control"`
}

type AdtyTicketBadges struct {
	New               int64 `json:"new"`
	PendingAssignment int64 `json:"pending_assignment"`
	InProgress        int64 `json:"in_progress"`
	WaitingUser       int64 `json:"waiting_user"`
	WaitingInternal   int64 `json:"waiting_internal"`
	Urgent            int64 `json:"urgent"`
	Resolved          int64 `json:"resolved"`
	Closed            int64 `json:"closed"`
	Pending           int64 `json:"pending"`
}

type AdtyTicketList struct {
	TeamID      int64                  `json:"team_id,omitempty"`
	Total       int64                  `json:"total"`
	Page        int                    `json:"page"`
	PageSize    int                    `json:"page_size"`
	ImagePolicy model.AdtyTicketPolicy `json:"image_policy"`
	CanViewTeam bool                   `json:"can_view_team"`
	Tickets     []model.AdtyTicket     `json:"tickets"`
	CanNote     bool                   `json:"can_note"`
	CanManage   bool                   `json:"can_manage"`
	Badges      AdtyTicketBadges       `json:"badges"`
}

type AdtyTicketSearchFilter struct {
	Queue      string
	Status     string
	Priority   string
	Type       string
	AssigneeId int
	DateFrom   string
	DateTo     string
	Search     string
}

type adtyTicketActor struct {
	Scope        string
	PlatformMain bool
	PlatformAll  bool
	StaffTickets bool
	User         model.User
	Staff        *model.AdtySiteStaff
	OwnerSiteId  int
	OwnerTickets bool
	TeamId       int64
	TeamRole     string
}

func CreateAdtyTicket(userId int, input AdtyTicketInput) (*model.AdtyTicket, error) {
	input.Title = strings.TrimSpace(redactAdtySecrets(input.Title))
	input.Body = strings.TrimSpace(redactAdtySecrets(input.Body))
	// 关联字段同样是用户手输的自由文本：related_error 最常见的就是一段带请求头或
	// token 的报错原文，related_ref / model / group 也可能粘进 key。四个字段一律
	// 先脱敏再落库，和 Title/Body 走同一条路径，而不是拿原始文本拒单——拒单会让
	// 用户知道「哪句话里有敏感串」，却拿不到单。
	input.RelatedRef = strings.TrimSpace(redactAdtySecrets(input.RelatedRef))
	input.RelatedModel = strings.TrimSpace(redactAdtySecrets(input.RelatedModel))
	input.RelatedGroup = strings.TrimSpace(redactAdtySecrets(input.RelatedGroup))
	input.RelatedError = strings.TrimSpace(redactAdtySecrets(input.RelatedError))
	if userId <= 0 || input.Title == "" || input.Body == "" || slices.Contains(retiredTicketReferenceKinds, input.RelatedKind) ||
		utf8.RuneCountInString(input.Title) > 120 ||
		utf8.RuneCountInString(input.Body) > 10000 ||
		utf8.RuneCountInString(input.RelatedError) > 4000 ||
		utf8.RuneCountInString(input.RelatedRef) > 255 ||
		utf8.RuneCountInString(input.RelatedModel) > 255 ||
		utf8.RuneCountInString(input.RelatedGroup) > 255 {
		return nil, ErrAdtyTicketInvalid
	}
	if input.Type == "" {
		input.Type = "other"
	}
	switch input.Type {
	case "billing", "api", "account", "other", adtyTicketTypeComplaint:
	default:
		return nil, ErrAdtyTicketInvalid
	}
	priority := model.AdtyTicketPriorityNormal
	switch input.Priority {
	case "", model.AdtyTicketPriorityNormal, model.AdtyTicketPriorityHigh, model.AdtyTicketPriorityUrgent:
		if input.Priority != "" {
			priority = input.Priority
		}
	default:
		return nil, ErrAdtyTicketInvalid
	}
	if input.Audience != "" && input.Audience != "personal" && input.Audience != "team" {
		return nil, ErrAdtyTicketInvalid
	}
	if input.Type == "account" && input.Audience == "team" {
		return nil, ErrAdtyTicketInvalid
	}
	complaint := input.Type == adtyTicketTypeComplaint
	if complaint && (input.Audience != "personal" || input.RelatedKind != "" || input.RelatedRef != "" ||
		input.RelatedModel != "" || input.RelatedGroup != "" || input.RelatedError != "") {
		return nil, ErrAdtyTicketInvalid
	}
	if strings.HasPrefix(input.RelatedKind, "team_") && input.Audience != "team" {
		return nil, ErrAdtyTicketInvalid
	}
	var created *model.AdtyTicket
	createdNew := false
	var createAudit *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := model.AdtyLockForUpdate(tx).Select("id").First(&user, userId).Error; err != nil {
			return err
		}
		actor, err := loadAdtyTicketWorkspace(tx, userId, "personal")
		if err != nil {
			return err
		}
		var teamID int64
		if input.Audience == "team" {
			if actor.TeamId <= 0 {
				return ErrAdtyTicketForbidden
			}
			teamID = actor.TeamId
		}
		// A team can change while a customer writes a draft. New clients pin
		// the audience from the list; legacy clients still resolve it here.
		if input.ExpectedTeamID != nil && (teamID <= 0 || *input.ExpectedTeamID != teamID) {
			return ErrAdtyTicketInvalid
		}
		dedupe := ticketCreateDedupe(-1, actor.User.Id, input.Idempotency)
		if strings.TrimSpace(input.Idempotency) != "" {
			var prior model.AdtyTicketMessage
			// Include site-scoped keys used before cross-site replay was supported.
			var priorSites []int
			if err := tx.Model(&model.AdtyTicket{}).Where("user_id=?", actor.User.Id).Distinct().Pluck("site_id", &priorSites).Error; err != nil {
				return err
			}
			keys := []string{dedupe}
			for _, siteID := range priorSites {
				keys = append(keys, ticketCreateDedupe(siteID, actor.User.Id, input.Idempotency))
			}
			lookup := tx.Where("dedupe IN ?", keys).Order("id").Limit(1).Find(&prior)
			if lookup.Error != nil {
				return lookup.Error
			}
			if lookup.RowsAffected > 0 {
				var ticket model.AdtyTicket
				if err := tx.First(&ticket, prior.TicketId).Error; err != nil {
					return err
				}
				// An idempotent retry must keep the original attachment audience.
				if complaint != (ticket.Type == adtyTicketTypeComplaint) || ticket.TeamId != teamID {
					return ErrAdtyTicketInvalid
				}
				if prior.AuthorId != actor.User.Id || ticket.UserId != actor.User.Id || !actor.canReadOwnTicket(ticket) {
					return ErrAdtyTicketForbidden
				}
				ticket.Status = model.NormalizeAdtyTicketStatus(ticket.Status, ticket.AssigneeId)
				hideRetiredTicketReference(&ticket)
				ticket.AssigneeId = 0
				ticket.InitialMessageId = prior.Id
				ticket.TicketNo = model.FormatAdtyTicketNo(ticket.Id, ticket.CreatedAt)
				ticket.Username = actor.User.Username
				created = &ticket
				return nil
			}
		}

		if complaint && (actor.User.Role != common.RoleCommonUser || actor.User.SiteId <= 0 || actor.OwnerTickets) {
			return ErrAdtyTicketForbidden
		}

		// R7-33 & R8-18: Cap concurrent unresolved tickets (excluding both closed
		// and customer-resolved terminal tickets) plus a rolling 24h creation cap
		// so legitimate customers are not locked out while spam remains bounded.
		// A site report records the reported customer in user_id, not its author.
		var usage struct{ Open, Recent int64 }
		if err := tx.Model(&model.AdtyTicket{}).
			Where("user_id = ? AND kind <> ?", actor.User.Id, model.AdtyTicketKindSiteReport).
			Select(`COUNT(CASE WHEN status NOT IN ? THEN 1 END) AS open,
				COUNT(CASE WHEN created_at >= ? THEN 1 END) AS recent`,
				[]string{model.AdtyTicketClosed, model.AdtyTicketResolved}, time.Now().Add(-24*time.Hour).Unix()).
			Scan(&usage).Error; err != nil {
			return err
		}
		if usage.Open >= 20 {
			return common.NewMessage("Too many open tickets; please wait for existing tickets to be resolved")
		}
		if usage.Recent >= 20 {
			return common.NewMessage("Too many tickets created in the last 24 hours; please try again later")
		}

		ticket := model.AdtyTicket{
			SiteId: actor.User.SiteId, UserId: actor.User.Id, TeamId: teamID, Type: input.Type,
			TeamShared: teamID > 0, Title: input.Title, Priority: priority, Status: model.AdtyTicketNew,
			RelatedKind: input.RelatedKind, RelatedRef: input.RelatedRef,
			RelatedModel: boundedTicketHint(input.RelatedModel, 80),
			RelatedGroup: boundedTicketHint(input.RelatedGroup, 64),
			RelatedError: boundedTicketHint(input.RelatedError, 64),
		}
		if complaint {
			// Keep the originating site on this support case, but route it directly to main support.
			ticket.HandlingSiteId = new(int)
		}
		if input.RelatedKind == "request" {
			payer, err := ticketRequestSnapshot(tx, actor, input.RelatedRef, &ticket)
			if err != nil {
				return err
			}
			if payer != teamID {
				return ErrAdtyTicketInvalid
			}
		} else if err := validateTicketReference(tx, actor, teamID, input.RelatedKind, input.RelatedRef); err != nil {
			return err
		}
		if ticket.TeamShared {
			ticket.ContactId = userId
		}
		if err := tx.Create(&ticket).Error; err != nil {
			return err
		}
		message := model.AdtyTicketMessage{
			TicketId: ticket.Id, MessageType: model.AdtyTicketMsgTypeMessage, AuthorId: actor.User.Id, Visibility: model.AdtyTicketVisibilityPublic,
			Body: input.Body, Dedupe: &dedupe, AuthorRole: "customer",
		}
		if err := tx.Create(&message).Error; err != nil {
			return err
		}
		createEvent := model.AdtyTicketEvent{TicketId: ticket.Id, ActorId: actor.User.Id, Action: "create", Detail: input.RelatedKind}
		if err := model.CreateAdtyTicketEventTx(tx, &createEvent); err != nil {
			return err
		}
		if err := emitAdtyTicketCreateNoticesTx(tx, ticket, createEvent.Id, actor.User.Id); err != nil {
			return err
		}
		ticket.InitialMessageId = message.Id
		ticket.TicketNo = model.FormatAdtyTicketNo(ticket.Id, ticket.CreatedAt)
		ticket.Username = actor.User.Username
		created = &ticket
		createdNew = true
		var auditErr error
		createAudit, auditErr = appendAdtyOfficialAuditTx(tx, userId, ticket.SiteId, "ticket", strconv.FormatInt(ticket.Id, 10), "adty.ticket.create", "", "",
			nil,
			map[string]any{
				"ticket_id": ticket.Id, "site_id": ticket.SiteId, "user_id": ticket.UserId,
				"team_id": ticket.TeamId, "type": ticket.Type, "title": ticket.Title,
				"priority": ticket.Priority, "status": ticket.Status, "related_kind": ticket.RelatedKind,
			},
			model.AuditResultSuccess)
		return auditErr
	})
	if err == nil && createdNew && created != nil {
		if createAudit != nil {
			deliverAdtyCommittedAudit(*createAudit)
		} else {
			writeAdtyOfficialAudit(userId, created.SiteId, "ticket", strconv.FormatInt(created.Id, 10), "adty.ticket.create", "", "",
				nil,
				map[string]any{
					"ticket_id": created.Id, "site_id": created.SiteId, "user_id": created.UserId,
					"team_id": created.TeamId, "type": created.Type, "title": created.Title,
					"priority": created.Priority, "status": created.Status, "related_kind": created.RelatedKind,
				},
				model.AuditResultSuccess)
		}
	}
	return created, err
}

func SearchAdtyTicketPageWithFilter(userId int, filter AdtyTicketSearchFilter, before int64, page, pageSize int, workspace ...string) (*AdtyTicketList, error) {
	actor, err := loadAdtyTicketWorkspace(model.DB, userId, workspace...)
	if err != nil {
		return nil, err
	}
	if page < 1 || pageSize < 1 || pageSize > 100 || page > math.MaxInt/pageSize || before < 0 || filter.AssigneeId < 0 {
		return nil, ErrAdtyTicketInvalid
	}
	scope := scopedAdtyTickets(model.DB, actor)
	query, err := applyAdtyTicketQueueFilter(scope.Session(&gorm.Session{}), filter.Queue)
	if err != nil {
		return nil, err
	}
	query, err = applyAdtyTicketStatusFilter(query, filter.Status)
	if err != nil {
		return nil, err
	}
	if priority := strings.TrimSpace(filter.Priority); priority != "" && priority != "all" {
		switch priority {
		case model.AdtyTicketPriorityNormal, model.AdtyTicketPriorityHigh, model.AdtyTicketPriorityUrgent:
			query = query.Where("priority = ?", priority)
		default:
			return nil, ErrAdtyTicketInvalid
		}
	}
	if typ := strings.TrimSpace(filter.Type); typ != "" && typ != "all" {
		switch typ {
		case "billing", "api", "account", "other", adtyTicketTypeComplaint:
			query = query.Where("type = ?", typ)
		default:
			return nil, ErrAdtyTicketInvalid
		}
	}
	if filter.AssigneeId > 0 && actor.isHandling() {
		query = query.Where("assignee_id = ?", filter.AssigneeId)
	}
	loc, _, locErr := loadAdtyBusinessLocation()
	if locErr != nil || loc == nil {
		loc = adtyFixedBusinessLocation()
	}
	if dateFrom := strings.TrimSpace(filter.DateFrom); dateFrom != "" {
		t, parseErr := time.ParseInLocation("2006-01-02", dateFrom, loc)
		if parseErr != nil {
			return nil, ErrAdtyTicketInvalid
		}
		query = query.Where("created_at >= ?", t.Unix())
	}
	if dateTo := strings.TrimSpace(filter.DateTo); dateTo != "" {
		t, parseErr := time.ParseInLocation("2006-01-02", dateTo, loc)
		if parseErr != nil {
			return nil, ErrAdtyTicketInvalid
		}
		query = query.Where("created_at <= ?", t.Add(24*time.Hour-time.Second).Unix())
	}
	search := strings.TrimSpace(filter.Search)
	if len(search) > 128 {
		return nil, ErrAdtyTicketInvalid
	}
	if search != "" {
		likePattern := "%" + escapeAdtyTicketLike(strings.ToLower(search)) + "%"
		clauses := make([]string, 0, 4)
		args := make([]any, 0, 4)
		if ticketID := parseAdtyTicketSearchID(search); ticketID > 0 {
			clauses = append(clauses, "id = ?")
			args = append(args, ticketID)
		}
		clauses = append(clauses, "(related_ref = ? AND COALESCE(related_kind, '') NOT IN ?)", `LOWER(title) LIKE ? ESCAPE '!'`)
		args = append(args, search, retiredTicketReferenceKinds, likePattern)
		if actor.isHandling() {
			clauses = append(clauses, `user_id IN (SELECT id FROM users WHERE LOWER(username) LIKE ? ESCAPE '!')`)
			args = append(args, likePattern)
		}
		query = query.Where("("+strings.Join(clauses, " OR ")+")", args...)
	}
	if before > 0 {
		query = query.Where("id < ?", before)
	}
	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, err
	}
	var rows []model.AdtyTicket
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].Status = model.NormalizeAdtyTicketStatus(rows[i].Status, rows[i].AssigneeId)
		if !actor.isHandling() {
			rows[i].AssigneeId = 0
		}
	}
	if err := enrichAdtyTickets(model.DB, actor, rows); err != nil {
		return nil, err
	}
	badges, err := countAdtyTicketBadges(scope)
	if err != nil {
		return nil, err
	}
	manages := actor.isHandling()
	return &AdtyTicketList{Tickets: rows, Total: total, Page: page, PageSize: pageSize, ImagePolicy: adtyTicketPolicy(), TeamID: actor.TeamId, CanViewTeam: actor.TeamId > 0, CanNote: manages, CanManage: manages, Badges: badges}, nil
}

func applyAdtyTicketStatusFilter(query *gorm.DB, rawStatus string) (*gorm.DB, error) {
	status := strings.TrimSpace(rawStatus)
	switch status {
	case "", "all":
		return query, nil
	case model.AdtyTicketNew:
		return query.Where("(status = ? OR (status = ? AND assignee_id = 0))",
			model.AdtyTicketNew, model.AdtyTicketLegacyOpen), nil
	case "pending":
		return query.Where("(status = ? OR status = ? OR (status = ? AND assignee_id = 0))",
			model.AdtyTicketNew, model.AdtyTicketPendingAssignment, model.AdtyTicketLegacyOpen), nil
	case model.AdtyTicketPendingAssignment:
		return query.Where("status = ?", model.AdtyTicketPendingAssignment), nil
	case model.AdtyTicketInProgress:
		return query.Where("(status = ? OR status = ? OR (status = ? AND assignee_id > 0))",
			model.AdtyTicketInProgress, model.AdtyTicketLegacyAssigned, model.AdtyTicketLegacyOpen), nil
	case model.AdtyTicketWaitingUser, model.AdtyTicketWaitingInternal, model.AdtyTicketResolved, model.AdtyTicketClosed:
		return query.Where("status = ?", status), nil
	default:
		return nil, ErrAdtyTicketInvalid
	}
}

func parseAdtyTicketSearchID(search string) int64 {
	s := strings.TrimSpace(search)
	if s == "" {
		return 0
	}
	if id, err := strconv.ParseInt(strings.TrimPrefix(s, "#"), 10, 64); err == nil && id > 0 {
		return id
	}
	upper := strings.ToUpper(s)
	for _, prefix := range []string{"TK", "ADTY"} {
		if rest, ok := strings.CutPrefix(upper, prefix); ok {
			if idx := strings.LastIndex(rest, "-"); idx >= 0 && idx < len(rest)-1 {
				if id, err := strconv.ParseInt(rest[idx+1:], 10, 64); err == nil && id > 0 {
					return id
				}
			}
		}
	}
	return 0
}

func escapeAdtyTicketLike(s string) string {
	r := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
	return r.Replace(s)
}

func enrichAdtyTickets(db *gorm.DB, actor adtyTicketActor, tickets []model.AdtyTicket) error {
	if len(tickets) == 0 {
		return nil
	}
	handling := actor.isHandling()
	idSet := make(map[int]struct{}, len(tickets)*2)
	for i := range tickets {
		hideRetiredTicketReference(&tickets[i])
		tickets[i].TicketNo = model.FormatAdtyTicketNo(tickets[i].Id, tickets[i].CreatedAt)
		if handling {
			if tickets[i].UserId > 0 {
				idSet[tickets[i].UserId] = struct{}{}
			}
			if tickets[i].AssigneeId > 0 {
				idSet[tickets[i].AssigneeId] = struct{}{}
			}
		} else {
			tickets[i].AssigneeId = 0
			tickets[i].AssigneeUsername = ""
			if tickets[i].UserId == actor.User.Id && tickets[i].UserId > 0 {
				idSet[tickets[i].UserId] = struct{}{}
			}
		}
	}
	if len(idSet) == 0 {
		return nil
	}
	ids := make([]int, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	var users []model.User
	if err := db.Model(&model.User{}).Select("id", "username").Where("id IN ?", ids).Find(&users).Error; err != nil {
		return err
	}
	usernames := make(map[int]string, len(users))
	for _, u := range users {
		usernames[u.Id] = u.Username
	}
	for i := range tickets {
		if handling {
			if name, ok := usernames[tickets[i].UserId]; ok {
				tickets[i].Username = name
			}
			if tickets[i].AssigneeId > 0 {
				if name, ok := usernames[tickets[i].AssigneeId]; ok {
					tickets[i].AssigneeUsername = name
				}
			}
		} else if tickets[i].UserId == actor.User.Id {
			if name, ok := usernames[tickets[i].UserId]; ok {
				tickets[i].Username = name
			}
		}
	}
	return nil
}

// Every operation resolves the requested workspace before applying this same
// row filter. A handler visiting the account page sees only their public case.
func scopedAdtyTickets(tx *gorm.DB, actor adtyTicketActor) *gorm.DB {
	query := tx.Model(&model.AdtyTicket{}).Where("kind <> ?", model.AdtyTicketKindSiteReport)
	if actor.Scope == "personal" && actor.OwnerTickets {
		query = query.Where("NOT (type = ? AND COALESCE(handling_site_id, site_id) = ?)", adtyTicketTypeComplaint, 0)
	}
	switch actor.Scope {
	case "platform_main":
		return query.Where("COALESCE(handling_site_id,site_id) = ?", 0)
	case "platform":
		if actor.PlatformAll {
			return query
		}
		return query.Where("COALESCE(handling_site_id,site_id) = ?", 0)
	case "owner":
		return query.Where("COALESCE(handling_site_id,site_id) = ?", actor.OwnerSiteId)
	case "staff":
		return query.Where("COALESCE(handling_site_id,site_id) = ?", actor.Staff.SiteId)
	case "participant":
		if actor.TeamId > 0 && actor.TeamRole == model.AdtyTeamRoleLeader {
			return query.Where("(user_id = ? AND COALESCE(team_shared,false)=false) OR team_id = ?", actor.User.Id, actor.TeamId)
		}
		if actor.TeamId > 0 {
			return query.Where("(user_id = ? AND COALESCE(team_shared,false)=false) OR (team_id = ? AND team_shared = ?)", actor.User.Id, actor.TeamId, true)
		}
		return query.Where("user_id = ? AND COALESCE(team_shared,false)=false", actor.User.Id)
	case "team":
		query = query.Where("team_id = ?", actor.TeamId)
		if actor.TeamRole != model.AdtyTeamRoleLeader {
			query = query.Where("team_shared = ? OR user_id = ?", true, actor.User.Id)
		}
		return query
	default:
		return query.Where("user_id = ? AND (COALESCE(team_shared,false)=false OR (team_id > 0 AND team_id = ?))", actor.User.Id, actor.TeamId)
	}
}

// A duplicate hint is restricted to the customer's authorized workspace and
// exact business reference. Customers can still open a separate issue.
func RelatedOpenAdtyTickets(userID int, scope, kind, ref string) ([]model.AdtyTicket, error) {
	if (scope != "personal" && scope != "team") || ref == "" || len(ref) > 64 || len(kind) > 32 || slices.Contains(retiredTicketReferenceKinds, kind) {
		return nil, ErrAdtyTicketInvalid
	}
	actor, err := loadAdtyTicketWorkspace(model.DB, userID, scope)
	if err != nil {
		return nil, err
	}
	var tickets []model.AdtyTicket
	q := scopedAdtyTickets(model.DB, actor).Where("related_kind=? AND related_ref=? AND status NOT IN ?", kind, ref, []string{model.AdtyTicketClosed, model.AdtyTicketResolved})
	err = q.Select("id", "title", "status", "team_id", "team_shared").Order("id DESC").Limit(20).Find(&tickets).Error
	return tickets, err
}

func applyAdtyTicketQueueFilter(query *gorm.DB, queue string) (*gorm.DB, error) {
	switch strings.TrimSpace(queue) {
	case "", "all":
		return query, nil
	case "pending":
		return query.Where("status = ? OR status = ? OR (status = ? AND assignee_id = 0)",
			model.AdtyTicketNew, model.AdtyTicketPendingAssignment, model.AdtyTicketLegacyOpen), nil
	case "waiting_user":
		return query.Where("status = ?", model.AdtyTicketWaitingUser), nil
	case "in_progress":
		return query.Where("status = ? OR status = ? OR (status = ? AND assignee_id > 0)",
			model.AdtyTicketInProgress, model.AdtyTicketLegacyAssigned, model.AdtyTicketLegacyOpen), nil
	case "waiting_internal", "resolved", "closed":
		return query.Where("status = ?", queue), nil
	case "urgent":
		return query.Where("priority = ? AND status NOT IN ?", model.AdtyTicketPriorityUrgent, []string{model.AdtyTicketResolved, model.AdtyTicketClosed}), nil
	default:
		return nil, ErrAdtyTicketInvalid
	}
}

func countAdtyTicketBadges(scope *gorm.DB) (AdtyTicketBadges, error) {
	var row struct {
		New               int64
		PendingAssignment int64
		InProgress        int64
		WaitingUser       int64
		WaitingInternal   int64
		Urgent            int64
		Resolved          int64
		Closed            int64
	}
	err := scope.Session(&gorm.Session{}).
		Where("kind <> ?", model.AdtyTicketKindSiteReport).
		Select(
			`COALESCE(SUM(CASE WHEN status = ? OR (status = ? AND assignee_id = 0) THEN 1 ELSE 0 END), 0) AS new,
			 COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS pending_assignment,
			 COALESCE(SUM(CASE WHEN status = ? OR status = ? OR (status = ? AND assignee_id > 0) THEN 1 ELSE 0 END), 0) AS in_progress,
			 COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS waiting_user,
			 COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS waiting_internal,
			 COALESCE(SUM(CASE WHEN priority = ? AND status NOT IN (?, ?) THEN 1 ELSE 0 END), 0) AS urgent,
			 COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS resolved,
			 COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS closed`,
			model.AdtyTicketNew, model.AdtyTicketLegacyOpen,
			model.AdtyTicketPendingAssignment,
			model.AdtyTicketInProgress, model.AdtyTicketLegacyAssigned, model.AdtyTicketLegacyOpen,
			model.AdtyTicketWaitingUser,
			model.AdtyTicketWaitingInternal,
			model.AdtyTicketPriorityUrgent, model.AdtyTicketResolved, model.AdtyTicketClosed,
			model.AdtyTicketResolved,
			model.AdtyTicketClosed,
		).
		Scan(&row).Error
	badges := AdtyTicketBadges{
		New:               row.New,
		PendingAssignment: row.PendingAssignment,
		InProgress:        row.InProgress,
		WaitingUser:       row.WaitingUser,
		WaitingInternal:   row.WaitingInternal,
		Urgent:            row.Urgent,
		Resolved:          row.Resolved,
		Closed:            row.Closed,
		Pending:           row.New + row.PendingAssignment,
	}
	return badges, err
}

func GetAdtyTicket(userId int, ticketId int64, workspace ...string) (*AdtyTicketDetail, error) {
	actor, err := loadAdtyTicketWorkspace(model.DB, userId, workspace...)
	if err != nil {
		return nil, err
	}
	var ticket model.AdtyTicket
	if err := scopedAdtyTickets(model.DB, actor).First(&ticket, ticketId).Error; err != nil {
		return nil, err
	}
	visibility := []string{model.AdtyTicketVisibilityPublic}
	if actor.isHandling() {
		visibility = append(visibility, model.AdtyTicketVisibilityNote)
	}
	var messages []model.AdtyTicketMessage
	if err := model.DB.Where("ticket_id = ? AND message_type <> ? AND visibility IN ?", ticket.Id, model.AdtyTicketMsgTypeSystemEvent, visibility).Order("id ASC").Find(&messages).Error; err != nil {
		return nil, err
	}
	autoTranslateTickets, _ := adtyAutoTranslateTicketsEnabled(model.DB)
	keys := map[string]int{}
	var translationKeys []string
	for i, m := range messages {
		if ticketSupportAuthor(m.AuthorRole) && m.Visibility == model.AdtyTicketVisibilityPublic && adtyContainsChinese(m.Body) {
			key := ticketTranslationKey(m.Id)
			keys[key] = i
			translationKeys = append(translationKeys, key)
		}
	}
	if len(translationKeys) > 0 {
		var heads []model.AdtyTranslationHead
		if err := model.DB.Where("object_key IN ?", translationKeys).Find(&heads).Error; err != nil {
			return nil, err
		}
		for _, head := range heads {
			// R10-P2-03: Never expose stuck pending status when auto_translate_tickets
			// is disabled; historical replies without a head row never get synthesized pending.
			if !autoTranslateTickets && head.Status == model.AdtyTranslationPending {
				continue
			}
			m := &messages[keys[head.ObjectKey]]
			m.TranslationStatus, m.English, m.HumanEdited = head.Status, head.English, head.HumanEdited
		}
	}
	capacity, err := ticketImageCapacity(model.DB, ticket.Id, adtyTicketPolicy())
	if err != nil {
		return nil, err
	}
	images := []model.AdtyTicketImage{}
	imageQuery := model.DB.Select("id", "object_id", "ticket_id", "message_id", "uploader_id", "uploader_role", "visibility", "mime", "size", "width", "height", "sha256", "created_at").
		Where("ticket_id = ? AND COALESCE(delete_pending, false) = false", ticket.Id)
	if !actor.isHandling() {
		imageQuery = imageQuery.Where("visibility = ?", model.AdtyTicketVisibilityPublic)
	}
	if err := imageQuery.Order("id ASC").Find(&images).Error; err != nil {
		return nil, err
	}
	var eventRows []model.AdtyTicketMessage
	eventQuery := model.DB.Where("ticket_id = ? AND message_type = ?", ticket.Id, model.AdtyTicketMsgTypeSystemEvent)
	if !actor.isHandling() {
		eventQuery = eventQuery.Where("action IN ?", []string{"create", "reply", "status", "reopen", "priority", "assign", "transfer", "site_handoff"})
	} else {
		// S05-P2-08: Exclude high-frequency image_view audit entries from ticket timeline.
		eventQuery = eventQuery.Where("action <> ?", "image_view")
	}
	if err := eventQuery.Order("id ASC").Find(&eventRows).Error; err != nil {
		return nil, err
	}
	events := make([]model.AdtyTicketEvent, 0, len(eventRows))
	for _, ev := range eventRows {
		if ev.Action == "create" && slices.Contains(retiredTicketReferenceKinds, ev.Detail) {
			ev.Detail = ""
		}
		events = append(events, ev.ToAdtyTicketEvent())
	}
	ticket.Status = model.NormalizeAdtyTicketStatus(ticket.Status, ticket.AssigneeId)
	messageByID := make(map[int64]*model.AdtyTicketMessage, len(messages))
	for i := range messages {
		msgCopy := messages[i]
		messageByID[msgCopy.Id] = &msgCopy
	}
	for i := range images {
		images[i].CanDelete = canDeleteAdtyTicketImage(actor, ticket, images[i], messageByID[images[i].MessageId])
	}
	if !actor.isHandling() {
		ticket.AssigneeId = 0
		for i := range messages {
			if ticketSupportAuthor(messages[i].AuthorRole) {
				messages[i].AuthorRole = "support"
				messages[i].AuthorId = 0
			} else if messages[i].AuthorRole != "customer" && messages[i].AuthorId != actor.User.Id {
				messages[i].AuthorId = 0
			}
		}
		for i := range events {
			if events[i].Action == "assign" || events[i].Action == "transfer" || events[i].Action == "site_handoff" {
				events[i].ActorId = 0
				events[i].Detail = ""
			} else if events[i].ActorId != actor.User.Id {
				events[i].ActorId = 0
			}
		}
	}
	var assignees []AdtyTicketAssignee
	if actor.isHandling() {
		assignees, err = adtyTicketAssigneesTx(model.DB, ticket, actor.Scope == "platform" || actor.Scope == "platform_main", 0)
		if err != nil {
			return nil, err
		}
	}
	enriched := []model.AdtyTicket{ticket}
	if err := enrichAdtyTickets(model.DB, actor, enriched); err != nil {
		return nil, err
	}
	ticket = enriched[0]
	canReopen, err := canReopenAdtySupportTicket(model.DB, ticket, time.Now())
	if err != nil {
		return nil, err
	}
	canControl := actor.isHandling() || isAdtyTicketCustomerController(actor, ticket)
	return &AdtyTicketDetail{ImageCapacity: capacity, Actions: allowedTicketActions(actor, ticket, canReopen), Assignees: assignees, Ticket: ticket, Messages: messages, Images: images, Events: events, CanNote: actor.isHandling(), CanManage: actor.isHandling(), CanControl: canControl}, nil
}

func isAdtyTicketCustomerController(actor adtyTicketActor, ticket model.AdtyTicket) bool {
	if actor.Staff != nil || actor.User.StaffSiteId > 0 {
		return false
	}
	if actor.User.Id == ticket.UserId {
		return !ticket.TeamShared || (actor.TeamId > 0 && actor.TeamId == ticket.TeamId)
	}
	return ticket.TeamShared && actor.TeamId > 0 && actor.TeamId == ticket.TeamId && actor.TeamRole == model.AdtyTeamRoleLeader
}

func allowedTicketActions(actor adtyTicketActor, ticket model.AdtyTicket, canReopen bool) []string {
	var actions []string
	status := model.NormalizeAdtyTicketStatus(ticket.Status, ticket.AssigneeId)
	active := canAssignAdtyTicket(status)
	handler := actor.isHandling()
	if active {
		actions = append(actions, "reply")
	}
	if handler && active {
		actions = append(actions, "assign", "note", "priority")
		if status == model.AdtyTicketNew && ticket.AssigneeId == 0 {
			actions = append(actions, model.AdtyTicketPendingAssignment)
		}
		if ticket.AssigneeId > 0 && status != model.AdtyTicketInProgress {
			actions = append(actions, model.AdtyTicketInProgress)
		}
		if canMoveAdtyTicketToWaiting(status) {
			for _, next := range []string{model.AdtyTicketWaitingUser, model.AdtyTicketWaitingInternal} {
				if next != status {
					actions = append(actions, next)
				}
			}
		}
	}
	if handler && status != model.AdtyTicketClosed {
		actions = append(actions, "close")
	}
	if handler || isAdtyTicketCustomerController(actor, ticket) {
		if active {
			actions = append(actions, "resolve")
		} else if canReopen {
			actions = append(actions, "reopen")
		}
	}
	return actions
}
