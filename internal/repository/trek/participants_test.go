package trek_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/repository/trek"
)

func TestCreateExpense_EmptyParticipantsDoNotApplyServiceDefaults(t *testing.T) {
	stub := newCreateStub(t)
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := withExpense(func(e *domain.Expense) { e.ParticipantIDs = nil })

	if err := repo.CreateExpense(context.Background(), expense); err != nil {
		t.Fatalf("CreateExpense() error = %v", err)
	}

	got, _ := body(t, oneCreate(t, stub))["member_ids"].([]any)
	if want := []any{}; !reflect.DeepEqual(got, want) {
		t.Errorf("member_ids = %#v, want the owner and the member, in id order", got)
	}
}

func TestCreateExpense_ASplitIsRefusedWhenAParticipantIsNotOnTheTrip(t *testing.T) {
	stub := newCreateStub(t)
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := withExpense(func(e *domain.Expense) { e.ParticipantIDs = []string{"8", "42"} })

	err := repo.CreateExpense(context.Background(), expense)
	if !errors.Is(err, trek.ErrParticipantNotOnTrip) {
		t.Fatalf("CreateExpense() error = %v, want ErrParticipantNotOnTrip", err)
	}
	if creates := stub.creates(); len(creates) != 0 {
		t.Errorf("an expense shared with someone off the trip was written anyway: %v", creates)
	}
}

func TestCreateExpense_AParticipantNamedTwiceSharesOnce(t *testing.T) {
	stub := newCreateStub(t)
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := withExpense(func(e *domain.Expense) { e.ParticipantIDs = []string{"8", "3", "8"} })

	if err := repo.CreateExpense(context.Background(), expense); err != nil {
		t.Fatalf("CreateExpense() error = %v", err)
	}

	got, _ := body(t, oneCreate(t, stub))["member_ids"].([]any)
	if want := []any{float64(8), float64(3)}; !reflect.DeepEqual(got, want) {
		t.Errorf("member_ids = %#v, want each participant once, in the order named", got)
	}
}

func TestCreateExpense_ACategoryOutsideTREKsSetIsRefused(t *testing.T) {
	stub := newCreateStub(t)
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := withExpense(func(e *domain.Expense) { e.Category = domain.Category("souvenirs") })

	if err := repo.CreateExpense(context.Background(), expense); !errors.Is(err, trek.ErrInvalidExpense) {
		t.Fatalf("CreateExpense() error = %v, want ErrInvalidExpense", err)
	}
	if creates := stub.creates(); len(creates) != 0 {
		t.Errorf("an expense with an unrenderable category was written anyway: %v", creates)
	}
}

func TestUpdateExpense_KeepsTheCategoryTheListingRead(t *testing.T) {
	for _, category := range domain.CategoryValues() {
		t.Run(string(category), func(t *testing.T) {
			stub := newCreateStub(t)
			stub.listing = listingOf(t, map[string]any{
				"id": 42, "category": string(category), "members": []any{map[string]any{"user_id": 3}, map[string]any{"user_id": 8}},
			})
			repo := stub.repo(t, domain.CurrencyTWD, nil)

			read, err := repo.QueryExpenses(context.Background())
			if err != nil {
				t.Fatalf("QueryExpenses() error = %v", err)
			}
			expense := oneExpense(t, read)
			if expense.Category != category {
				t.Fatalf("Category = %q, want %q read as itself", expense.Category, category)
			}
			if want := []string{"3", "8"}; !reflect.DeepEqual(expense.ParticipantIDs, want) {
				t.Fatalf("ParticipantIDs = %v, want %v read off the item's members", expense.ParticipantIDs, want)
			}

			expense.Price = 1500
			if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
				t.Fatalf("UpdateExpense() error = %v", err)
			}

			fields := body(t, oneUpdate(t, stub))
			if fields["category"] != string(category) {
				t.Errorf("update category = %v, want %q written back unchanged", fields["category"], category)
			}
			if got, _ := fields["member_ids"].([]any); !reflect.DeepEqual(got, []any{float64(3), float64(8)}) {
				t.Errorf("update member_ids = %#v, want the split the item was read with", fields["member_ids"])
			}
		})
	}
}

// readForEdit is the one listed expense, read the way both apps read what they edit.
func readForEdit(t *testing.T, repo *tripRepoFixture) domain.Expense {
	t.Helper()
	read, err := repo.QueryExpenses(context.Background())
	if err != nil {
		t.Fatalf("QueryExpenses() error = %v", err)
	}
	return oneExpense(t, read)
}

