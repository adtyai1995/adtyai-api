// Package adtylimit 按用户限制每分钟请求数（RPM）、每分钟 token 数（TPM）和同时进行的请求数（任务 7.4）。
// 开了 Redis 用 Redis（多实例共享），没开用进程内存（只适合单实例）。
//
// TPM 是事后累计：token 数在请求结束写消费日志时才加上，同一分钟里并发进来的大请求拦不住，
// 只能挡住之后的请求。
package adtylimit

import (
	"log"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Limits 是一个用户的限额，0 表示不限。
type Limits struct {
	RPM         int
	TPM         int
	Concurrency int
}

// Store 是计数的存放处。
type Store interface {
	// IncrRPM 给这一分钟的请求数加一，返回加之后的值。
	IncrRPM(userID int, minute int64) (int64, error)
	// TPM 返回这一分钟已经累计的 token 数。
	TPM(userID int, minute int64) (int64, error)
	// AddTPM 给这一分钟加上 token 数。
	AddTPM(userID int, minute int64, tokens int64) error
	// Acquire 在没超过上限时登记一个进行中的请求（ttl 后自动过期），返回是否登记成功。
	Acquire(userID int, member string, limit int, now time.Time, ttl time.Duration) (bool, error)
	// Release 去掉一个进行中的请求。
	Release(userID int, member string) error
}

// leaseRenewer 由支持对仍在运行的活跃请求续租的 Store 实现。
type leaseRenewer interface {
	Renew(userID int, member string, now time.Time, ttl time.Duration) error
}

type leaseBatchEntry struct {
	userID int
	member string
	now    time.Time
}

// batchLeaseRenewer 由支持批量续租的 Store 实现（如 Redis pipeline）。
type batchLeaseRenewer interface {
	RenewBatch(entries []leaseBatchEntry, ttl time.Duration) error
}

// storeHandle 为每个 Store 实例提供可比较的句柄 ID，避免直接拿接口 Store 做 map key。
type storeHandle interface {
	storeHandleID() uint64
}

var nextStoreHandleID atomic.Uint64

func allocateStoreHandleID(slot *atomic.Uint64) uint64 {
	if id := slot.Load(); id != 0 {
		return id
	}
	id := nextStoreHandleID.Add(1)
	if slot.CompareAndSwap(0, id) {
		return id
	}
	return slot.Load()
}

// Reason 是拒绝的原因。
type Reason string

const (
	ReasonNone        Reason = ""
	ReasonRPM         Reason = "rpm"
	ReasonTPM         Reason = "tpm"
	ReasonConcurrency Reason = "concurrency"
)

// ConcurrencyTTL 是进行中请求的单次故障回收租期：请求没走到释放（进程崩溃）时，到期自动清掉；
// 仍在运行中的长流式/Realtime 请求会在活跃期间持续续租，直到 release 被调用或超过绝对总租期上限。
const ConcurrencyTTL = 15 * time.Minute

// ConcurrencyRenewInterval 是后台对活跃请求自动续租的周期。
const ConcurrencyRenewInterval = ConcurrencyTTL / 3

// DefaultMaxConcurrencyLeaseDuration 是单条并发租约允许持续续租的绝对最大总时长，
// 防止泄漏的请求永久占用并发名额。
const DefaultMaxConcurrencyLeaseDuration = 24 * time.Hour

var maxConcurrencyLeaseDuration atomic.Int64

func init() {
	maxConcurrencyLeaseDuration.Store(int64(DefaultMaxConcurrencyLeaseDuration))
}

// MaxConcurrencyLeaseDuration 返回当前生效的单条并发租约绝对最大总时长。
func MaxConcurrencyLeaseDuration() time.Duration {
	if v := maxConcurrencyLeaseDuration.Load(); v > 0 {
		return time.Duration(v)
	}
	return DefaultMaxConcurrencyLeaseDuration
}

// SetMaxConcurrencyLeaseDuration 配置单条并发租约绝对最大总时长；非正值将重置为默认值。
func SetMaxConcurrencyLeaseDuration(d time.Duration) {
	if d <= 0 {
		d = DefaultMaxConcurrencyLeaseDuration
	}
	maxConcurrencyLeaseDuration.Store(int64(d))
}

type storeHandleKey struct {
	kind uint8
	id   uint64
}

type activeLeaseKey struct {
	store  storeHandleKey
	userID int
}

type activeLease struct {
	id          uint64
	store       Store
	userID      int
	member      string
	startedAt   time.Time
	lastRenewed time.Time
}

var (
	activeLeasesMu   sync.Mutex
	activeLeaseSeq   atomic.Uint64
	activeLeasesMap  = map[activeLeaseKey]map[uint64]*activeLease{}
	leaseRenewerMu   sync.Mutex
	leaseRenewerStop chan struct{}
	leaseRenewerDone chan struct{}
)

func resolveStoreHandleKey(store Store, fallbackID uint64) storeHandleKey {
	if handle, ok := store.(storeHandle); ok {
		return storeHandleKey{kind: 1, id: handle.storeHandleID()}
	}
	rv := reflect.ValueOf(store)
	if rv.IsValid() && rv.Kind() == reflect.Pointer {
		return storeHandleKey{kind: 2, id: uint64(rv.Pointer())}
	}
	return storeHandleKey{kind: 3, id: fallbackID}
}

func startSharedLeaseRenewer() {
	leaseRenewerMu.Lock()
	defer leaseRenewerMu.Unlock()
	if leaseRenewerStop != nil {
		return
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	leaseRenewerStop = stopCh
	leaseRenewerDone = doneCh
	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(ConcurrencyRenewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case tickNow := <-ticker.C:
				renewAllActiveLeases(tickNow)
			}
		}
	}()
}

