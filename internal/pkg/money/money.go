// Package money provides exact decimal values for usage settlement and legacy
// conversions for product features whose storage contract is integer US cents.
package money

// CentsToUSD converts integer US cents to a USD float (2 decimals of scale).
func CentsToUSD(cents int64) float64 {
	return float64(cents) / 100.0
}
