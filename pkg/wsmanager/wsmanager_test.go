package wsmanager

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegisterCloseAndPanicRecovery(t *testing.T) {
	var called atomic.Int32
	var gotReason atomic.Value

	unreg1 := Register(9001, KindRealtime, func(reason string) {
		called.Add(1)
		gotReason.Store(reason)
	})
	t.Cleanup(unreg1)

	unregPanic := Register(9001, KindResponses, func(reason string) {
		panic("boom")
	})
	t.Cleanup(unregPanic)

	closed := CloseChannel(9001, "channel disabled")
	assert.Equal(t, 2, closed)
	assert.Equal(t, int32(1), called.Load())
	assert.Equal(t, "channel disabled", gotReason.Load())

	// Second close on the same channel finds no remaining connections.
	assert.Equal(t, 0, CloseChannel(9001, "again"))
}

func TestCloseChannelsAndBroadcastDoesNotWaitForSlowLocalClose(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	prevEnabled := common.RedisEnabled
	prevRDB := common.RDB
	common.RedisEnabled = true
	common.RDB = rdb
	t.Cleanup(func() {
		common.RedisEnabled = prevEnabled
		common.RDB = prevRDB
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	topic := channelCloseTopic(rdb.Options().DB)
	sub := rdb.Subscribe(ctx, topic)
	defer sub.Close()
	_, err := sub.Receive(ctx)
	require.NoError(t, err)
	msgCh := sub.Channel()

	localStarted := make(chan struct{})
	releaseLocal := make(chan struct{})
	unreg := Register(9101, KindRealtime, func(reason string) {
		close(localStarted)
		<-releaseLocal
	})
	t.Cleanup(unreg)

	done := make(chan int, 1)
	go func() {
		done <- CloseChannelsAndBroadcast([]int{9101}, "rotated")
	}()

	select {
	case <-localStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for local close callback to start")
	}

	// S06-P1-06: Redis broadcast must arrive while the slow local close callback is still blocked.
	select {
	case msg := <-msgCh:
		var ev closeEvent
		require.NoError(t, json.Unmarshal([]byte(msg.Payload), &ev))
		assert.Equal(t, []int{9101}, ev.ChannelIDs)
		assert.Equal(t, "rotated", ev.Reason)
	case <-time.After(2 * time.Second):
		t.Fatal("broadcast was blocked by slow local close callback")
	}

	close(releaseLocal)
	select {
	case count := <-done:
		assert.Equal(t, 1, count)
	case <-time.After(2 * time.Second):
		t.Fatal("CloseChannelsAndBroadcast did not return after local close finished")
	}
}

func TestReceiveChannelCloseEventsAsyncWorkerPool(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var selfClosed atomic.Int32
	unregSelf := Register(9200, KindRealtime, func(string) { selfClosed.Add(1) })
	t.Cleanup(unregSelf)

	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	unregSlow := Register(9201, KindRealtime, func(string) {
		close(slowStarted)
		<-releaseSlow
	})
	t.Cleanup(unregSlow)

	fastDone := make(chan struct{})
	unregFast := Register(9202, KindResponses, func(string) {
		close(fastDone)
	})
	t.Cleanup(unregFast)

	ch := make(chan *redis.Message, 8)
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		receiveChannelCloseEvents(ctx, ch, "self-node")
	}()

	marshalMsg := func(ev closeEvent) *redis.Message {
		raw, err := json.Marshal(ev)
		require.NoError(t, err)
		return &redis.Message{Payload: string(raw)}
	}

	// Same-origin events must be ignored.
	ch <- marshalMsg(closeEvent{ChannelIDs: []int{9200}, Reason: "ignore", Origin: "self-node"})
	// Remote slow event followed immediately by a second remote event.
	ch <- marshalMsg(closeEvent{ChannelIDs: []int{9201}, Reason: "slow", Origin: "peer-1"})
	ch <- marshalMsg(closeEvent{ChannelIDs: []int{9202}, Reason: "fast", Origin: "peer-2"})

	select {
	case <-slowStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("slow close event was not dispatched")
	}

	// S06-P1-06: fast event must finish even while slow event is still blocked.
	select {
	case <-fastDone:
	case <-time.After(2 * time.Second):
		t.Fatal("fast close event was blocked behind slow close event")
	}

	assert.Equal(t, int32(0), selfClosed.Load(), "same-origin close event should be skipped")

	close(releaseSlow)
	close(ch)
	select {
	case <-loopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("receiveChannelCloseEvents did not exit cleanly after channel close")
	}
}
