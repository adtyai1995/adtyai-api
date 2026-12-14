package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

// ChannelRetryPlan freezes one request's eligible channel order and builds its
// three retry rounds after the initial channel fails.
type ChannelRetryPlan struct {
	candidates    []*model.Channel
	channels      map[int]*model.Channel
	queue         []int
	next          int
	firstRoundEnd int
	started       bool
	initialID     int
	selectedID    int
	checkStatus   bool
	rounds        int
}

// NewChannelRetryPlan creates a retry plan from ordered channel IDs. It is
// exported so the round rules can be tested without a database or Gin context.
func NewChannelRetryPlan(candidateIDs []int, initialFailedChannelID int) *ChannelRetryPlan {
	candidates := make([]*model.Channel, 0, len(candidateIDs))
	for _, id := range candidateIDs {
		candidates = append(candidates, &model.Channel{Id: id})
	}
	plan := newChannelRetryPlan(candidates)
	plan.checkStatus = false
	plan.Start(initialFailedChannelID)
	return plan
}

func newChannelRetryPlan(candidates []*model.Channel) *ChannelRetryPlan {
	plan := &ChannelRetryPlan{
		candidates:  make([]*model.Channel, 0, len(candidates)),
		channels:    make(map[int]*model.Channel, len(candidates)),
		checkStatus: true,
	}
	for _, channel := range candidates {
		if channel == nil || channel.Id <= 0 {
			continue
		}
		if _, duplicate := plan.channels[channel.Id]; duplicate {
			continue
		}
		copy := *channel
		plan.candidates = append(plan.candidates, &copy)
		plan.channels[channel.Id] = &copy
	}
	return plan
}

// Start records the channel that failed first. Retry round one tries every
// other candidate; rounds two and three include the initial channel again.
func (plan *ChannelRetryPlan) Start(initialFailedChannelID int) {
	plan.StartRounds(initialFailedChannelID, 3)
}

func (plan *ChannelRetryPlan) StartRounds(initialFailedChannelID int, rounds int) {
	if plan == nil {
		return
	}
	if rounds < 1 {
		rounds = 3
	}
	if plan.started && (plan.next > 0 || plan.initialID == initialFailedChannelID && plan.rounds == rounds) {
		return
	}
	plan.started = true
	plan.initialID = initialFailedChannelID
	plan.selectedID = initialFailedChannelID
	plan.rounds = rounds
	plan.next = 0
	plan.firstRoundEnd = 0
	plan.queue = make([]int, 0, max(0, len(plan.candidates)-1)+max(rounds-1, 0)*len(plan.candidates))
	for round := range rounds {
		for _, channel := range plan.candidates {
			if round == 0 && channel.Id == initialFailedChannelID {
				continue
			}
			plan.queue = append(plan.queue, channel.Id)
			if round == 0 {
				plan.firstRoundEnd++
			}
		}
	}
}

// LimitToFirstRound removes later retry rounds while preserving any remaining
// candidates in the first pass. Async task submission uses this after the
// middleware may already have consumed candidates while initializing channels.
func (plan *ChannelRetryPlan) LimitToFirstRound() {
	if plan == nil || !plan.started || plan.rounds <= 1 {
		return
	}
	keepUntil := max(plan.next, plan.firstRoundEnd)
	if keepUntil < len(plan.queue) {
		plan.queue = plan.queue[:keepUntil]
	}
	plan.rounds = 1
}

func (plan *ChannelRetryPlan) Next() (int, bool) {
	channel, ok := plan.NextChannel()
	if !ok {
		return 0, false
	}
	return channel.Id, true
}

func (plan *ChannelRetryPlan) NextChannel() (*model.Channel, bool) {
	return plan.NextChannelMatching("", nil)
}

// NextChannelMatching returns the next live candidate that still satisfies
// the request's current filters. Candidates rejected by the current filters
// are consumed from this request's frozen retry order.
func (plan *ChannelRetryPlan) NextChannelMatching(modelName string, filters []dto.ChannelFilter) (*model.Channel, bool) {
	for plan != nil && plan.next < len(plan.queue) {
		id := plan.queue[plan.next]
		plan.next++
		if channel := plan.availableChannel(id); channel != nil && channelSatisfiesRetryFilters(channel, modelName, filters) {
			plan.selectedID = id
			return channel, true
		}
	}
	return nil, false
}

// SkipChannel removes a candidate from this request's snapshot and unconsumed
// retry queue. Channel setup proved it cannot serve this request, so neither
// later rounds nor a rebuilt queue may select it again.
func (plan *ChannelRetryPlan) SkipChannel(channelID int) {
	if plan == nil || channelID <= 0 {
		return
	}
	for i := plan.next; i < len(plan.queue); {
		if plan.queue[i] == channelID {
			if i < plan.firstRoundEnd {
				plan.firstRoundEnd--
			}
			plan.queue = append(plan.queue[:i], plan.queue[i+1:]...)
			continue
		}
		i++
	}
	for i, candidate := range plan.candidates {
		if candidate.Id == channelID {
			plan.candidates = append(plan.candidates[:i], plan.candidates[i+1:]...)
			break
		}
	}
	delete(plan.channels, channelID)
}

func (plan *ChannelRetryPlan) HasNext() bool {
	return plan.HasNextMatching("", nil)
}

// HasNextMatching reports whether a live queued candidate still satisfies the
// request's current filters, consuming candidates that are unavailable or
// filtered out along the way.
func (plan *ChannelRetryPlan) HasNextMatching(modelName string, filters []dto.ChannelFilter) bool {
	for plan != nil && plan.next < len(plan.queue) {
		channel := plan.availableChannel(plan.queue[plan.next])
		if channel != nil && channelSatisfiesRetryFilters(channel, modelName, filters) {
			return true
		}
		plan.next++
	}
	return false
}

// MatchingCandidates returns live candidates in the frozen cost order that
// satisfy the request's current filters.
func (plan *ChannelRetryPlan) MatchingCandidates(modelName string, filters []dto.ChannelFilter) []*model.Channel {
	if plan == nil {
		return nil
	}
	candidates := make([]*model.Channel, 0, len(plan.candidates))
	for _, candidate := range plan.candidates {
		channel := plan.availableChannel(candidate.Id)
		if channel != nil && channelSatisfiesRetryFilters(channel, modelName, filters) {
			candidates = append(candidates, channel)
		}
	}
	return candidates
}

func channelSatisfiesRetryFilters(channel *model.Channel, modelName string, filters []dto.ChannelFilter) bool {
	if len(filters) == 0 {
		return true
	}
	pass, _ := model.ChannelSatisfiesFilters(channel, modelName, filters)
	return pass
}

func (plan *ChannelRetryPlan) HasStarted() bool {
	return plan != nil && plan.started
}

// SelectedChannel preserves the distributor's latest choice when the controller
// takes over, without restarting selection or rewinding the retry queue.
func (plan *ChannelRetryPlan) SelectedChannel() *model.Channel {
	if plan == nil || !plan.started {
		return nil
	}
	return plan.availableChannel(plan.selectedID)
}

func (plan *ChannelRetryPlan) availableChannel(id int) *model.Channel {
	if plan == nil || plan.channels[id] == nil {
		return nil
	}
	channel := plan.channels[id]
	if plan.checkStatus {
		var err error
		channel, err = model.CacheGetChannel(id)
		if err != nil || channel.Status != common.ChannelStatusEnabled || channel.ValidateRoutingConfiguration() != nil {
			return nil
		}
	}
	copy := *channel
	return &copy
}
