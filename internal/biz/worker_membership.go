package biz

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

const (
	workerMembershipHeartbeat = 5 * time.Second
	workerMembershipTTL       = 20 * time.Second
)

// WorkerMembershipStore keeps one expiring heartbeat per live Platform
// process. It is deliberately process-scoped: Workspace ownership is computed
// locally from the common member view instead of creating one Redis lock per
// Workspace or task.
type WorkerMembershipStore interface {
	Refresh(ctx context.Context, memberID string, ttl time.Duration) ([]string, error)
	Remove(ctx context.Context, memberID string) error
}

// WorkspaceOwner answers whether this process owns a Workspace-scoped worker
// item in the latest healthy membership view.
type WorkspaceOwner interface {
	OwnsWorkspace(workspaceID int64) bool
	OwnershipChanges() <-chan struct{}
}

// WorkspaceWorkerRun is a low-cardinality execution summary. It excludes
// Workspace and user IDs so metrics stay bounded and logs do not expose item lists.
type WorkspaceWorkerRun struct {
	Worker    string
	Trigger   string
	Outcome   string
	Scanned   int
	Owned     int
	Skipped   int
	Processed int
	Produced  int
	Noop      int
	Failed    int
	Duration  time.Duration
}

// BackgroundWorkerObserver is implemented by process-local observability.
type BackgroundWorkerObserver interface {
	ObserveWorkerMembershipRefresh(result string)
	SetWorkerMembership(activeMembers int, failOpen bool)
	ObserveWorkerMembershipChange()
	ObserveWorkspaceWorkerRun(run WorkspaceWorkerRun)
}

func workspaceOwnershipChanges(owner WorkspaceOwner) <-chan struct{} {
	if owner == nil {
		return nil
	}
	return owner.OwnershipChanges()
}

type workspaceWorkerRunObserver interface {
	ObserveWorkspaceWorkerRun(WorkspaceWorkerRun)
}

func observeWorkspaceWorkerRun(owner WorkspaceOwner, run WorkspaceWorkerRun) {
	if observer, ok := owner.(workspaceWorkerRunObserver); ok {
		observer.ObserveWorkspaceWorkerRun(run)
	}
}

func logWorkspaceWorkerRun(logger *log.Helper, run WorkspaceWorkerRun) {
	logger.Infow("msg", "workspace worker run",
		"worker", run.Worker, "trigger", run.Trigger, "outcome", run.Outcome,
		"scanned", run.Scanned, "owned", run.Owned, "skipped", run.Skipped,
		"processed", run.Processed, "produced", run.Produced, "noop", run.Noop, "failed", run.Failed,
		"duration_ms", run.Duration.Milliseconds())
}

// WorkerMembership heartbeats this process and maintains the active member
// snapshot used for rendezvous-hash Workspace assignment.
type WorkerMembership struct {
	store      WorkerMembershipStore
	memberID   string
	heartbeat  time.Duration
	ttl        time.Duration
	now        func() time.Time
	log        *log.Helper
	observer   BackgroundWorkerObserver
	stop       chan struct{}
	done       chan struct{}
	stopOnce   sync.Once
	snapshotMu sync.RWMutex
	members    []string
	refreshed  time.Time
	changed    chan struct{}
	failures   int
	failOpen   bool
}

func NewWorkerMembership(store WorkerMembershipStore, observer BackgroundWorkerObserver, logger log.Logger) *WorkerMembership {
	return &WorkerMembership{
		store: store, memberID: newWorkerMemberID(), heartbeat: workerMembershipHeartbeat,
		ttl: workerMembershipTTL, now: time.Now, log: log.NewHelper(logger), observer: observer,
		stop: make(chan struct{}), done: make(chan struct{}), changed: make(chan struct{}),
	}
}

func newWorkerMemberID() string {
	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		hostname = "platform"
	}
	var boot [8]byte
	if _, err := rand.Read(boot[:]); err == nil {
		return hostname + "/" + hex.EncodeToString(boot[:])
	}
	return hostname + "/" + strconv.FormatInt(time.Now().UnixNano(), 36)
}

func (m *WorkerMembership) Start(context.Context) error {
	if m == nil {
		return nil
	}
	m.log.Infow("msg", "worker membership started", "member_id", m.memberID,
		"heartbeat_ms", m.heartbeat.Milliseconds(), "ttl_ms", m.ttl.Milliseconds())
	m.refresh(context.Background())
	go m.loop()
	return nil
}

