package service

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// adtyTeamTableReady caches a positive schema check per connection pool.
// A missing team table means no binding can exist, so personal billing continues.
var adtyTeamTableReady sync.Map

func adtyTeamTableReadyForStrict(tx *gorm.DB, modelValue any) (bool, error) {
	if tx == nil {
		return false, nil
	}
	sqlDB, err := tx.DB()
	if err != nil {
		return false, err
	}
	key := struct {
		db    any
		model reflect.Type
	}{sqlDB, reflect.TypeOf(modelValue)}
	if ready, ok := adtyTeamTableReady.Load(key); ok {
		return ready.(bool), nil
	}
	ready, err := model.AdtyTableExists(tx, modelValue)
	if err != nil {
		return false, err
	}
	if ready {
		adtyTeamTableReady.Store(key, true)
	}
	return ready, nil
}

func creditAdtyTeamTopUpTx(tx *gorm.DB, ext *model.PaymentOrder, principal int64) error {
	if principal <= 0 || ext == nil || ext.TeamId <= 0 {
		return ErrAdtyTeamInvalid
	}
	var team model.AdtyTeam
	if err := model.AdtyLockForUpdate(tx).First(&team, ext.TeamId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errors.Join(ErrAdtyTeamForbidden, model.ErrTopUpStatusInvalid)
		}
		return err
	}
	if team.LeaderUserId != ext.UserId || (team.Status != model.AdtyTeamStatusActive && team.Status != model.AdtyTeamStatusClosed) {
		return errors.Join(ErrAdtyTeamForbidden, model.ErrTopUpStatusInvalid)
	}
	if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
		return err
	}
	if err := applyAdtyTeamQuotaTx(tx, &team, principal, "topup", ext.TradeNo, ext.UserId, ext.TeamPaymentEffectiveAt); err != nil {
		return err
	}
	if team.Status == model.AdtyTeamStatusClosed {
		hasAnomalyTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtyAnomalyDisposition{})
		if err != nil {
			return err
		}
		if hasAnomalyTable {
			var existing int64
			if err := tx.Model(&model.AdtyAnomalyDisposition{}).
				Where("kind = ? AND ref = ?", "closed_team_topup", ext.TradeNo).
				Count(&existing).Error; err != nil {
				return err
			}
			if existing == 0 {
				if err := tx.Create(&model.AdtyAnomalyDisposition{
					Kind: "closed_team_topup",
					Ref:  ext.TradeNo, OrderRef: ext.TradeNo, TeamId: team.Id, SiteId: ext.SiteId, AccountId: ext.UserId,
					Status: "open",
					Note:   fmt.Sprintf("team %d closed before paid topup callback credited %d quota", team.Id, principal),
				}).Error; err != nil {
					return err
				}
			}
		}
	}
	return nil
}

var (
	ErrAdtyTeamInvalid     = common.NewMessage("Invalid parameters")
	ErrAdtyTeamForbidden   = common.NewMessage("No permission to perform this action")
	ErrAdtyTeamBusy        = common.NewMessage("This account already belongs to a team")
	ErrAdtyTeamFunds       = common.NewMessage("Insufficient available funds")
	ErrAdtyTeamClosed      = common.NewMessage("This team is closed")
	ErrAdtyTeamLeaderFixed = common.NewMessage("The team leader cannot be replaced")
	// 幂等键是客户端自由文本，和仓库内其它入参一样要限长（40/64/100/128 都有先例，
	// 团队充值取 64）。超长必须报出具体原因：只说 Invalid parameters 的话，
	// 调用方会以为是业务冲突而不是入参问题。
	ErrAdtyTeamIdempotencyKey = common.NewMessage("Idempotency-Key is too long (maximum 64 characters)")
	ErrAdtyTeamKeyBound       = common.NewMessage("This API key is already bound to a team")
)

type AdtyTeamCreated struct {
	Team   model.AdtyTeam
	Member model.AdtyTeamMember
}

