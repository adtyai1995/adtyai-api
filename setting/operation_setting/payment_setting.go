package operation_setting

import (
	"slices"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

type PaymentSetting struct {
	AmountOptions []int `json:"amount_options"`
}

// 默认配置
var paymentSetting = PaymentSetting{
	AmountOptions: []int{10, 20, 50, 100, 200, 500},
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("payment_setting", &paymentSetting)
}

func GetPaymentSetting() *PaymentSetting {
	common.OptionMapRWMutex.RLock()
	snap := PaymentSetting{
		AmountOptions: slices.Clone(paymentSetting.AmountOptions),
	}
	common.OptionMapRWMutex.RUnlock()
	return &snap
}

var paymentOldMu sync.RWMutex

var CustomCallbackAddress = ""
var Price = 7.3
var MinTopUp = 1
var USDExchangeRate = 7.3

func GetMinTopUp() int {
	paymentOldMu.RLock()
	v := MinTopUp
	paymentOldMu.RUnlock()
	return v
}

func SetMinTopUp(v int) {
	paymentOldMu.Lock()
	MinTopUp = v
	paymentOldMu.Unlock()
}

func GetPrice() float64 {
	paymentOldMu.RLock()
	v := Price
	paymentOldMu.RUnlock()
	return v
}

func SetPrice(v float64) {
	paymentOldMu.Lock()
	Price = v
	paymentOldMu.Unlock()
}

func GetUSDExchangeRate() float64 {
	paymentOldMu.RLock()
	v := USDExchangeRate
	paymentOldMu.RUnlock()
	return v
}

func SetUSDExchangeRate(v float64) {
	paymentOldMu.Lock()
	USDExchangeRate = v
	paymentOldMu.Unlock()
}

func GetCustomCallbackAddress() string {
	paymentOldMu.RLock()
	v := CustomCallbackAddress
	paymentOldMu.RUnlock()
	return v
}

func SetCustomCallbackAddress(v string) {
	paymentOldMu.Lock()
	CustomCallbackAddress = v
	paymentOldMu.Unlock()
}