func (m *WorkerMembership) Stop(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.stopOnce.Do(func() { close(m.stop) })
	select {
	case <-m.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

func (m *WorkerMembership) loop() {
	defer close(m.done)
	ticker := time.NewTicker(m.heartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			if m.store == nil {
				return
			}
			removeCtx, cancel := context.WithTimeout(context.Background(), m.heartbeat)
			if err := m.store.Remove(removeCtx, m.memberID); err != nil {
				m.log.Warnw("msg", "worker membership remove failed", "member_id", m.memberID, "err", err)
			} else {
				m.log.Infow("msg", "worker membership stopped", "member_id", m.memberID, "removed", true)
			}
			cancel()
			return
		case <-ticker.C:
			m.refresh(context.Background())
		}
	}
}

func (m *WorkerMembership) refresh(ctx context.Context) {
	if m == nil || m.store == nil {
		return
	}
	members, err := m.store.Refresh(ctx, m.memberID, m.ttl)
	if err != nil {
		if m.observer != nil {
			m.observer.ObserveWorkerMembershipRefresh("failure")
		}
		wasFailOpen := m.failOpen
		failOpen, activeMembers, snapshotAge := m.expireStaleSnapshot()
		m.failOpen = failOpen
		m.failures++
		if m.observer != nil {
			m.observer.SetWorkerMembership(activeMembers, failOpen)
		}
		if m.failures == 1 || (!wasFailOpen && failOpen) {
			m.log.Warnw("msg", "worker membership refresh failed", "member_id", m.memberID,
				"consecutive_failures", m.failures, "active_members", activeMembers,
				"snapshot_age_ms", snapshotAge.Milliseconds(), "fail_open", failOpen, "err", err)
		}
		return
	}
	if m.observer != nil {
		m.observer.ObserveWorkerMembershipRefresh("success")
	}
	members = canonicalWorkerMembers(members)
	if len(members) == 0 {
		return
	}
	m.snapshotMu.Lock()
	previous := append([]string(nil), m.members...)
	changed := !equalWorkerMembers(m.members, members)
	m.members = members
	m.refreshed = m.now()
	if changed {
		m.signalOwnershipChangeLocked()
	}
	m.snapshotMu.Unlock()
	m.failOpen = false
	if m.observer != nil {
		m.observer.SetWorkerMembership(len(members), false)
	}
	if m.failures > 0 {
		m.log.Infow("msg", "worker membership refresh recovered", "member_id", m.memberID,
			"previous_failures", m.failures, "active_members", len(members), "fail_open", false)
		m.failures = 0
	}
	if changed {
		if m.observer != nil {
			m.observer.ObserveWorkerMembershipChange()
		}
		m.log.Infow("msg", "worker membership changed", "member_id", m.memberID,
			"previous_members", len(previous), "active_members", len(members),
			"added", workerMemberDifference(members, previous), "removed", workerMemberDifference(previous, members),
			"snapshot_age_ms", 0, "fail_open", false)
	}
}

func (m *WorkerMembership) expireStaleSnapshot() (failOpen bool, activeMembers int, snapshotAge time.Duration) {
	m.snapshotMu.Lock()
	defer m.snapshotMu.Unlock()
	if !m.refreshed.IsZero() {
		snapshotAge = m.now().Sub(m.refreshed)
	}
	if len(m.members) == 0 || m.refreshed.IsZero() || snapshotAge > m.ttl {
		if len(m.members) > 0 {
			m.members = nil
			m.refreshed = time.Time{}
			m.signalOwnershipChangeLocked()
			if m.observer != nil {
				m.observer.ObserveWorkerMembershipChange()
			}
			m.log.Warnw("msg", "worker membership entered fail open", "member_id", m.memberID,
				"snapshot_age_ms", snapshotAge.Milliseconds(), "ttl_ms", m.ttl.Milliseconds())
		}
		return true, 0, snapshotAge
	}
	return false, len(m.members), snapshotAge
}

func (m *WorkerMembership) ObserveWorkspaceWorkerRun(run WorkspaceWorkerRun) {
	if m != nil && m.observer != nil {
		m.observer.ObserveWorkspaceWorkerRun(run)
	}
}

func (m *WorkerMembership) signalOwnershipChangeLocked() {
	if m.changed != nil {
		close(m.changed)
	}
	m.changed = make(chan struct{})
}

func (m *WorkerMembership) OwnershipChanges() <-chan struct{} {
	if m == nil {
		return nil
	}
	m.snapshotMu.RLock()
	defer m.snapshotMu.RUnlock()
	return m.changed
}

// OwnsWorkspace fails open when Redis has never produced a membership view or
// the last view is older than its TTL. Business-level idempotency remains the
// final guard, so an infrastructure outage can duplicate work but cannot leave
// Workspaces permanently unprocessed.
func (m *WorkerMembership) OwnsWorkspace(workspaceID int64) bool {
	if m == nil || workspaceID <= 0 {
		return true
	}
	m.snapshotMu.RLock()
	members := append([]string(nil), m.members...)
	refreshed := m.refreshed
	m.snapshotMu.RUnlock()
	if len(members) == 0 || refreshed.IsZero() || m.now().Sub(refreshed) > m.ttl {
		return true
	}
	return rendezvousWorkspaceOwner(workspaceID, members) == m.memberID
}

func canonicalWorkerMembers(members []string) []string {
	seen := make(map[string]struct{}, len(members))
	out := make([]string, 0, len(members))
	for _, member := range members {
		if member == "" {
			continue
		}
		if _, ok := seen[member]; ok {
			continue
		}
		seen[member] = struct{}{}
		out = append(out, member)
	}
	sort.Strings(out)
	return out
}

func equalWorkerMembers(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func workerMemberDifference(left, right []string) []string {
	rightSet := make(map[string]struct{}, len(right))
	for _, member := range right {
		rightSet[member] = struct{}{}
	}
	difference := make([]string, 0)
	for _, member := range left {
		if _, ok := rightSet[member]; !ok {
			difference = append(difference, member)
		}
	}
	return difference
}

func rendezvousWorkspaceOwner(workspaceID int64, members []string) string {
	var owner string
	var best uint64
	workspace := strconv.FormatInt(workspaceID, 10)
	for _, member := range canonicalWorkerMembers(members) {
		digest := sha256.Sum256([]byte(workspace + "\x00" + member))
		score := binary.BigEndian.Uint64(digest[:8])
		if owner == "" || score > best || (score == best && member < owner) {
			owner, best = member, score
		}
	}
	return owner
}
