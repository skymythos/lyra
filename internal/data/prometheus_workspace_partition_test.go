package data

import (
	"reflect"
	"strconv"
	"testing"
)

func TestWorkspaceMetricMatchersMirrorAlloyHashmod(t *testing.T) {
	t.Parallel()

	tests := []struct {
		workspaceID int64
		bucket      string
	}{
		{workspaceID: 9, bucket: `workspace_bucket="2"`},
		{workspaceID: 332449848688641, bucket: `workspace_bucket="0"`},
		{workspaceID: 338748160557056, bucket: `workspace_bucket="0"`},
	}
	for _, test := range tests {
		got := workspaceMetricMatchers(test.workspaceID)
		want := []string{
			`workspace_id="` + fmtInt64(test.workspaceID) + `"`,
			test.bucket,
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("workspace %d matchers = %v, want %v", test.workspaceID, got, want)
		}
	}
}

func fmtInt64(value int64) string {
	return strconv.FormatInt(value, 10)
}
