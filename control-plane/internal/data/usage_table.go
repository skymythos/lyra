package data

import (
	"context"
	"time"
)

const usageRecordsTable = "usage_records"

func (d *Data) analyticsUsageTable(context.Context) (string, error) {
	return usageRecordsTable, nil
}

func utcDay(value time.Time) time.Time {
	value = value.UTC()
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.UTC)
}
