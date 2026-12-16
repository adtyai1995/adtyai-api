package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	AdtyLedgerTypeTopUp              = "topup"
	AdtyLedgerTypeRefund             = "refund"
	AdtyLedgerTypeManualAdjust       = "manual_adjust"
	AdtyLedgerTypeCommissionTransfer = "commission_transfer"
	AdtyLedgerTypeSiteTrial          = "site_trial" // 站长送的试用额度（P11）
	// AdtyLedgerTypeGiftFulfillment 是「待履约赠金补发」：客户已实付、当时因站长
	// 保障不足被扣下，站长补足保证金后补进余额（ISS-R4-0076）。
	AdtyLedgerTypeGiftFulfillment = "gift_fulfillment"

	AdtyBalanceOwnerUser = "user"
	AdtyBalanceOwnerTeam = "team"
)

var ErrAdtyIdempotencyConflict = errors.New("idempotency key reused for a different operation")

// AdtyBalanceLedger unifies personal balance ledgers (owner_type='user') and
// team shared-balance ledgers (owner_type='team', owner_id=team_id).
// Reason 只给后台看，不写进用户自己的日志。
type AdtyBalanceLedger struct {
	Id             int64   `json:"id"`
	OwnerType      string  `json:"-" gorm:"type:varchar(16);not null;default:'user'"`
	OwnerId        int64   `json:"-" gorm:"not null;default:0"`
	UserId         int     `json:"user_id" gorm:"index"`
	DeltaQuota     int64   `json:"delta_quota"`
	BalanceBefore  int64   `json:"balance_before"`
	BalanceAfter   int64   `json:"balance_after"`
	Type           string  `json:"type" gorm:"type:varchar(32);index"`
	RefType        string  `json:"ref_type" gorm:"type:varchar(32)"`
	RefId          string  `json:"ref_id" gorm:"type:varchar(128);index"`
	Reason         string  `json:"reason" gorm:"type:text"`
	OperatorId     int     `json:"operator_id"`
	IdempotencyKey *string `json:"-" gorm:"uniqueIndex;type:varchar(128)"`
	CreatedAt      int64   `json:"created_at" gorm:"autoCreateTime;index"`
}

func (AdtyBalanceLedger) TableName() string {
	return "adty_balance_ledgers"
}

func (b *AdtyBalanceLedger) BeforeCreate(*gorm.DB) error {
	if b.OwnerType == "" {
		b.OwnerType = AdtyBalanceOwnerUser
	}
	if b.OwnerType == AdtyBalanceOwnerUser && b.OwnerId == 0 && b.UserId > 0 {
		b.OwnerId = int64(b.UserId)
	}
	return nil
}

func (b *AdtyBalanceLedger) BeforeUpdate(*gorm.DB) error {
	return errors.New("adty_balance_ledgers is append-only and cannot be updated")
}

func (b *AdtyBalanceLedger) BeforeDelete(*gorm.DB) error {
	return errors.New("adty_balance_ledgers is append-only and cannot be deleted")
}

func NewAdtyTeamBalanceLedger(l AdtyTeamLedger) AdtyBalanceLedger {
	var idemPtr *string
	if k := strings.TrimSpace(l.IdempotencyKey); k != "" {
		idemPtr = &k
	}
	return AdtyBalanceLedger{
		OwnerType:      AdtyBalanceOwnerTeam,
		OwnerId:        l.TeamId,
		UserId:         0,
		DeltaQuota:     l.DeltaQuota,
		BalanceBefore:  l.BalanceBefore,
		BalanceAfter:   l.BalanceAfter,
		Type:           l.Type,
		RefType:        "team",
		RefId:          l.RefId,
		OperatorId:     l.ActorUserId,
		IdempotencyKey: idemPtr,
		CreatedAt:      l.CreatedAt,
	}
}

func CreateAdtyTeamLedgerTx(tx *gorm.DB, l *AdtyTeamLedger) error {
	if l == nil {
		return nil
	}
	row := NewAdtyTeamBalanceLedger(*l)
	if err := tx.Create(&row).Error; err != nil {
		return err
	}
	l.Id = row.Id
	l.CreatedAt = row.CreatedAt
	return nil
}

func (b AdtyBalanceLedger) ToAdtyTeamLedger() AdtyTeamLedger {
	idem := ""
	if b.IdempotencyKey != nil {
		idem = *b.IdempotencyKey
	}
	return AdtyTeamLedger{
		Id:             b.Id,
		TeamId:         b.OwnerId,
		DeltaQuota:     b.DeltaQuota,
		BalanceBefore:  b.BalanceBefore,
		BalanceAfter:   b.BalanceAfter,
		Type:           b.Type,
		RefId:          b.RefId,
		ActorUserId:    b.OperatorId,
		IdempotencyKey: idem,
		CreatedAt:      b.CreatedAt,
	}
}

// InsertAdtyLedgerTx 写一条流水。
func InsertAdtyLedgerTx(tx *gorm.DB, entry *AdtyBalanceLedger) error {
	if entry == nil {
		return errors.New("ledger entry is required")
	}
	if entry.IdempotencyKey != nil && strings.TrimSpace(*entry.IdempotencyKey) == "" {
		entry.IdempotencyKey = nil
	}
	if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{
		AccountID: entry.UserId,
		OrderRef:  strings.TrimSpace(entry.RefId),
	}); err != nil {
		return err
	}
	return tx.Create(entry).Error
}

// FindAdtyLedgerByIdemKeyTx 按幂等键查流水；没有时返回 nil。先查后写，不靠唯一键冲突判断：
// PostgreSQL 冲突后整个事务作废（审阅重点 10）。
func FindAdtyLedgerByIdemKeyTx(tx *gorm.DB, key string) (*AdtyBalanceLedger, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, nil
	}
	var rows []AdtyBalanceLedger
	if err := tx.Where("idempotency_key = ?", key).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

