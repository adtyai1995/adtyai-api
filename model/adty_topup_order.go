package model

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Supported providers share frozen order facts and the ADTY settlement ledger.
const (
	AdtyBusinessTeamTopup         = "team_topup"
	AdtyBusinessWalletTopup       = "wallet_topup"
	AdtyBusinessOwnerSelfUseTopup = "owner_self_use_topup"
	AdtyBusinessOwnerMarginTopup  = "owner_margin_topup"
	PaymentProviderAdtyBEpusdt    = "bepusdt"
	PaymentProviderAdtyEpay       = "adty_epay"

	TopUpStatusCanceled = "canceled"
	TopUpStatusRefunded = "refunded"
	TopUpStatusReplaced = "replaced"

	AdtyPaymentSourceCallback = "callback"
	AdtyPaymentSourceQuery    = "query"
	AdtyPaymentSourceManual   = "manual"
)

// IsAdtyPaymentProvider 说明这是不是二开的支付商。
func IsAdtyPaymentProvider(provider string) bool {
	switch provider {
	case PaymentProviderAdtyBEpusdt, PaymentProviderAdtyEpay:
		return true
	}
	return false
}

// AdtyTopupOrder 是订单事实（任务 3.2），按 trade_no 对应上游的 top_ups，上游表不加字段。
type AdtyTopupOrder struct {
	CheckoutStage          string          `json:"checkout_stage,omitempty" gorm:"type:varchar(16);not null;default:''"`
	CheckoutGateway        string          `json:"-" gorm:"type:text"`
	Business               string          `json:"business" gorm:"type:varchar(32);not null;default:'wallet_topup'"`
	Id                     int64           `json:"id"`
	TradeNo                string          `json:"trade_no" gorm:"uniqueIndex;type:varchar(64);not null"`
	UserId                 int             `json:"user_id" gorm:"index"`
	Provider               string          `json:"provider" gorm:"type:varchar(32)"`
	PaymentScene           string          `json:"payment_scene" gorm:"type:varchar(64)"`
	PaymentSceneName       string          `json:"payment_scene_name" gorm:"type:varchar(480)"`
	PaymentSceneVersion    int64           `json:"payment_scene_version"`
	PaymentSceneSnapshot   string          `json:"-" gorm:"type:text"`
	SiteReferralSnapshot   string          `json:"-" gorm:"type:text"`
	Method                 string          `json:"method" gorm:"type:varchar(32)"`
	BonusMethod            string          `json:"bonus_method" gorm:"type:varchar(16)"`
	BonusExpiresAt         int64           `json:"bonus_expires_at" gorm:"not null;default:0"`
	GiftReserveSource      string          `json:"gift_reserve_source" gorm:"type:varchar(32)"`
	GiftReserveEarning     decimal.Decimal `json:"gift_reserve_earning" gorm:"type:decimal(20,8);not null;default:0"`
	GiftReserveMargin      decimal.Decimal `json:"gift_reserve_margin" gorm:"type:decimal(20,8);not null;default:0"`
	GiftFulfillmentStatus  string          `json:"gift_fulfillment_status" gorm:"type:varchar(32)"`
	FaceUSD                decimal.Decimal `json:"face_usd" gorm:"column:face_usd;type:decimal(20,8);not null;default:0"`
	BonusRate              decimal.Decimal `json:"bonus_rate" gorm:"type:decimal(20,8);not null;default:0"`
	BonusUSD               decimal.Decimal `json:"bonus_usd" gorm:"column:bonus_usd;type:decimal(20,8);not null;default:0"`
	CreditQuota            int64           `json:"credit_quota"`
	PayAmount              decimal.Decimal `json:"pay_amount" gorm:"type:decimal(20,8);not null;default:0"`
	PayCurrency            string          `json:"pay_currency" gorm:"type:varchar(16)"`
	PriceSnapshot          decimal.Decimal `json:"price_snapshot" gorm:"type:decimal(20,8);not null;default:0"`
	TopupGroupRatio        decimal.Decimal `json:"topup_group_ratio" gorm:"type:decimal(20,8);not null;default:1"`
	TeamPaymentEffectiveAt int64           `json:"-" gorm:"-"`
	ExpireAt               int64           `json:"expire_at" gorm:"index"`
	GatewayTradeId         string          `json:"gateway_trade_id" gorm:"type:varchar(128)"`
	PayAddress             string          `json:"pay_address" gorm:"type:varchar(128)"`
	PayURL                 string          `json:"pay_url" gorm:"column:pay_url;type:text"`
	QRCode                 string          `json:"qr_code" gorm:"column:qr_code;type:text"`
	URLScheme              string          `json:"url_scheme" gorm:"column:url_scheme;type:text"`
	ChannelId              int             `json:"channel_id" gorm:"index"`
	ChannelName            string          `json:"channel_name" gorm:"type:varchar(128);not null;default:''"` // 下单时通道名称（快照），通道改名或删除后历史订单保留原名
	ChannelConfigVersion   int64           `json:"-" gorm:"not null;default:0"`                               // 下单时通道配置版本，凭据/网关变更后阻止复用旧待支付单
	MethodLabel            string          `json:"method_label" gorm:"type:varchar(64);not null;default:''"`  // 下单时通道方式的显示名称（快照）
	UnpaidCounted          bool            `json:"-"`
	PaidAmount             decimal.Decimal `json:"paid_amount" gorm:"type:decimal(20,8);not null;default:0"`
	PaidCurrency           string          `json:"paid_currency" gorm:"type:varchar(16)"`
	PaidTxHash             string          `json:"paid_tx_hash" gorm:"type:varchar(255)"`
	PaidSource             string          `json:"paid_source" gorm:"type:varchar(16)"`
	ReferralAffiliateId    int             `json:"-" gorm:"index"`
	ReferralRate           decimal.Decimal `json:"-" gorm:"type:decimal(10,4);not null;default:0"`
	TeamId                 int64           `json:"team_id" gorm:"index;not null;default:0"` // 团队充值；0 表示个人订单
	SiteId                 int             `json:"-" gorm:"index"`                          // 下单时客户所属的分站（P11）；加赠由这个站的站长出
	SiteOwnerUserId        int             `json:"-" gorm:"not null;default:0"`
	LastQueryAt            int64           `json:"-"`
	RefundedAt             int64           `json:"refunded_at"`
	RefundReason           string          `json:"-" gorm:"type:text"`
	RefundQuota            int64           `json:"refund_quota" gorm:"not null;default:0"`                     // 退款时退的本金额度 P（赠金不退）
	RefundAmount           decimal.Decimal `json:"refund_amount" gorm:"type:decimal(20,8);not null;default:0"` // 退款时应退的金额，支付币种，线下退
	RefundProof            string          `json:"refund_proof" gorm:"type:varchar(255)"`
	ProviderPayload        string          `json:"-" gorm:"type:text"`
	ProviderProductId      string          `json:"-" gorm:"type:varchar(255)"`
	ProviderMerchantId     string          `json:"-" gorm:"type:varchar(255)"`
	ProviderEnvironment    string          `json:"-" gorm:"type:varchar(16)"`
	CreatedAt              int64           `json:"created_at" gorm:"autoCreateTime;index"`
	UpdatedAt              int64           `json:"updated_at" gorm:"autoUpdateTime"`
	// RefundDeductedQuota、RefundBonusQuota 是这次退款扣回的 R 和订单赠金 G，只在退款钩子里用，不入库。
	RefundDeductedQuota int64 `json:"-" gorm:"-"`
	RefundBonusQuota    int64 `json:"-" gorm:"-"`
	// MaxActivePending enforces the active unexpired pending cap atomically inside
	// CreateAdtyTopUpWithPolicy when positive; never persisted.
	MaxActivePending int `json:"-" gorm:"-"`
}

func (AdtyTopupOrder) TableName() string {
	return "adty_topup_orders"
}

func (order *AdtyTopupOrder) IsOwnerSelfUse() bool {
	return order != nil && order.Business == AdtyBusinessOwnerSelfUseTopup
}

func (order *AdtyTopupOrder) IsOwnerMargin() bool {
	return order != nil && order.Business == AdtyBusinessOwnerMarginTopup
}

func (order *AdtyTopupOrder) IsOwnerBusiness() bool {
	return order.IsOwnerSelfUse() || order.IsOwnerMargin()
}

func (order *AdtyTopupOrder) IsTeamTopup() bool {
	return order != nil && (order.TeamId > 0 || order.Business == AdtyBusinessTeamTopup)
}

func (order *AdtyTopupOrder) ValidOwnerSelfUseCredit() bool {
	return order.IsOwnerSelfUse() && order.TeamId == 0 && order.CreditQuota > 0 && order.CreditQuota <= int64(common.MaxWalletQuota) &&
		order.TopupGroupRatio.Equal(decimal.NewFromInt(1)) && order.BonusUSD.IsZero() && order.BonusRate.IsZero() &&
		order.FaceUSD.Mul(common.QuotaPerUnitDecimal()).Equal(decimal.NewFromInt(order.CreditQuota)) &&
		order.ReferralAffiliateId == 0 && order.ReferralRate.IsZero()
}

