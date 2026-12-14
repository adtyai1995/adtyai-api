package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	BillingReserved      = "reserved"
	BillingSettlePending = "settle_pending"
	BillingRefundPending = "refund_pending"
	BillingSettled       = "settled"
	BillingRefunded      = "refunded"
	BillingCanceled      = "canceled"
	// BillingDead 是重试预算耗尽的死信：结算永远成功不了的 op 停在这里等人工，
	// 不再参与恢复扫描，把队头让给还能成功的 op（ISS-R4-0094）。
	//
	// 人工处置有两条路，都不在自动恢复里替人决定：补齐前置条件（例如 `adty_fund_batch`
	// 补批次）后把行放回队列——
	// `UPDATE billing_operations SET state='settle_pending', attempts=0, next_retry_at=0 WHERE operation_key=$1`
	// ——或者按 attempts/last_error 对账后退钱。amounts 都还在行上，没有丢。
	BillingDead = "dead"
)

var (
	ErrBillingOperationConflict  = errors.New("billing operation conflicts with its durable intent")
	ErrBillingWalletInsufficient = errors.New("wallet quota insufficient")
	ErrBillingTokenInsufficient  = errors.New("token quota insufficient")
	ErrBillingTeamUnavailable    = errors.New("team consumption is paused because its leader is unavailable")
)

// BillingEarningFactorsUsable reports whether a stored markup k and supply
// cost factor d can book A.10 earnings or be kept on a pricing snapshot.
// k may be below 1 and d may be above 1; only non-positive or non-finite
// values are rejected.
func BillingEarningFactorsUsable(k, d float64) bool {
	return k > 0 && d > 0 && !math.IsNaN(k) && !math.IsNaN(d) && !math.IsInf(k, 0) && !math.IsInf(d, 0)
}

// BillingOperation is the main-database identity and recovery record for a
// reservation and its final disposition. It contains no credential or payload.
// Reserved/applied wallet amounts are distinct from token charges and shortfall.
type BillingOperation struct {
	OperationKey       string `gorm:"type:varchar(191);primaryKey"`
	UserId             int    `gorm:"index;not null"`
	TokenId            int
	TokenUnlimited     bool
	PayerKind          string `gorm:"type:varchar(16);not null;default:''"`
	PayerTeamId        int64  `gorm:"not null;default:0"`
	LeaseOwner         string `gorm:"type:varchar(64);index"`
	Kind               string `gorm:"type:varchar(24);not null"` // request, task, mj_charge, mj_refund
	ReferenceId        int64  `gorm:"index"`
	ReservedQuota      int    `gorm:"type:bigint;not null;default:0"`
	TokenReservedQuota int    `gorm:"type:bigint;not null;default:0"`
	StreamWalletQuota  int    `gorm:"type:bigint;not null;default:0"` // independently committed realtime chunks included in the final target
	StreamTokenQuota   int    `gorm:"type:bigint;not null;default:0"`
	ActualQuota        int    `gorm:"type:bigint;not null;default:0"`
	AppliedQuota       int    `gorm:"type:bigint;not null;default:0"`
	TokenAppliedQuota  int    `gorm:"type:bigint;not null;default:0"`
	Shortfall          int    `gorm:"type:bigint;not null;default:0"`
	HoldStatus         string `gorm:"type:varchar(16);not null;default:'';index"`
	HoldShortfall      int    `gorm:"type:bigint;not null;default:0"`
	// FundBatchGap 是「本次实扣」减去「批次真正支撑得起的额度」的差。
	// 它和 Shortfall 不是一回事：Shortfall 是用户余额不够，Gap 是批次账不全
	// （存量用户本来就有一部分额度没有批次）。两者都为 0 才说明账是平的。
	// 对账口径：`select user_id, sum(fund_batch_gap) ... group by user_id`，
	// 非零即有漂移，且能定位到具体 operation。
	FundBatchGap int64  `gorm:"not null;default:0"`
	State        string `gorm:"type:varchar(24);not null"`
	// 恢复重试预算。失败的结算整笔回滚，连 autoUpdateTime 写的 updated_at 一起
	// 撤销，所以只靠 `Order("updated_at")` 排序时同一条永久失败的 op 每轮都排在
	// 最前：积够 limit 条就把恢复链彻底饿死。三列让失败真正落到行上：
	// attempts 计连续失败次数，next_retry_at 是下次允许重试的时刻（0 = 立即，
	// 兼容存量行），用完预算的 op 转 BillingDead。
	Attempts            int     `gorm:"not null;default:0"`
	LastError           string  `gorm:"type:text"`
	NextRetryAt         int64   `gorm:"not null;default:0;index"`
	SiteId              int     `gorm:"index"`
	SiteOwnerUserId     int     `gorm:"not null;default:0"`
	SiteMarkup          float64 `gorm:"type:decimal(20,8);not null;default:0"`
	SiteCostFactor      float64 `gorm:"type:decimal(20,8);not null;default:0"`
	BillingContext      string  `gorm:"type:text"`
	PriceSnapshot       string  `gorm:"type:text"`
	EarningRootKey      string  `gorm:"type:varchar(191)"`
	EarningRiskFlag     string  `gorm:"type:varchar(16)"`
	EarningRiskFrozen   bool
	EarningReviewStatus string `gorm:"type:varchar(24)"`
	EarningRiskReviewId int64
	Movements           AdtyJSONSlice[BillingOperationMovement] `gorm:"column:movements"`
	CreatedAt           int64                                   `gorm:"autoCreateTime;index"`
	UpdatedAt           int64                                   `gorm:"autoUpdateTime;index"`
	// Set at reservation even if the upstream task's local insert later fails.
	TaskDeliveryRequired bool                                      `gorm:"not null;default:false"`
	SiteInviteFunding    AdtyJSONObject[SiteInviteFundingSnapshot] `gorm:"column:site_invite_funding" json:"-"`
	// Admission witness supplied by the pricing path, never by a client and
	// never copied into a follow-up operation. Zero means no proven ceiling.
	SiteInviteQuotaCeiling int64 `gorm:"-" json:"-"`
}

