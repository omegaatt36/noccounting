package trek_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/repository/trek"
)

// drugstore is a receipt split line by line: owner 3 paid, two lines are 3's,
// one is bob's (8) and one is for both.
func drugstore() *domain.Expense {
	return withExpense(func(e *domain.Expense) {
		e.Name = "ココカラファイン"
		e.Price = 3300
		e.Currency = domain.CurrencyJPY
		e.PaidByID = "3"
		e.ParticipantIDs = []string{"3", "8"}
		e.ReceiptItems = []domain.ReceiptItem{
			{Name: "化粧水", Price: 1100, ParticipantIDs: []string{"3"}},
			{Name: "目薬", Price: 700, ParticipantIDs: []string{"8"}},
			{Name: "マスク", Price: 1001},
			{Name: "リップ", Price: 499, ParticipantIDs: []string{"3"}},
		}
	})
}

func TestCreateExpense_ALineByLineSplitWritesEachLinesPeopleAndTheirAmounts(t *testing.T) {
	stub := newCreateStub(t)
	repo := stub.repo(t, domain.CurrencyJPY, nil)
	stub.storedTotal = new(float64)
	*stub.storedTotal = 3300

	if err := repo.CreateExpense(context.Background(), drugstore()); err != nil {
		t.Fatalf("CreateExpense() error = %v", err)
	}
	sent := body(t, oneCreate(t, stub))

	var ticket struct {
		Items []struct {
			Name  string  `json:"name"`
			Price string  `json:"price"`
			Parts []int64 `json:"parts"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(sent["ticket_json"].(string)), &ticket); err != nil {
		t.Fatalf("ticket_json: %v", err)
	}
	gotParts := [][]int64{}
	for _, item := range ticket.Items {
		gotParts = append(gotParts, item.Parts)
	}
	if want := [][]int64{{3}, {8}, {3, 8}, {3}}; !reflect.DeepEqual(gotParts, want) {
		t.Errorf("ticket parts = %v, want %v", gotParts, want)
	}

	// マスク 1001 shared: 100100 hundredths, 50050 each. Owner: 1100+499+500.50.
	wantMembers := []any{
		map[string]any{"user_id": float64(3), "amount": 2099.5},
		map[string]any{"user_id": float64(8), "amount": 1200.5},
	}
	if got := sent["members"]; !reflect.DeepEqual(got, wantMembers) {
		t.Errorf("members = %#v, want %#v", got, wantMembers)
	}
	if got, want := sent["member_ids"], []any{float64(3), float64(8)}; !reflect.DeepEqual(got, want) {
		t.Errorf("member_ids = %#v, want %#v", got, want)
	}
	if got, want := sent["payers"], []any{map[string]any{"user_id": float64(3), "amount": float64(3300)}}; !reflect.DeepEqual(got, want) {
		t.Errorf("payers = %#v, want %#v", got, want)
	}
}

func TestCreateExpense_AnEqualReceiptStillSendsNoAmounts(t *testing.T) {
	stub := newCreateStub(t)
	repo := stub.repo(t, domain.CurrencyTWD, nil)
	expense := withExpense(func(e *domain.Expense) {
		e.ReceiptItems = []domain.ReceiptItem{{Name: "拉麵", Price: 1200}}
	})

	if err := repo.CreateExpense(context.Background(), expense); err != nil {
		t.Fatalf("CreateExpense() error = %v", err)
	}
	if _, ok := body(t, oneCreate(t, stub))["members"]; ok {
		t.Error("a receipt shared by everyone was sent with member amounts, which TREK reads as a custom split")
	}
}

func TestCreateExpense_ALineByLineSplitThatMissesTheTotalIsRefused(t *testing.T) {
	stub := newCreateStub(t)
	repo := stub.repo(t, domain.CurrencyJPY, nil)
	expense := drugstore()
	expense.Price = 3500

	err := repo.CreateExpense(context.Background(), expense)
	if !errors.Is(err, trek.ErrInvalidExpense) {
		t.Fatalf("CreateExpense() error = %v, want ErrInvalidExpense", err)
	}
	if creates := stub.creates(); len(creates) != 0 {
		t.Errorf("a split whose shares miss the total was written anyway: %v", creates)
	}
}

func TestCreateExpense_ALineForSomeoneOffTheTripIsRefused(t *testing.T) {
	stub := newCreateStub(t)
	repo := stub.repo(t, domain.CurrencyJPY, nil)
	expense := drugstore()
	expense.ReceiptItems[1].ParticipantIDs = []string{"42"}

	err := repo.CreateExpense(context.Background(), expense)
	if !errors.Is(err, trek.ErrParticipantNotOnTrip) {
		t.Fatalf("CreateExpense() error = %v, want ErrParticipantNotOnTrip", err)
	}
	if creates := stub.creates(); len(creates) != 0 {
		t.Errorf("a line for someone off the trip was written anyway: %v", creates)
	}
}
