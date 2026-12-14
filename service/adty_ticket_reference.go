package service

import (
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var retiredTicketReferenceKinds = []string{"refund", "team_refund"}

// Archived tickets keep their conversation, while the retired link stays in storage.
func hideRetiredTicketReference(ticket *model.AdtyTicket) {
	if slices.Contains(retiredTicketReferenceKinds, ticket.RelatedKind) {
		ticket.RelatedKind, ticket.RelatedRef = "", ""
	}
}

// A link is an identified record the customer can access. Unverified details
// and reports about missing records can be entered in the ticket description.
func validateTicketReference(tx *gorm.DB, actor adtyTicketActor, teamID int64, kind, ref string) error {
	if kind == "" && ref == "" {
		return nil
	}
	if ref == "" || len(ref) > 64 {
		return ErrAdtyTicketInvalid
	}
	id, _ := strconv.ParseInt(ref, 10, 64)
	var q *gorm.DB
	switch kind {
	case "topup", "team_order":
		teamOrder := kind == "team_order"
		if teamOrder != (teamID > 0) {
			return ErrAdtyTicketInvalid
		}
		q = tx.Model(&model.PaymentOrder{}).Where("team_id=?", teamID)
		if teamID == 0 || actor.TeamRole != model.AdtyTeamRoleLeader {
			q = q.Where("user_id=?", actor.User.Id)
		}
		q = q.Where("trade_no=?", ref)
	case "ledger":
		if teamID != 0 {
			return ErrAdtyTicketInvalid
		}
		q = tx.Model(&model.AdtyBalanceLedger{}).Where("owner_type=? AND owner_id=?", model.AdtyBalanceOwnerUser, actor.User.Id).
			Where("id=? OR ref_id=?", id, ref)
	case "voucher":
		if teamID != 0 {
			return ErrAdtyTicketInvalid
		}
		q = tx.Model(&model.AdtyVoucher{}).Where("id=? OR trade_no=?", id, ref).Where("redeemer_id=? OR designated_owner_id=? OR issuer_id=?", actor.User.Id, actor.User.Id, actor.User.Id)
	case "team_balance":
		if teamID == 0 || teamID != id {
			return ErrAdtyTicketInvalid
		}
		return nil // The active team and membership have already been resolved.
	case "team_key":
		if teamID == 0 || id <= 0 {
			return ErrAdtyTicketInvalid
		}
		q = tx.Unscoped().Model(&model.Token{}).Where("team_id=? AND id=?", teamID, id)
		if actor.TeamRole != model.AdtyTeamRoleLeader {
			q = q.Where("user_id=?", actor.User.Id)
		}
	case "request":
		payer, err := ticketRequestPayer(tx, actor, ref)
		if err != nil {
			return err
		}
		if payer != teamID {
			return ErrAdtyTicketInvalid
		}
		return nil
	default:
		return ErrAdtyTicketInvalid
	}
	var count int64
	if err := q.Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return ErrAdtyTicketInvalid
	}
	return nil
}

// Resolve the audience from the same authorized source used at submission.
func AdtyTicketRequestAudience(userID int, ref string) (string, error) {
	actor, err := loadAdtyTicketWorkspace(model.DB, userID, "personal")
	if err != nil {
		return "", err
	}
	payer, err := ticketRequestPayer(model.DB, actor, ref)
	if err != nil {
		return "", err
	}
	if payer > 0 {
		return "team", nil
	}
	return "personal", nil
}

func ticketRequestPayer(tx *gorm.DB, actor adtyTicketActor, ref string) (int64, error) {
	return ticketRequestSnapshot(tx, actor, ref, nil)
}