func (order *AdtyTopupOrder) ValidOwnerMarginCredit() bool {
	return order.IsOwnerMargin() && order.TeamId == 0 && order.FaceUSD.IsPositive() &&
		order.CreditQuota > 0 && order.CreditQuota <= int64(common.MaxWalletQuota) &&
		order.TopupGroupRatio.Equal(decimal.NewFromInt(1)) && order.BonusUSD.IsZero() && order.BonusRate.IsZero() &&
		order.FaceUSD.Mul(common.QuotaPerUnitDecimal()).Equal(decimal.NewFromInt(order.CreditQuota)) &&
		order.ReferralAffiliateId == 0 && order.ReferralRate.IsZero()
}

// AdtyPaymentFacts 是支付商告诉我们的到账事实。
type AdtyPaymentFacts struct {
	Provider, Method string
	PaidAmount       decimal.Decimal // USDT 数量或人民币金额
	PurchaseAmount   decimal.Decimal // Signed provider item subtotal before tax/discount; zero means exact payment only.
	FiatAmount       decimal.Decimal // BEpusdt 回调里的法币金额；易支付不用
	PaidCurrency     string
	PayAddress       string // BEpusdt 回调里的 token
	GatewayTradeId   string
	TxHash, Payload  string
	Source           string // callback | query | manual
	ProductId        string
	MerchantId       string
	Environment      string
	OperatorId       int   // Server-side actor; zero denotes a provider or maintenance task.
	ActorRole        int   // > 0 on admin-initiated completions; enforces hierarchy & anti-self-credit (R11-003).
	DenyAdminTarget  bool  // True on PAT-authenticated admin calls; forbids Role >= RoleAdminUser targets (R11-003).
	PaidAt           int64 // Verified Unix timestamp when payment became effective (ISS-R1-0009).
	PaidTimeVerified bool  // True only when PaidAt comes from verified gateway or reviewed timing evidence.
	AllowReplaced    bool  // True only on explicit operator orphan-credit / manual-complete paths (R5-08).
}

const MaxActivePendingAdtyTopUps = 10

var (
	ErrPaymentAmountMismatch    = errors.New("payment amount mismatch")
	ErrAdtyTopUpNotCancel       = errors.New("adty topup cannot be canceled")
	ErrAdtyDuplicatePayment     = errors.New("duplicate payment on a completed order")
	ErrAdtyOwnerTopupReview     = errors.New("owner self-use payment requires review for the original closed site")
	ErrAdtyEpayChannelRevoked   = common.NewMessage("This payment channel's credentials have been revoked")
	ErrAdtyTooManyPendingOrders = common.NewMessage("Too many pending payment orders. Please complete or cancel an existing order first")
)

// AdtyAfterTopUpCreditedTx 在入账事务里调用（P6 注册返佣计佣任务）。只能做不会失败的写，
// PostgreSQL 事务里任何一条语句出错，整个入账事务都会作废（审阅重点 10）。
var AdtyAfterTopUpCreditedTx func(tx *gorm.DB, topUp *TopUp, ext *AdtyTopupOrder) error

// AdtyCreditTeamTopUpTx credits a team order inside the payment transaction.
// A nil hook must fail closed so a team order cannot fall through to a personal wallet.
var AdtyCreditTeamTopUpTx func(tx *gorm.DB, topUp *TopUp, ext *AdtyTopupOrder, principal int64) error

// AdtyCreditOwnerMarginTopUpTx credits the site's margin wallet and starts a new
// 90% margin cycle inside the payment transaction.
var AdtyCreditOwnerMarginTopUpTx func(tx *gorm.DB, topUp *TopUp, ext *AdtyTopupOrder) error

// AdtyBeforeTopUpCreateTx 在订单写入事务内生成需要冻结的业务快照。它在创建订单前执行，
// 使快照与站点身份变更共享同一行锁，避免在事务外读取后被并发开站插入。
var AdtyBeforeTopUpCreateTx func(tx *gorm.DB, topUp *TopUp, ext *AdtyTopupOrder) error

// AdtyAfterTopUpCompleted 在入账提交之后调用（P5 用它清零通道的连续未付）。未注册就跳过。
var AdtyAfterTopUpCompleted func(topUp *TopUp, ext *AdtyTopupOrder)

// AdtyReleaseTopUpReserveTx 在取消、过期或被替换改状态的同一事务里释放分站赠金冻结。未注册就跳过。
var AdtyReleaseTopUpReserveTx func(tx *gorm.DB, ext *AdtyTopupOrder) error

// AdtyBeforeExpireReleaseTx checks contractual grace buffer and remote unpaid state
// before releasing a locally expired pending order's guarantee (ISS-R1-0010).
// Returning allowExpire=false leaves the order pending with its guarantee intact.
var AdtyBeforeExpireReleaseTx func(tx *gorm.DB, topUp *TopUp, ext *AdtyTopupOrder, now int64) (allowExpire bool, err error)

// AdtyOrderExpiredHook evaluates whether ext has passed its payment deadline
// (including provider fallback timeouts for legacy rows with ExpireAt == 0).
var AdtyOrderExpiredHook func(ext *AdtyTopupOrder, now int64) bool

// AdtyTopupOrderIsExpired reports whether ext has passed its payment deadline at now.
func AdtyTopupOrderIsExpired(ext *AdtyTopupOrder, now int64) bool {
	if ext == nil {
		return false
	}
	if AdtyOrderExpiredHook != nil {
		return AdtyOrderExpiredHook(ext, now)
	}
	return ext.ExpireAt > 0 && now >= ext.ExpireAt
}

// AdtyPrepareTopUpGiftOnCreditTx runs inside the credit transaction with the
// pre-update order status and payment facts. After cancel or expiry released
// a site-gift reserve, it checks verified payment effective-time evidence
// before re-acquiring a guarantee or persisting a 待履约/待核查 record.
var AdtyPrepareTopUpGiftOnCreditTx func(tx *gorm.DB, ext *AdtyTopupOrder, priorStatus string, facts AdtyPaymentFacts) (grantedBonusQuota int64, err error)

// AdtyAfterTopUpCreditCommitted runs after a successful credit commit
// (including 待履约 persistence). It must not be used to change ledger
// outcomes. Unregistered hooks are skipped.
var AdtyAfterTopUpCreditCommitted func(topUp *TopUp, ext *AdtyTopupOrder, credited int)

// CreateAdtyTopUp 在一个事务里插 top_ups 和扩展行。
func CreateAdtyTopUp(topUp *TopUp, ext *AdtyTopupOrder) error {
	return CreateAdtyTopUpWithPolicy(topUp, ext, nil, nil)
}

// Prepare runs before channel locks; validate runs after the existing referral
// identity locks. Callers must preserve configuration → channel → user order.
func CreateAdtyTopUpWithPolicy(topUp *TopUp, ext *AdtyTopupOrder, prepare, validate func(*gorm.DB) error) error {
	if topUp == nil || ext == nil || topUp.TradeNo == "" || topUp.TradeNo != ext.TradeNo {
		return errors.New("invalid adty topup order")
	}
	if !IsAdtyPaymentProvider(topUp.PaymentProvider) || topUp.PaymentProvider != ext.Provider {
		return ErrPaymentMethodMismatch
	}
	var options []*sql.TxOptions
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		// Identity checks after waiting for user locks must see committed site
		// openings, even when the daily-cap query ran earlier in this transaction.
		options = append(options, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if prepare != nil {
			if err := prepare(tx); err != nil {
				return err
			}
		}
		// Acquire the payment-method lock before any consistent read: on MySQL
		// REPEATABLE READ an earlier snapshot could miss a previous reservation.
		now := time.Now().Unix()
		if ext.Provider == PaymentProviderAdtyEpay && ext.ChannelId > 0 {
			if err := lockAdtyEpayDailyRoom(tx, ext.ChannelId, ext.Method, ext.PayAmount, now); err != nil {
				return err
			}
		}
		if AdtyBeforeTopUpCreateTx != nil {
			if err := AdtyBeforeTopUpCreateTx(tx, topUp, ext); err != nil {
				return err
			}
		}
		// R10-05: Freeze the current site financial owner before validate(tx)
		// (which may call ReserveAdtySiteGiftTx) so transferred sites never
		// attribute a new order's gift reserve to the legacy pre-handover owner.
		owner, err := CurrentAdtySiteFinancialOwnerTx(tx, ext.SiteId)
		if err != nil {
			return err
		}
		ext.SiteOwnerUserId = owner
		if validate != nil {
			if err := validate(tx); err != nil {
				return err
			}
		}
		if ext.MaxActivePending > 0 && topUp.Status == common.TopUpStatusPending {
			var pendingCount int64
			if ext.TeamId > 0 {
				pendingCount, err = CountTeamActivePendingAdtyTopUpsTx(tx, ext.TeamId, now)
			} else {
				ownerSiteID, scopeBusiness := 0, ""
				if ext.IsOwnerBusiness() {
					ownerSiteID, scopeBusiness = ext.SiteId, ext.Business
				}
				pendingCount, err = CountUserActivePendingAdtyTopUpsForBusinessTx(tx, topUp.UserId, scopeBusiness, ownerSiteID, now)
			}
			if err != nil {
				return err
			}
			if pendingCount >= int64(ext.MaxActivePending) {
				return ErrAdtyTooManyPendingOrders
			}
		}
		if err := tx.Create(topUp).Error; err != nil {
			return err
		}
		return tx.Create(ext).Error
	}, options...)
}

