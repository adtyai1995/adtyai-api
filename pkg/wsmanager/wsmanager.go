package wsmanager

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

const (
	KindRealtime  = "realtime"
	KindResponses = "responses"

	defaultCloseReason   = "channel disabled or deleted"
	redisChannel         = "new-api:wsmanager:channel-close"
	publishTimeout       = 3 * time.Second
	closeEntryTimeout    = 5 * time.Second
	subscribeInitTimeout = 5 * time.Second
	reconnectBackoffMin  = 1 * time.Second
	reconnectBackoffMax  = 30 * time.Second
	closeWorkerCount     = 4
	closeWorkerQueueSize = 64
)

type entry struct {
	id        uint64
	channelID int
	kind      string
	close     func(reason string)
}

type closeEvent struct {
	ChannelIDs []int  `json:"channel_ids"`
	Reason     string `json:"reason"`
	Origin     string `json:"origin"`
}

var (
	mu       sync.Mutex
	nextID   uint64
	registry = map[int]map[uint64]*entry{}

	originOnce sync.Once
	originID   string

	subscriberOnce sync.Once
)

func Register(channelID int, kind string, close func(reason string)) func() {
	if channelID <= 0 || close == nil {
		return func() {}
	}
	var closeOnce sync.Once
	safeClose := func(reason string) {
		closeOnce.Do(func() {
			close(reason)
		})
	}
	id := atomic.AddUint64(&nextID, 1)
	e := &entry{
		id:        id,
		channelID: channelID,
		kind:      kind,
		close:     safeClose,
	}

	mu.Lock()
	if registry[channelID] == nil {
		registry[channelID] = map[uint64]*entry{}
	}
	registry[channelID][id] = e
	mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			mu.Lock()
			defer mu.Unlock()
			entries := registry[channelID]
			if entries == nil {
				return
			}
			delete(entries, id)
			if len(entries) == 0 {
				delete(registry, channelID)
			}
		})
	}
}

func CloseChannel(channelID int, reason string) int {
	return CloseChannels([]int{channelID}, reason)
}

func CloseChannels(channelIDs []int, reason string) int {
	reason = normalizeReason(reason)
	entries := takeEntries(channelIDs)
	if len(entries) > 0 {
		var wg sync.WaitGroup
		for _, e := range entries {
			if e == nil || e.close == nil {
				continue
			}
			wg.Add(1)
			go func(target *entry) {
				defer wg.Done()
				defer func() {
					if r := recover(); r != nil {
						common.SysError(common.LogText("websocket close callback panicked for channel=%d kind=%s: %v", target.channelID, target.kind, r))
					}
				}()
				target.close(reason)
			}(e)
		}
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		timer := time.NewTimer(closeEntryTimeout)
		select {
		case <-done:
			timer.Stop()
		case <-timer.C:
			common.SysError(common.LogText("timed out after %s closing %d active websocket connection(s), channels=%v", closeEntryTimeout, len(entries), entryChannelIDs(entries)))
		}
		common.SysLog(common.LogText("closed %d active websocket connection(s), channels=%v, kinds=%v, reason=%s", len(entries), entryChannelIDs(entries), entryKindCounts(entries), reason))
	}
	return len(entries)
}

func CloseChannelsAndBroadcast(channelIDs []int, reason string) int {
	// Broadcast concurrently so slow local close callbacks never delay notifying
	// sibling instances over Redis Pub/Sub.
	var broadcastWG sync.WaitGroup
	broadcastWG.Add(1)
	go func() {
		defer broadcastWG.Done()
		if err := PublishCloseChannels(context.Background(), channelIDs, reason); err != nil {
			common.SysLog(common.LogText("failed to publish websocket close event: %v", err))
		}
	}()
	count := CloseChannels(channelIDs, reason)
	broadcastWG.Wait()
	return count
}