type AdtyTeamMemberView struct {
	UserId              int    `json:"user_id"`
	Username            string `json:"username"`
	Role                string `json:"role"`
	Status              string `json:"status"`
	IndependentEmployee bool   `json:"independent_employee"`
}

type AdtyTeamKeyView struct {
	BindingStatus string `json:"binding_status"`
	TokenId       int    `json:"token_id"`
	Name          string `json:"name"`
	UserId        int    `json:"user_id"`
	Status        string `json:"status"`
}

type AdtyTeamMine struct {
	TeamId       int64                `json:"team_id"`
	Name         string               `json:"name"`
	SiteId       int                  `json:"site_id"`
	SourceSiteId int                  `json:"source_site_id"`
	Role         string               `json:"role"`
	Discount     decimal.Decimal      `json:"discount"`
	SharedQuota  int64                `json:"shared_quota"`
	Status       string               `json:"status"`
	ClosedAt     int64                `json:"closed_at,omitempty"`
	Members      []AdtyTeamMemberView `json:"members"`
	Keys         []AdtyTeamKeyView    `json:"keys"`
}

// AdtyUserHasTeam reports whether the user currently belongs to an active team
// or led a closed team whose read-only history remains accessible on /my-team.
func AdtyUserHasTeam(userId int) bool {
	if userId <= 0 || model.DB == nil {
		return false
	}
	var count int64
	if err := model.DB.Model(&model.AdtyTeamMember{}).
		Where("user_id = ? AND status = ?", userId, model.AdtyTeamMemberActive).
		Count(&count).Error; err == nil && count > 0 {
		return true
	}
	if err := model.DB.Model(&model.AdtyTeam{}).
		Where("leader_user_id = ? AND status = ?", userId, model.AdtyTeamStatusClosed).
		Count(&count).Error; err == nil && count > 0 {
		return true
	}
	return false
}

func GetAdtyTeamMine(userId int) (*AdtyTeamMine, error) {
	var membership model.AdtyTeamMember
	lookup := model.DB.Where("user_id = ? AND status = ?", userId, model.AdtyTeamMemberActive).Limit(1).Find(&membership)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	var team model.AdtyTeam
	if lookup.RowsAffected == 0 {
		// After closing a team, its leader's membership becomes "left". Keep the
		// most recently closed team visible read-only so history and remaining
		// balance stay inspectable on /my-team.
		closed := model.DB.Where("leader_user_id = ? AND status = ?", userId, model.AdtyTeamStatusClosed).
			Order("closed_at DESC, id DESC").Limit(1).Find(&team)
		if closed.Error != nil {
			return nil, closed.Error
		}
		if closed.RowsAffected == 0 {
			return nil, nil
		}
		membership = model.AdtyTeamMember{TeamId: team.Id, UserId: userId, Role: model.AdtyTeamRoleLeader, Status: model.AdtyTeamMemberLeft}
	} else if err := model.DB.First(&team, membership.TeamId).Error; err != nil {
		return nil, err
	}
	page := &AdtyTeamMine{
		TeamId: team.Id, Name: team.Name, SiteId: team.SiteId, SourceSiteId: team.SourceSiteId, Role: membership.Role,
		Discount: team.Discount, SharedQuota: team.SharedQuota, Status: team.Status, ClosedAt: team.ClosedAt,
		Members: []AdtyTeamMemberView{}, Keys: []AdtyTeamKeyView{},
	}
	if err := fillAdtyTeamPage(model.DB, page, membership); err != nil {
		return nil, err
	}
	return page, nil
}