// GetAdtyTopupOrder 按订单号取扩展行，没有时返回 nil。
func GetAdtyTopupOrder(tradeNo string) (*AdtyTopupOrder, error) {
	var rows []AdtyTopupOrder
	if err := DB.Where("trade_no = ?", tradeNo).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

// TouchAdtyTopupOrderLastQueryAt advances last_query_at monotonically without
// taking a cross-table lock or mutating checkout/settlement fields.
func TouchAdtyTopupOrderLastQueryAt(tradeNo string, ts int64) error {
	if strings.TrimSpace(tradeNo) == "" {
		return ErrTopUpNotFound
	}
	if ts <= 0 {
		return nil
	}
	return DB.Model(&AdtyTopupOrder{}).
		Where("trade_no = ? AND last_query_at < ?", tradeNo, ts).
		Update("last_query_at", ts).Error
}

// UpdateAdtyTopupOrderFields 改扩展行的几个字段（下单后写回网关信息等）。
// 仅更新 last_query_at 时走无锁单调条件更新；修改 pay_url/expire_at 等结算字段时在事务内
// 锁定 top_ups 与 adty_topup_orders，拒绝覆盖已取消/已支付/已过期订单。
func UpdateAdtyTopupOrderFields(tradeNo string, fields map[string]any) error {
	if len(fields) == 0 {
		return nil
	}
	parseInt64 := func(raw any) (int64, bool) {
		switch v := raw.(type) {
		case int64:
			return v, true
		case int:
			return int64(v), true
		case int32:
			return int64(v), true
		case uint:
			return int64(v), true
		case uint32:
			return int64(v), true
		case uint64:
			return int64(v), true
		default:
			return 0, false
		}
	}
	if len(fields) == 1 {
		if rawTS, ok := fields["last_query_at"]; ok {
			ts, valid := parseInt64(rawTS)
			if !valid {
				return common.NewMessage("Invalid parameters")
			}
			return TouchAdtyTopupOrderLastQueryAt(tradeNo, ts)
		}
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		topUp, ext, err := lockAdtyTopUpTx(tx, tradeNo)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if topUp.Status != common.TopUpStatusPending || (ext.ExpireAt > 0 && now >= ext.ExpireAt) {
			return ErrTopUpStatusInvalid
		}
		updates := make(map[string]any, len(fields))
		maps.Copy(updates, fields)
		if rawTS, ok := updates["last_query_at"]; ok {
			ts, valid := parseInt64(rawTS)
			if !valid {
				return common.NewMessage("Invalid parameters")
			}
			if ts <= ext.LastQueryAt {
				delete(updates, "last_query_at")
			} else {
				updates["last_query_at"] = ts
			}
		}
		if len(updates) == 0 {
			return nil
		}
		return tx.Model(&AdtyTopupOrder{}).Where("id = ?", ext.Id).Updates(updates).Error
	})
}

// lockAdtyTopUpTx 按固定顺序先锁 top_ups 行、再锁扩展行（Complete、Cancel、Expire、Refund 都这样）。
func lockAdtyTopUpTx(tx *gorm.DB, tradeNo string) (*TopUp, *AdtyTopupOrder, error) {
	var topUps []TopUp
	if err := lockForUpdate(tx).Where("trade_no = ?", tradeNo).Limit(1).Find(&topUps).Error; err != nil {
		return nil, nil, err
	}
	if len(topUps) == 0 {
		return nil, nil, ErrTopUpNotFound
	}
	var exts []AdtyTopupOrder
	if err := lockForUpdate(tx).Where("trade_no = ?", tradeNo).Limit(1).Find(&exts).Error; err != nil {
		return nil, nil, err
	}
	if len(exts) == 0 {
		return &topUps[0], nil, ErrTopUpNotFound
	}
	return &topUps[0], &exts[0], nil
}

// loadAdtyTopUpReadOnly 无锁读取 top_ups 与扩展行，供只读预览接口使用。
func loadAdtyTopUpReadOnly(tx *gorm.DB, tradeNo string) (*TopUp, *AdtyTopupOrder, error) {
	var topUps []TopUp
	if err := tx.Where("trade_no = ?", tradeNo).Limit(1).Find(&topUps).Error; err != nil {
		return nil, nil, err
	}
	if len(topUps) == 0 {
		return nil, nil, ErrTopUpNotFound
	}
	var exts []AdtyTopupOrder
	if err := tx.Where("trade_no = ?", tradeNo).Limit(1).Find(&exts).Error; err != nil {
		return nil, nil, err
	}
	if len(exts) == 0 {
		return &topUps[0], nil, ErrTopUpNotFound
	}
	return &topUps[0], &exts[0], nil
}