func ticketRequestSnapshot(tx *gorm.DB, actor adtyTicketActor, ref string, ticket *model.AdtyTicket) (int64, error) {
	if ref == "" || len(ref) > 64 {
		return 0, ErrAdtyTicketInvalid
	}
	var op model.BillingOperation
	found := ticketBillingOperations(tx).
		Where("kind=? AND operation_key IN ?", "request", []string{"request:" + ref, ref}).
		Order("operation_key DESC").Limit(1).Find(&op)
	if found.Error != nil {
		return 0, found.Error
	}

	var log model.Log
	if model.LOG_DB != nil {
		logDB := model.LOG_DB
		if logDB == model.DB {
			logDB = tx
		} else if model.DB != nil {
			if logSQL, err1 := logDB.DB(); err1 == nil && logSQL != nil {
				if mainSQL, err2 := model.DB.DB(); err2 == nil && logSQL == mainSQL {
					logDB = tx
				}
			}
		}
		query := logDB.Select("user_id", "token_id", "model_name", "group", "created_at", "use_time", "type", "other", "id").Where("request_id=?", ref)
		if found.RowsAffected > 0 {
			query = query.Where("user_id=?", op.UserId)
		} else {
			query = query.Order("CASE WHEN user_id = " + strconv.Itoa(actor.User.Id) + " THEN 0 ELSE 1 END")
		}
		if err := query.Order("id DESC").Limit(1).Find(&log).Error; err != nil {
			return 0, err
		}
	}

	// A request ID on a top-up or system event is only a trace ID. Even a
	// matching token or operation must not turn it into a request reference.
	var meta struct {
		Admin     usageLogEvidence `json:"admin_info"`
		TaskID    string           `json:"task_id"`
		IsTask    bool             `json:"is_task"`
		ErrorType string           `json:"error_type"`
	}
	userID := op.UserId
	if log.Id > 0 {
		if log.Type != model.LogTypeConsume && log.Type != model.LogTypeError && log.Type != model.LogTypeRefund {
			return 0, ErrAdtyTicketInvalid
		}
		if log.Other != "" && common.UnmarshalJsonStr(log.Other, &meta) != nil {
			return 0, ErrAdtyTicketInvalid
		}
		userID = log.UserId
		if key := meta.Admin.OperationKey; key != "" {
			if op.OperationKey != "" && op.OperationKey != key {
				return 0, ErrAdtyTicketInvalid
			}
			if op.OperationKey == "" {
				if err := ticketBillingOperations(tx).Where("operation_key=?", key).Limit(1).Find(&op).Error; err != nil {
					return 0, err
				}
			}
		}
		// A direct playground reservation deliberately has no billable token.
		checkToken := found.RowsAffected == 0 || op.TokenId > 0
		if op.OperationKey != "" && (op.UserId != userID || checkToken && op.TokenId != log.TokenId) {
			return 0, ErrAdtyTicketInvalid
		}
	}
	if userID <= 0 {
		return 0, ErrAdtyTicketInvalid
	}

	var evidence ticketRequestEvidence
	if owner := meta.Admin.Owner; owner != nil {
		if err := evidence.addOwner(*owner); err != nil {
			return 0, err
		}
	}
	if op.OperationKey != "" {
		switch op.Kind {
		case "request":
		case "task", "mj_charge", "mj_refund":
			if log.Type == model.LogTypeError || (op.Kind == "mj_refund" && log.Type != model.LogTypeRefund) {
				return 0, ErrAdtyTicketInvalid
			}
		default:
			return 0, ErrAdtyTicketInvalid
		}
		if err := evidence.addOperation(tx, op); err != nil {
			return 0, err
		}
	}
	taskLog := meta.IsTask || meta.TaskID != "" || log.Type == model.LogTypeRefund ||
		op.ReferenceId > 0 || op.Kind == "task" || op.Kind == "mj_charge" || op.Kind == "mj_refund"
	if taskLog && log.Id > 0 {
		if err := evidence.addOriginalTask(tx, log, meta.TaskID, op); err != nil {
			return 0, err
		}
	} else if evidence.owner.PayerKind == "" && op.OperationKey == "" && meta.Admin.OperationKey == "" {
		// Only a timed synchronous request can establish a start from its end.
		if err := evidence.addSynchronousBinding(tx, log); err != nil {
			return 0, err
		}
	}
	if evidence.owner.PayerKind == "" {
		return 0, ErrAdtyTicketInvalid
	}
	teamID := evidence.owner.PayerTeamID
	if teamID > 0 && actor.TeamId != teamID {
		return 0, ErrAdtyTicketInvalid
	}
	if userID != actor.User.Id && (teamID == 0 || actor.TeamRole != model.AdtyTeamRoleLeader) {
		return 0, ErrAdtyTicketInvalid
	}
	if ticket == nil {
		return teamID, nil
	}

	ticket.RelatedAt = log.CreatedAt
	if ticket.RelatedAt == 0 {
		ticket.RelatedAt = op.CreatedAt
	}
	ticket.RelatedModel, ticket.RelatedGroup, ticket.RelatedError = log.ModelName, log.Group, ""
	if ticket.RelatedModel == "" {
		ticket.RelatedModel = evidence.originModel
	}
	if snap := evidence.price; snap != nil {
		if snap.ModelName != "" {
			ticket.RelatedModel = snap.ModelName
		}
		if snap.BillingGroup != "" {
			ticket.RelatedGroup = snap.BillingGroup
		}
		ticket.RelatedAt = snap.AcceptedAt
	}
	if log.Type == model.LogTypeError {
		ticket.RelatedError = meta.ErrorType
		if ticket.RelatedError == "" {
			ticket.RelatedError = "request_error"
		}
	}
	ticket.RelatedModel = boundedTicketHint(ticket.RelatedModel, 80)
	ticket.RelatedGroup = boundedTicketHint(ticket.RelatedGroup, 64)
	ticket.RelatedError = boundedTicketHint(ticket.RelatedError, 64)
	return teamID, nil
}