// StopSharedLeaseRenewer gracefully stops the shared concurrency lease renewer
// goroutine (for shutdown and tests). Subsequent lease acquisitions lazily restart it.
func StopSharedLeaseRenewer() {
	leaseRenewerMu.Lock()
	stopCh := leaseRenewerStop
	doneCh := leaseRenewerDone
	leaseRenewerStop = nil
	leaseRenewerDone = nil
	leaseRenewerMu.Unlock()
	if stopCh != nil {
		close(stopCh)
		<-doneCh
	}
}

func renewAllActiveLeases(tickNow time.Time) {
	type storeBatch struct {
		store   Store
		entries []leaseBatchEntry
	}
	type expiredLease struct {
		store  Store
		userID int
		member string
		age    time.Duration
	}

	maxDur := MaxConcurrencyLeaseDuration()
	var expired []expiredLease

	activeLeasesMu.Lock()
	if len(activeLeasesMap) == 0 {
		activeLeasesMu.Unlock()
		return
	}
	batches := make(map[storeHandleKey]*storeBatch)
	for key, userLeases := range activeLeasesMap {
		for id, lease := range userLeases {
			if lease == nil || lease.store == nil {
				delete(userLeases, id)
				continue
			}
			if age := tickNow.Sub(lease.startedAt); maxDur > 0 && age >= maxDur {
				delete(userLeases, id)
				stillHeld := false
				for _, other := range userLeases {
					if other != nil && other.member == lease.member {
						stillHeld = true
						break
					}
				}
				if !stillHeld {
					expired = append(expired, expiredLease{
						store:  lease.store,
						userID: lease.userID,
						member: lease.member,
						age:    age,
					})
				}
				continue
			}
			renewNow := lease.lastRenewed.Add(ConcurrencyRenewInterval)
			if tickNow.After(renewNow) {
				renewNow = tickNow
			}
			lease.lastRenewed = renewNow
			group := batches[key.store]
			if group == nil {
				group = &storeBatch{store: lease.store}
				batches[key.store] = group
			}
			group.entries = append(group.entries, leaseBatchEntry{
				userID: lease.userID,
				member: lease.member,
				now:    renewNow,
			})
		}
		if len(userLeases) == 0 {
			delete(activeLeasesMap, key)
		}
	}
	activeLeasesMu.Unlock()

	for _, exp := range expired {
		log.Printf("adtylimit: concurrency lease exceeded max duration %s (age=%s), stopping renewal and releasing user=%d member=%s", maxDur, exp.age, exp.userID, exp.member)
		_ = exp.store.Release(exp.userID, exp.member)
	}

	for _, group := range batches {
		if len(group.entries) == 0 {
			continue
		}
		if batchRenewer, ok := group.store.(batchLeaseRenewer); ok {
			_ = batchRenewer.RenewBatch(group.entries, ConcurrencyTTL)
			continue
		}
		if renewer, ok := group.store.(leaseRenewer); ok {
			for _, entry := range group.entries {
				_ = renewer.Renew(entry.userID, entry.member, entry.now, ConcurrencyTTL)
			}
		}
	}
}