// BillingOperationMovement preserves every committed debit/credit stage even
// as the operation's recovery state advances. Its key deduplicates replay;
// movements are stored inline in billing_operations.movements.
type BillingOperationMovement struct {
	MovementKey  string `json:"movement_key"`
	OperationKey string `json:"operation_key"`
	Stage        string `json:"stage"`
	UserId       int    `json:"user_id"`
	TokenId      int    `json:"token_id"`
	WalletDelta  int    `json:"wallet_delta"`
	TokenDelta   int    `json:"token_delta"`
	CreatedAt    int64  `json:"created_at"`
}

func recordBillingMovementTx(tx *gorm.DB, op *BillingOperation, stage string, walletDelta, tokenDelta int) error {
	digest := sha256.Sum256([]byte(op.OperationKey + ":" + stage))
	movementKey := fmt.Sprintf("%x", digest)
	for _, existing := range op.Movements {
		if existing.MovementKey == movementKey {
			return gorm.ErrDuplicatedKey
		}
	}
	entry := BillingOperationMovement{
		MovementKey:  movementKey,
		OperationKey: op.OperationKey,
		Stage:        stage,
		UserId:       op.UserId,
		TokenId:      op.TokenId,
		WalletDelta:  walletDelta,
		TokenDelta:   tokenDelta,
		CreatedAt:    common.GetTimestamp(),
	}
	op.Movements = append(op.Movements, entry)
	return tx.Model(&BillingOperation{}).Where("operation_key = ?", op.OperationKey).Update("movements", op.Movements).Error
}