func ticketBillingOperations(tx *gorm.DB) *gorm.DB {
	return tx.Select("operation_key", "kind", "reference_id", "earning_root_key", "user_id", "token_id", "site_id",
		"payer_kind", "payer_team_id", "created_at", "billing_context", "price_snapshot", "movements")
}

type ticketRequestEvidence struct {
	owner       requestUsageOwner
	price       *model.RequestPriceSnapshot
	originModel string
}

// A conflicting source must never replace a personal payer with a team.
func (e *ticketRequestEvidence) addOwner(owner requestUsageOwner) error {
	if owner.payer() == "" {
		return ErrAdtyTicketInvalid
	}
	if prior := e.owner; prior.PayerKind != "" {
		if prior.PayerKind != owner.PayerKind || prior.PayerTeamID != owner.PayerTeamID ||
			(prior.SiteID != nil && owner.SiteID != nil && *prior.SiteID != *owner.SiteID) {
			return ErrAdtyTicketInvalid
		}
		if prior.SiteID != nil {
			return nil
		}
	}
	e.owner = owner
	return nil
}

func (e *ticketRequestEvidence) addPrice(snap *model.RequestPriceSnapshot) error {
	if !snap.HasOfficialFields() {
		return nil
	}
	e.price = snap
	if snap.PayerKind == "" && snap.PayerTeamID == 0 {
		return nil // Pre-payer snapshots supply investigation hints only.
	}
	return e.addOwner(requestUsageOwner{PayerKind: snap.PayerKind, PayerTeamID: snap.PayerTeamID, SiteID: &snap.SiteId})
}

func (e *ticketRequestEvidence) addOperation(tx *gorm.DB, op model.BillingOperation) error {
	price := op.RequestPriceSnapshot()
	if op.BillingContext != "" {
		var bc model.TaskBillingContext
		if common.UnmarshalJsonStr(op.BillingContext, &bc) == nil {
			if bc.OriginModelName != "" {
				e.originModel = bc.OriginModelName
			}
			if price == nil {
				price = bc.PriceSnapshot
			}
		}
	}
	if err := e.addPrice(price); err != nil {
		return err
	}
	owner := requestUsageOwner{PayerKind: op.PayerKind, PayerTeamID: op.PayerTeamId, SiteID: &op.SiteId}
	if owner.PayerKind == "" && owner.PayerTeamID > 0 {
		owner.PayerKind = model.BillingPayerTeam // Legacy operations retained only the team ID.
	}
	if owner.payer() != "" || owner.PayerTeamID != 0 {
		return e.addOwner(owner)
	}
	for _, movement := range op.Movements {
		if movement.WalletDelta == 0 {
			continue
		}
		if movement.OperationKey != op.OperationKey || movement.UserId != op.UserId {
			return ErrAdtyTicketInvalid
		}
		if err := e.addOwner(requestUsageOwner{PayerKind: model.BillingPayerPersonal}); err != nil {
			return err
		}
	}
	hasLedger, err := model.AdtyTableExists(tx, &model.AdtyBalanceLedger{})
	if err != nil || !hasLedger {
		return err
	}
	var rows []model.AdtyBalanceLedger
	if err := tx.Where("owner_type = ? AND ref_id = ? AND type IN ?", model.AdtyBalanceOwnerTeam, op.OperationKey, []string{"reserve", "settle", "refund"}).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		if row.OwnerId <= 0 || row.OperatorId != op.UserId {
			return ErrAdtyTicketInvalid
		}
		if err := e.addOwner(requestUsageOwner{PayerKind: model.BillingPayerTeam, PayerTeamID: row.OwnerId}); err != nil {
			return err
		}
	}
	return nil
}