// CompleteAdtyTopUpTx 在调用方的事务里给我们的订单入账（照上游 RechargeEpay 的写法）。
// R-41 #1：已过期订单（status=expired 或 pending 但已过 expire_at）不再允许非人工回调/查单自动入账，
// 仅保留人工对账审核入口（Source=manual）由管理员核验后手动补单。
// Source=manual 时跳过金额核对，按下单时的面额加赠入账（任务 3.5）。
func CompleteAdtyTopUpTx(tx *gorm.DB, tradeNo string, facts AdtyPaymentFacts) (alreadyDone bool, credited int, topUp *TopUp, ext *AdtyTopupOrder, err error) {
	// R4-006: Pre-read site_id unlocked and lock AdtySite BEFORE TopUp/AdtyTopupOrder/User
	// to preserve global canonical lock order:
	// AdtySite -> TopUp -> AdtyTopupOrder -> User -> earnings -> margin -> operating.
	var peekSite struct {
		SiteId int
	}
	if err = tx.Model(&AdtyTopupOrder{}).Select("site_id").Where("trade_no = ?", tradeNo).Limit(1).Scan(&peekSite).Error; err != nil {
		return false, 0, nil, nil, err
	}
	var lockedSite AdtySite
	lockedSiteID := 0
	if peekSite.SiteId > 0 {
		res := lockForUpdate(tx).Where("id = ?", peekSite.SiteId).Limit(1).Find(&lockedSite)
		if res.Error != nil {
			return false, 0, nil, nil, res.Error
		}
		if res.RowsAffected > 0 {
			lockedSiteID = lockedSite.Id
		}
	}
	topUp, ext, err = lockAdtyTopUpTx(tx, tradeNo)
	if err != nil {
		return false, 0, nil, nil, err
	}
	if !IsAdtyPaymentProvider(topUp.PaymentProvider) || topUp.PaymentProvider != facts.Provider || ext.Provider != facts.Provider {
		return false, 0, nil, nil, ErrPaymentMethodMismatch
	}
	priorStatus := topUp.Status
	switch topUp.Status {
	case common.TopUpStatusSuccess:
		if facts.ActorRole > 0 || facts.DenyAdminTarget {
			if ext.TeamId > 0 {
				hasTeamTable, err := AdtyTableExists(tx, &AdtyTeam{})
				if err != nil {
					return false, 0, nil, nil, err
				}
				if hasTeamTable {
					var team AdtyTeam
					if err := lockForUpdate(tx).Select("id").Where("id = ?", ext.TeamId).Limit(1).Find(&team).Error; err != nil {
						return false, 0, nil, nil, err
					}
				}
			}
			var targetUser User
			if err := lockForUpdate(tx).Select("id", "role").First(&targetUser, topUp.UserId).Error; err != nil {
				return false, 0, nil, nil, err
			}
			if facts.Source == AdtyPaymentSourceManual && facts.OperatorId > 0 && facts.OperatorId == targetUser.Id {
				return false, 0, nil, nil, ErrUserQuotaPermission
			}
			if facts.ActorRole > 0 && facts.ActorRole != common.RoleRootUser && facts.ActorRole <= targetUser.Role {
				return false, 0, nil, nil, ErrUserQuotaPermission
			}
			if facts.DenyAdminTarget && targetUser.Role >= common.RoleAdminUser {
				return false, 0, nil, nil, ErrAdminTargetSessionRequired
			}
		}
		if adtyPaymentVoucherDiffers(ext, facts) {
			return false, 0, topUp, ext, ErrAdtyDuplicatePayment
		}
		err = appendAdtyPaymentEventTx(tx, ext, facts.Source, "replayed", facts.OperatorId)
		return true, 0, topUp, ext, err
	case common.TopUpStatusPending, common.TopUpStatusExpired, common.TopUpStatusFailed, TopUpStatusCanceled:
	case TopUpStatusReplaced:
		if !facts.AllowReplaced {
			return false, 0, nil, nil, ErrTopUpStatusInvalid
		}
	default:
		return false, 0, nil, nil, ErrTopUpStatusInvalid
	}
	now := common.GetTimestamp()
	if facts.Source != AdtyPaymentSourceManual {
		if topUp.Status == common.TopUpStatusExpired || AdtyTopupOrderIsExpired(ext, now) {
			return false, 0, nil, nil, ErrTopUpStatusInvalid
		}
		var reversals int64
		if err := tx.Model(&PaymentOrphanEvent{}).Where("provider = ? AND reference_id = ? AND status <> ? AND (event_id LIKE ? OR status IN ?)", ext.Provider, tradeNo, PaymentOrphanStatusDismissed, "reversal:%", []string{PaymentOrphanStatusNeverCredited, PaymentOrphanStatusRefunded}).Count(&reversals).Error; err != nil {
			return false, 0, nil, nil, err
		}
		if reversals > 0 {
			return false, 0, nil, nil, ErrPaymentOrphanNotCredit
		}
		if err := checkAdtyPaymentFacts(ext, facts); err != nil {
			return false, 0, nil, nil, err
		}
		if ext.Provider == PaymentProviderAdtyEpay {
			var channel AdtyEpayChannel
			if err := AdtyLockForUpdate(tx).First(&channel, ext.ChannelId).Error; err != nil {
				return false, 0, nil, nil, err
			}
			if channel.Status == AdtyEpayStatusRevoked {
				return false, 0, nil, nil, ErrAdtyEpayChannelRevoked
			}
		}
	}
	if ext.CreditQuota <= 0 || ext.CreditQuota > int64(common.MaxWalletQuota) {
		return false, 0, nil, nil, ErrInvalidTopUpQuota
	}
	credited = int(ext.CreditQuota)
	if ext.TeamId > 0 {
		if ext.BonusUSD.IsPositive() || !ext.BonusRate.IsZero() || int64(credited) != ext.FaceQuota() {
			return false, 0, nil, nil, errors.New("team top-up cannot include a gift")
		}
		if AdtyCreditTeamTopUpTx == nil {
			return false, 0, nil, nil, errors.New("team top-up credit is not configured")
		}
	}
	// Canonical lock order: AdtySite -> TopUp -> AdtyTopupOrder -> User.
	// AdtySite was already locked upfront when ext.SiteId > 0.
	if ext.IsOwnerSelfUse() {
		if !ext.ValidOwnerSelfUseCredit() || ext.SiteId <= 0 || ext.UserId != topUp.UserId || ext.SiteOwnerUserId != topUp.UserId {
			return false, 0, nil, nil, ErrInvalidTopUpQuota
		}
		site := lockedSite
		if lockedSiteID != ext.SiteId {
			if err := lockForUpdate(tx).First(&site, ext.SiteId).Error; err != nil {
				return false, 0, nil, nil, err
			}
		}
		if site.Status == AdtySiteStatusClosed || site.OwnerUserId != ext.SiteOwnerUserId {
			return false, 0, nil, nil, ErrAdtyOwnerTopupReview
		}
	}
	if ext.IsOwnerMargin() {
		if !ext.ValidOwnerMarginCredit() || ext.SiteId <= 0 || ext.UserId != topUp.UserId || ext.SiteOwnerUserId != topUp.UserId {
			return false, 0, nil, nil, ErrInvalidTopUpQuota
		}
		if AdtyCreditOwnerMarginTopUpTx == nil {
			return false, 0, nil, nil, errors.New("owner margin top-up credit is not configured")
		}
		site := lockedSite
		if lockedSiteID != ext.SiteId {
			if err := lockForUpdate(tx).First(&site, ext.SiteId).Error; err != nil {
				return false, 0, nil, nil, err
			}
		}
		if site.Status == AdtySiteStatusClosed || site.OwnerUserId != ext.SiteOwnerUserId {
			return false, 0, nil, nil, ErrAdtyOwnerTopupReview
		}
	}
	// Serialize personal-customer crediting on the user row before mutating TopUp.Status so concurrent
	// first-payment eligibility checks (e.g. site invite binding) never observe uncommitted status.
	var user User
	if ext.TeamId == 0 {
		if err := lockForUpdate(tx).First(&user, topUp.UserId).Error; err != nil {
			return false, 0, nil, nil, err
		}
	}
	if facts.ActorRole > 0 || facts.DenyAdminTarget {
		targetUser := user
		if ext.TeamId > 0 {
			if err := tx.Select("id", "role").First(&targetUser, topUp.UserId).Error; err != nil {
				return false, 0, nil, nil, err
			}
		}
		if facts.Source == AdtyPaymentSourceManual && facts.OperatorId > 0 && facts.OperatorId == targetUser.Id {
			return false, 0, nil, nil, ErrUserQuotaPermission
		}
		if facts.ActorRole > 0 && facts.ActorRole != common.RoleRootUser && facts.ActorRole <= targetUser.Role {
			return false, 0, nil, nil, ErrUserQuotaPermission
		}
		if facts.DenyAdminTarget && targetUser.Role >= common.RoleAdminUser {
			return false, 0, nil, nil, ErrAdminTargetSessionRequired
		}
	}
	if err := tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Updates(map[string]any{
		"status":        common.TopUpStatusSuccess,
		"complete_time": now,
	}).Error; err != nil {
		return false, 0, nil, nil, err
	}
	topUp.Status = common.TopUpStatusSuccess
	topUp.CompleteTime = now
	extUpdates := map[string]any{
		"paid_amount":   facts.PaidAmount,
		"paid_currency": facts.PaidCurrency,
		"paid_tx_hash":  strings.TrimSpace(facts.TxHash),
		"paid_source":   facts.Source,
	}
	backfillAddress := ""
	if strings.TrimSpace(ext.PayAddress) == "" && strings.TrimSpace(facts.PayAddress) != "" {
		backfillAddress = strings.TrimSpace(facts.PayAddress)
		extUpdates["pay_address"] = backfillAddress
	}
	backfillGatewayTradeID := ""
	if strings.TrimSpace(ext.GatewayTradeId) == "" && strings.TrimSpace(facts.GatewayTradeId) != "" {
		backfillGatewayTradeID = strings.TrimSpace(facts.GatewayTradeId)
		extUpdates["gateway_trade_id"] = backfillGatewayTradeID
	}
	if facts.Payload != "" {
		extUpdates["provider_payload"] = facts.Payload
	}
	if err := tx.Model(&AdtyTopupOrder{}).Where("id = ?", ext.Id).Updates(extUpdates).Error; err != nil {
		return false, 0, nil, nil, err
	}
	ext.PaidAmount = facts.PaidAmount
	ext.PaidCurrency = facts.PaidCurrency
	ext.PaidTxHash = strings.TrimSpace(facts.TxHash)
	ext.PaidSource = facts.Source
	if backfillAddress != "" {
		ext.PayAddress = backfillAddress
	}
	if backfillGatewayTradeID != "" {
		ext.GatewayTradeId = backfillGatewayTradeID
	}
	// 不在事务里调 ValidateTopUpQuotaCapacity：它读全局 DB，看不到事务里的改动。
	if ext.TeamId > 0 {
		ext.TeamPaymentEffectiveAt = now
		if facts.PaidTimeVerified && facts.PaidAt > 0 && facts.PaidAt <= now {
			ext.TeamPaymentEffectiveAt = facts.PaidAt
		}
		if err := AdtyCreditTeamTopUpTx(tx, topUp, ext, ext.FaceQuota()); err != nil {
			return false, 0, nil, nil, err
		}
		err = appendAdtyPaymentEventTx(tx, ext, facts.Source, "credited", facts.OperatorId)
		return false, credited, topUp, ext, err
	}
	if ext.IsOwnerMargin() {
		if err := AdtyCreditOwnerMarginTopUpTx(tx, topUp, ext); err != nil {
			return false, 0, nil, nil, err
		}
		err = appendAdtyPaymentEventTx(tx, ext, facts.Source, "credited", facts.OperatorId)
		return false, credited, topUp, ext, err
	}
	before, err := userWalletBalance(user.Quota, user.QuotaPending)
	if err != nil {
		return false, 0, nil, nil, err
	}
	faceQuota := ext.FaceQuota()
	bonusQuota := int64(credited) - faceQuota
	if bonusQuota < 0 {
		bonusQuota = 0
		faceQuota = int64(credited)
	}
	if AdtyPrepareTopUpGiftOnCreditTx != nil {
		granted, prepErr := AdtyPrepareTopUpGiftOnCreditTx(tx, ext, priorStatus, facts)
		if prepErr != nil {
			return false, 0, nil, nil, prepErr
		}
		if granted < 0 {
			granted = 0
		}
		if granted < bonusQuota {
			bonusQuota = granted
			credited = int(faceQuota + bonusQuota)
		}
	}
	if err := creditTopUpQuota(tx, topUp.UserId, credited, nil); err != nil {
		return false, 0, nil, nil, err
	}
	batchSiteID := ext.SiteId
	if batchSiteID > 0 && lockedSiteID == ext.SiteId && lockedSite.Status == AdtySiteStatusClosed {
		// R10-020: A late customer top-up settled after subsite close belongs to
		// the customer's migrated main-site wallet (site_id = 0), never the closed site.
		batchSiteID = 0
	}
	if err := CreateAdtyFundBatchesWithSiteTx(tx, topUp.UserId, AdtyFundBatchSiteID(batchSiteID), tradeNo, faceQuota, bonusQuota); err != nil {
		return false, 0, nil, nil, err
	}
	key := "topup:" + common.Sha1([]byte(tradeNo))
	if err := InsertAdtyLedgerTx(tx, &AdtyBalanceLedger{
		UserId: topUp.UserId, DeltaQuota: int64(credited), BalanceBefore: int64(before), BalanceAfter: int64(before) + int64(credited),
		Type: AdtyLedgerTypeTopUp, RefType: "topup", RefId: tradeNo, IdempotencyKey: &key,
	}); err != nil {
		return false, 0, nil, nil, err
	}
	if AdtyAfterTopUpCreditedTx != nil {
		if err := AdtyAfterTopUpCreditedTx(tx, topUp, ext); err != nil {
			return false, 0, nil, nil, err
		}
	}
	err = appendAdtyPaymentEventTx(tx, ext, facts.Source, "credited", facts.OperatorId)
	return false, credited, topUp, ext, err
}