func trackActiveLease(store Store, userID int, member string, now time.Time) func() {
	id := activeLeaseSeq.Add(1)
	key := activeLeaseKey{
		store:  resolveStoreHandleKey(store, id),
		userID: userID,
	}
	lease := &activeLease{
		id:          id,
		store:       store,
		userID:      userID,
		member:      member,
		startedAt:   now,
		lastRenewed: now,
	}
	activeLeasesMu.Lock()
	userLeases := activeLeasesMap[key]
	if userLeases == nil {
		userLeases = map[uint64]*activeLease{}
		activeLeasesMap[key] = userLeases
	}
	userLeases[id] = lease
	activeLeasesMu.Unlock()

	if _, ok := store.(batchLeaseRenewer); ok {
		startSharedLeaseRenewer()
	} else if _, ok := store.(leaseRenewer); ok {
		startSharedLeaseRenewer()
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			shouldRelease := true
			activeLeasesMu.Lock()
			if current := activeLeasesMap[key]; current != nil {
				delete(current, id)
				for _, other := range current {
					if other.member == member {
						shouldRelease = false
						break
					}
				}
				if len(current) == 0 {
					delete(activeLeasesMap, key)
				}
			}
			activeLeasesMu.Unlock()
			if shouldRelease {
				_ = store.Release(userID, member)
			}
		})
	}
}

// MinuteOf 是分钟编号，RPM 和 TPM 都按它分桶。
func MinuteOf(now time.Time) int64 { return now.Unix() / 60 }

// RetryAfter 是到下一分钟还剩的秒数，至少 1 秒。
func RetryAfter(now time.Time) int64 { return max(60-now.Unix()%60, 1) }

// Redis 的键（内存实现直接按分钟和用户分桶）。
func rpmKey(userID int, minute int64) string {
	return "ADTY:RPM:" + strconv.Itoa(userID) + ":" + strconv.FormatInt(minute, 10)
}

func tpmKey(userID int, minute int64) string {
	return "ADTY:TPM:" + strconv.Itoa(userID) + ":" + strconv.FormatInt(minute, 10)
}

func concurrencyKey(userID int) string { return "ADTY:CONC:" + strconv.Itoa(userID) }

// Check 按顺序检查 TPM、并发、RPM（并发被拒时不误扣 RPM）；通过时如果登记了并发，release 非空，请求结束时调用。
func Check(store Store, userID int, limits Limits, member string, now time.Time) (release func(), reason Reason, err error) {
	minute := MinuteOf(now)
	if limits.TPM > 0 {
		used, err := store.TPM(userID, minute)
		if err != nil {
			return nil, ReasonNone, err
		}
		if used >= int64(limits.TPM) {
			return nil, ReasonTPM, nil
		}
	}
	if limits.Concurrency > 0 {
		ok, err := store.Acquire(userID, member, limits.Concurrency, now, ConcurrencyTTL)
		if err != nil {
			return nil, ReasonNone, err
		}
		if !ok {
			return nil, ReasonConcurrency, nil
		}
		release = trackActiveLease(store, userID, member, now)
	}
	if limits.RPM > 0 {
		count, err := store.IncrRPM(userID, minute)
		if err != nil {
			if release != nil {
				release()
			}
			return nil, ReasonNone, err
		}
		if count > int64(limits.RPM) {
			if release != nil {
				release()
			}
			return nil, ReasonRPM, nil
		}
	}
	return release, ReasonNone, nil
}

// KeySubjectID maps a positive token ID to a negative subject key in Store so
// per-Key RPM/TPM/Concurrency counters never collide with positive user IDs.
func KeySubjectID(tokenID int) int {
	if tokenID <= 0 {
		return 0
	}
	return -tokenID
}

// CheckKey enforces per-Key TPM, RPM, and Concurrency limits independently of
// the owning user's limits.
func CheckKey(store Store, tokenID int, limits Limits, member string, now time.Time) (release func(), reason Reason, err error) {
	if tokenID <= 0 {
		return nil, ReasonNone, nil
	}
	return Check(store, KeySubjectID(tokenID), limits, member, now)
}

// AddKeyTPM records token consumption against a specific API key's current minute bucket.
func AddKeyTPM(store Store, tokenID int, minute int64, tokens int64) error {
	if tokenID <= 0 || tokens <= 0 {
		return nil
	}
	return store.AddTPM(KeySubjectID(tokenID), minute, tokens)
}