func fillAdtyTeamPage(tx *gorm.DB, page *AdtyTeamMine, membership model.AdtyTeamMember) error {
	memberQuery := tx.Where("team_id = ?", page.TeamId)
	keyQuery := tx.Unscoped().
		Select("id", "user_id", "team_id", "team_key_status", "team_bound_at", "name", "status", "deleted_at", "expired_time", "remain_quota", "unlimited_quota", "quota_pending", "used_quota").
		Where("team_id = ?", page.TeamId)
	if membership.Role != model.AdtyTeamRoleLeader {
		memberQuery = memberQuery.Where("user_id = ?", membership.UserId)
		keyQuery = keyQuery.Where("user_id = ?", membership.UserId)
	}
	var members []model.AdtyTeamMember
	if err := memberQuery.Order("id ASC").Find(&members).Error; err != nil {
		return err
	}
	ids := make([]int, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.UserId)
	}
	names := map[int]string{}
	if len(ids) > 0 {
		var users []model.User
		if err := tx.Unscoped().Select("id", "username").Where("id IN ?", ids).Find(&users).Error; err != nil {
			return err
		}
		for _, user := range users {
			names[user.Id] = user.Username
		}
	}
	for _, member := range members {
		page.Members = append(page.Members, AdtyTeamMemberView{
			UserId: member.UserId, Username: names[member.UserId], Role: member.Role,
			Status: member.Status, IndependentEmployee: member.IndependentEmployee,
		})
	}
	var tokens []model.Token
	if err := keyQuery.Order("id ASC").Find(&tokens).Error; err != nil {
		return err
	}
	for _, token := range tokens {
		key := token.ToAdtyTeamKey()
		page.Keys = append(page.Keys, AdtyTeamKeyView{
			TokenId: token.Id, Name: token.Name, UserId: token.UserId, Status: teamKeyStatus(key, token), BindingStatus: token.TeamKeyStatus,
		})
	}
	return nil
}

func teamKeyStatus(key model.AdtyTeamKey, token model.Token) string {
	switch {
	case token.Id == 0 || token.DeletedAt.Valid:
		return "deleted"
	case key.Status != model.AdtyTeamMemberActive:
		return key.Status
	}
	switch token.EffectiveStatus(common.GetTimestamp()) {
	case common.TokenStatusExpired:
		return "expired"
	case common.TokenStatusExhausted:
		return "exhausted"
	case common.TokenStatusEnabled:
		return key.Status
	default:
		return "disabled"
	}
}

// adtyTeamTopupKeyMaxLen 是团队充值幂等键的长度上限。
const adtyTeamTopupKeyMaxLen = 64

// adtyTeamTopupTradeNo 由「团队 + 客户端幂等键」派生单号。
//
// 键必须带团队作用域：单号是全局唯一的，若只由客户端自由文本派生，A 团队用过的
// key 会永久占住 B 团队的同一个 key，B 只会拿到 Invalid parameters 而查不出原因
// （ISS-R4-0068）。
func adtyTeamTopupTradeNo(prefix string, teamID int64, key string) string {
	return prefix + common.Sha1([]byte(fmt.Sprintf("%d:%s", teamID, key)))[:20]
}

// adtyTeamTopupLegacyTradeNo 是 ISS-R4-0068 之前的单号规则：只有 key，没有团队。
// 仅用于认出旧规则下已经建过的单，让同一个 key 的重放仍然回到那张单。
func adtyTeamTopupLegacyTradeNo(prefix, key string) string {
	return prefix + common.Sha1([]byte(key))[:20]
}

var adtyTeamTopupKeyLocks = newAdtyKeyedLocker[string]()

func lockAdtyTeamTopupKey(teamID int64, key string) func() {
	mapKey := fmt.Sprintf("%d:%s", teamID, strings.TrimSpace(key))
	return adtyTeamTopupKeyLocks.Lock(mapKey)
}