func StartSubscriber(ctx context.Context) {
	rdb := common.RDB
	if !common.RedisEnabled || rdb == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	subscriberOnce.Do(func() {
		go func() {
			topic := channelCloseTopic(rdb.Options().DB)
			origin := getOriginID()
			backoff := reconnectBackoffMin
			for {
				if ctx.Err() != nil {
					return
				}
				started := time.Now()
				err := runSubscriberSession(ctx, rdb, topic, origin)
				if ctx.Err() != nil {
					return
				}
				if time.Since(started) >= reconnectBackoffMax {
					backoff = reconnectBackoffMin
				}
				if err != nil {
					common.SysError(common.LogText("websocket close subscriber disconnected (%v), reconnecting in %s", err, backoff))
				} else {
					common.SysError(common.LogText("websocket close subscriber channel closed, reconnecting in %s", backoff))
				}
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				backoff = min(backoff*2, reconnectBackoffMax)
			}
		}()
	})
}

func runSubscriberSession(ctx context.Context, rdb *redis.Client, topic, origin string) error {
	pubsub := rdb.Subscribe(ctx, topic)
	defer pubsub.Close()
	initCtx, cancel := context.WithTimeout(ctx, subscribeInitTimeout)
	_, err := pubsub.Receive(initCtx)
	cancel()
	if err != nil {
		return err
	}
	receiveChannelCloseEvents(ctx, pubsub.Channel(), origin)
	return nil
}

func PublishCloseChannels(ctx context.Context, channelIDs []int, reason string) error {
	rdb := common.RDB
	if !common.RedisEnabled || rdb == nil {
		return nil
	}
	ids := uniqueChannelIDs(channelIDs)
	if len(ids) == 0 {
		return nil
	}
	payload, err := common.Marshal(closeEvent{
		ChannelIDs: ids,
		Reason:     normalizeReason(reason),
		Origin:     getOriginID(),
	})
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pubCtx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	return rdb.Publish(pubCtx, channelCloseTopic(rdb.Options().DB), payload).Err()
}

func channelCloseTopic(database int) string {
	// Redis Pub/Sub crosses logical databases, unlike the cache keys. Include
	// the selected database so independent deployments cannot close each other.
	return fmt.Sprintf("%s:db:%d", redisChannel, database)
}

func receiveChannelCloseEvents(ctx context.Context, ch <-chan *redis.Message, origin string) {
	jobs := make(chan closeEvent, closeWorkerQueueSize)
	var wg sync.WaitGroup
	for i := 0; i < closeWorkerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for event := range jobs {
				CloseChannels(event.ChannelIDs, event.Reason)
			}
		}()
	}
	defer func() {
		close(jobs)
		wg.Wait()
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			var event closeEvent
			if err := common.Unmarshal([]byte(msg.Payload), &event); err != nil {
				common.SysLog(common.LogText("failed to unmarshal websocket close event: %v", err))
				continue
			}
			if event.Origin == origin {
				continue
			}
			select {
			case jobs <- event:
			case <-ctx.Done():
				return
			}
		}
	}
}

func takeEntries(channelIDs []int) []*entry {
	ids := uniqueChannelIDs(channelIDs)
	if len(ids) == 0 {
		return nil
	}

	mu.Lock()
	defer mu.Unlock()

	var entries []*entry
	for _, channelID := range ids {
		for _, e := range registry[channelID] {
			entries = append(entries, e)
		}
		delete(registry, channelID)
	}
	return entries
}

func entryChannelIDs(entries []*entry) []int {
	ids := make([]int, 0, len(entries))
	for _, e := range entries {
		if e != nil {
			ids = append(ids, e.channelID)
		}
	}
	return uniqueChannelIDs(ids)
}

func entryKindCounts(entries []*entry) map[string]int {
	counts := make(map[string]int)
	for _, e := range entries {
		if e == nil {
			continue
		}
		counts[e.kind]++
	}
	return counts
}

func uniqueChannelIDs(channelIDs []int) []int {
	seen := make(map[int]struct{}, len(channelIDs))
	ids := make([]int, 0, len(channelIDs))
	for _, id := range channelIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func normalizeReason(reason string) string {
	if reason == "" {
		return defaultCloseReason
	}
	return reason
}

func getOriginID() string {
	originOnce.Do(func() {
		name := common.NodeName
		if name == "" {
			name = "node"
		}
		originID = fmt.Sprintf("%s-%d-%d", name, os.Getpid(), time.Now().UnixNano())
	})
	return originID
}