// AdtySiteEarningEvent is committed with the applied wallet operation. Daily
// earnings and optional consume logs are projections, never recovery inputs.
type AdtySiteEarningEvent struct {
	OperationKey         string                                     `json:"operation_key" gorm:"type:varchar(191);primaryKey"`
	RootOperationKey     string                                     `json:"root_operation_key" gorm:"type:varchar(191);index"`
	SiteId               int                                        `json:"site_id" gorm:"index;not null"`
	SiteOwnerUserId      int                                        `json:"site_owner_user_id" gorm:"not null;default:0"`
	UserId               int                                        `json:"user_id" gorm:"index;not null"`
	Quota                int                                        `json:"quota" gorm:"type:bigint;not null;default:0"`
	PartnerExcludedQuota int64                                      `json:"partner_excluded_quota" gorm:"not null;default:0"`
	Markup               float64                                    `json:"markup" gorm:"type:decimal(20,8);not null;default:0"`
	CostFactor           float64                                    `json:"cost_factor" gorm:"type:decimal(20,8);not null;default:0"`
	RiskFlag             string                                     `json:"risk_flag" gorm:"type:varchar(16)"`
	RiskReleased         bool                                       `json:"risk_released"`
	ReviewStatus         string                                     `json:"review_status" gorm:"type:varchar(24);index"`
	Day                  string                                     `json:"day" gorm:"type:varchar(16);index"`
	HourSlot             string                                     `json:"hour_slot" gorm:"type:varchar(48);index"`
	Projected            bool                                       `json:"projected"`
	PartnerAccounting    AdtyJSONObject[AdtyPartnerEventAccounting] `json:"-"`
	// The actual wallet posting determines the unlock date. Refunds can trace
	// only the credited part of this sale which has not already been reversed.
	SpreadUnlockAt      int64           `json:"-" gorm:"not null;default:0"`
	SpreadRefundableUSD decimal.Decimal `json:"-" gorm:"type:decimal(28,8);not null;default:0"`
	SettledAt           int64           `json:"settled_at" gorm:"not null;default:0;index"`
	CreatedAt           int64           `json:"created_at" gorm:"autoCreateTime;index"`
}

func (AdtySiteEarningEvent) TableName() string { return "adty_site_earning_events" }

// Partner facts are saved with the charge or its hourly posting. SQL NULL is
// historical unknown, distinct from an explicitly recorded zero commission.
type AdtyPartnerEventAccounting struct {
	Version                      int                          `json:"version"`
	SourcesKnown                 bool                         `json:"sources_known,omitempty"`
	Sources                      []AdtyPartnerRefundSource    `json:"sources,omitempty"`
	Settled                      bool                         `json:"settled,omitempty"`
	Basis                        *AdtyPartnerSpendBasis       `json:"basis,omitempty"`
	RefundGross                  decimal.Decimal              `json:"refund_gross,omitempty"`
	RefundSupply                 decimal.Decimal              `json:"refund_supply,omitempty"`
	UnearnedQuota                int64                        `json:"unearned_quota,omitempty"`
	UnearnedExcludedQuota        int64                        `json:"unearned_excluded_quota,omitempty"`
	ExternalOverlapQuota         int64                        `json:"external_overlap_quota,omitempty"`
	ExternalOverlapExcludedQuota int64                        `json:"external_overlap_excluded_quota,omitempty"`
	ExternalReversal             *AdtyEarningExternalReversal `json:"external_reversal,omitempty"`
}

// The original sale keeps external attribution independently of genuine
// refund events and their later source-overlap records.
type AdtyEarningExternalReversal struct {
	Quota                  int64           `json:"quota"`
	ExcludedQuota          int64           `json:"excluded_quota"`
	ProjectedExternalQuota int64           `json:"projected_external_quota,omitempty"`
	SpreadReversedUSD      decimal.Decimal `json:"spread_reversed_usd,omitempty"`
}

// Failed delivery can reverse a mixture of historical earned and never-earned
// charges. Preserve the raw refund while projecting only its earned portion.
func (e AdtySiteEarningEvent) AccountedQuota() int64 {
	if facts := e.PartnerAccounting.Data; facts != nil && e.Quota > 0 && facts.ExternalReversal != nil {
		external := facts.ExternalReversal
		if e.Projected {
			return int64(e.Quota) - external.ProjectedExternalQuota
		}
		return int64(e.Quota) - external.Quota
	}
	if data := e.PartnerAccounting.Data; data != nil && e.Quota < 0 && !AdtyEarningIsSkipped(e.ReviewStatus) {
		return int64(e.Quota) + data.UnearnedQuota + data.ExternalOverlapQuota
	}
	return int64(e.Quota)
}