// adtyClaimTeamTopupReplay 认领同一个幂等键上一次下过的单，返回 (订单, 是否冲突)。
//
// 先按新规则（团队作用域）在全部支付商前缀（TTEP / TTU / TTEAM）下查：命中且是
// 同一笔单就是重放，不是同一笔就冲突——同一个 key 换了金额、付款方式或支付商都
// 必须拒绝（ISS-R1-0161）。
//
// 再按旧规则（只有 key）的单号查：那是升级前建的单，同团队且 sameOrder 成立算
// 重放，同团队但参数变了同样算冲突，跨团队则忽略。
func adtyClaimTeamTopupReplay(newTradeNo, legacyTradeNo string, teamID int64, sameOrder func(*model.PaymentOrder) bool) (*model.PaymentOrder, bool, error) {
	for _, tradeNo := range model.AdtyTeamTopupSiblingTradeNos(newTradeNo) {
		if tradeNo == "" {
			continue
		}
		var existing model.PaymentOrder
		lookup := model.DB.Where("trade_no = ?", tradeNo).Limit(1).Find(&existing)
		if lookup.Error != nil {
			return nil, false, lookup.Error
		}
		if lookup.RowsAffected != 1 {
			continue
		}
		if sameOrder(&existing) {
			return &existing, false, nil
		}
		return nil, true, nil
	}
	for _, tradeNo := range model.AdtyTeamTopupSiblingTradeNos(legacyTradeNo) {
		if tradeNo == "" {
			continue
		}
		var existing model.PaymentOrder
		lookup := model.DB.Where("trade_no = ?", tradeNo).Limit(1).Find(&existing)
		if lookup.Error != nil {
			return nil, false, lookup.Error
		}
		if lookup.RowsAffected != 1 {
			continue
		}
		if sameOrder(&existing) {
			return &existing, false, nil
		}
		if existing.TeamId == teamID {
			return nil, true, nil
		}
	}
	return nil, false, nil
}

func ListAdtyTeamTopups(leaderID int, teamID int64, pendingOnly ...bool) ([]model.PaymentOrder, error) {
	var team model.AdtyTeam
	if err := model.DB.First(&team, teamID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdtyTeamForbidden
		}
		return nil, err
	}
	if team.LeaderUserId != leaderID {
		return nil, ErrAdtyTeamForbidden
	}
	var rows []model.PaymentOrder
	query := model.DB.Model(&model.PaymentOrder{}).Where("team_id = ?", teamID)
	if len(pendingOnly) > 0 && pendingOnly[0] {
		now := time.Now().Unix()
		query = query.Where("status = ? AND user_id = ? AND (expire_at = 0 OR expire_at > ?)", common.TopUpStatusPending, leaderID, now)
	}
	err := query.Order("id desc").Limit(20).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(pendingOnly) > 0 && pendingOnly[0] {
		now := time.Now().Unix()
		active := rows[:0]
		for i := range rows {
			if !AdtyTopupOrderExpired(&rows[i], now) {
				active = append(active, rows[i])
			}
		}
		rows = active
	}
	return rows, nil
}