func member(id int64, amount any) map[string]any {
	return map[string]any{"user_id": id, "amount": amount}
}

func TestQueryExpenses_TellsWhichSplitsAreLocked(t *testing.T) {
	tests := []struct {
		name    string
		members []any
		locked  bool
		people  []string
	}{
		{"shared equally", []any{member(3, nil), member(8, nil)}, false, []string{"3", "8"}},
		{"one person's whole amount", []any{member(8, 1200)}, false, []string{"8"}},
		{"every receipt line given to one person", []any{member(3, 0), member(8, 1200)}, false, []string{"8"}},
		{"an amount each", []any{member(3, 900), member(8, 300)}, true, []string{"3", "8"}},
		{"one person's amount short of the total", []any{member(8, 300)}, true, []string{"8"}},
		{"an amount for only some", []any{member(3, nil), member(8, 1200)}, true, []string{"3", "8"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := newCreateStub(t)
			stub.listing = listingOf(t, map[string]any{"id": 42, "total_price": 1200, "members": tt.members})

			got := readForEdit(t, stub.repo(t, domain.CurrencyTWD, nil))

			if got.SplitLocked != tt.locked {
				t.Errorf("SplitLocked = %t, want %t", got.SplitLocked, tt.locked)
			}
			if !reflect.DeepEqual(got.ParticipantIDs, tt.people) {
				t.Errorf("ParticipantIDs = %v, want %v", got.ParticipantIDs, tt.people)
			}
		})
	}
}

func TestUpdateExpense_OnePersonsAmountFollowsANewTotal(t *testing.T) {
	stub := newCreateStub(t)
	stub.listing = listingOf(t, map[string]any{
		"id": 42, "total_price": 1200, "ticket_json": `{"items":[{"name":"目薬","price":"1200","parts":[8]}]}`,
		"members": []any{member(3, 0), member(8, 1200)},
	})
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := readForEdit(t, repo)
	expense.Price = 1500

	if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
		t.Fatalf("UpdateExpense() error = %v", err)
	}

	fields := body(t, oneUpdate(t, stub))
	if fields["total_price"] != float64(1500) {
		t.Errorf("total_price = %v, want the new total", fields["total_price"])
	}
	if got, _ := fields["member_ids"].([]any); !reflect.DeepEqual(got, []any{float64(8)}) {
		t.Errorf("member_ids = %#v, want the one person it is for", fields["member_ids"])
	}
	if _, sent := fields["members"]; sent {
		t.Error("the update carried an amount per member, which would not follow the next new total")
	}
}

func lockedSplit() map[string]any {
	return map[string]any{
		"id": 42, "total_price": 1200, "currency": "JPY", "exchange_rate": 4.7916,
		"note": "PAYMENT:cash|for the trip", "expense_date": "2026-05-03",
		"payers":      []any{map[string]any{"user_id": 3, "amount": 1000}, map[string]any{"user_id": 8, "amount": 200}},
		"members":     []any{member(3, 900), member(8, 300)},
		"ticket_json": `{"items":[{"name":"目薬","price":"900","parts":[3]},{"name":"お茶","price":"300","parts":[8]}]}`,
	}
}

// TREK keeps what an update leaves out, so the whole body is checked: one more
// field in it could move somebody's amount.
func TestUpdateExpense_ALockedSplitSendsOnlyWhatMovesNoMoney(t *testing.T) {
	stub := newCreateStub(t)
	stub.listing = listingOf(t, lockedSplit())
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := readForEdit(t, repo)
	expense.Name = " 藥妝 "
	expense.Category = domain.CategoryShopping
	expense.Method = domain.PaymentMethodCreditCard
	expense.ShoppedAt = expense.ShoppedAt.AddDate(0, 0, 1)
	expense.ParticipantIDs = []string{"8", "3"}

	if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
		t.Fatalf("UpdateExpense() error = %v", err)
	}

	want := map[string]any{
		"name": "藥妝", "category": "shopping", "note": "PAYMENT:credit_card|for the trip", "expense_date": "2026-05-04",
	}
	if got := body(t, oneUpdate(t, stub)); !reflect.DeepEqual(got, want) {
		t.Errorf("update body = %#v, want only %#v", got, want)
	}
}

func TestUpdateExpense_ALockedSplitOfSomeoneWhoLeftTheTripCanStillBeRenamed(t *testing.T) {
	stub := newCreateStub(t)
	row := lockedSplit()
	row["members"] = []any{member(8, 300), member(42, 900)}
	stub.listing = listingOf(t, row)
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := readForEdit(t, repo)
	expense.Name = "藥妝"

	if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
		t.Fatalf("UpdateExpense() error = %v", err)
	}
	oneUpdate(t, stub)
}

