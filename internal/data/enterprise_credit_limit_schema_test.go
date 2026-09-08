package data

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestEnterpriseCreditLimitSchemaDefinesExactNonNegativeWalletField(t *testing.T) {
	columnPattern := regexp.MustCompile(`credit_limit_usd\s+numeric\(38,18\)\s+NOT NULL DEFAULT 0`)
	content, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	if !columnPattern.MatchString(sql) ||
		!strings.Contains(sql, "ck_wallet_credit_limit_nonnegative") ||
		!strings.Contains(sql, "credit_limit_usd >= 0") {
		t.Fatal("canonical schema does not define the exact non-negative wallet credit limit")
	}
}