// adtyPaymentVoucherDiffers is true when a completed order is notified again
// with a different payment voucher. An empty incoming hash is a replay of the
// same notice, not a second payment.
func adtyPaymentVoucherDiffers(ext *AdtyTopupOrder, facts AdtyPaymentFacts) bool {
	incoming := strings.TrimSpace(facts.TxHash)
	stored := strings.TrimSpace(ext.PaidTxHash)
	return incoming != "" && stored != "" && !strings.EqualFold(incoming, stored)
}

func recordDuplicatePaymentReview(tradeNo string, facts AdtyPaymentFacts, cause error) error {
	if DB == nil {
		return nil
	}
	if err := RecordPaymentOrphanEvent(&PaymentOrphanEvent{
		Provider:    facts.Provider,
		EventType:   "duplicate_payment",
		ReferenceID: tradeNo,
		SessionID:   strings.TrimSpace(facts.TxHash),
		Reason:      "a completed order received a different payment voucher",
		Error:       cause.Error(),
		Payload:     facts.Payload,
	}); err != nil {
		common.SysError(common.LogText("record duplicate payment review failed trade_no=%s: %s", tradeNo, err.Error()))
		return err
	}
	return nil
}

// checkAdtyPaymentFacts 核对回调或补查的金额：USDT 要求法币金额等于面额 × 分组充值倍率、
// 实付不少于应付、收款地址和 trade_id 与下单时一致；易支付要求人民币金额分毫不差且通道单号非空一致。
func checkAdtyPaymentFacts(ext *AdtyTopupOrder, facts AdtyPaymentFacts) error {
	switch ext.Provider {
	case PaymentProviderAdtyBEpusdt:
		ratio := ext.TopupGroupRatio
		if !ratio.IsPositive() {
			ratio = decimal.NewFromInt(1)
		}
		expectedFiat := ext.FaceUSD.Mul(ratio).Round(2)
		if !facts.FiatAmount.Equal(expectedFiat) {
			return fmt.Errorf("%w: fiat %s != %s", ErrPaymentAmountMismatch, facts.FiatAmount, expectedFiat)
		}
		if facts.PaidAmount.LessThan(ext.PayAmount) {
			return fmt.Errorf("%w: paid %s < %s", ErrPaymentAmountMismatch, facts.PaidAmount, ext.PayAmount)
		}
		payAddress := strings.TrimSpace(facts.PayAddress)
		if payAddress == "" {
			return fmt.Errorf("%w: missing address", ErrPaymentMethodMismatch)
		}
		if ext.PayAddress != "" && !strings.EqualFold(payAddress, strings.TrimSpace(ext.PayAddress)) {
			return fmt.Errorf("%w: address", ErrPaymentAmountMismatch)
		}
		gatewayTradeID := strings.TrimSpace(facts.GatewayTradeId)
		if gatewayTradeID == "" {
			return fmt.Errorf("%w: missing trade id", ErrPaymentMethodMismatch)
		}
		if ext.GatewayTradeId != "" && gatewayTradeID != strings.TrimSpace(ext.GatewayTradeId) {
			return fmt.Errorf("%w: trade id", ErrPaymentAmountMismatch)
		}
		if facts.Source == AdtyPaymentSourceCallback && strings.TrimSpace(facts.TxHash) == "" {
			return fmt.Errorf("%w: missing tx hash", ErrPaymentMethodMismatch)
		}
	case PaymentProviderAdtyEpay:
		gatewayTradeID := strings.TrimSpace(facts.GatewayTradeId)
		if gatewayTradeID == "" {
			return fmt.Errorf("%w: missing gateway trade id", ErrPaymentMethodMismatch)
		}
		if strings.TrimSpace(ext.GatewayTradeId) != "" && strings.TrimSpace(ext.GatewayTradeId) != gatewayTradeID {
			return fmt.Errorf("%w: gateway trade id mismatch", ErrPaymentMethodMismatch)
		}
		if !facts.PaidAmount.Equal(ext.PayAmount) {
			return fmt.Errorf("%w: paid %s != %s", ErrPaymentAmountMismatch, facts.PaidAmount, ext.PayAmount)
		}
	default:
		return ErrPaymentMethodMismatch
	}
	return nil
}

// CompleteAdtyTopUp 包一层事务入账，提交后同步额度缓存、写充值日志。
func CompleteAdtyTopUp(tradeNo string, facts AdtyPaymentFacts, callerIp string) (alreadyDone bool, err error) {
	var credited int
	var topUp *TopUp
	var ext *AdtyTopupOrder
	err = DB.Transaction(func(tx *gorm.DB) error {
		var txErr error
		alreadyDone, credited, topUp, ext, txErr = CompleteAdtyTopUpTx(tx, tradeNo, facts)
		return txErr
	})
	if errors.Is(err, ErrAdtyDuplicatePayment) {
		recordAdtyRejectedPayment(tradeNo, facts)
		if reviewErr := recordDuplicatePaymentReview(tradeNo, facts, err); reviewErr != nil {
			return false, reviewErr
		}
		return false, err
	}
	if err != nil {
		recordAdtyRejectedPayment(tradeNo, facts)
		return false, err
	}
	if alreadyDone {
		return true, nil
	}
	finishAdtyTopUpCredit(topUp, ext, credited, callerIp)
	return false, nil
}

// FinishAdtyTopUpCredit 是入账提交以后的收尾：同步缓存、写日志、通知钩子。补单在自己的事务里入账后也调它。
func FinishAdtyTopUpCredit(topUp *TopUp, ext *AdtyTopupOrder, credited int, callerIp string) {
	finishAdtyTopUpCredit(topUp, ext, credited, callerIp)
}

func finishAdtyTopUpCredit(topUp *TopUp, ext *AdtyTopupOrder, credited int, callerIp string) {
	syncCreditUserQuotaCache(topUp.UserId, credited, common.LogText("adty topup"))
	common.SysLog(common.LogText("adty top-up credited trade_no=%s user_id=%d quota=%d", topUp.TradeNo, topUp.UserId, credited))
	RecordTopupLog(topUp.UserId, adtyTopUpCreditedMessage(ext, credited), callerIp, topUp.PaymentMethod, topUp.PaymentProvider)
	if AdtyAfterTopUpCompleted != nil {
		AdtyAfterTopUpCompleted(topUp, ext)
	}
	if AdtyAfterTopUpCreditCommitted != nil {
		AdtyAfterTopUpCreditCommitted(topUp, ext, credited)
	}
}

// adtyTopUpCreditedMessage 是用户看到的入账说明，里面的数字必须等于实际到账：
// 站点保障金不够时加赠会缩水，差额记为待履约，而 ext.BonusUSD 仍是下单时冻结的
// 全额。直接报全额，说明就比用户余额多出一笔加赠（ISS-R4-0112）。
func adtyTopUpCreditedMessage(ext *AdtyTopupOrder, credited int) *common.Message {
	bonusQuota := int64(credited) - ext.FaceQuota()
	if bonusQuota < 0 {
		bonusQuota = 0
	}
	bonusUSD := ext.BonusUSD
	if int64(credited) < ext.CreditQuota {
		// 加赠被削减过：按真实到账倒算加赠，别再报冻结的全额。
		bonusUSD = decimal.NewFromInt(bonusQuota).Div(common.QuotaPerUnitDecimal())
	}
	return common.NewMessage("Top-up credited: {{face}} plus {{bonus}} bonus ({{quota}} credited in total), paid {{paid}} {{currency}}", map[string]any{
		"face":     "$" + ext.FaceUSD.StringFixed(2),
		"bonus":    "$" + bonusUSD.StringFixed(2),
		"paid":     ext.PaidAmount.String(),
		"currency": ext.PaidCurrency,
		"quota":    logger.FormatQuota(credited),
	})
}