// ListAdtyTeamTopupsPage returns a paginated list of team top-up orders
// for the team leader. When status=="pending", only active unexpired pending orders are returned.
func ListAdtyTeamTopupsPage(leaderID int, teamID int64, status string, page, pageSize int) ([]model.PaymentOrderView, int64, error) {
	if leaderID <= 0 || teamID <= 0 {
		return nil, 0, ErrAdtyTeamForbidden
	}
	var team model.AdtyTeam
	if err := model.DB.First(&team, teamID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, 0, ErrAdtyTeamForbidden
		}
		return nil, 0, err
	}
	if team.LeaderUserId != leaderID {
		return nil, 0, ErrAdtyTeamForbidden
	}
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	normalizedStatus := strings.ToLower(strings.TrimSpace(status))
	if normalizedStatus == "cancelled" {
		normalizedStatus = model.TopUpStatusCanceled
	}
	if normalizedStatus == "all" {
		normalizedStatus = ""
	}
	const publicStatusExpr = "CASE WHEN LOWER(status) = 'refunded' THEN 'closed' ELSE LOWER(status) END"
	base := model.DB.Model(&model.PaymentOrder{}).Where("team_id = ?", teamID)
	now := time.Now().Unix()
	if normalizedStatus == common.TopUpStatusPending {
		base = base.Where("status = ? AND user_id = ? AND (expire_at = 0 OR expire_at > ?)", common.TopUpStatusPending, leaderID, now)
	} else if normalizedStatus == common.TopUpStatusExpired {
		base = base.Where("(LOWER(status) = ? OR (LOWER(status) = ? AND expire_at > 0 AND expire_at <= ?))", common.TopUpStatusExpired, common.TopUpStatusPending, now)
	} else if normalizedStatus != "" {
		base = base.Where(publicStatusExpr+" = ?", normalizedStatus)
	}
	var total int64
	if err := base.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 || page-1 > math.MaxInt/pageSize {
		return []model.PaymentOrderView{}, total, nil
	}
	offset := (page - 1) * pageSize
	if int64(offset) >= total {
		return []model.PaymentOrderView{}, total, nil
	}
	var orders []model.PaymentOrder
	if err := base.Session(&gorm.Session{}).Order("id DESC").Offset(offset).Limit(pageSize).Find(&orders).Error; err != nil {
		return nil, 0, err
	}
	views := make([]model.PaymentOrderView, 0, len(orders))
	for i := range orders {
		views = append(views, orders[i].View())
	}
	return views, total, nil
}

// ListAdtyTeamLedgersForLeader returns a paginated list of shared-balance ledger
// entries for a team, accessible only to that team's leader.
func ListAdtyTeamLedgersForLeader(leaderID int, teamID int64, page, pageSize int) ([]model.AdtyTeamLedger, int64, error) {
	if leaderID <= 0 || teamID <= 0 {
		return nil, 0, ErrAdtyTeamForbidden
	}
	var team model.AdtyTeam
	if err := model.DB.First(&team, teamID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, 0, ErrAdtyTeamForbidden
		}
		return nil, 0, err
	}
	if team.LeaderUserId != leaderID {
		return nil, 0, ErrAdtyTeamForbidden
	}
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	var total int64
	if err := model.DB.Model(&model.AdtyBalanceLedger{}).Where("owner_type = ? AND owner_id = ?", model.AdtyBalanceOwnerTeam, teamID).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 || page-1 > math.MaxInt/pageSize {
		return []model.AdtyTeamLedger{}, total, nil
	}
	offset := (page - 1) * pageSize
	if int64(offset) >= total {
		return []model.AdtyTeamLedger{}, total, nil
	}
	var rawRows []model.AdtyBalanceLedger
	if err := model.DB.Where("owner_type = ? AND owner_id = ?", model.AdtyBalanceOwnerTeam, teamID).Order("id DESC").Offset(offset).Limit(pageSize).Find(&rawRows).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]model.AdtyTeamLedger, 0, len(rawRows))
	for _, r := range rawRows {
		rows = append(rows, r.ToAdtyTeamLedger())
	}
	return rows, total, nil
}

func reserveAdtyTeamQuotaHook(tx *gorm.DB, teamId int64, userId, delta int, ref string) (bool, error) {
	if teamId <= 0 || delta < 0 {
		return false, nil
	}
	var team model.AdtyTeam
	if err := model.AdtyLockForUpdate(tx).First(&team, teamId).Error; err != nil {
		return true, err
	}
	priorReserved, err := adtyTeamPriorReservedQuotaTx(tx, team.Id, ref)
	if err != nil {
		return true, err
	}
	if priorReserved == 0 {
		if err := validateNewAdtyTeamReserveTx(tx, &team, userId, ref); err != nil {
			return true, err
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
			SiteID:                        team.SiteId,
			AccountID:                     userId,
			OrderRef:                      ref,
			AllowOperatingShortfallReview: true,
		}); err != nil {
			return true, err
		}
		if team.LeaderUserId > 0 && team.LeaderUserId != userId {
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
				SiteID:                        team.SiteId,
				AccountID:                     team.LeaderUserId,
				OrderRef:                      ref,
				AllowOperatingShortfallReview: true,
			}); err != nil {
				return true, err
			}
		}
	}
	if delta == 0 {
		if team.SharedQuota <= 0 {
			return false, model.ErrBillingWalletInsufficient
		}
		return true, nil
	}
	if team.SharedQuota < int64(delta) {
		return false, model.ErrBillingWalletInsufficient
	}
	if err := applyAdtyTeamQuotaTx(tx, &team, -int64(delta), "reserve", ref, userId); err != nil {
		return true, err
	}
	return true, nil
}

