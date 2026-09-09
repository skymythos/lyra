// Package pagination provides the standard request/response paging shape
// defined in API Spec v2 §0.4.
package pagination

const (
	// DefaultPageSize is used when page_size is omitted or non-positive.
	DefaultPageSize = 15
	// MaxPageSize caps page_size.
	MaxPageSize = 100
)

// Params holds a normalized page request.
type Params struct {
	Page     int
	PageSize int
}

// Normalize clamps page/page_size into valid ranges (page >= 1,
// 1 <= page_size <= MaxPageSize, default DefaultPageSize).
func Normalize(page, pageSize int) Params {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}
	return Params{Page: page, PageSize: pageSize}
}

// Offset returns the SQL OFFSET for the params.
func (p Params) Offset() int {
	return (p.Page - 1) * p.PageSize
}

// Limit returns the SQL LIMIT for the params.
func (p Params) Limit() int {
	return p.PageSize
}

// Page is the response envelope for paginated lists (§0.4).
type Page[T any] struct {
	Items    []T   `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
	HasNext  bool  `json:"has_next"`
}

// NewPage builds a response page. items may be nil (rendered as []).
func NewPage[T any](items []T, total int64, p Params) Page[T] {
	if items == nil {
		items = []T{}
	}
	hasNext := int64(p.Page*p.PageSize) < total
	return Page[T]{
		Items:    items,
		Total:    total,
		Page:     p.Page,
		PageSize: p.PageSize,
		HasNext:  hasNext,
	}
}
