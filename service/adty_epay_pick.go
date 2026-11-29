package service

import (
	"errors"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

var ErrAdtyEpayNoChannel = errors.New("no epay channel can take this payment")

// adtyEpayRand 是挑通道用的随机源。
func adtyEpayRand() *rand.Rand {
	return rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0))
}

// PickAdtyEpayChannel 按规则挑通道：只看启用的、支持这种方式的、金额在单笔范围内、
// 当天加上这笔不超过每日限额的通道 → 取优先级最高的一组 → 电脑上如果这组里有能返回二维码的，
// 就只在它们里面挑 → 按权重随机。
func PickAdtyEpayChannel(method string, payCNY decimal.Decimal, device string, exclude map[int]bool, now int64, allowed ...[]int) (*model.AdtyEpayChannel, *model.AdtyEpayChannelMethod, error) {
	channels, err := model.ListAdtyEpayChannels()
	if err != nil {
		return nil, nil, err
	}
	type candidate struct {
		channel *model.AdtyEpayChannel
		method  *model.AdtyEpayChannelMethod
	}
	var preEligible []candidate
	var dailyLimitChannels []model.AdtyEpayChannel
	for i := range channels {
		channel := &channels[i]
		if len(allowed) > 0 && len(allowed[0]) > 0 && !slices.Contains(allowed[0], channel.Id) {
			continue
		}
		if channel.Status != model.AdtyEpayStatusEnabled || !channel.HasCredentials() || exclude[channel.Id] {
			continue
		}
		m := channel.MethodFor(method)
		if m == nil {
			continue
		}
		if m.MinCNY.IsPositive() && payCNY.LessThan(m.MinCNY) {
			continue
		}
		if m.MaxCNY.IsPositive() && payCNY.GreaterThan(m.MaxCNY) {
			continue
		}
		if m.DailyLimitCNY.IsPositive() {
			dailyLimitChannels = append(dailyLimitChannels, *channel)
		}
		preEligible = append(preEligible, candidate{channel: channel, method: m})
	}
	if len(preEligible) == 0 {
		return nil, nil, ErrAdtyEpayNoChannel
	}
	var committedByChannel map[int]decimal.Decimal
	if len(dailyLimitChannels) > 0 {
		committedByChannel, err = model.SumAdtyEpayCommittedTodayBatch(dailyLimitChannels, method, now)
		if err != nil {
			return nil, nil, err
		}
	}
	eligible := make([]candidate, 0, len(preEligible))
	for _, c := range preEligible {
		if c.method.DailyLimitCNY.IsPositive() {
			if committedByChannel[c.channel.Id].Add(payCNY).GreaterThan(c.method.DailyLimitCNY) {
				continue
			}
		}
		eligible = append(eligible, c)
	}
	if len(eligible) == 0 {
		return nil, nil, ErrAdtyEpayNoChannel
	}
	top := eligible[0].channel.Priority
	for _, c := range eligible {
		top = max(top, c.channel.Priority)
	}
	var group []candidate
	for _, c := range eligible {
		if c.channel.Priority == top {
			group = append(group, c)
		}
	}
	if device != "mobile" {
		var qr []candidate
		for _, c := range group {
			if c.method.ReturnType == "qrcode" {
				qr = append(qr, c)
			}
		}
		if len(qr) > 0 {
			group = qr
		}
	}
	total := 0
	for _, c := range group {
		total += max(c.channel.Weight, 1)
	}
	roll := adtyEpayRand().IntN(total)
	for _, c := range group {
		roll -= max(c.channel.Weight, 1)
		if roll < 0 {
			return c.channel, c.method, nil
		}
	}
	last := group[len(group)-1]
	return last.channel, last.method, nil
}
