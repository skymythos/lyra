// Package idcodec generates snowflake-style bigint IDs and encodes them for API
// responses as <prefix>_<base36> (e.g. u_3f9a2, ws_1a2b3). Storage uses the raw
// bigint; the encoded form is the stable external identifier.
package idcodec

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Prefix enumerates the external-ID namespaces used across the platform.
const (
	PrefixUser           = "u"
	PrefixWorkspace      = "ws"
	PrefixMember         = "m"
	PrefixAPIKey         = "key"
	PrefixExport         = "exp"
	PrefixBillingExport  = "bex"
	PrefixNotification   = "notif"
	PrefixClosure        = "cls"
	PrefixInvite         = "inv"
	PrefixBillingRec     = "b"
	PrefixTopup          = "ts"
	PrefixRoutingRule    = "route"
	PrefixInvoice        = "inv_rec"
	PrefixAudit          = "audit"
	PrefixLegalBroadcast = "lnb"
	PrefixAnnouncement   = "ann"
	PrefixNews           = "news"
)

// epoch is the custom snowflake epoch: 2024-01-01T00:00:00Z (ms).
const epoch int64 = 1704067200000

var (
	mu       sync.Mutex
	lastMs   int64
	sequence int64
)

// New returns a new monotonic snowflake bigint. Layout: 41-bit ms timestamp
// (since epoch) << 12 | 12-bit per-ms sequence. Node bits are omitted; app-side
// generation on a single writer plus the sequence is sufficient for uniqueness
// at platform scale, and IDs stay time-sortable.
func New() int64 {
	mu.Lock()
	defer mu.Unlock()

	now := time.Now().UnixMilli()
	if now == lastMs {
		sequence = (sequence + 1) & 0xFFF
		if sequence == 0 {
			// sequence exhausted this ms: spin to the next millisecond.
			for now <= lastMs {
				now = time.Now().UnixMilli()
			}
		}
	} else {
		sequence = 0
	}
	lastMs = now

	return ((now - epoch) << 12) | sequence
}

// Encode renders a raw bigint ID as prefix_<base36>.
func Encode(prefix string, id int64) string {
	if id < 0 {
		id = 0
	}
	return prefix + "_" + strconv.FormatInt(id, 36)
}

// Decode parses a prefix_<base36> external ID back to (prefix, rawID). It
// validates the prefix when expectedPrefix is non-empty.
func Decode(expectedPrefix, encoded string) (int64, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return 0, errors.New("idcodec: empty id")
	}
	idx := strings.LastIndexByte(encoded, '_')
	if idx <= 0 || idx == len(encoded)-1 {
		return 0, fmt.Errorf("idcodec: malformed id %q", encoded)
	}
	prefix := encoded[:idx]
	if expectedPrefix != "" && prefix != expectedPrefix {
		return 0, fmt.Errorf("idcodec: id %q has prefix %q, want %q", encoded, prefix, expectedPrefix)
	}
	raw, err := strconv.ParseInt(encoded[idx+1:], 36, 64)
	if err != nil {
		return 0, fmt.Errorf("idcodec: invalid id body in %q: %w", encoded, err)
	}
	return raw, nil
}