func TestUpdateExpense_ALockedSplitRefusesWhatWouldMoveMoney(t *testing.T) {
	tests := []struct {
		name   string
		change func(*domain.Expense)
	}{
		{"the amount", func(e *domain.Expense) { e.Price = 1500 }},
		{"the currency", func(e *domain.Expense) { e.Currency = domain.CurrencyTWD }},
		{"the rate", func(e *domain.Expense) { e.ExchangeRate = decimal.RequireFromString("0.3") }},
		{"the payer", func(e *domain.Expense) { e.PaidByID = "8" }},
		{"who shares it", func(e *domain.Expense) { e.ParticipantIDs = []string{"8"} }},
		{"a split locked after it was read", func(e *domain.Expense) { e.SplitLocked = false }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := newCreateStub(t)
			stub.listing = listingOf(t, lockedSplit())
			repo := stub.repo(t, domain.CurrencyTWD, nil)
			expense := readForEdit(t, repo)
			tt.change(&expense)

			if err := repo.UpdateExpense(context.Background(), &expense); !errors.Is(err, domain.ErrUnsupportedSplit) {
				t.Fatalf("UpdateExpense() error = %v, want ErrUnsupportedSplit", err)
			}
			if updates := stub.updates(); len(updates) != 0 {
				t.Errorf("a refused edit wrote %d request(s), want none", len(updates))
			}
		})
	}
}

// sharedByNobody is an expense TREK only counts toward the trip's total.
func sharedByNobody() map[string]any {
	return map[string]any{
		"id": 42, "total_price": 1200.5, "currency": "JPY", "exchange_rate": 4.0, "expense_date": "2026-05-03",
		"payers":      []any{payer(3, 1200.5)},
		"members":     []any{},
		"ticket_json": `{"items":[{"name":"刺身","price":"1000.5","parts":[3]},{"name":"お茶","price":"200","parts":[8]}]}`,
	}
}

func TestUpdateExpense_AnExpenseNobodySharesStaysThatWay(t *testing.T) {
	severalPaid := sharedByNobody()
	severalPaid["payers"] = []any{payer(3, 1000), payer(8, 200.5)}
	for name, row := range map[string]map[string]any{"paid by one": sharedByNobody(), "paid by two": severalPaid} {
		t.Run(name, func(t *testing.T) {
			stub := newCreateStub(t)
			stub.listing = listingOf(t, row)
			repo := stub.repo(t, domain.CurrencyTWD, nil)
			expense := readForEdit(t, repo)
			if len(expense.ParticipantIDs) != 0 {
				t.Fatalf("read as shared by %v, want nobody", expense.ParticipantIDs)
			}
			expense.Name = "居酒屋"

			if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
				t.Fatalf("UpdateExpense() error = %v", err)
			}

			fields := body(t, oneUpdate(t, stub))
			if fields["name"] != "居酒屋" {
				t.Errorf("name = %v, want the new one", fields["name"])
			}
			for _, key := range []string{"member_ids", "members", "ticket_json"} {
				if value, sent := fields[key]; sent {
					t.Errorf("the update carried %s = %v, want it left as stored", key, value)
				}
			}
		})
	}
}

func TestUpdateExpense_AnExpenseNobodySharesCanBeShared(t *testing.T) {
	stub := newCreateStub(t)
	stub.listing = listingOf(t, sharedByNobody())
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := readForEdit(t, repo)
	expense.ParticipantIDs = []string{"3", "8"}

	if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
		t.Fatalf("UpdateExpense() error = %v", err)
	}

	if got := body(t, oneUpdate(t, stub))["member_ids"]; !reflect.DeepEqual(got, []any{float64(3), float64(8)}) {
		t.Errorf("member_ids = %v, want the people chosen", got)
	}
}

func TestUpdateExpense_PeopleAddedInTREKMeanwhileStay(t *testing.T) {
	stub := newCreateStub(t)
	stub.listing = listingOf(t, sharedByNobody())
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := readForEdit(t, repo)
	expense.Name = "居酒屋"
	shared := sharedByNobody()
	shared["members"] = []any{member(3, nil), member(8, nil)}
	stub.listing = listingOf(t, shared)

	if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
		t.Fatalf("UpdateExpense() error = %v", err)
	}

	if got := body(t, oneUpdate(t, stub))["member_ids"]; !reflect.DeepEqual(got, []any{float64(3), float64(8)}) {
		t.Errorf("member_ids = %v, want the people TREK has", got)
	}
}