// RecordTaskBillingLog generates a new trace ID at settlement. Follow its
// durable operation back to admission, or a unique user task for older logs.
func (e *ticketRequestEvidence) addOriginalTask(tx *gorm.DB, log model.Log, taskID string, op model.BillingOperation) error {
	rootKey := op.EarningRootKey
	if op.Kind == "request" || op.Kind == "mj_charge" {
		rootKey = op.OperationKey
	} else if rootKey == op.OperationKey {
		rootKey = ""
	}
	ref := op.ReferenceId
	task, err := ticketOriginalTask(tx, log, taskID, ref)
	if err != nil {
		return err
	}
	if task != nil {
		ref = task.ID
		data := task.PrivateData
		if key := data.BillingOperationKey; key != "" {
			if rootKey != "" && rootKey != key {
				return ErrAdtyTicketInvalid
			}
			rootKey = key
		}
		if mj := data.MidjourneyBilling; mj != nil {
			if mj.BillingPayerKind != "" || mj.BillingPayerTeamId != 0 {
				owner := requestUsageOwner{PayerKind: mj.BillingPayerKind, PayerTeamID: mj.BillingPayerTeamId, SiteID: &mj.BillingSiteId}
				if err := e.addOwner(owner); err != nil {
					return err
				}
			}
			if err := e.addPrice(model.DecodeRequestPriceSnapshot(mj.BillingPriceSnapshot)); err != nil {
				return err
			}
		} else if data.BillingContext != nil {
			if err := e.addPrice(data.BillingContext.PriceSnapshot); err != nil {
				return err
			}
		}
		if rootKey == "" && data.Execution != nil && data.Execution.RequestID != "" {
			rootKey = "request:" + data.Execution.RequestID
		}
	}
	if rootKey == op.OperationKey && rootKey != "" {
		return nil
	}
	var roots []model.BillingOperation
	query := ticketBillingOperations(tx)
	if rootKey != "" {
		query = query.Where("operation_key=?", rootKey)
	} else if ref > 0 {
		query = query.Where("reference_id=? AND kind IN ?", ref, []string{"request", "mj_charge"})
	} else {
		return nil
	}
	if err := query.Limit(2).Find(&roots).Error; err != nil {
		return err
	}
	if len(roots) == 0 {
		return nil
	}
	root := roots[0]
	if len(roots) != 1 || (root.Kind != "request" && root.Kind != "mj_charge") || root.UserId != log.UserId || root.TokenId != log.TokenId ||
		(ref > 0 && root.ReferenceId > 0 && ref != root.ReferenceId) {
		return ErrAdtyTicketInvalid
	}
	return e.addOperation(tx, root)
}

func ticketOriginalTask(tx *gorm.DB, log model.Log, taskID string, ref int64) (*model.Task, error) {
	query := tx.Select("id", "user_id", "task_id", "private_data")
	if ref > 0 {
		query = query.Where("id=?", ref)
	} else if taskID != "" {
		query = query.Where("user_id=? AND task_id=?", log.UserId, taskID)
	} else {
		return nil, nil
	}
	var tasks []model.Task
	if err := query.Limit(2).Find(&tasks).Error; err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return nil, nil // Retention can leave only the billing and log snapshots.
	}
	task := &tasks[0]
	if len(tasks) != 1 || task.UserId != log.UserId || (taskID != "" && task.TaskID != taskID) {
		return nil, ErrAdtyTicketInvalid
	}
	data := &task.PrivateData
	if mj := data.MidjourneyBilling; mj != nil {
		if mj.TokenId != 0 {
			if data.TokenId != 0 && data.TokenId != mj.TokenId {
				return nil, ErrAdtyTicketInvalid
			}
			data.TokenId = mj.TokenId
		}
		if key := mj.BillingOperationKey; key != "" {
			if data.BillingOperationKey != "" && data.BillingOperationKey != key {
				return nil, ErrAdtyTicketInvalid
			}
			data.BillingOperationKey = key
		}
	}
	if data.TokenId != log.TokenId {
		return nil, ErrAdtyTicketInvalid
	}
	return task, nil
}

func (e *ticketRequestEvidence) addSynchronousBinding(tx *gorm.DB, log model.Log) error {
	if log.TokenId <= 0 || log.UseTime <= 0 || log.CreatedAt <= int64(log.UseTime) {
		return ErrAdtyTicketInvalid
	}
	requestStartedAt := log.CreatedAt - int64(log.UseTime)
	var token model.Token
	if err := tx.Unscoped().Select("team_id").
		Where("id = ? AND user_id = ?", log.TokenId, log.UserId).
		Where("team_id > 0 AND team_bound_at > 0 AND team_bound_at < ?", requestStartedAt).
		Limit(1).Find(&token).Error; err != nil {
		return err
	}
	return e.addOwner(requestUsageOwner{PayerKind: model.BillingPayerTeam, PayerTeamID: token.TeamId})
}

func boundedTicketHint(value string, limit int) string {
	chars := []rune(redactAdtySecrets(value))
	return string(chars[:min(len(chars), limit)])
}
