package catalog_test

import (
	"testing"

	"github.com/Falasefemi2/ticket/internal/catalog"
)

func TestNormalizePage(t *testing.T) {
	tests := []struct {
		name       string
		limit      int
		offset     int
		wantLimit  int
		wantOffset int
	}{
		{name: "explicit values are kept", limit: 50, offset: 20, wantLimit: 50, wantOffset: 20},
		{
			name:       "zero limit becomes the default",
			limit:      0,
			offset:     0,
			wantLimit:  catalog.DefaultLimit,
			wantOffset: 0,
		},
		{
			name:       "negative limit becomes the default",
			limit:      -1,
			offset:     5,
			wantLimit:  catalog.DefaultLimit,
			wantOffset: 5,
		},
		{
			name:       "limit is capped",
			limit:      5000,
			offset:     0,
			wantLimit:  catalog.MaxLimit,
			wantOffset: 0,
		},
		{name: "negative offset is clamped", limit: 10, offset: -10, wantLimit: 10, wantOffset: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := catalog.NormalizePage(tc.limit, tc.offset)

			if got.Limit != tc.wantLimit {
				t.Errorf("Limit = %d, want %d", got.Limit, tc.wantLimit)
			}
			if got.Offset != tc.wantOffset {
				t.Errorf("Offset = %d, want %d", got.Offset, tc.wantOffset)
			}
		})
	}
}

func TestNormalizePageIsIdempotent(t *testing.T) {
	once := catalog.NormalizePage(5000, -3)
	twice := catalog.NormalizePage(once.Limit, once.Offset)

	if once != twice {
		t.Errorf("NormalizePage is not idempotent: %+v then %+v", once, twice)
	}
}