func validateNewAdtyTeamReserveTx(tx *gorm.DB, team *model.AdtyTeam, userId int, ref string) error {
	if team == nil || team.Status != model.AdtyTeamStatusActive {
		return ErrAdtyTeamClosed
	}
	hasMemberTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtyTeamMember{})
	if err != nil {
		return err
	}
	if hasMemberTable {
		var member model.AdtyTeamMember
		lookup := tx.Where("team_id = ? AND user_id = ? AND status = ?", team.Id, userId, model.AdtyTeamMemberActive).Limit(1).Find(&member)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 {
			return ErrAdtyTeamForbidden
		}
	}
	if ref != "" {
		hasOpTable, err := adtyTeamTableReadyForStrict(tx, &model.BillingOperation{})
		if err != nil {
			return err
		}
		if hasOpTable {
			var op model.BillingOperation
			opLookup := tx.Select("operation_key", "token_id").Where("operation_key = ?", ref).Limit(1).Find(&op)
			if opLookup.Error != nil {
				return opLookup.Error
			}
			if opLookup.RowsAffected > 0 && op.TokenId > 0 {
				return validateAdtyTeamTokenActiveTx(tx, team.Id, userId, op.TokenId)
			}
		}
	}
	hasTokenTable, err := adtyTeamTableReadyForStrict(tx, &model.Token{})
	if err != nil {
		return err
	}
	if hasTokenTable {
		var tokens []model.Token
		if err := tx.Unscoped().Select("id", "user_id", "team_id", "team_key_status", "status", "deleted_at").Where("team_id = ? AND user_id = ?", team.Id, userId).Find(&tokens).Error; err != nil {
			return err
		}
		if len(tokens) > 0 {
			for _, tok := range tokens {
				if tok.TeamKeyStatus != model.AdtyTeamMemberActive {
					continue
				}
				if !tok.DeletedAt.Valid && tok.Status == common.TokenStatusEnabled {
					return nil
				}
			}
			return ErrAdtyTeamForbidden
		}
	}
	return nil
}

func validateAdtyTeamTokenActiveTx(tx *gorm.DB, teamId int64, userId, tokenId int) error {
	hasTokenTable, err := adtyTeamTableReadyForStrict(tx, &model.Token{})
	if err != nil {
		return err
	}
	if !hasTokenTable {
		return nil
	}
	var token model.Token
	tokLookup := tx.Unscoped().Select("id", "user_id", "team_id", "team_key_status", "status", "deleted_at").Where("id = ?", tokenId).Limit(1).Find(&token)
	if tokLookup.Error != nil {
		return tokLookup.Error
	}
	if tokLookup.RowsAffected == 0 || token.TeamId != teamId || token.UserId != userId || token.TeamKeyStatus != model.AdtyTeamMemberActive || token.DeletedAt.Valid || token.Status != common.TokenStatusEnabled {
		return ErrAdtyTeamForbidden
	}
	return nil
}

