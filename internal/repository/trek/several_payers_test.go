package trek_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
)

func payer(id int64, amount any) map[string]any {
	return map[string]any{"user_id": id, "amount": amount}
}

// paidByTwo is a dinner of ¥1,200.5 that 3 and 8 both paid for and share equally.
func paidByTwo() map[string]any {
	return map[string]any{
		"id": 42, "total_price": 1200.5, "currency": "JPY", "exchange_rate": 4.0,
		"note": "PAYMENT:cash|for the trip", "expense_date": "2026-05-03",
		"payers":  []any{payer(3, 1000), payer(8, 200.5)},
		"members": []any{member(3, nil), member(8, nil)},
	}
}

func paidByOne(id int64) map[string]any {
	row := paidByTwo()
	row["payers"] = []any{payer(id, 1200.5)}
	return row
}

func TestQueryExpenses_WhatEachOfSeveralPayersPaidAddsUpToThePrice(t *testing.T) {
	tests := []struct {
		name   string
		total  float64
		payers []any
		want   []string
	}{
		{"whole amounts", 1200, []any{payer(3, 1000), payer(8, 200)}, []string{"3:1000", "8:200"}},
		{"cents that round to the price", 1200.75, []any{payer(3, 800.5), payer(8, 400.25)}, []string{"3:801", "8:400"}},
		{"cents that round past it", 1001, []any{payer(3, 200.5), payer(8, 800.5)}, []string{"3:201", "8:800"}},
		{"cents that round short of it", 100, []any{payer(3, 33.34), payer(8, 33.33), payer(9, 33.33)}, []string{"3:34", "8:33", "9:33"}},
		{"a refund to one of them", 800, []any{payer(3, -200), payer(8, 1000)}, []string{"3:-200", "8:1000"}},
		{"one person", 1200, []any{payer(3, 1200)}, nil},
		{"nobody", 1200, []any{}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := newCreateStub(t)
			row := paidByTwo()
			row["total_price"], row["payers"] = tt.total, tt.payers
			stub.listing = listingOf(t, row)

			expense := readForEdit(t, stub.repo(t, domain.CurrencyTWD, nil))

			var got []string
			for _, payment := range expense.Payments {
				got = append(got, payment.UserID+":"+payment.Amount.String())
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("payments = %v, want %v", got, tt.want)
			}
			sum := decimal.Zero
			for _, payment := range expense.PaidBy() {
				sum = sum.Add(payment.Amount)
			}
			if !sum.Equal(expense.PriceDecimal()) {
				t.Errorf("the payments add up to %s, want the price %s", sum, expense.PriceDecimal())
			}
		})
	}
}

// TREK keeps what an update leaves out, and works the total out from any payers
// it is sent, so the whole body is checked.
func TestUpdateExpense_SeveralPayersKeepWhatEachPaid(t *testing.T) {
	stub := newCreateStub(t)
	stub.listing = listingOf(t, paidByTwo())
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := readForEdit(t, repo)
	if !expense.SeveralPayers() || expense.PaidByID != "3" {
		t.Fatalf("read %+v, want it marked as paid by several, 3 being the first", expense)
	}
	expense.Name = "居酒屋"
	expense.Category = domain.CategoryActivities
	expense.Method = domain.PaymentMethodCreditCard
	expense.ShoppedAt = expense.ShoppedAt.AddDate(0, 0, 1)

	if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
		t.Fatalf("UpdateExpense() error = %v", err)
	}

	want := map[string]any{
		"name": "居酒屋", "category": "activities", "note": "PAYMENT:credit_card|for the trip", "expense_date": "2026-05-04",
		"currency": "JPY", "exchange_rate": 4.0, "member_ids": []any{float64(3), float64(8)},
	}
	if got := body(t, oneUpdate(t, stub)); !reflect.DeepEqual(got, want) {
		t.Errorf("update body = %#v, want %#v, with neither a payer nor a total", got, want)
	}
}

func TestUpdateExpense_WhoSharesItCanChangeWithSeveralPayers(t *testing.T) {
	stub := newCreateStub(t)
	row := paidByTwo()
	row["ticket_json"] = `{"items":[{"name":"刺身","price":"1000.5","parts":[3,8]},{"name":"お茶","price":"200","parts":[3,8]}]}`
	stub.listing = listingOf(t, row)
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := readForEdit(t, repo)
	expense.ParticipantIDs = []string{"8"}

	if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
		t.Fatalf("UpdateExpense() error = %v", err)
	}

	fields := body(t, oneUpdate(t, stub))
	if !reflect.DeepEqual(fields["member_ids"], []any{float64(8)}) {
		t.Errorf("member_ids = %v, want only 8", fields["member_ids"])
	}
	if want := `{"items":[{"name":"刺身","price":"1000.5","parts":[8]},{"name":"お茶","price":"200","parts":[8]}]}`; fields["ticket_json"] != want {
		t.Errorf("ticket_json = %v, want the stored prices shared by 8: %s", fields["ticket_json"], want)
	}
	for _, key := range []string{"payers", "total_price"} {
		if value, sent := fields[key]; sent {
			t.Errorf("the update carried %s = %v, want it left as stored", key, value)
		}
	}
}