type AdtyPartnerRefundSource struct {
	OperationKey                 string `json:"operation_key"`
	Quota                        int64  `json:"quota"`
	ExcludedQuota                int64  `json:"excluded_quota,omitempty"`
	ExternalOverlapQuota         int64  `json:"external_overlap_quota,omitempty"`
	ExternalOverlapExcludedQuota int64  `json:"external_overlap_excluded_quota,omitempty"`
}

type AdtyPartnerSpendBasis struct {
	CommissionID    int             `json:"commission_id"`
	Quota           int64           `json:"quota"`
	EligibleQuota   int64           `json:"eligible_quota"`
	SupplyUSD       decimal.Decimal `json:"supply_usd"`
	GrossUSD        decimal.Decimal `json:"gross_usd"`
	RatePercent     decimal.Decimal `json:"rate_percent"`
	PostedSupplyUSD decimal.Decimal `json:"posted_supply_usd"`
	PostedGrossUSD  decimal.Decimal `json:"posted_gross_usd"`
	// VoidedGrossUSD is the part of PostedGrossUSD that a Root void cancelled
	// while it was still unreleased. That part was never paid out, so a refund
	// of this sale has nothing to take back for it.
	VoidedGrossUSD       decimal.Decimal  `json:"voided_gross_usd"`
	VoidReversedEligible int64            `json:"void_reversed_eligible,omitempty"`
	VoidReversedGrossUSD decimal.Decimal  `json:"void_reversed_gross_usd,omitempty"`
	ReversedGrossUSD     *decimal.Decimal `json:"reversed_gross_usd,omitempty"`
	ReturnedQuota        int64            `json:"returned_quota,omitempty"`
	ReturnedEligible     int64            `json:"returned_eligible,omitempty"`
	AbsorbedEligible     int64            `json:"absorbed_eligible,omitempty"`
	AbsorbedGrossUSD     decimal.Decimal  `json:"absorbed_gross_usd,omitempty"`
}

func GetBillingOperation(key string) (*BillingOperation, error) {
	var row BillingOperation
	err := DB.Where("operation_key = ?", key).First(&row).Error
	return &row, err
}

// BillingOperationRetryBackoff 是恢复链的退避阶梯：每一步都比上一步长一个
// 数量级，走完还在失败就进死信。15 秒是扫描周期本身，所以第一次失败只是
// 「下一轮再试」，之后才真正拉开距离。
var BillingOperationRetryBackoff = []time.Duration{
	15 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 12 * time.Hour,
}

// BillingOperationMaxAttempts 是单条 op 的重试上限，含第一次尝试的失败。
const BillingOperationMaxAttempts = 7

// BillingOperationRetryDelay 返回第 attempts 次失败之后要等多久再试。
func BillingOperationRetryDelay(attempts int) time.Duration {
	if attempts <= 0 {
		return 0
	}
	if attempts > len(BillingOperationRetryBackoff) {
		return BillingOperationRetryBackoff[len(BillingOperationRetryBackoff)-1]
	}
	return BillingOperationRetryBackoff[attempts-1]
}

// RecordBillingOperationRetryFailure 把一次失败的结算记到行上：attempts+1、
// last_error、next_retry_at，用完预算就转 BillingDead。返回 dead 表示这条 op
// 已经进死信，调用方应当把它报出来。
//
// 它必须单独提交：结算事务已经整笔回滚，这次记录是唯一留下来的证据。也因此
// 它用 UpdateColumns 而不是 Save——updated_at 由 autoUpdateTime 维护，这里想
// 让它继续只表示「最后一次真正动过财务状态」的时刻，排序交给 next_retry_at。
func RecordBillingOperationRetryFailure(key string, failure error, now int64) (bool, error) {
	if key == "" || failure == nil {
		return false, nil
	}
	dead := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var row BillingOperation
		if err := lockForUpdate(tx).Where("operation_key = ?", key).First(&row).Error; err != nil {
			return err
		}
		if row.State != BillingSettlePending && row.State != BillingRefundPending {
			return nil
		}
		attempts := row.Attempts + 1
		state, nextRetryAt := row.State, int64(0)
		if attempts >= BillingOperationMaxAttempts {
			state, dead = BillingDead, true
		} else {
			nextRetryAt = now + int64(BillingOperationRetryDelay(attempts)/time.Second)
		}
		return tx.Model(&BillingOperation{}).
			Where("operation_key = ? AND state IN ?", key, []string{BillingSettlePending, BillingRefundPending}).
			UpdateColumns(map[string]any{
				"attempts": attempts, "last_error": truncateBillingOperationError(failure.Error()),
				"next_retry_at": nextRetryAt, "state": state,
			}).Error
	})
	if err != nil {
		return false, err
	}
	return dead, nil
}

