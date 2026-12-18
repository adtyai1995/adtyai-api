package model

import (
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// AdtyEpaySubmitForm carries structured POST form parameters for Rainbow Epay v2
// RSA /api/pay/submit checkouts so the browser submits an HTTP POST form instead
// of a GET navigation that gateways reject.
type AdtyEpaySubmitForm struct {
	Action string            `json:"action"`
	Method string            `json:"method"`
	Fields map[string]string `json:"fields"`
}

// Supported providers share frozen order facts and the ADTY settlement ledger.
const (
	AdtyBusinessTeamTopup        = "team_topup"
	AdtyBusinessWalletTopup      = "wallet_topup"
	AdtyBusinessOwnerMarginTopup = "owner_margin_topup"
	PaymentProviderAdtyBEpusdt   = "bepusdt"
	PaymentProviderAdtyEpay      = "adty_epay"

	TopUpStatusCanceled = "canceled"
	TopUpStatusRefunded = "refunded"
	TopUpStatusReplaced = "replaced"

	AdtyPaymentSourceCallback = "callback"
	AdtyPaymentSourceQuery    = "query"
	AdtyPaymentSourceManual   = "manual"
)

// IsAdtyPaymentProvider 说明这是不是现行支持的外部支付商。
func IsAdtyPaymentProvider(provider string) bool {
	switch provider {
	case PaymentProviderAdtyBEpusdt, PaymentProviderAdtyEpay:
		return true
	}
	return false
}

// PaymentOrder 是合并原 top_ups 与 adty_topup_orders 后的单一权威支付订单表。
// Status/CompleteTime 标记为 json:"-"，由 PaymentOrderView 在顶层统一投影输出
// （同时在视图层由 FaceUSD/PayAmount/CreatedAt 计算 Amount/Money/MoneyExact/CreateTime），
// 确保对外 HTTP JSON 契约与前端 100% 一致且数据库无冗余投影列（C2-P1-05）。
type PaymentOrder struct {
	Id                     int64                                `json:"id"`
	TradeNo                string                               `json:"trade_no" gorm:"uniqueIndex;type:varchar(64);not null"`
	UserId                 int                                  `json:"user_id" gorm:"not null"`
	Status                 string                               `json:"-" gorm:"type:varchar(32);not null;default:''"`
	Business               string                               `json:"business" gorm:"type:varchar(32);not null;default:'wallet_topup'"`
	Provider               string                               `json:"provider" gorm:"type:varchar(50);not null;default:''"`
	Method                 string                               `json:"method" gorm:"type:varchar(50);not null;default:''"`
	CompleteTime           int64                                `json:"-" gorm:"index;not null;default:0"`
	CheckoutStage          string                               `json:"checkout_stage,omitempty" gorm:"type:varchar(16);not null;default:''"`
	CheckoutGateway        string                               `json:"-" gorm:"type:text"`
	PaymentScene           string                               `json:"payment_scene" gorm:"type:varchar(64)"`
	PaymentSceneName       string                               `json:"payment_scene_name" gorm:"type:varchar(480)"`
	PaymentSceneVersion    int64                                `json:"payment_scene_version"`
	PaymentSceneSnapshot   string                               `json:"-" gorm:"type:text"`
	BonusMethod            string                               `json:"bonus_method" gorm:"type:varchar(16)"`
	GiftReserveSource      string                               `json:"-" gorm:"type:varchar(32)"`
	GiftReserveEarning     decimal.Decimal                      `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	GiftReserveMargin      decimal.Decimal                      `json:"-" gorm:"type:decimal(20,8);not null;default:0"`
	GiftFulfillmentStatus  string                               `json:"gift_fulfillment_status" gorm:"type:varchar(32)"`
	FaceUSD                decimal.Decimal                      `json:"face_usd" gorm:"column:face_usd;type:decimal(20,8);not null;default:0"`
	BonusRate              decimal.Decimal                      `json:"bonus_rate" gorm:"type:decimal(20,8);not null;default:0"`
	BonusUSD               decimal.Decimal                      `json:"bonus_usd" gorm:"column:bonus_usd;type:decimal(20,8);not null;default:0"`
	CreditQuota            int64                                `json:"credit_quota"`
	PayAmount              decimal.Decimal                      `json:"pay_amount" gorm:"type:decimal(20,8);not null;default:0"`
	PayCurrency            string                               `json:"pay_currency" gorm:"type:varchar(16)"`
	PriceSnapshot          decimal.Decimal                      `json:"price_snapshot" gorm:"type:decimal(20,8);not null;default:0"`
	TopupGroupRatio              decimal.Decimal                      `json:"topup_group_ratio" gorm:"type:decimal(20,8);not null;default:1"`
	TeamPaymentEffectiveAt       int64                                `json:"-" gorm:"-"`
	OwnerMarginTierChanged       bool                                 `json:"-" gorm:"-"`
	OwnerMarginCostFactorChanged bool                                 `json:"-" gorm:"-"`
	ExpireAt               int64                                `json:"expire_at" gorm:"index"`
	GatewayTradeId         string                               `json:"gateway_trade_id" gorm:"type:varchar(128)"`
	PayAddress             string                               `json:"pay_address" gorm:"type:varchar(128)"`
	PayURL                 string                               `json:"pay_url" gorm:"column:pay_url;type:text"`
	SubmitForm             *AdtyEpaySubmitForm                  `json:"submit_form,omitempty" gorm:"-"`
	QRCode                 string                               `json:"qr_code" gorm:"column:qr_code;type:text"`
	URLScheme              string                               `json:"url_scheme" gorm:"column:url_scheme;type:text"`
	ChannelId              int                                  `json:"channel_id" gorm:"index"`
	ChannelName            string                               `json:"channel_name" gorm:"type:varchar(128);not null;default:''"` // 下单时通道名称（快照），通道改名或删除后历史订单保留原名
	ChannelConfigVersion   int64                                `json:"-" gorm:"not null;default:0"`                               // 下单时通道配置版本，凭据/网关变更后阻止复用旧待支付单
	MethodLabel            string                               `json:"method_label" gorm:"type:varchar(64);not null;default:''"`  // 下单时通道方式的显示名称（快照）
	UnpaidCounted          bool                                 `json:"-"`
	PaidAmount             decimal.Decimal                      `json:"paid_amount" gorm:"type:decimal(20,8);not null;default:0"`
	PaidCurrency           string                               `json:"paid_currency" gorm:"type:varchar(16)"`
	PaidTxHash             string                               `json:"paid_tx_hash" gorm:"type:varchar(255)"`
	PaidSource             string                               `json:"paid_source" gorm:"type:varchar(16)"`
	ReferralAffiliateId    int                                  `json:"-" gorm:"index"`
	ReferralRate           decimal.Decimal                      `json:"-" gorm:"type:decimal(10,4);not null;default:0"`
	TeamId                 int64                                `json:"team_id" gorm:"not null;default:0"` // 团队充值；0 表示个人订单
	SiteId                 int                                  `json:"-"`                                 // 下单时客户所属的分站（P11）；加赠由这个站的站长出
	SiteOwnerUserId        int                                  `json:"-" gorm:"not null;default:0"`
	LastQueryAt            int64                                `json:"-"`
	RefundedAt             int64                                `json:"-"`
	RefundReason           string                               `json:"-" gorm:"type:text"`
	RefundQuota            int64                                `json:"-" gorm:"not null;default:0"`                    // 退款时退的本金额度 P（赠金不退）
	RefundAmount           decimal.Decimal                      `json:"-" gorm:"type:decimal(20,8);not null;default:0"` // 退款时应退的金额，支付币种，线下退
	RefundProof            string                               `json:"-" gorm:"type:varchar(255)"`
	ProviderMerchantId     string                               `json:"-" gorm:"type:varchar(255)"`
	PaymentEvents          AdtyJSONSlice[AdtyOrderPaymentEvent] `json:"-" gorm:"column:payment_events"`
	CreatedAt              int64                                `json:"created_at" gorm:"autoCreateTime;index"`
	UpdatedAt              int64                                `json:"updated_at" gorm:"autoUpdateTime"`
	// RefundDeductedQuota、RefundBonusQuota 是这次退款扣回的 R 和订单赠金 G，只在退款钩子里用，不入库。
	RefundDeductedQuota int64 `json:"-" gorm:"-"`
	RefundBonusQuota    int64 `json:"-" gorm:"-"`
	// MaxActivePending enforces the active unexpired pending cap atomically inside
	// CreateAdtyTopUpWithPolicy when positive; never persisted.
	MaxActivePending int `json:"-" gorm:"-"`
	// MaxActiveBonusPending enforces the active unexpired bonus-order pending cap
	// atomically inside CreateAdtyTopUpWithPolicy when positive (GAP-P1-19 #2).
	MaxActiveBonusPending int `json:"-" gorm:"-"`
	// EnforceQuoteSnapshot instructs CreateAdtyPaymentOrder to reject creation if
	// transactional bonus/pricing recalculation differs from the pre-tx quote snapshot (C-P2-08).
	EnforceQuoteSnapshot bool `json:"-" gorm:"-"`
}

func (PaymentOrder) TableName() string {
	return "payment_orders"
}

func (order *PaymentOrder) BeforeCreate(_ *gorm.DB) error {
	if order.CreatedAt == 0 {
		order.CreatedAt = time.Now().Unix()
	}
	return nil
}

func (order *PaymentOrder) IsOwnerMargin() bool {
	return order != nil && order.Business == AdtyBusinessOwnerMarginTopup
}

func (order *PaymentOrder) IsOwnerBusiness() bool {
	return order.IsOwnerMargin()
}

func (order *PaymentOrder) IsTeamTopup() bool {
	return order != nil && (order.TeamId > 0 || order.Business == AdtyBusinessTeamTopup)
}

func (order *PaymentOrder) ValidOwnerMarginCredit() bool {
	return order.IsOwnerMargin() && order.TeamId == 0 && order.FaceUSD.IsPositive() &&
		order.CreditQuota > 0 && order.CreditQuota <= int64(common.MaxWalletQuota) &&
		order.TopupGroupRatio.Equal(decimal.NewFromInt(1)) && order.BonusUSD.IsZero() && order.BonusRate.IsZero() &&
		order.FaceUSD.Mul(common.QuotaPerUnitDecimal()).Equal(decimal.NewFromInt(order.CreditQuota)) &&
		order.ReferralAffiliateId == 0 && order.ReferralRate.IsZero()
}

// PaymentOrderView 是用户和后台看到的单笔支付订单 JSON 视图（100% 兼容原顶层 + ext 结构）。
type PaymentOrderView struct {
	Confirming bool `json:"confirming,omitempty"`

	Id              int64           `json:"id"`
	UserId          int             `json:"user_id"`
	Amount          int64           `json:"amount"`
	Money           float64         `json:"money"`
	MoneyExact      decimal.Decimal `json:"money_exact"`
	TradeNo         string          `json:"trade_no"`
	PaymentMethod   string          `json:"payment_method"`
	PaymentProvider string          `json:"payment_provider"`
	CreateTime      int64           `json:"create_time"`
	CompleteTime    int64           `json:"complete_time"`
	Status          string          `json:"status"`
	Ext             *PaymentOrder   `json:"ext"`
}

// PopulateSubmitForm computes SubmitForm for Rainbow Epay v2 RSA /api/pay/submit
// checkout links so browsers can POST the signed parameters directly.
func (order *PaymentOrder) PopulateSubmitForm() {
	if order == nil {
		return
	}
	order.SubmitForm = nil
	if order.Provider != PaymentProviderAdtyEpay || strings.TrimSpace(order.PayURL) == "" {
		return
	}
	parsed, err := url.Parse(strings.TrimSpace(order.PayURL))
	if err != nil || parsed == nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return
	}
	if !strings.HasSuffix(strings.TrimRight(parsed.Path, "/"), "/api/pay/submit") {
		return
	}
	query := parsed.Query()
	if len(query) == 0 {
		return
	}
	fields := make(map[string]string, len(query))
	for k, vals := range query {
		if len(vals) > 0 {
			fields[k] = vals[0]
		}
	}
	actionURL := *parsed
	actionURL.RawQuery = ""
	actionURL.Fragment = ""
	order.SubmitForm = &AdtyEpaySubmitForm{
		Action: actionURL.String(),
		Method: "POST",
		Fields: fields,
	}
}

// IsConfirmingTransfer keeps a detected chain transfer out of the payable UI until settlement.
func (order *PaymentOrder) IsConfirmingTransfer() bool {
	if order == nil || order.Provider != PaymentProviderAdtyBEpusdt || order.Status != common.TopUpStatusPending {
		return false
	}
	for _, event := range order.PaymentEvents {
		if event.Outcome == "confirming" && (event.Source == AdtyPaymentSourceCallback || event.Source == AdtyPaymentSourceQuery) {
			return true
		}
	}
	return false
}

// View projects a single payment_orders row into the API response shape without joins.
func (order *PaymentOrder) View() PaymentOrderView {
	if order == nil {
		return PaymentOrderView{}
	}
	copied := *order
	copied.PopulateSubmitForm()
	// Redact internal Root payment-channel name and manual-completion proof
	// from customer/owner PaymentOrderView (matching admin_finance & order_trace).
	copied.ChannelName = ""
	if copied.PaidSource == AdtyPaymentSourceManual {
		copied.PaidTxHash = ""
		copied.PaidSource = ""
	}
	// GAP-P1-15: External non-admin order views never project internal "refunded"
	// status (which is reserved for Root payment-reversal reconciliation).
	if copied.Status == TopUpStatusRefunded {
		copied.Status = "closed"
		copied.RefundReason = ""
		copied.RefundProof = ""
	}
	moneyExact := copied.PayAmount
	if moneyExact.IsZero() && copied.FaceUSD.IsPositive() {
		moneyExact = copied.FaceUSD
	}
	confirming := order.IsConfirmingTransfer()
	if confirming {
		copied.PayURL = ""
		copied.PayAddress = ""
		copied.QRCode = ""
	}
	return PaymentOrderView{
		Confirming:      confirming,
		Id:              copied.Id,
		UserId:          copied.UserId,
		Amount:          copied.FaceUSD.IntPart(),
		Money:           moneyExact.InexactFloat64(),
		MoneyExact:      moneyExact,
		TradeNo:         copied.TradeNo,
		PaymentMethod:   copied.Method,
		PaymentProvider: copied.Provider,
		CreateTime:      copied.CreatedAt,
		CompleteTime:    copied.CompleteTime,
		Status:          copied.Status,
		Ext:             &copied,
	}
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
	ErrPaymentMethodMismatch = errors.New("payment method mismatch")
	ErrTopUpNotFound         = errors.New("topup not found")
	ErrTopUpStatusInvalid    = errors.New("topup status invalid")
	// The quota errors reach the web console, so they carry message keys.
	ErrInvalidTopUpQuota        error = common.NewMessage("Invalid top-up quota")
	ErrTopUpQuotaLimitExceeded  error = common.NewMessage("Top-up quota limit exceeded")
	ErrWalletQuotaLimitExceeded error = common.NewMessage("Wallet quota limit exceeded")

	ErrPaymentAmountMismatch    = errors.New("payment amount mismatch")
	ErrAdtyTopUpNotCancel       = errors.New("adty topup cannot be canceled")
	ErrAdtyDuplicatePayment     = errors.New("duplicate payment on a completed order")
	ErrAdtyOwnerTopupReview     = errors.New("owner margin payment requires review for the original closed site")
	ErrAdtyEpayChannelRevoked        = common.NewMessage("This payment channel's credentials have been revoked")
	ErrAdtyTooManyPendingOrders      = common.NewMessage("Too many pending payment orders. Please complete or cancel an existing order first")
	ErrAdtyTooManyBonusPendingOrders = common.NewMessage("Too many pending bonus payment orders. Please complete or cancel an existing order first")
)

func (order *PaymentOrder) Insert() error {
	return DB.Create(order).Error
}

func (order *PaymentOrder) Update() error {
	return DB.Save(order).Error
}

func topUpQuotaMaxCurrent(creditedQuota int) (int, error) {
	if creditedQuota <= 0 || creditedQuota > common.MaxWalletQuota {
		return 0, ErrInvalidTopUpQuota
	}
	return common.MaxWalletQuota - creditedQuota, nil
}

// ValidateTopUpQuotaCapacity performs the user-facing pre-payment check. The
// settlement path repeats the same invariant with an atomic conditional
// update, because the wallet balance can change after checkout creation.
func ValidateTopUpQuotaCapacity(userId int, creditedQuota int) error {
	maxCurrentQuota, err := topUpQuotaMaxCurrent(creditedQuota)
	if err != nil {
		return err
	}
	var user User
	if err := DB.Select("quota", "quota_pending").Where("id = ?", userId).First(&user).Error; err != nil {
		return err
	}
	balance, err := userWalletBalance(user.Quota, user.QuotaPending)
	if err != nil || balance > maxCurrentQuota {
		return ErrTopUpQuotaLimitExceeded
	}
	return nil
}

// creditTopUpQuota shares the owner lock with reservations, refunds, and flushes.
// Both the logical balance and the raw field addition must fit before credit.
func creditTopUpQuota(tx *gorm.DB, userId int, creditedQuota int, updates map[string]any) error {
	if _, err := topUpQuotaMaxCurrent(creditedQuota); err != nil {
		return err
	}
	var user User
	if err := lockForUpdate(tx).First(&user, userId).Error; err != nil {
		return err
	}
	if err := applyUserQuotaDeltaTx(tx, &user, creditedQuota, false); err != nil {
		if errors.Is(err, ErrWalletQuotaLimitExceeded) {
			return ErrTopUpQuotaLimitExceeded
		}
		return err
	}
	if len(updates) > 0 {
		return tx.Model(&User{}).Where("id = ?", userId).Updates(updates).Error
	}
	return nil
}

// AdtyAfterTopUpCreditedTx 在入账事务里调用（P6 注册返佣计佣任务）。只能做不会失败的写，
// PostgreSQL 事务里任何一条语句出错，整个入账事务都会作废。
var AdtyAfterTopUpCreditedTx func(tx *gorm.DB, order *PaymentOrder) error

// AdtyCreditTeamTopUpTx credits a team order inside the payment transaction.
// A nil hook must fail closed so a team order cannot fall through to a personal wallet.
var AdtyCreditTeamTopUpTx func(tx *gorm.DB, order *PaymentOrder, principal int64) error

// AdtyCreditOwnerMarginTopUpTx credits the site's margin wallet and starts a new
// 90% margin cycle inside the payment transaction.
var AdtyCreditOwnerMarginTopUpTx func(tx *gorm.DB, order *PaymentOrder) error

// AdtyBeforeTopUpCreateTx 在订单写入事务内生成需要冻结的业务快照。
var AdtyBeforeTopUpCreateTx func(tx *gorm.DB, order *PaymentOrder) error

// AdtyAfterTopUpCompleted 在入账提交之后调用（P5 用它清零通道的连续未付）。未注册就跳过。
var AdtyAfterTopUpCompleted func(order *PaymentOrder)

// AdtyReleaseTopUpReserveTx 在取消、过期或被替换改状态的同一事务里释放分站赠金冻结。未注册就跳过。
var AdtyReleaseTopUpReserveTx func(tx *gorm.DB, order *PaymentOrder) error

// AdtyBeforeExpireReleaseTx checks contractual grace buffer and remote unpaid state
// before releasing a locally expired pending order's guarantee (ISS-R1-0010).
var AdtyBeforeExpireReleaseTx func(tx *gorm.DB, order *PaymentOrder, now int64) (allowExpire bool, err error)

// PaymentOrderIsExpired reports whether order has passed its payment deadline at now,
// falling back to provider timeout from CreatedAt for legacy rows whose ExpireAt is 0.
func PaymentOrderIsExpired(order *PaymentOrder, now int64) bool {
	deadline := order.PaymentDeadline()
	return deadline > 0 && deadline <= now
}

// PaymentDeadline includes the provider timeout for older orders with no stored expiry.
func (order *PaymentOrder) PaymentDeadline() int64 {
	if order == nil {
		return 0
	}
	deadline := order.ExpireAt
	if deadline == 0 && order.CreatedAt > 0 {
		switch order.Provider {
		case PaymentProviderAdtyEpay:
			minutes := adty_setting.GetTopupSetting().EpayOrderMinutes
			if minutes <= 0 {
				minutes = 10
			}
			deadline = order.CreatedAt + int64(minutes)*60
		case PaymentProviderAdtyBEpusdt:
			minutes := adty_setting.GetTopupSetting().USDTOrderMinutes
			seconds := int64(900)
			if minutes > 0 {
				seconds = min(max(int64(minutes)*60, int64(180)), int64(3600))
			}
			deadline = order.CreatedAt + seconds
		}
	}
	return deadline
}

// AdtyPrepareTopUpGiftOnCreditTx runs inside the credit transaction with the
// pre-update order status and payment facts.
var AdtyPrepareTopUpGiftOnCreditTx func(tx *gorm.DB, order *PaymentOrder, priorStatus string, facts AdtyPaymentFacts) (grantedBonusQuota int64, err error)

// AdtyAfterTopUpCreditCommitted runs after a successful credit commit.
var AdtyAfterTopUpCreditCommitted func(order *PaymentOrder, credited int)

// GetPaymentOrderByTradeNo 按订单号取支付订单，没有时返回 (nil, nil)。
func GetPaymentOrderByTradeNo(tradeNo string) (*PaymentOrder, error) {
	var rows []PaymentOrder
	if err := DB.Where("trade_no = ?", tradeNo).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

// LookupPaymentOrderByTradeNo 把「没有这张订单」和数据库故障分开。
func LookupPaymentOrderByTradeNo(tradeNo string) (*PaymentOrder, error) {
	var order PaymentOrder
	if err := DB.Where("trade_no = ?", tradeNo).First(&order).Error; err != nil {
		return nil, err
	}
	return &order, nil
}

// TouchPaymentOrderLastQueryAt advances last_query_at monotonically without
// taking a cross-table lock or mutating checkout/settlement fields.
func TouchPaymentOrderLastQueryAt(tradeNo string, ts int64) error {
	if strings.TrimSpace(tradeNo) == "" {
		return ErrTopUpNotFound
	}
	if ts <= 0 {
		return nil
	}
	return DB.Model(&PaymentOrder{}).
		Where("trade_no = ? AND last_query_at < ?", tradeNo, ts).
		Update("last_query_at", ts).Error
}

// lockPaymentOrderTx 锁定单条 payment_orders 行（Complete、Cancel、Expire、Refund 共享统一锁序）。
func lockPaymentOrderTx(tx *gorm.DB, tradeNo string) (*PaymentOrder, error) {
	var rows []PaymentOrder
	if err := lockForUpdate(tx).Where("trade_no = ?", tradeNo).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrTopUpNotFound
	}
	return &rows[0], nil
}

// loadPaymentOrderReadOnly 无锁读取 payment_orders 行，供只读预览接口使用。
func loadPaymentOrderReadOnly(tx *gorm.DB, tradeNo string) (*PaymentOrder, error) {
	var rows []PaymentOrder
	if err := tx.Where("trade_no = ?", tradeNo).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrTopUpNotFound
	}
	return &rows[0], nil
}

// GetUserPaymentOrder 取本人的一笔订单；别人的订单返回 ErrTopUpNotFound。
func GetUserPaymentOrder(tradeNo string, userId int) (*PaymentOrderView, error) {
	var rows []PaymentOrder
	if err := DB.Where("trade_no = ? AND user_id = ?", tradeNo, userId).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrTopUpNotFound
	}
	view := rows[0].View()
	return &view, nil
}

// GetUserPendingPaymentOrder 返回本人最新的一笔还没过期的 pending 订单，没有时为 nil。
func GetUserPendingPaymentOrder(userId int, now int64, ownerSiteID ...int) (*PaymentOrderView, error) {
	siteID := 0
	business := ""
	if len(ownerSiteID) > 0 && ownerSiteID[0] > 0 {
		siteID = ownerSiteID[0]
		business = AdtyBusinessOwnerMarginTopup
	}
	return GetUserPendingPaymentOrderForBusiness(userId, now, siteID, business)
}

func GetUserPendingPaymentOrderForBusiness(userId int, now int64, ownerSiteID int, business string) (*PaymentOrderView, error) {
	var orders []PaymentOrder
	query := DB.Model(&PaymentOrder{}).
		Where("user_id = ? AND status = ? AND expire_at > ?", userId, common.TopUpStatusPending, now)
	query = adtyPendingBusinessScope(query, ownerSiteID, business)
	err := query.Order("id DESC").Limit(1).Find(&orders).Error
	if err != nil || len(orders) == 0 {
		return nil, err
	}
	view := orders[0].View()
	return &view, nil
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

func personalWalletTopupOrders(query *gorm.DB) *gorm.DB {
	return query.Where(
		"COALESCE(team_id, 0) = 0 AND COALESCE(business, '') IN ('', ?) AND NOT (COALESCE(provider, '') = ? AND COALESCE(method, '') = ?)",
		AdtyBusinessWalletTopup, AdtyVoucherProvider, AdtyVoucherPurposeSiteMargin,
	)
}

// ListUserPaymentOrdersFiltered returns paginated user payment orders with all
// business, status, method, scene, trade_no, keyword, and timestamp filters applied in SQL.
func ListUserPaymentOrdersFiltered(userID int, filter AdtyUserTopUpListFilter) ([]PaymentOrderView, int64, error) {
	if filter.OwnerSiteID < 0 {
		return []PaymentOrderView{}, 0, nil
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = common.ItemsPerPage
	}
	if limit > 100 {
		limit = 100
	}
	offset := max(filter.Offset, 0)

	base := DB.Model(&PaymentOrder{}).
		Where("user_id = ? AND provider IN ?", userID, []string{
			PaymentProviderAdtyBEpusdt, PaymentProviderAdtyEpay, AdtyVoucherProvider,
		})

	if filter.OwnerSiteID > 0 {
		base = base.Where("site_id = ?", filter.OwnerSiteID)
	}
	business := strings.TrimSpace(filter.Business)
	if !strings.EqualFold(business, "all") && business != "" {
		switch business {
		case AdtyBusinessWalletTopup:
			base = personalWalletTopupOrders(base)
		case AdtyBusinessOwnerMarginTopup:
			base = base.Where(
				"(business = ? OR (provider = ? AND method = ?))",
				AdtyBusinessOwnerMarginTopup, AdtyVoucherProvider, AdtyVoucherPurposeSiteMargin,
			)
		case AdtyBusinessTeamTopup:
			base = base.Where("(business = ? OR COALESCE(team_id, 0) > 0)", AdtyBusinessTeamTopup)
		default:
			base = base.Where("business = ?", business)
		}
	}
	const publicStatusExpr = "CASE WHEN LOWER(status) = 'refunded' THEN 'closed' ELSE LOWER(status) END"
	if status := strings.ToLower(strings.TrimSpace(filter.Status)); status != "" && status != "all" {
		if status == "cancelled" {
			status = TopUpStatusCanceled
		}
		now := time.Now().Unix()
		switch status {
		case common.TopUpStatusPending:
			base = base.Where("LOWER(status) = ? AND (expire_at = 0 OR expire_at > ?)", common.TopUpStatusPending, now)
		case common.TopUpStatusExpired:
			base = base.Where("(LOWER(status) = ? OR (LOWER(status) = ? AND expire_at > 0 AND expire_at <= ?))", common.TopUpStatusExpired, common.TopUpStatusPending, now)
		default:
			base = base.Where(publicStatusExpr+" = ?", status)
		}
	}
	if method := strings.ToLower(strings.TrimSpace(filter.Method)); method != "" && method != "all" {
		if method == "usdt" {
			base = base.Where(
				"(LOWER(method) = 'usdt' OR LOWER(method) LIKE 'usdt.%' OR LOWER(provider) = ?)",
				PaymentProviderAdtyBEpusdt,
			)
		} else {
			base = base.Where(
				"(LOWER(method) = ? OR LOWER(method_label) = ?)",
				method, method,
			)
		}
	}
	if scene := strings.ToLower(strings.TrimSpace(filter.PaymentScene)); scene != "" && scene != "all" {
		base = base.Where(
			"(LOWER(payment_scene) = ? OR LOWER(payment_scene_name) = ?)",
			scene, scene,
		)
	}
	if tradeNo := strings.TrimSpace(filter.TradeNo); tradeNo != "" {
		like := "%" + escapeAdtySQLLike(tradeNo) + "%"
		base = base.Where("LOWER(trade_no) LIKE ? ESCAPE '!'", like)
	}
	if keyword := strings.TrimSpace(filter.Keyword); keyword != "" {
		like := "%" + escapeAdtySQLLike(keyword) + "%"
		base = base.Where(
			"(LOWER(trade_no) LIKE ? ESCAPE '!' OR LOWER(method) LIKE ? ESCAPE '!' OR LOWER(provider) LIKE ? ESCAPE '!' OR "+publicStatusExpr+" LIKE ? ESCAPE '!' OR LOWER(method_label) LIKE ? ESCAPE '!' OR LOWER(payment_scene) LIKE ? ESCAPE '!' OR LOWER(payment_scene_name) LIKE ? ESCAPE '!' OR LOWER(gateway_trade_id) LIKE ? ESCAPE '!')",
			like, like, like, like, like, like, like, like,
		)
	}
	if filter.StartTimestamp > 0 {
		base = base.Where("created_at >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		base = base.Where("created_at <= ?", filter.EndTimestamp)
	}

	var total int64
	if err := base.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []PaymentOrderView{}, 0, nil
	}
	var orders []PaymentOrder
	if err := base.Session(&gorm.Session{}).Order("id DESC").Limit(limit).Offset(offset).Find(&orders).Error; err != nil {
		return nil, 0, err
	}
	out := make([]PaymentOrderView, 0, len(orders))
	for i := range orders {
		out = append(out, orders[i].View())
	}
	return out, total, nil
}
