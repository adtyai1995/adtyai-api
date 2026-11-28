package model

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"strings"
	"time"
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
