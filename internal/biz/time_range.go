package biz

import (
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// ResolveRFC3339Range parses and validates a bounded exact time window.
func ResolveRFC3339Range(fromValue, toValue string, maxDuration time.Duration) (time.Time, time.Time, error) {
	from, fromErr := time.Parse(time.RFC3339, fromValue)
	to, toErr := time.Parse(time.RFC3339, toValue)
	if fromErr != nil || toErr != nil {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "custom range requires RFC3339 from/to")
	}
	return ValidateTimeRange(from, to, maxDuration)
}

// ValidateTimeRange normalizes and validates already parsed time boundaries.
func ValidateTimeRange(from, to time.Time, maxDuration time.Duration) (time.Time, time.Time, error) {
	if !to.After(from) {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "custom range end must be after start")
	}
	if to.Sub(from) > maxDuration {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "custom range exceeds maximum duration")
	}
	return from.UTC(), to.UTC(), nil
}
