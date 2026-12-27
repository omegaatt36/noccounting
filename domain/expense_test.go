package domain_test

import (
	"slices"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
)

func TestExpense_PriceDecimal(t *testing.T) {
	expense := &domain.Expense{Price: 1200}
	got := expense.PriceDecimal()
	expected := decimal.NewFromInt(1200)
	if !got.Equal(expected) {
		t.Errorf("PriceDecimal() = %s, want %s", got, expected)
	}
}

func TestExpense_TotalInBase(t *testing.T) {
	tests := []struct {
		name     string
		base     domain.Currency
		expense  domain.Expense
		expected decimal.Decimal
	}{
		{
			name: "TWD stays as is",
			base: domain.CurrencyTWD,
			expense: domain.Expense{
				Price:    500,
				Currency: domain.CurrencyTWD,
			},
			expected: decimal.NewFromInt(500),
		},
		{
			name: "the base currency ignores a stray rate",
			base: domain.CurrencyTWD,
			expense: domain.Expense{
				Price:        500,
				Currency:     domain.CurrencyTWD,
				ExchangeRate: decimal.NewFromFloat(0.22),
			},
			expected: decimal.NewFromInt(500),
		},
		{
			name: "JPY converted with exchange rate",
			base: domain.CurrencyTWD,
			expense: domain.Expense{
				Price:        1000,
				Currency:     domain.CurrencyJPY,
				ExchangeRate: decimal.NewFromFloat(0.22),
			},
			expected: decimal.NewFromFloat(220),
		},
		{
			name: "TWD converted into a JPY trip",
			base: domain.CurrencyJPY,
			expense: domain.Expense{
				Price:        100,
				Currency:     domain.CurrencyTWD,
				ExchangeRate: decimal.NewFromFloat(4.65),
			},
			expected: decimal.NewFromInt(465),
		},
		{
			name: "JPY with zero exchange rate returns price as is",
			base: domain.CurrencyTWD,
			expense: domain.Expense{
				Price:        1000,
				Currency:     domain.CurrencyJPY,
				ExchangeRate: decimal.Zero,
			},
			expected: decimal.NewFromInt(1000),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.expense.TotalInBase(tt.base)
			if !got.Equal(tt.expected) {
				t.Errorf("TotalInBase(%s) = %s, want %s", tt.base, got, tt.expected)
			}
		})
	}
}

func TestExpense_PaidBy(t *testing.T) {
	several := []domain.Payment{{UserID: "3", Amount: decimal.NewFromInt(1000)}, {UserID: "8", Amount: decimal.NewFromInt(200)}}
	tests := []struct {
		name    string
		expense domain.Expense
		several bool
		want    []domain.Payment
	}{
		{"one person", domain.Expense{Price: 1200, PaidByID: "3"}, false, []domain.Payment{{UserID: "3", Amount: decimal.NewFromInt(1200)}}},
		{"nobody", domain.Expense{Price: 1200}, false, []domain.Payment{{Amount: decimal.NewFromInt(1200)}}},
		{"two people", domain.Expense{Price: 1200, PaidByID: "3", Payments: several}, true, several},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.expense.SeveralPayers(); got != tt.several {
				t.Errorf("SeveralPayers() = %t, want %t", got, tt.several)
			}
			same := func(a, b domain.Payment) bool { return a.UserID == b.UserID && a.Amount.Equal(b.Amount) }
			if got := tt.expense.PaidBy(); !slices.EqualFunc(got, tt.want, same) {
				t.Errorf("PaidBy() = %v, want %v", got, tt.want)
			}
		})
	}
}