// AdtyMainSiteLedgerFilterConds returns SQL WHERE conditions (safe for both
// PostgreSQL and SQLite) excluding balance ledger rows whose origin belongs to
// a subsite (site_id > 0). Optional subqueries are gated on table existence so
// minimal-schema unit tests remain unaffected.
func AdtyMainSiteLedgerFilterConds(db *gorm.DB, alias string) ([]string, error) {
	col := func(name string) string {
		if alias == "" {
			return name
		}
		return alias + "." + name
	}
	// COALESCE keeps rows with a NULL ref_type or ref_id: NOT (NULL AND ...) is NULL and would drop them.
	conds := []string{
		"COALESCE(" + col("type") + ", '') <> '" + AdtyLedgerTypeSiteTrial + "'",
		"COALESCE(" + col("ref_type") + ", '') NOT IN ('site_invite', 'site_invite_withdrawal')",
	}
	hasOrders, err := AdtyTableExists(db, &PaymentOrder{})
	if err != nil {
		return nil, err
	}
	if hasOrders {
		conds = append(conds,
			"NOT (COALESCE("+col("ref_type")+", '') IN ('topup', 'voucher') AND COALESCE("+col("ref_id")+", '') IN (SELECT trade_no FROM payment_orders WHERE site_id > 0 AND trade_no IS NOT NULL))",
		)
	}
	hasAdjust, err := AdtyTableExists(db, &AdtyFinancialAdjustment{})
	if err != nil {
		return nil, err
	}
	if hasAdjust {
		conds = append(conds,
			"NOT (COALESCE("+col("ref_type")+", '') = 'financial_adjustment' AND COALESCE("+col("ref_id")+", '') IN (SELECT CAST(id AS TEXT) FROM adty_financial_adjustments WHERE site_id > 0))",
		)
	}
	hasBatch, err := AdtyTableExists(db, &AdtyFundBatch{})
	if err != nil {
		return nil, err
	}
	if hasBatch {
		batchSitePred := "b.site_id > 0"
		if hasOrders {
			batchSitePred = "(b.site_id > 0 OR b.source IN (SELECT trade_no FROM payment_orders WHERE site_id > 0))"
		}
		conds = append(conds,
			"NOT (COALESCE("+col("ref_type")+", '') = 'fund_batch' AND EXISTS (SELECT 1 FROM adty_fund_batches b WHERE "+batchSitePred+" AND COALESCE("+col("ref_id")+", '') LIKE 'batch:' || CAST(b.id AS TEXT) || '|%'))",
		)
	}
	hasComm, err := AdtyTableExists(db, &ReferralCommission{})
	if err != nil {
		return nil, err
	}
	if hasComm {
		conds = append(conds,
			"NOT (COALESCE("+col("ref_type")+", '') = 'referral_commission_clawback' AND COALESCE("+col("ref_id")+", '') IN (SELECT CAST(id AS TEXT) FROM referral_commissions WHERE site_id > 0))",
		)
	}
	return conds, nil
}

// ListAdtyLedgers 分页列出一个用户的余额流水。
//
// mainSiteOnly 是给非 Root 的后台账号用的：分站订单和分站资金对它们不可见（rules/03 §4），
// 过滤仍关联分站来源的记录。充值、退款、赠金补发、代金券都以原订单号为 ref_id，人工调额以
// 调账单号为 ref_id，过期赠金以批次号为 ref_id，分站邀请佣金转余额与回扣按来源排除；
// 这些来源带站点的（site_id 大于 0）一律排除。站点来源证不出来的（批次站点为 NULL）不当作分站处理。
func ListAdtyLedgers(userId int, pageInfo *common.PageInfo, mainSiteOnly bool) ([]AdtyBalanceLedger, int64, error) {
	if userId <= 0 {
		return []AdtyBalanceLedger{}, 0, nil
	}
	query := DB.Model(&AdtyBalanceLedger{}).Where("owner_type = ? AND owner_id = ?", AdtyBalanceOwnerUser, int64(userId))
	if mainSiteOnly {
		conds, err := AdtyMainSiteLedgerFilterConds(DB, "adty_balance_ledgers")
		if err != nil {
			return nil, 0, err
		}
		for _, cond := range conds {
			query = query.Where(cond)
		}
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []AdtyBalanceLedger
	err := query.Order("id DESC").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&rows).Error
	return rows, total, err
}

// lockUserQuotaForRefundTx 锁用户行，返回余额和还在钱包里的签到赠送。
func lockUserQuotaForRefundTx(tx *gorm.DB, userId int) (balance, checkin int64, err error) {
	return queryUserQuotaForRefund(lockForUpdate(tx), userId)
}

// readUserQuotaForRefund 无锁读取用户余额和签到赠送，专供只读预览接口使用。
func readUserQuotaForRefund(tx *gorm.DB, userId int) (balance, checkin int64, err error) {
	return queryUserQuotaForRefund(tx, userId)
}

func queryUserQuotaForRefund(query *gorm.DB, userId int) (balance, checkin int64, err error) {
	var users []User
	if err := query.Select("id", "quota", "quota_pending").Where("id = ?", userId).Limit(1).Find(&users).Error; err != nil {
		return 0, 0, err
	}
	if len(users) == 0 {
		return 0, 0, gorm.ErrRecordNotFound
	}
	balanceInt, err := userWalletBalance(users[0].Quota, users[0].QuotaPending)
	if err != nil {
		return 0, 0, err
	}
	return int64(balanceInt), 0, nil
}
