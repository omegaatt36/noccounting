package trek_test

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
)

// Every other test's people have one-digit ids, which read the same in any base.
func TestPeopleWithLongIDsAreTheSamePeopleBothWays(t *testing.T) {
	stub := newCreateStub(t)
	stub.roster = `{"owner":{"id":1203,"username":"ann"},"members":[{"id":98,"username":"bob"}]}`
	stub.settlement = `{"balances":[{"user_id":1203,"username":"ann","balance":300}],
	  "flows":[{"from":{"user_id":98,"username":"bob"},"to":{"user_id":1203,"username":"ann"},"amount":300}],
	  "currency":"TWD","unconverted":{"item_ids":[],"settlement_ids":[]}}`
	stub.listing = listingOf(t, map[string]any{
		"id": 42, "total_price": 1200,
		"payers":  []any{map[string]any{"user_id": 1203, "amount": 1200}},
		"members": []any{member(98, nil), member(1203, nil)},
	})
	repo := stub.repo(t, domain.CurrencyTWD, nil)

	people, err := repo.Members(context.Background())
	if err != nil {
		t.Fatalf("Members() error = %v", err)
	}
	if want := []domain.Member{{ID: "98", Name: "bob"}, {ID: "1203", Name: "ann"}}; !reflect.DeepEqual(people, want) {
		t.Errorf("Members() = %v, want %v", people, want)
	}

	read := readForEdit(t, repo)
	if read.PaidByID != "1203" || !reflect.DeepEqual(read.ParticipantIDs, []string{"98", "1203"}) {
		t.Errorf("read paid by %q for %v, want 1203 for 98 and 1203", read.PaidByID, read.ParticipantIDs)
	}

	settlement, err := repo.Settlement(context.Background())
	if err != nil {
		t.Fatalf("Settlement() error = %v", err)
	}
	owed := settlement.Transfers[0]
	if owed.FromID != "98" || owed.ToID != "1203" {
		t.Errorf("the transfer is from %q to %q, want 98 to 1203", owed.FromID, owed.ToID)
	}
	if err := repo.RecordTransfer(context.Background(), owed, read.ShoppedAt); err != nil {
		t.Fatalf("RecordTransfer() error = %v", err)
	}
	stub.mu.Lock()
	defer stub.mu.Unlock()
	sent := stub.calls[len(stub.calls)-1]
	if sent.method != http.MethodPost || !strings.Contains(sent.body, `"from_user_id":98`) || !strings.Contains(sent.body, `"to_user_id":1203`) {
		t.Errorf("sent %s %s, want 98 paying 1203", sent.method, sent.body)
	}
}

// What was filed or deleted has to show at once, not when the cached list runs out.
func TestQueryExpenses_ReadsAgainAfterAWrite(t *testing.T) {
	writes := map[string]func(*tripRepoFixture) error{
		"create": func(repo *tripRepoFixture) error { return repo.CreateExpense(context.Background(), ramen()) },
		"delete": func(repo *tripRepoFixture) error { return repo.DeleteExpense(context.Background(), "42") },
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			stub := newCreateStub(t)
			stub.listing = listingOf(t, map[string]any{"id": 42})
			repo := stub.repo(t, domain.CurrencyTWD, nil)
			if _, err := repo.QueryExpenses(context.Background()); err != nil {
				t.Fatalf("QueryExpenses() error = %v", err)
			}

			if err := write(repo); err != nil {
				t.Fatalf("%s error = %v", name, err)
			}
			if _, err := repo.QueryExpenses(context.Background()); err != nil {
				t.Fatalf("QueryExpenses() error = %v", err)
			}

			if reads := stub.budgetReads(); len(reads) != 2 {
				t.Errorf("TREK was read %d times, want again after the %s", len(reads), name)
			}
		})
	}
}

func TestUpdateExpense_ReportsAnAmountTREKStoredDifferently(t *testing.T) {
	for stored, reported := range map[string]bool{`{"item":{"id":42,"total_price":1100}}`: true, `{"item":{"id":42,"total_price":1200}}`: false} {
		stub := newCreateStub(t)
		stub.listing = listingOf(t, map[string]any{"id": 42})
		stub.updateBody = stored
		repo := stub.repo(t, domain.CurrencyTWD, nil)
		warnings := captureWarnings(t)

		if err := repo.UpdateExpense(context.Background(), edited(nil)); err != nil {
			t.Fatalf("UpdateExpense() error = %v, want the edit reported as made", err)
		}
		if got := strings.Contains(warnings.String(), "1200"); got != reported {
			t.Errorf("warned = %t for the answer %s, want %t: %s", got, stored, reported, warnings)
		}
	}
}

func TestUpdateExpense_ALockedSplitWithoutAStoredRateCanBeRenamed(t *testing.T) {
	stub := newCreateStub(t)
	row := lockedSplit()
	row["exchange_rate"] = 1
	stub.listing = listingOf(t, row)
	repo := stub.repo(t, domain.CurrencyTWD, &quotedRate{rate: decimal.RequireFromString("0.21")})
	expense := readForEdit(t, repo)
	expense.Name = "藥妝"
	expense.ExchangeRate = decimal.RequireFromString("0.22")

	if err := repo.UpdateExpense(context.Background(), &expense); err != nil {
		t.Errorf("UpdateExpense() error = %v, want a rate that was never stored to stand in nobody's way", err)
	}
}
