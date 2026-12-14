package service

import (
	"context"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func monitorRedisClient(t *testing.T) *redis.Client {
	t.Helper()
	var opt redis.Options
	if socket := os.Getenv("ADTY_TEST_REDIS_SOCKET"); socket != "" {
		opt.Network, opt.Addr = "unix", socket
	} else {
		opt.Addr = miniredis.RunT(t).Addr()
	}
	client := redis.NewClient(&opt)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestMonitorExactHourEdges(t *testing.T) {
	for _, backend := range []string{"local", "redis"} {
		t.Run(backend, func(t *testing.T) {
			setupTraffic(t)
			now := time.Unix(1800000030, 0)
			group := common.GetUUID()
			if backend == "redis" {
				common.RedisEnabled = true
				common.RDB = monitorRedisClient(t)
			}
			write := func(age int64, ok bool) {
				s := trafficSample{trafficSeries: trafficSeries{3, group, "model"}, at: time.Unix(now.Unix()-age, 0), success: ok, ms: 5, kind: "response"}
				if common.RedisEnabled {
					require.NoError(t, s.writeRedis(t.Context(), common.RDB, common.GetUUID()))
				} else {
					s.record()
				}
			}
			write(86400, false)
			for range 97 {
				write(86385, true)
			}
			write(3600, true)
			write(3599, true)
			write(1, false)
			// These completions arrived while other groups were being read.
			// They must not affect earlier counters or recovery evidence.
			write(-1, true)
			write(-1, false)
			for _, name := range []string{"model", ""} {
				rows, err := ReadMonitorTraffic(t.Context(), 3, group, name, now.Unix())
				require.NoError(t, err)
				var ok, bad, recent, latency int64
				for _, m := range rows {
					if m.Time > now.Unix()-86400 {
						ok += m.Success
						bad += m.Failure
						latency += m.LatencyCount
					}
					if m.Time > now.Unix()-3600 {
						recent += m.Success
					}
				}
				require.Equal(t, int64(99), ok)
				require.Equal(t, int64(1), bad)
				require.Equal(t, int64(1), recent)
				require.Equal(t, int64(99), latency)
				require.Equal(t, []bool{false}, rows[len(rows)-1].Streak)
				rows, err = ReadMonitorTraffic(t.Context(), 3, group, name, now.Unix()+1)
				require.NoError(t, err)
				latest := rows[len(rows)-1]
				require.Equal(t, int64(1), latest.Success)
				require.Equal(t, int64(2), latest.Failure)
				require.Len(t, latest.Streak, 3)
			}
		})
	}
}

func TestMonitorRedisHistoryOutlivesHealthEvents(t *testing.T) {
	setupTraffic(t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	common.RedisEnabled, common.RDB = true, client

	key := trafficSeries{site: 3, group: common.GetUUID(), model: "m"}
	at := time.Now().Truncate(time.Minute)
	sample := trafficSample{trafficSeries: key, at: at, success: true, kind: "response", ms: 12}
	require.NoError(t, sample.writeRedis(t.Context(), client, common.GetUUID()))

	generation, err := client.ZRangeByScore(t.Context(), key.key()+":minutes", &redis.ZRangeBy{Min: "0", Max: "0"}).Result()
	require.NoError(t, err)
	require.Len(t, generation, 1)
	reader := MonitorTrafficReader{witnesses: map[string][]trafficWitness{
		key.key(): {{generation: generation[0], until: at.Unix() + trafficMinuteRetention}},
	}}

	indexTTL := client.TTL(t.Context(), key.key()+":minutes").Val()
	require.Greater(t, indexTTL, 24*time.Hour)
	eventTTL := client.TTL(t.Context(), key.eventsKey(at.Unix())).Val()
	require.Greater(t, eventTTL, time.Duration(0))
	require.LessOrEqual(t, eventTTL, time.Duration(TrafficHealthSeconds+120)*time.Second)

	elapsed := time.Duration(TrafficHealthSeconds+121) * time.Second
	server.FastForward(elapsed)
	rows, err := reader.Read(t.Context(), key.site, key.group, key.model, at.Unix()+int64(elapsed/time.Second))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(1), rows[0].Success)
	require.Zero(t, rows[0].Failure)
}

func TestMonitorRedisWriteGapPG18(t *testing.T) {
	t.Cleanup(model.InitColumnNames)
	db := openIsolatedServicePG18DB(t)
	model.InitColumnNames()
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.Less(t, version, 190000)
	setupTraffic(t)
	common.RedisEnabled = true
	common.RDB = monitorRedisClient(t)
	now := time.Now()
	group := common.GetUUID()
	s := trafficSample{trafficSeries: trafficSeries{3, group, "m"}, at: now, success: true}
	for range 100 {
		require.NoError(t, s.writeRedis(t.Context(), common.RDB, common.GetUUID()))
	}
	broken := redis.NewClient(common.RDB.Options())
	require.NoError(t, broken.Close())
	q := new(trafficQueue)
	s.success = false
	for range 5 {
		require.True(t, q.enqueue(trafficWrite{sample: s, client: broken}))
	}
	require.NoError(t, q.drain(t.Context()))
	trafficLoss.drain(t.Context())
	// Simulate a fresh reader with no knowledge of the writer's local gaps.
	trafficLoss.mu.Lock()
	delete(trafficLoss.until, s.key())
	delete(trafficLoss.until, (trafficSeries{3, group, ""}).key())
	trafficLoss.mu.Unlock()
	for _, name := range []string{"m", ""} {
		rows, err := ReadMonitorTraffic(t.Context(), 3, group, name, now.Unix())
		require.ErrorIs(t, err, errTrafficIncomplete)
		require.Empty(t, rows)
		_, err = ReadMonitorTraffic(t.Context(), 4, group, name, now.Unix())
		require.NoError(t, err)
		_, err = ReadMonitorTraffic(t.Context(), 3, group, name, now.Unix()+86460)
		require.NoError(t, err)
	}
	_, err := ReadMonitorTraffic(t.Context(), 3, group, "other", now.Unix())
	require.NoError(t, err)
}

func TestMonitorMissingMinuteCannotEraseOutage(t *testing.T) {
	setupTraffic(t)
	common.RedisEnabled, common.RDB = true, monitorRedisClient(t)
	ctx := t.Context()
	now := time.Now().Truncate(time.Minute)
	key := trafficSeries{3, common.GetUUID(), "m"}
	s := trafficSample{trafficSeries: key, at: now.Add(-time.Minute), success: true}
	for range 100 {
		require.NoError(t, s.writeRedis(ctx, common.RDB, common.GetUUID()))
	}
	s.success, s.at = false, now
	for range 5 {
		require.NoError(t, s.writeRedis(ctx, common.RDB, common.GetUUID()))
	}
	rows, err := ReadMonitorTraffic(ctx, 3, key.group, "m", now.Unix())
	require.NoError(t, err)
	require.Equal(t, int64(5), rows[len(rows)-1].Failure)
	minute := strconv.FormatInt(now.Unix(), 10)
	require.Equal(t, int64(1), common.RDB.ZRemRangeByScore(ctx, key.key(), minute, minute).Val())
	for _, offset := range []int64{0, 720, 43260} {
		_, err = ReadMonitorTraffic(ctx, 3, key.group, "m", now.Unix()+offset)
		require.ErrorIs(t, err, errTrafficIncomplete)
	}
	rows, err = ReadMonitorTraffic(ctx, 3, key.group, "", now.Unix())
	require.NoError(t, err)
	require.Equal(t, int64(5), rows[len(rows)-1].Failure)
	// A v3 series without the new index must also reject orphan events.
	require.NoError(t, common.RDB.Del(ctx, key.key(), key.key()+":minutes").Err())
	_, err = ReadMonitorTraffic(ctx, 3, key.group, "m", now.Unix())
	require.ErrorIs(t, err, errTrafficIncomplete)
}

func TestMonitorRetryAndShutdownGapsPG18(t *testing.T) {
	t.Cleanup(model.InitColumnNames)
	db := openIsolatedServicePG18DB(t)
	model.InitColumnNames()
	setupTraffic(t)
	common.RedisEnabled = true
	key := trafficSeries{3, common.GetUUID(), "m"}
	sample := trafficSample{trafficSeries: key, at: time.Now()}
	require.NoError(t, model.WriteOptionStoreRaw(db, trafficGapsKey, "{}"))
	lock := db.Begin()
	require.NoError(t, lock.Error)
	defer lock.Rollback()
	_, _, err := model.LockOptionStoreRow(lock, trafficGapsKey)
	require.NoError(t, err)
	// Observe a failed, timed-out transaction. The remote reader only uses
	// SQL; nothing on the affected writer nudges it to retry.
	var writer trafficGapTracker
	writer.mark(sample)
	require.Eventually(t, func() bool {
		writer.mu.Lock()
		defer writer.mu.Unlock()
		return !writer.dirty && writer.flushing != nil
	}, time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		writer.mu.Lock()
		defer writer.mu.Unlock()
		return writer.dirty && writer.flushing != nil
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, lock.Rollback().Error)
	require.Eventually(t, func() bool {
		r := NewMonitorTrafficReader(t.Context())
		return r.gaps[key.key()] > sample.at.Unix()
	}, 5*time.Second, 20*time.Millisecond)
	writer.drain(t.Context())

	// Two workers are blocked in a connection attempt. The last job never
	// starts, but its model and group must still be recorded at shutdown.
	started := make(chan struct{}, 2)
	client := redis.NewClient(&redis.Options{MaxRetries: -1, Dialer: func(ctx context.Context, _, _ string) (net.Conn, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	defer client.Close()
	q := new(trafficQueue)
	var queued trafficSeries
	for range 3 {
		queued = trafficSeries{3, common.GetUUID(), "m"}
		require.True(t, q.enqueue(trafficWrite{sample: trafficSample{trafficSeries: queued, at: sample.at}, client: client}))
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("no worker reached Redis")
		}
	}
	stop, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, q.drain(stop), context.Canceled)
	require.NoError(t, q.drain(t.Context()))
	trafficLoss.drain(t.Context())
	r := NewMonitorTrafficReader(t.Context())
	for _, name := range []string{"m", ""} {
		queued.model = name
		require.Greater(t, r.gaps[queued.key()], sample.at.Unix())
	}
}

// A complete loss of the index and summaries used to invent a clean history
// as soon as one hundred later requests succeeded. Use a second reader with
// no in-process knowledge of the lost generation.
func TestMonitorLostGenerationPG18(t *testing.T) {
	t.Cleanup(model.InitColumnNames)
	db := openIsolatedServicePG18DB(t)
	model.InitColumnNames()
	setupTraffic(t)
	common.RedisEnabled, common.RDB = true, monitorRedisClient(t)
	ctx := t.Context()
	t.Cleanup(func() { trafficLoss.drain(context.Background()) })
	now := time.Now().Truncate(time.Minute)
	for _, whole := range []bool{false, true} {
		key := trafficSeries{site: 3, group: common.GetUUID(), model: "m"}
		rollup := trafficSeries{site: 3, group: key.group}
		lost := now.Add(-11 * time.Minute)
		sample := trafficSample{trafficSeries: key, at: lost}
		for range 5 {
			require.NoError(t, sample.writeRedis(ctx, common.RDB, common.GetUUID()))
		}
		trafficLoss.drain(ctx)
		var ledger map[string]int64
		found, err := model.ReadOptionStoreJSON(db, trafficGapsKey, &ledger)
		require.NoError(t, err)
		require.True(t, found)
		// Delete only the keys belonging to this test, including all time slices
		// for the full-cache-loss case. Other test suites may share the socket.
		keys := []string{key.key(), key.key() + ":minutes"}
		if whole {
			keys = append(keys, key.secondsKey(lost.Unix()), key.eventsKey(lost.Unix()), rollup.key(), rollup.key()+":minutes", rollup.secondsKey(lost.Unix()), rollup.eventsKey(lost.Unix()))
		}
		require.NoError(t, common.RDB.Del(ctx, keys...).Err())
		sample.success, sample.at = true, now
		for range 100 {
			require.NoError(t, sample.writeRedis(ctx, common.RDB, common.GetUUID()))
		}
		trafficLoss.drain(ctx)
		trafficLoss.mu.Lock()
		for k := range ledger {
			delete(trafficLoss.until, k)
		}
		trafficLoss.mu.Unlock()
		for _, off := range []int64{0, 49 * 60, 50 * 60, 86400 - 660} {
			rows, err := ReadMonitorTraffic(ctx, 3, key.group, "m", now.Unix()+off)
			require.ErrorIs(t, err, errTrafficIncomplete)
			require.Empty(t, rows)
		}
		roll, err := ReadMonitorTraffic(ctx, 3, key.group, "", now.Unix())
		if whole {
			require.ErrorIs(t, err, errTrafficIncomplete)
		} else {
			require.NoError(t, err)
			require.Len(t, roll, 2)
			require.Equal(t, int64(5), roll[0].Failure)
		}
		_, err = ReadMonitorTraffic(ctx, 4, key.group, "m", now.Unix())
		require.NoError(t, err)
		_, err = ReadMonitorTraffic(ctx, 3, key.group, "m", lost.Unix()+86460)
		require.NoError(t, err)
	}
}
