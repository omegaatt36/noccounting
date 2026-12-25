package trek_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
)

var hundred = decimal.NewFromInt(100)

type storedLine struct {
	Name  string  `json:"name"`
	Price string  `json:"price"`
	Parts []int64 `json:"parts"`
}

// randomStoredLines are one to four lines that add up to total hundredths.
func randomStoredLines(random *rand.Rand, total int64) []storedLine {
	var lines []storedLine
	for left := total; left > 0; {
		price := left
		if len(lines) < 3 {
			price = 1 + random.Int64N(left)
		}
		left -= price
		lines = append(lines, storedLine{
			Name:  fmt.Sprintf("品 %d", len(lines)),
			Price: decimal.NewFromInt(price).Div(hundred).String(),
			Parts: []int64{8},
		})
	}
	return lines
}

func ticketOf(t *testing.T, lines []storedLine) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"items": lines})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TREK takes an amount to the hundredth in most currencies, TWD among them,
// and an expense here is in whole units. Reading one and saving it under
// another name must not round what it cost.
func TestUpdateExpense_ANewNameLeavesTheMoneyAlone(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 0))
	for range 500 {
		cents := 100 * (1 + random.Int64N(5000))
		if random.IntN(2) == 0 {
			cents = 50 + random.Int64N(500000)
		}
		total := decimal.NewFromInt(cents).Div(hundred).InexactFloat64()
		stored := map[string]any{
			"id": 42, "name": "拉麵", "note": "PAYMENT:cash", "currency": "TWD", "exchange_rate": 1.0,
			"total_price": total, "payers": []any{map[string]any{"user_id": 8, "amount": total}},
		}
		if random.IntN(2) == 0 {
			stored["currency"] = "JPY"
			stored["exchange_rate"] = decimal.NewFromInt(random.Int64N(1000)).Div(decimal.NewFromInt(1000)).Add(decimal.NewFromInt(4)).InexactFloat64()
		}
		if random.IntN(3) > 0 {
			stored["ticket_json"] = ticketOf(t, randomStoredLines(random, cents))
		}
		stub := newCreateStub(t)
		stub.listing = listingOf(t, stored)
		repo := stub.repo(t, domain.CurrencyTWD, nil)

		read, err := repo.QueryExpenses(context.Background())
		if err != nil || len(read) != 1 {
			t.Fatalf("QueryExpenses() = %v, %v, want the one stored expense", read, err)
		}
		expense := read[0]
		expense.Name = "牛肉麵"
		expense.ParticipantIDs = []string{"8"}
		if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
			t.Fatalf("UpdateExpense() of %v error = %v", stored, err)
		}

		sent := body(t, oneUpdate(t, stub))
		if sent["total_price"] != total {
			t.Fatalf("a new name changed the total of %v to %v", stored, sent["total_price"])
		}
		if paid := sent["payers"].([]any)[0].(map[string]any)["amount"]; paid != total {
			t.Fatalf("a new name changed what was paid for %v to %v", stored, paid)
		}
		if math.Abs(sent["exchange_rate"].(float64)-stored["exchange_rate"].(float64)) > 1e-9 {
			t.Fatalf("a new name changed the rate of %v to %v", stored, sent["exchange_rate"])
		}
		if sent["ticket_json"] != stored["ticket_json"] && sent["ticket_json"] != nil {
			t.Fatalf("a new name changed the lines %v to %v", stored["ticket_json"], sent["ticket_json"])
		}
	}
}

func TestUpdateExpense_LinesThatMissAnUnevenTotalAreNotWritten(t *testing.T) {
	stub := newCreateStub(t)
	stub.listing = listingOf(t, map[string]any{
		"id": 42, "note": "PAYMENT:cash", "currency": "TWD", "total_price": 1200.4, "ticket_json": `{"items":[{"name":"拉麵","price":"900","parts":[8]}]}`,
	})
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	read, err := repo.QueryExpenses(context.Background())
	if err != nil || len(read) != 1 {
		t.Fatalf("QueryExpenses() = %v, %v, want the one stored expense", read, err)
	}
	expense := read[0]
	expense.Name = "牛肉麵"

	if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
		t.Fatalf("UpdateExpense() error = %v", err)
	}

	sent := body(t, oneUpdate(t, stub))
	if sent["total_price"] != 1200.4 {
		t.Errorf("total_price = %v, want the stored 1200.4", sent["total_price"])
	}
	if lines, present := sent["ticket_json"]; present {
		t.Errorf("the update carried the lines %v, which come to another amount than the total", lines)
	}
}

func TestUpdateExpense_ANewAmountReplacesAnUnevenOne(t *testing.T) {
	stub := newCreateStub(t)
	stub.listing = listingOf(t, map[string]any{"id": 42, "note": "PAYMENT:cash", "currency": "TWD", "total_price": 1200.4})
	repo := stub.repo(t, domain.CurrencyTWD, nil)

	if err := repo.UpdateExpense(context.Background(), edited(func(e *domain.Expense) { e.Price = 1201 })); err != nil {
		t.Fatalf("UpdateExpense() error = %v", err)
	}

	if got := body(t, oneUpdate(t, stub))["total_price"]; got != float64(1201) {
		t.Errorf("total_price = %v, want the 1201 it was changed to", got)
	}
}

// What the people of a receipt split by line owe is what the settlement uses,
// so it has to be exactly what was paid.
func TestCreateExpense_WhatEachPersonOwesAddsUpToTheTotal(t *testing.T) {
	random := rand.New(rand.NewPCG(2, 0))
	stub := newCreateStub(t)
	people := [][]string{nil, {"3"}, {"8"}, {"3", "8"}}
	for range 500 {
		expense := drugstore()
		expense.Price = 0
		expense.ReceiptItems = make([]domain.ReceiptItem, 1+random.IntN(8))
		for i := range expense.ReceiptItems {
			expense.ReceiptItems[i] = domain.ReceiptItem{Name: "品", Price: 1 + random.Int64N(3000), ParticipantIDs: people[random.IntN(len(people))]}
			expense.Price += uint64(expense.ReceiptItems[i].Price)
		}
		expense.ReceiptItems[0].ParticipantIDs = []string{"3"}
		stub.calls = nil

		if err := stub.repo(t, domain.CurrencyJPY, nil).CreateExpense(context.Background(), expense); err != nil {
			t.Fatalf("CreateExpense() of %v error = %v", expense.ReceiptItems, err)
		}

		var owed decimal.Decimal
		for _, member := range body(t, oneCreate(t, stub))["members"].([]any) {
			owed = owed.Add(decimal.NewFromFloat(member.(map[string]any)["amount"].(float64)))
		}
		if !owed.Equal(decimal.NewFromUint64(expense.Price)) {
			t.Fatalf("people owe %s of %d for %v", owed, expense.Price, expense.ReceiptItems)
		}
	}
}
