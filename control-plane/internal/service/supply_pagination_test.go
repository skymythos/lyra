package service

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func pageContext(t *testing.T, query string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	request := httptest.NewRequest("GET", "/list"+query, nil)
	context.Request = request
	return context
}

func TestPageSupplyViews(t *testing.T) {
	views := []string{"a", "b", "c", "d", "e"}

	cases := []struct {
		name     string
		query    string
		wantLen  int
		wantPage any
		wantNext any
	}{
		{"no page_size returns everything", "", 5, nil, nil},
		{"first page", "?page=1&page_size=2", 2, 1, true},
		{"middle page", "?page=2&page_size=2", 2, 2, true},
		{"partial last page", "?page=3&page_size=2", 1, 3, false},
		{"beyond the end clamps empty", "?page=9&page_size=2", 0, 9, false},
		{"page_size capped by normalize", "?page=1&page_size=5000", 5, 1, false},
		{"blank page_size returns everything", "?page_size=", 5, nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			context := pageContext(t, tc.query)
			result := pageSupplyViews(context, views)
			items := result["items"].([]string)
			if len(items) != tc.wantLen {
				t.Fatalf("items length = %d, want %d", len(items), tc.wantLen)
			}
			if result["total"] != len(views) {
				t.Fatalf("total = %v, want %d", result["total"], len(views))
			}
			if result["page"] != tc.wantPage {
				t.Fatalf("page = %v, want %v", result["page"], tc.wantPage)
			}
			if result["has_next"] != tc.wantNext {
				t.Fatalf("has_next = %v, want %v", result["has_next"], tc.wantNext)
			}
		})
	}
}
