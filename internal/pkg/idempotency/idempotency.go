// Package idempotency implements the Idempotency-Key mechanism from API Spec
// v2 §0.6: POST mutation endpoints carry a client-generated Idempotency-Key
// header; the same key replayed within 24h returns the stored response without
// re-executing side effects. Backed by Redis with a 24h TTL.
package idempotency

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// TTL is the replay window for stored idempotent responses.
const TTL = 24 * time.Hour

// PendingTTL bounds an abandoned first execution. The owner token prevents a
// late handler from completing a claim that another replica already took over.
const PendingTTL = 5 * time.Minute

// Record is the stored response for a completed idempotent request.
type Record struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// Store persists idempotent responses keyed by a hash of (user, endpoint, key).
type Store struct {
	rdb redis.UniversalClient
}

// Claim is the opaque ownership proof for one first execution.
type Claim struct {
	resultKey string
	claimKey  string
	pending   string
}

type pendingRecord struct {
	State string `json:"state"`
	Owner string `json:"owner"`
}

// NewStore builds a Store over the given Redis client.
func NewStore(rdb redis.UniversalClient) *Store {
	return &Store{rdb: rdb}
}

// keyHash derives the Redis key: idem:{sha256(userID:endpoint:clientKey)}.
func keyHash(userID int64, endpoint, clientKey string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s:%s", userID, endpoint, clientKey)))
	return "idem:" + hex.EncodeToString(sum[:])
}

// ErrNotFound indicates no stored record for the key (first request).
var ErrNotFound = errors.New("idempotency: no record")

// ErrInProgress reports that another replica owns the first execution.
var ErrInProgress = errors.New("idempotency: request is in progress")

// ErrClaimLost reports that the pending lease expired or changed owner before
// the response could be committed.
var ErrClaimLost = errors.New("idempotency: claim lost")

var beginScript = redis.NewScript(`
local completed = redis.call('GET', KEYS[1])
if completed then
  return {0, completed}
end
if redis.call('EXISTS', KEYS[2]) == 1 then
  return {-1, ''}
end
redis.call('PSETEX', KEYS[2], ARGV[2], ARGV[1])
return {1, ''}
`)

var completeScript = redis.NewScript(`
if redis.call('GET', KEYS[2]) ~= ARGV[1] then
  return 0
end
redis.call('PSETEX', KEYS[1], ARGV[3], ARGV[2])
redis.call('DEL', KEYS[2])
return 1
`)

var abortScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

// Begin atomically elects one first executor or returns the completed replay.
// A concurrent pending owner receives ErrInProgress and must not run business
// side effects.
func (s *Store) Begin(ctx context.Context, userID int64, endpoint, clientKey string) (*Record, *Claim, error) {
	if s == nil || s.rdb == nil || clientKey == "" {
		return nil, nil, ErrNotFound
	}
	resultKey := keyHash(userID, endpoint, clientKey)
	claimKey := resultKey + ":claim"
	pendingBytes, err := json.Marshal(pendingRecord{State: "pending", Owner: uuid.NewString()})
	if err != nil {
		return nil, nil, err
	}
	pending := string(pendingBytes)
	raw, err := beginScript.Run(ctx, s.rdb, []string{resultKey, claimKey}, pending, PendingTTL.Milliseconds()).Slice()
	if err != nil {
		return nil, nil, err
	}
	if len(raw) != 2 {
		return nil, nil, fmt.Errorf("idempotency: invalid begin result")
	}
	created, err := redisResultInt64(raw[0])
	if err != nil {
		return nil, nil, err
	}
	if created == 1 {
		return nil, &Claim{resultKey: resultKey, claimKey: claimKey, pending: pending}, nil
	}
	if created == -1 {
		return nil, nil, ErrInProgress
	}
	existing := redisResultString(raw[1])
	var inFlight pendingRecord
	if json.Unmarshal([]byte(existing), &inFlight) == nil && inFlight.State == "pending" && inFlight.Owner != "" {
		return nil, nil, ErrInProgress
	}
	var record Record
	if err := json.Unmarshal([]byte(existing), &record); err != nil {
		return nil, nil, err
	}
	return &record, nil, nil
}

// Complete replaces the caller-owned pending marker with the replay record.
func (s *Store) Complete(ctx context.Context, claim *Claim, status int, body json.RawMessage) error {
	if s == nil || s.rdb == nil || claim == nil {
		return ErrClaimLost
	}
	raw, err := json.Marshal(Record{Status: status, Body: body})
	if err != nil {
		return err
	}
	ok, err := completeScript.Run(ctx, s.rdb, []string{claim.resultKey, claim.claimKey}, claim.pending, raw, TTL.Milliseconds()).Int64()
	if err != nil {
		return err
	}
	if ok != 1 {
		return ErrClaimLost
	}
	return nil
}

// Abort releases a caller-owned pending marker after handler failure.
func (s *Store) Abort(ctx context.Context, claim *Claim) error {
	if s == nil || s.rdb == nil || claim == nil {
		return nil
	}
	return abortScript.Run(ctx, s.rdb, []string{claim.claimKey}, claim.pending).Err()
}

func redisResultString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	default:
		return fmt.Sprint(v)
	}
}

func redisResultInt64(value any) (int64, error) {
	return strconv.ParseInt(redisResultString(value), 10, 64)
}

// Get returns the stored record for the key, or ErrNotFound.
func (s *Store) Get(ctx context.Context, userID int64, endpoint, clientKey string) (*Record, error) {
	if s == nil || s.rdb == nil || clientKey == "" {
		return nil, ErrNotFound
	}
	raw, err := s.rdb.Get(ctx, keyHash(userID, endpoint, clientKey)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var rec Record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// Save stores the response for the key with the 24h TTL. A no-op when clientKey
// is empty (idempotency not requested).
func (s *Store) Save(ctx context.Context, userID int64, endpoint, clientKey string, status int, body json.RawMessage) error {
	if s == nil || s.rdb == nil || clientKey == "" {
		return nil
	}
	raw, err := json.Marshal(Record{Status: status, Body: body})
	if err != nil {
		return err
	}
	return s.rdb.Set(ctx, keyHash(userID, endpoint, clientKey), raw, TTL).Err()
}