// DeferBillingOperationRetry postpones a pending settlement/refund without
// consuming retry budget or transitioning to BillingDead (used while a
// temporary site/account fund-write restriction is under anomaly review).
func DeferBillingOperationRetry(key string, failure error, nextRetryAt int64) error {
	if key == "" {
		return nil
	}
	msg := ""
	if failure != nil {
		msg = truncateBillingOperationError(failure.Error())
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var row BillingOperation
		if err := lockForUpdate(tx).Where("operation_key = ?", key).First(&row).Error; err != nil {
			return err
		}
		if row.State != BillingSettlePending && row.State != BillingRefundPending {
			return nil
		}
		return tx.Model(&BillingOperation{}).
			Where("operation_key = ? AND state IN ?", key, []string{BillingSettlePending, BillingRefundPending}).
			UpdateColumns(map[string]any{
				"last_error":    msg,
				"next_retry_at": nextRetryAt,
			}).Error
	})
}

// 一行的 last_error 只需要够定位问题，不该把整棵错误树塞进主库。
const billingOperationLastErrorLimit = 2000

// 按 rune 边界截断：错误里带中文时，切在多字节字符中间会让 PostgreSQL 直接
// 拒绝这条 UPDATE（invalid byte sequence），而这条 UPDATE 正是失败的唯一证据。
func truncateBillingOperationError(message string) string {
	if len(message) <= billingOperationLastErrorLimit {
		return message
	}
	cut := billingOperationLastErrorLimit
	for cut > 0 && !utf8.RuneStart(message[cut]) {
		cut--
	}
	return message[:cut]
}

// freezeBillingEarningRiskTx binds later adjustments to the original request's
// disposition. Review(false) permits new requests while preserving old skips.
func freezeBillingEarningRiskTx(tx *gorm.DB, row *BillingOperation) error {
	if row.SiteId <= 0 || row.EarningRiskFrozen {
		return nil
	}
	if row.EarningRootKey == "" {
		row.EarningRootKey = row.OperationKey
	}
	if row.EarningRootKey != row.OperationKey {
		var roots []BillingOperation
		if err := tx.Where("operation_key = ? AND user_id = ? AND site_id = ?", row.EarningRootKey, row.UserId, row.SiteId).Limit(1).Find(&roots).Error; err != nil {
			return err
		}
		if len(roots) > 0 && roots[0].EarningRiskFrozen {
			row.EarningRiskFlag, row.EarningRiskFrozen = roots[0].EarningRiskFlag, true
			row.EarningReviewStatus = roots[0].EarningReviewStatus
			row.EarningRiskReviewId = roots[0].EarningRiskReviewId
			return nil
		}
		// An event written before risk snapshots were added is still evidence
		// for this exact original operation, unlike a user's aggregate earnings.
		var original []AdtySiteEarningEvent
		if err := tx.Where("operation_key = ? AND user_id = ? AND site_id = ?", row.EarningRootKey, row.UserId, row.SiteId).Limit(1).Find(&original).Error; err != nil {
			return err
		}
		if len(original) > 0 {
			row.EarningRiskFlag, row.EarningRiskFrozen = original[0].RiskFlag, true
			row.EarningReviewStatus = original[0].ReviewStatus
			return nil
		}
	}
	if row.Kind == "task" || row.Kind == "mj_refund" {
		return freezeLegacyBillingEarningRiskTx(tx, row)
	}
	var customers []AdtySiteCustomer
	if err := lockForUpdate(tx).Where("user_id = ?", row.UserId).Limit(1).Find(&customers).Error; err != nil {
		return err
	}
	if len(customers) > 0 && !customers[0].Reviewed {
		row.EarningRiskFlag = customers[0].RiskFlag
	}
	// Record which review audits already existed when this request froze its
	// risk. An old review must not release a newly flagged request on a later visit.
	if row.EarningRiskFlag != "" && len(customers) > 0 {
		row.EarningRiskReviewId = int64(len(customers[0].RiskReviewHistory))
	}
	row.EarningRiskFrozen = true
	return nil
}