// settleAdtyTeamQuotaHook 是 reserveAdtyTeamQuotaHook 的结算侧对称项（`ISS-R4-0017`）。
//
// 预扣已经把 base 从团队余额扣掉了；结算时的差额 delta 必须记在同一条团队账上：
// delta>0 补扣团队，delta<0 退回团队，并写一条 adty_team_ledgers。成员个人钱包
// 全程不参与——这正是原来「补扣扣错人、退还凭空多给」的修法。
//
// 只使用受理时冻结的 teamId，不看当前绑定、不看团队是否已关闭：这笔是原团队付的，
// 成员事后退出团队或团队被关闭都不能把差额改记到个人钱包，也不能让结算永远卡住。
// 团队余额不够补扣时扣到 0 为止，剩下的差额由调用方记 Shortfall。
func settleAdtyTeamQuotaHook(tx *gorm.DB, teamId int64, userId, delta int, ref string) (bool, int, error) {
	if teamId <= 0 {
		return false, 0, nil
	}
	if delta == 0 {
		return true, 0, nil
	}
	var team model.AdtyTeam
	if err := model.AdtyLockForUpdate(tx).First(&team, teamId).Error; err != nil {
		return true, 0, err
	}
	applied, kind := delta, "settle"
	if delta > 0 {
		if team.SharedQuota < int64(delta) {
			applied = int(team.SharedQuota)
		}
		if applied <= 0 {
			// 团队余额已见底：不写 0 额流水，差额整笔记 Shortfall。
			return true, 0, nil
		}
	} else {
		kind = "refund"
	}
	if err := applyAdtyTeamQuotaTx(tx, &team, -int64(applied), kind, ref, userId); err != nil {
		return true, 0, err
	}
	return true, applied, nil
}

// adtyTeamSharedQuotaForToken 返回团队 Key 当前可用的共享余额，不是团队 Key 时 ok=false。
// 任何曾绑定到团队的 Key（含已撤销、成员已移除、团队已关闭的 left 绑定）都属于团队 Key
// （ok=true），失效后返回可用额度 0，绝不回退扣减成员个人钱包（`ISS-R1-0047` / `ISS-R4-0017`）。
func adtyTeamSharedQuotaForToken(tokenId int) (quota int64, ok bool, err error) {
	if tokenId <= 0 || model.DB == nil {
		return 0, false, nil
	}
	hasTokenTable, err := adtyTeamTableReadyForStrict(model.DB, &model.Token{})
	if err != nil {
		return 0, false, err
	}
	if !hasTokenTable {
		return 0, false, nil
	}
	var token model.Token
	tokLookup := model.DB.Unscoped().Select("id", "user_id", "team_id", "team_key_status", "status", "deleted_at").Where("id = ?", tokenId).Limit(1).Find(&token)
	if tokLookup.Error != nil {
		return 0, false, tokLookup.Error
	}
	if tokLookup.RowsAffected == 0 || token.TeamId <= 0 {
		return 0, false, nil
	}
	if token.TeamKeyStatus != model.AdtyTeamMemberActive || token.UserId <= 0 || token.DeletedAt.Valid || token.Status != common.TokenStatusEnabled {
		return 0, true, nil
	}
	hasMemberTable, err := adtyTeamTableReadyForStrict(model.DB, &model.AdtyTeamMember{})
	if err != nil {
		return 0, true, err
	}
	if hasMemberTable {
		var member model.AdtyTeamMember
		memLookup := model.DB.Where("team_id = ? AND user_id = ? AND status = ?", token.TeamId, token.UserId, model.AdtyTeamMemberActive).Limit(1).Find(&member)
		if memLookup.Error != nil {
			return 0, true, memLookup.Error
		}
		if memLookup.RowsAffected == 0 {
			return 0, true, nil
		}
	}
	var team model.AdtyTeam
	if err := model.DB.First(&team, token.TeamId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, true, nil
		}
		return 0, true, err
	}
	if team.Status != model.AdtyTeamStatusActive {
		return 0, true, nil
	}
	return team.SharedQuota, true, nil
}

