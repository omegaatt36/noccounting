package expense

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/omegaatt36/noccounting/domain"
)

func TestFindDuplicate(t *testing.T) {
	day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	lunch := domain.Expense{Name: "松屋", Price: 1200, Currency: domain.CurrencyJPY, ShoppedAt: day}
	splitA := domain.Expense{Name: "おにぎり", Price: 300, Currency: domain.CurrencyJPY, ShoppedAt: day, ReceiptURL: "/files/9"}
	splitB := domain.Expense{Name: "お茶", Price: 200, Currency: domain.CurrencyJPY, ShoppedAt: day, ReceiptURL: "/files/9"}

	tests := []struct {
		name     string
		expenses []domain.Expense
		currency domain.Currency
		total    uint64
		want     *Duplicate
	}{
		{name: "one expense of the same amount", expenses: []domain.Expense{lunch}, currency: domain.CurrencyJPY, total: 1200, want: &Duplicate{Name: "松屋", Lines: 1}},
		{name: "the lines of one photo add up to it", expenses: []domain.Expense{lunch, splitA, splitB}, currency: domain.CurrencyJPY, total: 500, want: &Duplicate{Name: "おにぎり", Lines: 2}},
		{name: "another amount", expenses: []domain.Expense{lunch, splitA, splitB}, currency: domain.CurrencyJPY, total: 800},
		{name: "the same number in another currency", expenses: []domain.Expense{lunch}, currency: domain.CurrencyTWD, total: 1200},
		{name: "another day", expenses: []domain.Expense{{Name: "松屋", Price: 1200, Currency: domain.CurrencyJPY, ShoppedAt: day.AddDate(0, 0, 1)}}, currency: domain.CurrencyJPY, total: 1200},
		{name: "lines without a photo are not one receipt", expenses: []domain.Expense{{Name: "a", Price: 300, Currency: domain.CurrencyJPY, ShoppedAt: day}, {Name: "b", Price: 200, Currency: domain.CurrencyJPY, ShoppedAt: day}}, currency: domain.CurrencyJPY, total: 500},
		{name: "no total matches nothing", expenses: []domain.Expense{lunch}, currency: domain.CurrencyJPY},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &spyRepo{expenses: tt.expenses}
			svc := NewService(repo, nil, nil)

			got, err := svc.FindDuplicate(t.Context(), testTrip, day, tt.currency, tt.total)
			if err != nil {
				t.Fatal(err)
			}
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Errorf("FindDuplicate() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestFindDuplicate_AsksForThatDayOnly(t *testing.T) {
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)
	day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)

	if _, err := svc.FindDuplicate(t.Context(), testTrip, day, domain.CurrencyJPY, 100); err != nil {
		t.Fatal(err)
	}

	if len(repo.queriedFilters) != 1 {
		t.Fatalf("queried %d times, want once", len(repo.queriedFilters))
	}
	f := repo.queriedFilters[0]
	if f.DateFrom == nil || f.DateTo == nil || !f.DateFrom.Equal(day) || !f.DateTo.Equal(day.Add(24*time.Hour-time.Nanosecond)) {
		t.Errorf("filter = %v to %v, want the whole of %s", f.DateFrom, f.DateTo, day.Format(time.DateOnly))
	}
}

func TestFindDuplicate_PassesOnTheBackendsError(t *testing.T) {
	svc := NewService(&erroringQueryRepo{}, nil, nil)

	_, err := svc.FindDuplicate(t.Context(), testTrip, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), domain.CurrencyJPY, 100)
	if !errors.Is(err, errQueryFailed) {
		t.Errorf("FindDuplicate() error = %v, want the query's error", err)
	}
}

var errQueryFailed = errors.New("trek down")

type erroringQueryRepo struct{ spyRepo }

func (r *erroringQueryRepo) QueryExpensesWithFilter(context.Context, domain.Trip, ExpenseFilter) ([]domain.Expense, error) {
	return nil, errQueryFailed
}