// ReserveBillingOperation atomically reserves both wallet and token. A rejected
// request leaves neither a debit nor a pending job that could charge it later.
var adtyBeijingLocation = func() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil && loc != nil {
		return loc
	}
	return time.FixedZone("Asia/Shanghai", 8*3600)
}()

// AdtyBusinessLocationStrict returns the fixed Beijing business-day timezone
// (Asia/Shanghai, UTC+8) without consulting legacy adty.business_timezone options.
func AdtyBusinessLocationStrict(_ *gorm.DB) (*time.Location, error) {
	return adtyBeijingLocation, nil
}

// AdtyBusinessLocation returns the fixed Beijing business-day timezone
// (Asia/Shanghai, UTC+8).
func AdtyBusinessLocation(_ *gorm.DB) *time.Location {
	return adtyBeijingLocation
}

// UpdateBillingOperationGroupSnapshot updates the frozen price snapshot and
// site earning factors of a reserved request operation when auto_group switches
// billing groups during retry (R1-002).
func UpdateBillingOperationGroupSnapshot(spec BillingOperation) error {
	if spec.OperationKey == "" || DB == nil {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var row BillingOperation
		if err := lockForUpdate(tx).Where("operation_key = ?", spec.OperationKey).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if row.Kind != "request" || row.State != BillingReserved {
			return nil
		}
		if row.PayerKind == BillingPayerOwner && row.SiteId != spec.SiteId {
			return ErrBillingOperationConflict
		}
		changed := false
		if spec.PriceSnapshot != "" && row.PriceSnapshot != spec.PriceSnapshot {
			row.PriceSnapshot = spec.PriceSnapshot
			changed = true
		}
		if row.SiteId != spec.SiteId || row.SiteMarkup != spec.SiteMarkup || row.SiteCostFactor != spec.SiteCostFactor {
			row.SiteId, row.SiteMarkup, row.SiteCostFactor = spec.SiteId, spec.SiteMarkup, spec.SiteCostFactor
			if spec.SiteOwnerUserId > 0 {
				row.SiteOwnerUserId = spec.SiteOwnerUserId
			}
			changed = true
		}
		if !changed {
			return nil
		}
		return tx.Save(&row).Error
	})
}

func refreshBillingProjections(row *BillingOperation) {
	if common.BatchUpdateEnabled && common.RedisEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, row.UserId, 0)
		if row.TokenId > 0 {
			addNewRecord(BatchUpdateTypeTokenQuota, row.TokenId, 0)
		}
	}
	if err := invalidateUserCache(row.UserId); err != nil {
		common.SysError(common.LogText("failed to invalidate committed wallet projection: user=%d error=%s", row.UserId, err.Error()))
	}
}

func stampConsumedAmountOnSnapshot(row *BillingOperation) {
	if row == nil {
		return
	}
	snap := DecodeRequestPriceSnapshot(row.PriceSnapshot)
	if snap == nil {
		return
	}
	stamped := snap.WithConsumedQuota(row.AppliedQuota)
	encoded, err := EncodeRequestPriceSnapshot(stamped)
	if err != nil || encoded == "" {
		return
	}
	row.PriceSnapshot = encoded
}

// RequestPriceSnapshot returns the frozen G.2-11 snapshot when the complete
// official field set is present. Old rows without it return nil; callers must
// keep previously stored amounts and must not reprice them from live config.
func (row *BillingOperation) RequestPriceSnapshot() *RequestPriceSnapshot {
	if row == nil {
		return nil
	}
	return DecodeRequestPriceSnapshot(row.PriceSnapshot)
}
