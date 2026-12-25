package expense

import (
	"errors"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
)

func TestRecordTransfer_RecordsOnlyWhatOnePersonOwesTheOther(t *testing.T) {
	// 9 owes two people and 3 is owed by two, so either end alone names the wrong payment.
	owed := &domain.Settlement{Transfers: []domain.Transfer{
		{FromID: "9", ToID: "8", Amount: decimal.NewFromInt(100)},
		{FromID: "8", ToID: "3", Amount: decimal.NewFromInt(200)},
		{FromID: "9", ToID: "3", Amount: decimal.NewFromInt(300)},
	}}
	repo := &spyRepo{settlement: owed}
	svc := NewService(repo, nil, nil)

	got, err := svc.RecordTransfer(t.Context(), testTrip, "9", "3", time.Now())
	if err != nil {
		t.Fatalf("RecordTransfer() error = %v", err)
	}
	if len(repo.transfers) != 1 || !repo.transfers[0].Amount.Equal(decimal.NewFromInt(300)) || !got.Amount.Equal(decimal.NewFromInt(300)) {
		t.Errorf("recorded %+v and answered %+v, want the 300 that 9 owes 3", repo.transfers, got)
	}

	if _, err := svc.RecordTransfer(t.Context(), testTrip, "3", "9", time.Now()); !errors.Is(err, domain.ErrTransferNotOwed) {
		t.Errorf("RecordTransfer() the other way error = %v, want ErrTransferNotOwed", err)
	}
	if len(repo.transfers) != 1 {
		t.Errorf("recorded %+v, want nothing for a payment nobody owes", repo.transfers)
	}
}

func TestGetTodaySummary_AsksForTheWholeDayInTheGivenZone(t *testing.T) {
	zone := time.FixedZone("far", 14*60*60)
	repo := &spyRepo{}
	before := time.Now().In(zone)

	if _, err := NewService(repo, nil, nil).GetTodaySummary(t.Context(), testTrip, zone); err != nil {
		t.Fatalf("GetTodaySummary() error = %v", err)
	}

	from, to := *repo.queriedFilters[0].DateFrom, *repo.queriedFilters[0].DateTo
	if from.Location() != zone || from.Hour() != 0 || from.Minute() != 0 || from.After(before) {
		t.Errorf("from = %v, want midnight of the current day in %v", from, zone)
	}
	if want := from.Add(24*time.Hour - time.Nanosecond); !to.Equal(want) {
		t.Errorf("to = %v, want the day's last moment %v", to, want)
	}
}

// A difference of exactly a fifth is read as tax, and one unit more is not.
func TestLines_SpreadUpToAFifthOfThem(t *testing.T) {
	tests := []struct {
		name       string
		total      uint64
		wantLines  int
		wantSpread int64
		wantErr    error
	}{
		{name: "a fifth added", total: 1200, wantLines: 2, wantSpread: 200},
		{name: "a unit more than that", total: 1201, wantLines: 3},
		{name: "a fifth taken off", total: 800, wantLines: 2, wantSpread: -200},
		{name: "a unit less than that", total: 799, wantErr: domain.ErrReceiptItemsExceedTotal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items := []domain.ReceiptItem{{Name: "A", Price: 400}, {Name: "B", Price: 600}}

			lines, spread, err := AssignedLines(items, tt.total)
			if !errors.Is(err, tt.wantErr) || len(lines) != tt.wantLines || spread != tt.wantSpread {
				t.Errorf("AssignedLines() = %v, %d, %v, want %d lines with %d spread, %v", lines, spread, err, tt.wantLines, tt.wantSpread, tt.wantErr)
			}
			if tt.total < 1000 {
				return
			}
			lines, spread = splitLines(&domain.ReceiptAnalysis{Items: items, Total: tt.total}, domain.CategoryFood)
			if len(lines) != tt.wantLines || spread != tt.wantSpread {
				t.Errorf("splitLines() = %v, %d, want %d lines with %d spread", lines, spread, tt.wantLines, tt.wantSpread)
			}
		})
	}
}

func TestLines_ADiscountInTheMiddleDoesNotEndTheReceipt(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{Total: 900, Items: []domain.ReceiptItem{
		{Name: "おにぎり", Price: 500}, {Name: "割引", Price: -100}, {Name: "お茶", Price: 400},
	}}

	lines, spread := splitLines(analysis, domain.CategoryFood)

	if len(lines) != 2 || lines[1].Name != "お茶" || lines[1].Price != 400 || spread != 0 {
		t.Errorf("splitLines() = %v, %d, want both priced lines as they are", lines, spread)
	}

	lines, _, err := AssignedLines(analysis.Items, analysis.Total)
	if err != nil || len(lines) != 2 || lines[1].Name != "お茶" || lines[1].Price != 400 {
		t.Errorf("AssignedLines() = %v, %v, want both priced lines as they are", lines, err)
	}
}

func TestFindDuplicate_LooksPastAnotherCurrency(t *testing.T) {
	day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	repo := &spyRepo{expenses: []domain.Expense{
		{Name: "計程車", Price: 1200, Currency: domain.CurrencyTWD, ShoppedAt: day},
		{Name: "松屋", Price: 1200, Currency: domain.CurrencyJPY, ShoppedAt: day},
	}}

	got, err := NewService(repo, nil, nil).FindDuplicate(t.Context(), testTrip, day, domain.CurrencyJPY, 1200)
	if err != nil {
		t.Fatalf("FindDuplicate() error = %v", err)
	}
	if got == nil || got.Name != "松屋" {
		t.Errorf("FindDuplicate() = %+v, want 松屋, the one in the same currency", got)
	}
}