// AdtyTeamSharedQuotaForToken returns the shared team quota for a team-bound
// API key, or ok=false when the token is not bound to any team.
func AdtyTeamSharedQuotaForToken(tokenId int) (quota int64, ok bool, err error) {
	return adtyTeamSharedQuotaForToken(tokenId)
}

func adtyTeamPriorReservedQuotaTx(tx *gorm.DB, teamId int64, ref string) (int64, error) {
	if tx == nil || teamId <= 0 || ref == "" {
		return 0, nil
	}
	hasLedgerTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtyBalanceLedger{})
	if err != nil {
		return 0, err
	}
	if !hasLedgerTable {
		return 0, nil
	}
	var rows []model.AdtyBalanceLedger
	if err := tx.Select("delta_quota").Where("owner_type = ? AND owner_id = ? AND type = ? AND ref_id = ?", model.AdtyBalanceOwnerTeam, teamId, "reserve", ref).Find(&rows).Error; err != nil {
		return 0, err
	}
	var sum int64
	for _, row := range rows {
		if row.DeltaQuota < 0 {
			sum += -row.DeltaQuota
		}
	}
	return sum, nil
}

func applyAdtyTeamQuotaTx(tx *gorm.DB, team *model.AdtyTeam, delta int64, kind, ref string, actor int, effectiveAt ...int64) error {
	before := team.SharedQuota
	if delta > 0 && delta > int64(common.MaxWalletQuota)-before {
		return fmt.Errorf("%w: wallet quota limit exceeded", ErrAdtyTeamInvalid)
	}
	after := before + delta
	if after < 0 {
		return ErrAdtyTeamFunds
	}
	discriminator := after
	if kind == "reserve" {
		priorReserved, err := adtyTeamPriorReservedQuotaTx(tx, team.Id, ref)
		if err != nil {
			return err
		}
		discriminator = priorReserved - delta
	}
	if err := model.ApplyAdtyTeamFundMovementTx(tx, team, kind, ref, delta, effectiveAt...); err != nil {
		return err
	}
	if err := tx.Model(team).Update("shared_quota", after).Error; err != nil {
		return err
	}
	team.SharedQuota = after
	return model.CreateAdtyTeamLedgerTx(tx, &model.AdtyTeamLedger{
		TeamId: team.Id, DeltaQuota: delta, BalanceBefore: before, BalanceAfter: after,
		Type: kind, RefId: ref, ActorUserId: actor, IdempotencyKey: adtyTeamLedgerKey(kind, ref, discriminator),
	})
}

// adtyTeamLedgerKey 构造团队流水的幂等键（`ISS-R4-0067` / `ISS-R1-0051`）。
//
// `reserve` 以该 operation 累计预扣目标额度（cumulativeTarget）作为区分后缀：
// 同一 operation 的多次预扣递增拥有不同且稳定的事件身份，且不受并发退款或充值
// 改变团队总余额（BalanceAfter）的影响（`ISS-R1-0051`）。
//
// 其余 kind 保持 `kind:ref`：同一 ref 对应唯一业务事件，由唯一索引阻止重复入账。
func adtyTeamLedgerKey(kind, ref string, cumulativeTarget int64) string {
	if kind == "reserve" {
		return kind + ":" + ref + ":" + strconv.FormatInt(cumulativeTarget, 10)
	}
	return kind + ":" + ref
}

// UpdateAdtyTeamProfile lets the leader rename the team. Discount changes stay on the create path.
func UpdateAdtyTeamProfile(leaderId int, teamId int64, name string) error {
	name = strings.TrimSpace(name)
	if err := validateAdtyTeamName(name); err != nil {
		return err
	}
	if teamId <= 0 {
		return ErrAdtyTeamInvalid
	}
	return model.DB.Transaction(func(tx *gorm.DB) error {
		team, err := lockActiveTeam(tx, teamId)
		if err != nil {
			return err
		}
		if team.LeaderUserId != leaderId {
			return ErrAdtyTeamForbidden
		}
		return tx.Model(team).Update("name", name).Error
	})
}
