package domain_test

import (
	"testing"

	"github.com/omegaatt36/noccounting/domain"
)

func TestReceiptAnalysis_ItemsAgainstTotal(t *testing.T) {
	tests := []struct {
		name       string
		total      uint64
		prices     []int64
		wantSum    uint64
		wantExceed bool
	}{
		{name: "lines short of the total, as tax left out", total: 1100, prices: []int64{600, 400}, wantSum: 1000},
		{name: "lines that reach the total", total: 1000, prices: []int64{600, 400}, wantSum: 1000},
		{name: "a discount line is left out of the sum", total: 100, prices: []int64{60, 40, -10}, wantSum: 100},
		{name: "prices before a discount", total: 900, prices: []int64{600, 400}, wantSum: 1000, wantExceed: true},
		{name: "the total listed as a line", total: 420, prices: []int64{150, 420}, wantSum: 570, wantExceed: true},
		{name: "no lines", total: 500, wantSum: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			analysis := &domain.ReceiptAnalysis{Total: tt.total}
			for _, price := range tt.prices {
				analysis.Items = append(analysis.Items, domain.ReceiptItem{Price: price})
			}

			if got := analysis.ItemsTotal(); got != tt.wantSum {
				t.Errorf("ItemsTotal() = %d, want %d", got, tt.wantSum)
			}
			if got := analysis.ItemsExceedTotal(); got != tt.wantExceed {
				t.Errorf("ItemsExceedTotal() = %v, want %v", got, tt.wantExceed)
			}
		})
	}
}