func TestUpdateExpense_APayerWhoLeftTheTripDoesNotStopARename(t *testing.T) {
	stub := newCreateStub(t)
	row := paidByTwo()
	row["payers"] = []any{payer(42, 1000), payer(8, 200.5)}
	stub.listing = listingOf(t, row)
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := readForEdit(t, repo)
	expense.Name = "居酒屋"

	if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
		t.Fatalf("UpdateExpense() error = %v", err)
	}
	oneUpdate(t, stub)
}

func TestUpdateExpense_SeveralPayersRefuseWhatWouldChangeWhatTheyPaid(t *testing.T) {
	tests := []struct {
		name   string
		change func(*domain.Expense)
	}{
		{"the amount", func(e *domain.Expense) { e.Price = 1500 }},
		{"the currency", func(e *domain.Expense) { e.Currency = domain.CurrencyTWD }},
		{"the payer", func(e *domain.Expense) { e.PaidByID = "8" }},
		{"no payer", func(e *domain.Expense) { e.PaidByID = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := newCreateStub(t)
			stub.listing = listingOf(t, paidByTwo())
			repo := stub.repo(t, domain.CurrencyTWD, nil)
			expense := readForEdit(t, repo)
			tt.change(&expense)

			if err := repo.UpdateExpense(context.Background(), &expense); !errors.Is(err, domain.ErrSeveralPayers) {
				t.Fatalf("UpdateExpense() error = %v, want ErrSeveralPayers", err)
			}
			if updates := stub.updates(); len(updates) != 0 {
				t.Errorf("a refused edit wrote %d request(s), want none", len(updates))
			}
		})
	}
}

// An expense stays open for editing while the same one can be changed in TREK.
func TestUpdateExpense_PayersChangedInTREKMeanwhileAreNotOverwritten(t *testing.T) {
	tests := []struct {
		name    string
		read    map[string]any
		now     map[string]any
		refused bool
	}{
		{"someone else paid a part", paidByOne(3), paidByTwo(), false},
		{"someone else is now the first of two", paidByOne(8), paidByTwo(), true},
		{"the second no longer paid", paidByTwo(), paidByOne(3), false},
		{"the first no longer paid", paidByTwo(), paidByOne(8), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := newCreateStub(t)
			stub.listing = listingOf(t, tt.read)
			repo := stub.repo(t, domain.CurrencyTWD, nil)
			expense := readForEdit(t, repo)
			expense.Name = "居酒屋"
			// Within the seconds a listing is cached for.
			stub.listing = listingOf(t, tt.now)

			err := repo.UpdateExpense(context.Background(), &expense)

			if tt.refused {
				if !errors.Is(err, domain.ErrSeveralPayers) || len(stub.updates()) != 0 {
					t.Errorf("UpdateExpense() error = %v after %d update(s), want ErrSeveralPayers and none", err, len(stub.updates()))
				}
				return
			}
			if err != nil {
				t.Fatalf("UpdateExpense() error = %v", err)
			}
			if sent, there := body(t, oneUpdate(t, stub))["payers"]; there {
				t.Errorf("the update carried the payers %v, want TREK to keep its own", sent)
			}
		})
	}
}

func TestUpdateExpense_ALockedSplitPaidByTwoIsRefusedAsALockedSplit(t *testing.T) {
	stub := newCreateStub(t)
	stub.listing = listingOf(t, lockedSplit())
	repo := stub.repo(t, domain.CurrencyTWD, &quotedRate{rate: decimal.RequireFromString("0.21")})
	expense := readForEdit(t, repo)
	if !expense.SplitLocked || !expense.SeveralPayers() {
		t.Fatalf("read %+v, want it both split by amounts and paid by several", expense)
	}
	expense.ParticipantIDs = []string{"8"}

	if err := repo.UpdateExpense(context.Background(), &expense); !errors.Is(err, domain.ErrUnsupportedSplit) {
		t.Errorf("UpdateExpense() error = %v, want ErrUnsupportedSplit, since the split is what keeps the people as they are", err)
	}
}