// CancelAdtyTopUp 取消本人的 pending 订单。
func CancelAdtyTopUp(tradeNo string, userId int) (*AdtyTopupOrder, error) {
	return CancelAdtyTopUpAfterLock(tradeNo, userId, nil)
}

// ListUserPendingAdtyTradeNos returns the user's still-payable order numbers.
func ListUserPendingAdtyTradeNos(userId int, ownerSiteID ...int) ([]string, error) {
	siteID := 0
	business := ""
	if len(ownerSiteID) > 0 && ownerSiteID[0] > 0 {
		siteID = ownerSiteID[0]
		business = AdtyBusinessOwnerSelfUseTopup
	}
	return ListUserPendingAdtyTradeNosForBusiness(userId, siteID, business)
}

func ListUserPendingAdtyTradeNosForBusiness(userId, ownerSiteID int, business string) ([]string, error) {
	var tradeNos []string
	query := DB.Table("adty_topup_orders AS a").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.user_id = ? AND t.status = ?", userId, common.TopUpStatusPending)
	query = adtyPendingBusinessScope(query, ownerSiteID, business)
	err := query.Order("a.id ASC").Pluck("a.trade_no", &tradeNos).Error
	return tradeNos, err
}

// CountUserActivePendingAdtyTopUpsForBusinessTx counts unexpired pending orders
// for a user within the business scope using the caller's transaction.
func CountUserActivePendingAdtyTopUpsForBusinessTx(tx *gorm.DB, userID int, business string, siteID int, now int64) (int64, error) {
	if tx == nil {
		tx = DB
	}
	var count int64
	query := tx.Table("adty_topup_orders AS a").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.user_id = ? AND t.status = ? AND a.expire_at > ?", userID, common.TopUpStatusPending, now)
	query = adtyPendingBusinessScope(query, siteID, business)
	err := query.Count(&count).Error
	return count, err
}

// CountUserActivePendingAdtyTopUps counts unexpired pending orders for a user within the business scope.
func CountUserActivePendingAdtyTopUps(userId int, now int64, ownerSiteID int, business string) (int64, error) {
	return CountUserActivePendingAdtyTopUpsForBusinessTx(DB, userId, business, ownerSiteID, now)
}

// CountTeamActivePendingAdtyTopUpsTx counts unexpired pending orders for a team inside tx.
func CountTeamActivePendingAdtyTopUpsTx(tx *gorm.DB, teamID int64, now int64) (int64, error) {
	if tx == nil {
		tx = DB
	}
	var count int64
	if err := tx.Table("adty_topup_orders AS a").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.team_id = ? AND t.status = ? AND a.expire_at > ?", teamID, common.TopUpStatusPending, now).
		Count(&count).Error; err != nil {
		return 0, err
	}
	var legacy []AdtyTopupOrder
	if err := tx.Table("adty_topup_orders AS a").Select("a.provider, a.created_at, a.expire_at").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.team_id = ? AND t.status = ? AND a.expire_at = 0", teamID, common.TopUpStatusPending).
		Scan(&legacy).Error; err != nil {
		return 0, err
	}
	for i := range legacy {
		if !AdtyTopupOrderIsExpired(&legacy[i], now) {
			count++
		}
	}
	return count, nil
}

// ListTeamActivePendingAdtyTopUps returns unexpired pending orders for a team, newest first.
func ListTeamActivePendingAdtyTopUps(teamID int64, now int64) ([]AdtyTopupOrder, error) {
	var exts []AdtyTopupOrder
	err := DB.Table("adty_topup_orders AS a").Select("a.*").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.team_id = ? AND t.status = ? AND (a.expire_at = 0 OR a.expire_at > ?)", teamID, common.TopUpStatusPending, now).
		Order("a.id DESC").Scan(&exts).Error
	if err != nil {
		return nil, err
	}
	active := exts[:0]
	for i := range exts {
		if !AdtyTopupOrderIsExpired(&exts[i], now) {
			active = append(active, exts[i])
		}
	}
	return active, nil
}

// ListUserActivePendingAdtyTopUpsForBusiness returns unexpired pending orders (newest first)
// for a user within the business scope so checkout can reuse matching orders without replacing others.
func ListUserActivePendingAdtyTopUpsForBusiness(userId int, now int64, ownerSiteID int, business string) ([]AdtyTopupOrder, error) {
	var exts []AdtyTopupOrder
	query := DB.Table("adty_topup_orders AS a").Select("a.*").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.user_id = ? AND t.status = ? AND a.expire_at > ?", userId, common.TopUpStatusPending, now)
	query = adtyPendingBusinessScope(query, ownerSiteID, business)
	err := query.Order("a.id DESC").Scan(&exts).Error
	return exts, err
}

// ListUserActivePendingAdtyTopUpViewsForBusiness returns up to MaxActivePendingAdtyTopUps
// unexpired pending order views (newest first) for a user within the business scope.
func ListUserActivePendingAdtyTopUpViewsForBusiness(userId int, now int64, ownerSiteID int, business string) ([]AdtyTopUpView, error) {
	var exts []AdtyTopupOrder
	query := DB.Table("adty_topup_orders AS a").Select("a.*").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.user_id = ? AND t.status = ? AND a.expire_at > ?", userId, common.TopUpStatusPending, now)
	query = adtyPendingBusinessScope(query, ownerSiteID, business)
	if err := query.Order("a.id DESC").Limit(MaxActivePendingAdtyTopUps).Scan(&exts).Error; err != nil {
		return nil, err
	}
	if len(exts) == 0 {
		return []AdtyTopUpView{}, nil
	}
	tradeNos := make([]string, 0, len(exts))
	for i := range exts {
		tradeNos = append(tradeNos, exts[i].TradeNo)
	}
	var topUps []TopUp
	if err := DB.Where("trade_no IN ? AND user_id = ?", tradeNos, userId).Find(&topUps).Error; err != nil {
		return nil, err
	}
	byTradeNo := make(map[string]TopUp, len(topUps))
	for _, topUp := range topUps {
		byTradeNo[topUp.TradeNo] = topUp
	}
	views := make([]AdtyTopUpView, 0, len(exts))
	for i := range exts {
		topUp, ok := byTradeNo[exts[i].TradeNo]
		if !ok {
			continue
		}
		extCopy := exts[i]
		views = append(views, AdtyTopUpView{TopUp: topUp, Ext: &extCopy})
	}
	return views, nil
}

func adtyPendingBusinessScope(query *gorm.DB, ownerSiteID int, business string) *gorm.DB {
	if ownerSiteID > 0 {
		if business == "" {
			business = AdtyBusinessOwnerSelfUseTopup
		}
		return query.Where("a.business = ? AND a.site_id = ?", business, ownerSiteID)
	}
	return query.Where("COALESCE(a.team_id, 0) = 0 AND COALESCE(a.business, '') NOT IN ?", []string{AdtyBusinessOwnerSelfUseTopup, AdtyBusinessOwnerMarginTopup})
}

// ReplaceAdtyTopUpAfterLock freezes a pending order the user is abandoning by
// starting another payment. A later success callback is reviewed instead of
// credited, unlike a user-canceled order that may still settle under PAY-06.
// External payment-provider confirmation runs outside the DB lock transaction,
// followed by a short CAS lock transaction to commit the terminal state.
func ReplaceAdtyTopUpAfterLock(tradeNo string, userId int, confirm func(*AdtyTopupOrder) error) (*AdtyTopupOrder, error) {
	return transitionPendingAdtyTopUpWithConfirm(tradeNo, userId, TopUpStatusReplaced, confirm)
}

