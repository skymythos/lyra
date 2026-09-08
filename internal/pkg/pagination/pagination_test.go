package pagination

import "testing"

func TestNormalizeClamps(t *testing.T) {
	cases := []struct {
		page, size       int
		wantPage, wantSz int
	}{
		{0, 0, 1, DefaultPageSize},
		{-3, -1, 1, DefaultPageSize},
		{2, 20, 2, 20},
		{1, 500, 1, MaxPageSize},
	}
	for _, c := range cases {
		got := Normalize(c.page, c.size)
		if got.Page != c.wantPage || got.PageSize != c.wantSz {
			t.Fatalf("Normalize(%d,%d) = %+v, want page=%d size=%d", c.page, c.size, got, c.wantPage, c.wantSz)
		}
	}
}

func TestOffset(t *testing.T) {
	p := Normalize(3, 20)
	if p.Offset() != 40 {
		t.Fatalf("Offset() = %d, want 40", p.Offset())
	}
}

func TestNewPageHasNext(t *testing.T) {
	p := Normalize(1, 15)
	page := NewPage([]int{1, 2, 3}, 128, p)
	if !page.HasNext {
		t.Fatalf("expected HasNext=true for total=128 on page 1")
	}
	if page.Total != 128 || page.Page != 1 || page.PageSize != 15 {
		t.Fatalf("unexpected page fields: %+v", page)
	}

	last := Normalize(9, 15) // 9*15 = 135 >= 128
	page2 := NewPage([]int{1}, 128, last)
	if page2.HasNext {
		t.Fatalf("expected HasNext=false on last page")
	}
}

func TestNewPageNilItemsRendersEmpty(t *testing.T) {
	page := NewPage[int](nil, 0, Normalize(1, 15))
	if page.Items == nil {
		t.Fatalf("Items should be non-nil empty slice")
	}
	if len(page.Items) != 0 {
		t.Fatalf("Items should be empty")
	}
}
