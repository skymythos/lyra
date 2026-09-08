package data

import (
	"crypto/md5"
	"fmt"
	"strconv"
	"strings"
)

const workspacePartitionBucketModulus uint32 = 4

// workspaceMetricMatchers mirrors Prometheus relabel's hashmod action used by
// the metrics collector. Keeping the original ID and its derived bucket in
// every Workspace-scoped query lets GreptimeDB prune three of four first-level
// physical partitions without making the bucket an API-visible identifier.
func workspaceMetricMatchers(workspaceID int64) []string {
	value := strconv.FormatInt(workspaceID, 10)
	digest := md5.Sum([]byte(value)) // #nosec G401 -- compatibility hash, not cryptography.
	var remainder uint32
	for _, part := range digest {
		remainder = (remainder*256 + uint32(part)) % workspacePartitionBucketModulus
	}
	return []string{
		fmt.Sprintf(`workspace_id="%s"`, value),
		fmt.Sprintf(`workspace_bucket="%d"`, remainder),
	}
}

func workspaceMetricSelector(workspaceID int64) string {
	return strings.Join(workspaceMetricMatchers(workspaceID), ",")
}