func transitionPendingAdtyTopUpWithConfirm(tradeNo string, userId int, targetStatus string, confirm func(*AdtyTopupOrder) error) (*AdtyTopupOrder, error) {
	var topUp TopUp
	if err := DB.Where("trade_no = ?", tradeNo).First(&topUp).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTopUpNotFound
		}
		return nil, err
	}
	if topUp.UserId != userId {
		return nil, ErrTopUpNotFound
	}
	if topUp.Status != common.TopUpStatusPending {
		return nil, ErrAdtyTopUpNotCancel
	}
	var snapshot AdtyTopupOrder
	if err := DB.Where("trade_no = ?", tradeNo).First(&snapshot).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTopUpNotFound
		}
		return nil, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		if confirm != nil {
			if err := confirm(&snapshot); err != nil {
				return nil, err
			}
		}
		var ext *AdtyTopupOrder
		var retrySnapshot *AdtyTopupOrder
		err := DB.Transaction(func(tx *gorm.DB) error {
			lockedTop, locked, err := lockAdtyTopUpTx(tx, tradeNo)
			if err != nil {
				return err
			}
			if lockedTop.UserId != userId {
				return ErrTopUpNotFound
			}
			if lockedTop.Status != common.TopUpStatusPending {
				return ErrAdtyTopUpNotCancel
			}
			// Re-verify gateway_trade_id under row lock so a concurrent order creation
			// that populated a remote BEpusdt trade ID after our unlocked snapshot cannot
			// skip remote cancellation.
			if confirm != nil && locked.GatewayTradeId != snapshot.GatewayTradeId {
				copied := *locked
				retrySnapshot = &copied
				return nil
			}
			ext = locked
			if AdtyReleaseTopUpReserveTx != nil {
				if err := AdtyReleaseTopUpReserveTx(tx, locked); err != nil {
					return err
				}
			}
			return tx.Model(&TopUp{}).Where("id = ? AND status = ?", lockedTop.Id, common.TopUpStatusPending).Update("status", targetStatus).Error
		})
		if err != nil {
			return nil, err
		}
		if retrySnapshot != nil {
			snapshot = *retrySnapshot
			continue
		}
		return ext, nil
	}
	return nil, ErrAdtyTopUpNotCancel
}

// UpdatePendingAdtyTopupOrderCheckout atomically persists gateway checkout fields
// only while the top-up order is still pending. Returns updated=false if the order
// was concurrently canceled, replaced, failed, or paid before checkout writeback.
func UpdatePendingAdtyTopupOrderCheckout(tradeNo string, money *float64, fields map[string]any) (bool, error) {
	updated := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		lockedTop, lockedExt, err := lockAdtyTopUpTx(tx, tradeNo)
		if err != nil {
			return err
		}
		if lockedTop.Status != common.TopUpStatusPending {
			return nil
		}
		if money != nil {
			if err := tx.Model(&TopUp{}).Where("id = ?", lockedTop.Id).Update("money", *money).Error; err != nil {
				return err
			}
		}
		if len(fields) > 0 {
			if err := tx.Model(&AdtyTopupOrder{}).Where("id = ?", lockedExt.Id).Updates(fields).Error; err != nil {
				return err
			}
		}
		updated = true
		return nil
	})
	return updated, err
}

// FailPendingAdtyTopUp atomically marks a pending ADTY top-up order as failed
// and releases any site gift guarantee held on it (R1-003 / G.4).
func FailPendingAdtyTopUp(tradeNo, expectedPaymentProvider string) error {
	if strings.TrimSpace(tradeNo) == "" {
		return errors.New("payment order number not provided")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		topUp, locked, err := lockAdtyTopUpTx(tx, tradeNo)
		if err != nil {
			if !errors.Is(err, ErrTopUpNotFound) || topUp == nil {
				return err
			}
		}
		if expectedPaymentProvider != "" && topUp.PaymentProvider != expectedPaymentProvider {
			return ErrPaymentMethodMismatch
		}
		if topUp.Status != common.TopUpStatusPending {
			return ErrTopUpStatusInvalid
		}
		if AdtyReleaseTopUpReserveTx != nil && locked != nil {
			if err := AdtyReleaseTopUpReserveTx(tx, locked); err != nil {
				return err
			}
		}
		return tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("status", common.TopUpStatusFailed).Error
	})
}

// CancelAdtyTopUpAfterLock 先校验待支付订单并在锁外询问支付商，随后短事务行锁 CAS 落终态。
// confirm 返回错误时本地状态不变。订单已经不是 pending 时不会调用 confirm。
func CancelAdtyTopUpAfterLock(tradeNo string, userId int, confirm func(*AdtyTopupOrder) error) (*AdtyTopupOrder, error) {
	return transitionPendingAdtyTopUpWithConfirm(tradeNo, userId, TopUpStatusCanceled, confirm)
}

// ExpiredAdtyTopUp 是被过期任务改成 expired 的订单（5.3 按通道计数要用）。
type ExpiredAdtyTopUp struct {
	TradeNo   string
	Provider  string
	ChannelId int
}

// ExpireAdtyTopUps 把到期的 pending 订单改成 expired，并在同一事务里释放赠金冻结。
func ExpireAdtyTopUps(now int64, limit int) ([]ExpiredAdtyTopUp, error) {
	expired, _, _, _, err := ExpireAdtyTopUpsAfter(now, 0, 0, limit)
	return expired, err
}

// ExpireAdtyTopUpsAfter scans expired pending orders using a (expire_at, id) keyset
// cursor so unconfirmable head-of-line orders never starve newer orders (R2-040).
func ExpireAdtyTopUpsAfter(now, cursorExpireAt, cursorID int64, limit int) ([]ExpiredAdtyTopUp, int, int64, int64, error) {
	if limit <= 0 {
		limit = 200
	}
	var candidates []struct {
		Id       int64
		TradeNo  string
		ExpireAt int64
	}
	q := DB.Table("adty_topup_orders AS a").Select("a.id, a.trade_no, a.expire_at").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("t.status = ? AND a.expire_at > 0 AND a.expire_at < ?", common.TopUpStatusPending, now)
	if cursorExpireAt > 0 || cursorID > 0 {
		q = q.Where("(a.expire_at > ? OR (a.expire_at = ? AND a.id > ?))", cursorExpireAt, cursorExpireAt, cursorID)
	}
	err := q.Order("a.expire_at ASC, a.id ASC").Limit(limit).Scan(&candidates).Error
	if err != nil || len(candidates) == 0 {
		return nil, 0, cursorExpireAt, cursorID, err
	}
	last := candidates[len(candidates)-1]
	out := make([]ExpiredAdtyTopUp, 0, len(candidates))
	var firstErr error
	for _, candidate := range candidates {
		var expired *ExpiredAdtyTopUp
		txErr := DB.Transaction(func(tx *gorm.DB) error {
			topUp, locked, err := lockAdtyTopUpTx(tx, candidate.TradeNo)
			if err != nil {
				return err
			}
			if topUp.Status != common.TopUpStatusPending || locked.ExpireAt <= 0 || locked.ExpireAt >= now {
				return nil
			}
			if AdtyBeforeExpireReleaseTx != nil {
				allow, err := AdtyBeforeExpireReleaseTx(tx, topUp, locked, now)
				if err != nil {
					return err
				}
				if !allow {
					return nil
				}
			}
			if AdtyReleaseTopUpReserveTx != nil {
				if err := AdtyReleaseTopUpReserveTx(tx, locked); err != nil {
					return err
				}
			}
			if err := tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("status", common.TopUpStatusExpired).Error; err != nil {
				return err
			}
			expired = &ExpiredAdtyTopUp{TradeNo: locked.TradeNo, Provider: locked.Provider, ChannelId: locked.ChannelId}
			return nil
		})
		if txErr != nil {
			common.SysError(common.LogText("expire adty topup failed trade_no=%s: %s", candidate.TradeNo, txErr.Error()))
			if firstErr == nil {
				firstErr = txErr
			}
			continue
		}
		if expired != nil {
			out = append(out, *expired)
		}
	}
	return out, len(candidates), last.ExpireAt, last.Id, firstErr
}

// AdtyTopUpView 是用户和后台看到的一笔订单：top_ups 加扩展行。
type AdtyTopUpView struct {
	TopUp
	Ext *AdtyTopupOrder `json:"ext"`
}

// GetUserAdtyTopUp 取本人的一笔订单；别人的订单返回 ErrTopUpNotFound。
func GetUserAdtyTopUp(tradeNo string, userId int) (*AdtyTopUpView, error) {
	var topUps []TopUp
	if err := DB.Where("trade_no = ? AND user_id = ?", tradeNo, userId).Limit(1).Find(&topUps).Error; err != nil {
		return nil, err
	}
	if len(topUps) == 0 {
		return nil, ErrTopUpNotFound
	}
	ext, err := GetAdtyTopupOrder(tradeNo)
	if err != nil {
		return nil, err
	}
	if ext == nil {
		return nil, ErrTopUpNotFound
	}
	return &AdtyTopUpView{TopUp: topUps[0], Ext: ext}, nil
}

// GetUserPendingAdtyTopUp 返回本人最新的一笔还没过期的 pending 订单，没有时为 nil。
func GetUserPendingAdtyTopUp(userId int, now int64, ownerSiteID ...int) (*AdtyTopUpView, error) {
	siteID := 0
	business := ""
	if len(ownerSiteID) > 0 && ownerSiteID[0] > 0 {
		siteID = ownerSiteID[0]
		business = AdtyBusinessOwnerSelfUseTopup
	}
	return GetUserPendingAdtyTopUpForBusiness(userId, now, siteID, business)
}

