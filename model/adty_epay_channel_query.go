package model

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ListAdtyEpayChannels 列出全部通道和它们的方式。
func ListAdtyEpayChannels() ([]AdtyEpayChannel, error) {
	var channels []AdtyEpayChannel
	err := DB.Order("priority DESC, id").Find(&channels).Error
	return channels, err
}

// GetAdtyEpayChannel 取一个通道和它的方式。
func GetAdtyEpayChannel(id int) (*AdtyEpayChannel, error) {
	var channels []AdtyEpayChannel
	if err := DB.Where("id = ?", id).Limit(1).Find(&channels).Error; err != nil {
		return nil, err
	}
	if len(channels) == 0 {
		return nil, ErrAdtyEpayChannelNotFound
	}
	return &channels[0], nil
}

// CountAdtyEpayOrdersByChannel returns historical order counts grouped by channel_id.
func CountAdtyEpayOrdersByChannel() (map[int]int64, error) {
	counts := map[int]int64{}
	hasOrders, err := AdtyTableExists(DB, &PaymentOrder{})
	if err != nil || !hasOrders {
		return counts, err
	}
	var rows []struct {
		ChannelId int
		Count     int64
	}
	if err := DB.Model(&PaymentOrder{}).
		Select("channel_id, COUNT(*) AS count").
		Where("channel_id > 0").
		Group("channel_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		counts[row.ChannelId] = row.Count
	}
	return counts, nil
}

func adtyEpayDayStart(tx *gorm.DB, now int64) int64 {
	loc := AdtyBusinessLocation(tx)
	t := time.Unix(now, 0).In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).Unix()
}

func adtyEpayChannelIdentityScope(tx *gorm.DB, channelID int) (merchant, gateway string) {
	if tx == nil || channelID <= 0 {
		return "", ""
	}
	var ch struct {
		MerchantId string
		GatewayURL string
	}
	if err := tx.Table("adty_epay_channels").Select("merchant_id, gateway_url").Where("id = ?", channelID).Take(&ch).Error; err != nil {
		return "", ""
	}
	return strings.TrimSpace(ch.MerchantId), strings.TrimRight(strings.TrimSpace(ch.GatewayURL), "/")
}

func sumAdtyEpayCommittedTodayTx(tx *gorm.DB, channelID int, method, merchant, gateway string, now int64) (decimal.Decimal, error) {
	dayStart := adtyEpayDayStart(tx, now)
	var total decimal.Decimal
	paidStatuses := []string{common.TopUpStatusSuccess, TopUpStatusRefunded}
	q := tx.Table("payment_orders AS a").
		Where("a.channel_id = ? AND a.method = ? AND ((a.status IN ? AND (a.complete_time >= ? OR a.created_at >= ?)) OR (a.status = ? AND a.created_at >= ? AND (a.expire_at = 0 OR a.expire_at > ?)))",
			channelID, method,
			paidStatuses, dayStart, dayStart,
			common.TopUpStatusPending, dayStart, now)
	if merchant != "" {
		q = q.Where("(a.provider_merchant_id = '' OR a.provider_merchant_id = ?)", merchant)
	}
	if gateway != "" {
		q = q.Where("(a.checkout_gateway = '' OR a.checkout_gateway = ?)", gateway)
	}
	err := q.Select("COALESCE(SUM(a.pay_amount), 0)").Scan(&total).Error
	return total, err
}

// lockAdtyEpayDailyRoom locks the channel row and rejects the order when paid
// plus currently unexpired pending amounts for today, plus this order, exceed
// the daily cap.
func lockAdtyEpayDailyRoom(tx *gorm.DB, channelId int, method string, amount decimal.Decimal, now int64) error {
	var channel AdtyEpayChannel
	if err := AdtyLockForUpdate(tx).First(&channel, channelId).Error; err != nil {
		return err
	}
	var row *AdtyEpayChannelMethod
	for i := range channel.Methods {
		if channel.Methods[i].Method == method {
			row = &channel.Methods[i]
			break
		}
	}
	if row == nil {
		return gorm.ErrRecordNotFound
	}
	if !row.DailyLimitCNY.IsPositive() {
		return nil
	}
	merchant := strings.TrimSpace(channel.MerchantId)
	gateway := strings.TrimRight(strings.TrimSpace(channel.GatewayURL), "/")
	total, err := sumAdtyEpayCommittedTodayTx(tx, channelId, method, merchant, gateway, now)
	if err != nil {
		return err
	}
	if total.Add(amount).GreaterThan(row.DailyLimitCNY) {
		return ErrAdtyEpayDailyLimit
	}
	return nil
}

// SumAdtyEpayCommittedToday returns today's paid amount plus currently unexpired
// pending reservations for a channel method, matching lockAdtyEpayDailyRoom.
func SumAdtyEpayCommittedToday(channelID int, method string, now int64) (decimal.Decimal, error) {
	merchant, gateway := adtyEpayChannelIdentityScope(DB, channelID)
	return sumAdtyEpayCommittedTodayTx(DB, channelID, method, merchant, gateway, now)
}