func GetUserPendingAdtyTopUpForBusiness(userId int, now int64, ownerSiteID int, business string) (*AdtyTopUpView, error) {
	var exts []AdtyTopupOrder
	query := DB.Table("adty_topup_orders AS a").Select("a.*").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("a.user_id = ? AND t.status = ? AND a.expire_at > ?", userId, common.TopUpStatusPending, now)
	query = adtyPendingBusinessScope(query, ownerSiteID, business)
	err := query.Order("a.id DESC").Limit(1).Scan(&exts).Error
	if err != nil || len(exts) == 0 {
		return nil, err
	}
	return GetUserAdtyTopUp(exts[0].TradeNo, userId)
}

// ListUserAdtyTopUps 分页列出本人的二开订单。
func ListUserAdtyTopUps(userId int, pageInfo *common.PageInfo) ([]AdtyTopUpView, int64, error) {
	query := DB.Model(&TopUp{}).Where("user_id = ? AND payment_provider IN ?", userId, []string{
		PaymentProviderAdtyBEpusdt, PaymentProviderAdtyEpay, AdtyVoucherProvider,
	})
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var topUps []TopUp
	if err := query.Order("id DESC").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topUps).Error; err != nil {
		return nil, 0, err
	}
	tradeNos := make([]string, 0, len(topUps))
	for _, topUp := range topUps {
		tradeNos = append(tradeNos, topUp.TradeNo)
	}
	byTradeNo := map[string]*AdtyTopupOrder{}
	if len(tradeNos) > 0 {
		var exts []AdtyTopupOrder
		if err := DB.Where("trade_no IN ?", tradeNos).Find(&exts).Error; err != nil {
			return nil, 0, err
		}
		for i := range exts {
			byTradeNo[exts[i].TradeNo] = &exts[i]
		}
	}
	out := make([]AdtyTopUpView, 0, len(topUps))
	for _, topUp := range topUps {
		out = append(out, AdtyTopUpView{TopUp: topUp, Ext: byTradeNo[topUp.TradeNo]})
	}
	return out, total, nil
}

// AdtyUserTopUpListFilter holds SQL-level filters for a user's top-up history.
type AdtyUserTopUpListFilter struct {
	OwnerSiteID    int
	Business       string
	Status         string
	Method         string
	PaymentScene   string
	TradeNo        string
	Keyword        string
	StartTimestamp int64
	EndTimestamp   int64
	Offset         int
	Limit          int
}

func escapeAdtySQLLikeRaw(raw string) string {
	r := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
	return r.Replace(raw)
}

func escapeAdtySQLLike(raw string) string {
	return escapeAdtySQLLikeRaw(strings.ToLower(strings.TrimSpace(raw)))
}

// ListUserAdtyTopUpsFiltered returns paginated user top-up orders with all
// business, status, method, scene, trade_no, keyword, and timestamp filters applied in SQL.
func ListUserAdtyTopUpsFiltered(userID int, filter AdtyUserTopUpListFilter) ([]AdtyTopUpView, int64, error) {
	if filter.OwnerSiteID < 0 {
		return []AdtyTopUpView{}, 0, nil
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = common.ItemsPerPage
	}
	if limit > 100 {
		limit = 100
	}
	offset := max(filter.Offset, 0)

	base := DB.Table("top_ups AS t").
		Joins("LEFT JOIN adty_topup_orders AS a ON a.trade_no = t.trade_no").
		Where("t.user_id = ? AND t.payment_provider IN ?", userID, []string{
			PaymentProviderAdtyBEpusdt, PaymentProviderAdtyEpay, AdtyVoucherProvider,
		})

	if filter.OwnerSiteID > 0 {
		base = base.Where("a.site_id = ?", filter.OwnerSiteID)
	}
	business := strings.TrimSpace(filter.Business)
	if !strings.EqualFold(business, "all") && business != "" {
		switch business {
		case AdtyBusinessWalletTopup:
			base = base.Where(
				"COALESCE(a.team_id, 0) = 0 AND (a.trade_no IS NULL OR (COALESCE(a.business, '') IN ('', ?) AND NOT (COALESCE(a.provider, '') = ? AND COALESCE(a.method, '') = ?)))",
				AdtyBusinessWalletTopup, AdtyVoucherProvider, AdtyVoucherPurposeSiteMargin,
			)
		case AdtyBusinessOwnerMarginTopup:
			base = base.Where(
				"(a.business = ? OR (a.provider = ? AND a.method = ?))",
				AdtyBusinessOwnerMarginTopup, AdtyVoucherProvider, AdtyVoucherPurposeSiteMargin,
			)
		case AdtyBusinessTeamTopup:
			base = base.Where("(a.business = ? OR COALESCE(a.team_id, 0) > 0)", AdtyBusinessTeamTopup)
		default:
			base = base.Where("a.business = ?", business)
		}
	}
	if status := strings.ToLower(strings.TrimSpace(filter.Status)); status != "" && status != "all" {
		if status == "cancelled" {
			status = TopUpStatusCanceled
		}
		now := time.Now().Unix()
		switch status {
		case common.TopUpStatusPending:
			base = base.Where("LOWER(t.status) = ? AND (a.trade_no IS NULL OR a.expire_at = 0 OR a.expire_at > ?)", common.TopUpStatusPending, now)
		case common.TopUpStatusExpired:
			base = base.Where("(LOWER(t.status) = ? OR (LOWER(t.status) = ? AND a.expire_at > 0 AND a.expire_at <= ?))", common.TopUpStatusExpired, common.TopUpStatusPending, now)
		default:
			base = base.Where("LOWER(t.status) = ?", status)
		}
	}
	if method := strings.ToLower(strings.TrimSpace(filter.Method)); method != "" && method != "all" {
		if method == "usdt" {
			base = base.Where(
				"(LOWER(t.payment_method) = 'usdt' OR LOWER(t.payment_method) LIKE 'usdt.%' OR LOWER(COALESCE(a.method, '')) = 'usdt' OR LOWER(COALESCE(a.method, '')) LIKE 'usdt.%' OR LOWER(t.payment_provider) = ?)",
				PaymentProviderAdtyBEpusdt,
			)
		} else {
			base = base.Where(
				"(LOWER(t.payment_method) = ? OR LOWER(COALESCE(a.method, '')) = ? OR LOWER(COALESCE(a.method_label, '')) = ?)",
				method, method, method,
			)
		}
	}
	if scene := strings.ToLower(strings.TrimSpace(filter.PaymentScene)); scene != "" && scene != "all" {
		base = base.Where(
			"(LOWER(COALESCE(a.payment_scene, '')) = ? OR LOWER(COALESCE(a.payment_scene_name, '')) = ?)",
			scene, scene,
		)
	}
	if tradeNo := strings.TrimSpace(filter.TradeNo); tradeNo != "" {
		like := "%" + escapeAdtySQLLike(tradeNo) + "%"
		base = base.Where("LOWER(t.trade_no) LIKE ? ESCAPE '!'", like)
	}
	if keyword := strings.TrimSpace(filter.Keyword); keyword != "" {
		like := "%" + escapeAdtySQLLike(keyword) + "%"
		base = base.Where(
			"(LOWER(t.trade_no) LIKE ? ESCAPE '!' OR LOWER(t.payment_method) LIKE ? ESCAPE '!' OR LOWER(t.payment_provider) LIKE ? ESCAPE '!' OR LOWER(t.status) LIKE ? ESCAPE '!' OR LOWER(COALESCE(a.method, '')) LIKE ? ESCAPE '!' OR LOWER(COALESCE(a.method_label, '')) LIKE ? ESCAPE '!' OR LOWER(COALESCE(a.payment_scene, '')) LIKE ? ESCAPE '!' OR LOWER(COALESCE(a.payment_scene_name, '')) LIKE ? ESCAPE '!' OR LOWER(COALESCE(a.gateway_trade_id, '')) LIKE ? ESCAPE '!')",
			like, like, like, like, like, like, like, like, like,
		)
	}
	if filter.StartTimestamp > 0 {
		base = base.Where("t.create_time >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		base = base.Where("t.create_time <= ?", filter.EndTimestamp)
	}

	var total int64
	if err := base.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []AdtyTopUpView{}, 0, nil
	}
	var topUps []TopUp
	if err := base.Session(&gorm.Session{}).Select("t.*").Order("t.id DESC").Limit(limit).Offset(offset).Scan(&topUps).Error; err != nil {
		return nil, 0, err
	}
	tradeNos := make([]string, 0, len(topUps))
	for _, topUp := range topUps {
		tradeNos = append(tradeNos, topUp.TradeNo)
	}
	byTradeNo := map[string]*AdtyTopupOrder{}
	if len(tradeNos) > 0 {
		var exts []AdtyTopupOrder
		if err := DB.Where("trade_no IN ?", tradeNos).Find(&exts).Error; err != nil {
			return nil, 0, err
		}
		for i := range exts {
			byTradeNo[exts[i].TradeNo] = &exts[i]
		}
	}
	out := make([]AdtyTopUpView, 0, len(topUps))
	for _, topUp := range topUps {
		out = append(out, AdtyTopUpView{TopUp: topUp, Ext: byTradeNo[topUp.TradeNo]})
	}
	return out, total, nil
}