// SumAdtyEpayCommittedTodayBatch aggregates today's paid plus currently unexpired
// pending CNY reservations for all given Epay channels on method in a single
// GROUP BY query, preserving each channel's merchant_id and gateway_url scope.
func SumAdtyEpayCommittedTodayBatch(channels []AdtyEpayChannel, method string, now int64) (map[int]decimal.Decimal, error) {
	out := make(map[int]decimal.Decimal, len(channels))
	if DB == nil || len(channels) == 0 {
		return out, nil
	}
	type channelScope struct {
		merchant string
		gateway  string
	}
	scopes := make(map[int]channelScope, len(channels))
	channelIDs := make([]int, 0, len(channels))
	for _, ch := range channels {
		if ch.Id <= 0 {
			continue
		}
		if _, exists := scopes[ch.Id]; exists {
			continue
		}
		channelIDs = append(channelIDs, ch.Id)
		scopes[ch.Id] = channelScope{
			merchant: strings.TrimSpace(ch.MerchantId),
			gateway:  strings.TrimRight(strings.TrimSpace(ch.GatewayURL), "/"),
		}
		out[ch.Id] = decimal.Zero
	}
	if len(channelIDs) == 0 {
		return out, nil
	}
	dayStart := adtyEpayDayStart(DB, now)
	var rows []struct {
		ChannelID          int             `gorm:"column:channel_id"`
		ProviderMerchantID string          `gorm:"column:provider_merchant_id"`
		CheckoutGateway    string          `gorm:"column:checkout_gateway"`
		Total              decimal.Decimal `gorm:"column:total"`
	}
	paidStatuses := []string{common.TopUpStatusSuccess, TopUpStatusRefunded}
	err := DB.Table("payment_orders AS a").
		Where("a.channel_id IN ? AND a.method = ? AND ((a.status IN ? AND (a.complete_time >= ? OR a.created_at >= ?)) OR (a.status = ? AND a.created_at >= ? AND (a.expire_at = 0 OR a.expire_at > ?)))",
			channelIDs, method,
			paidStatuses, dayStart, dayStart,
			common.TopUpStatusPending, dayStart, now).
		Group("a.channel_id, a.provider_merchant_id, a.checkout_gateway").
		Select("a.channel_id, a.provider_merchant_id, a.checkout_gateway, COALESCE(SUM(a.pay_amount), 0) AS total").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		sc, ok := scopes[row.ChannelID]
		if !ok {
			continue
		}
		if sc.merchant != "" && row.ProviderMerchantID != "" && row.ProviderMerchantID != sc.merchant {
			continue
		}
		if sc.gateway != "" && row.CheckoutGateway != "" && row.CheckoutGateway != sc.gateway {
			continue
		}
		out[row.ChannelID] = out[row.ChannelID].Add(row.Total)
	}
	return out, nil
}

// SumAdtyEpayPaidToday 统计一个通道某种方式当天已到账的人民币（每日限额用）。
func SumAdtyEpayPaidToday(channelId int, method string, dayStart int64) (decimal.Decimal, error) {
	merchant, gateway := adtyEpayChannelIdentityScope(DB, channelId)
	var total decimal.Decimal
	paidStatuses := []string{common.TopUpStatusSuccess, TopUpStatusRefunded}
	q := DB.Table("payment_orders AS a").
		Where("a.channel_id = ? AND a.method = ? AND a.status IN ? AND a.complete_time >= ?", channelId, method, paidStatuses, dayStart)
	if merchant != "" {
		q = q.Where("(a.provider_merchant_id = '' OR a.provider_merchant_id = ?)", merchant)
	}
	if gateway != "" {
		q = q.Where("(a.checkout_gateway = '' OR a.checkout_gateway = ?)", gateway)
	}
	err := q.Select("COALESCE(SUM(a.pay_amount), 0)").Scan(&total).Error
	return total, err
}

// SumAdtyEpayPaidTodayBatch aggregates today's paid CNY amounts for all given
// Epay channels and their methods in a single GROUP BY query, preserving each
// channel's merchant_id and gateway_url identity scope filter.
func SumAdtyEpayPaidTodayBatch(channels []AdtyEpayChannel, dayStart int64) (map[int]map[string]decimal.Decimal, error) {
	out := make(map[int]map[string]decimal.Decimal, len(channels))
	if DB == nil || len(channels) == 0 {
		return out, nil
	}
	type channelScope struct {
		merchant string
		gateway  string
	}
	scopes := make(map[int]channelScope, len(channels))
	channelIDs := make([]int, 0, len(channels))
	for _, ch := range channels {
		if ch.Id <= 0 {
			continue
		}
		if _, exists := scopes[ch.Id]; exists {
			continue
		}
		channelIDs = append(channelIDs, ch.Id)
		scopes[ch.Id] = channelScope{
			merchant: strings.TrimSpace(ch.MerchantId),
			gateway:  strings.TrimRight(strings.TrimSpace(ch.GatewayURL), "/"),
		}
		out[ch.Id] = make(map[string]decimal.Decimal, len(ch.Methods))
	}
	if len(channelIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		ChannelID          int             `gorm:"column:channel_id"`
		Method             string          `gorm:"column:method"`
		ProviderMerchantID string          `gorm:"column:provider_merchant_id"`
		CheckoutGateway    string          `gorm:"column:checkout_gateway"`
		Total              decimal.Decimal `gorm:"column:total"`
	}
	paidStatuses := []string{common.TopUpStatusSuccess, TopUpStatusRefunded}
	err := DB.Table("payment_orders AS a").
		Where("a.channel_id IN ? AND a.status IN ? AND a.complete_time >= ?", channelIDs, paidStatuses, dayStart).
		Group("a.channel_id, a.method, a.provider_merchant_id, a.checkout_gateway").
		Select("a.channel_id, a.method, a.provider_merchant_id, a.checkout_gateway, COALESCE(SUM(a.pay_amount), 0) AS total").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		sc, ok := scopes[row.ChannelID]
		if !ok {
			continue
		}
		if sc.merchant != "" && row.ProviderMerchantID != "" && row.ProviderMerchantID != sc.merchant {
			continue
		}
		if sc.gateway != "" && row.CheckoutGateway != "" && row.CheckoutGateway != sc.gateway {
			continue
		}
		byMethod := out[row.ChannelID]
		byMethod[row.Method] = byMethod[row.Method].Add(row.Total)
	}
	return out, nil
}
