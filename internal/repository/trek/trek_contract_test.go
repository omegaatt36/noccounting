package trek

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/util/idempotency"
)

const (
	trekAdminEmail    = "admin@example.com"
	trekAdminPassword = "Throwaway-7431!"
)

// TestTREK checks what the other tests' stand-ins take for granted against a
// real TREK, started for it with nobody but its admin in it.
func TestTREK(t *testing.T) {
	url := startTREK(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	// TREK takes ten logins in a quarter of an hour, so every test shares these two.
	service := NewClient(Config{BaseURL: url, Email: trekAdminEmail, Password: trekAdminPassword})
	// Not started, as when TREK did not answer while noccounting was starting.
	if _, err := service.ListTrips(ctx); err != nil {
		t.Fatalf("the first request did not sign in: %v", err)
	}
	const password = "Throwaway-9152!"
	ann := addTREKUser(ctx, t, service, "ann", password)
	bob := addTREKUser(ctx, t, service, "bob", password)
	owner := NewClient(Config{BaseURL: url, Email: "ann@example.com", Password: password})
	if err := owner.Start(ctx); err != nil {
		t.Fatalf("signing in as ann: %v", err)
	}

	// newTrip is ann's trip with bob and the service account on it.
	newTrip := func(t *testing.T, currency domain.Currency) (*tripRepo, domain.Trip) {
		t.Helper()
		trip := addTREKTrip(ctx, t, owner, service, currency)
		return newTripRepo(service, trip, NewPayerResolver(service, trip.ID), nil), trip
	}
	expenseFor := func(price uint64, currency domain.Currency) *domain.Expense {
		return &domain.Expense{
			Name: "拉麵", Price: price, Currency: currency, Category: domain.CategoryFood, Method: domain.PaymentMethodCash,
			ShoppedAt: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), PaidByID: ann, ParticipantIDs: []string{ann, bob},
		}
	}

	t.Run("an expense with a receipt survives edits", func(t *testing.T) {
		_, trip := newTrip(t, domain.CurrencyTWD)
		roundTrip(ctx, t, service, trip)
	})

	t.Run("the members are the people, without the service account", func(t *testing.T) {
		repo, _ := newTrip(t, domain.CurrencyTWD)

		members, err := repo.Members(ctx)
		if err != nil {
			t.Fatalf("Members() error = %v", err)
		}
		if want := []domain.Member{{ID: ann, Name: "ann"}, {ID: bob, Name: "bob"}}; !reflect.DeepEqual(members, want) {
			t.Errorf("Members() = %+v, want %+v", members, want)
		}
	})

	t.Run("a payment clears what was owed", func(t *testing.T) {
		repo, _ := newTrip(t, domain.CurrencyTWD)
		if err := repo.CreateExpense(ctx, expenseFor(1000, domain.CurrencyTWD)); err != nil {
			t.Fatalf("CreateExpense() error = %v", err)
		}

		owed := settlementOf(ctx, t, repo).Transfers
		if len(owed) != 1 || owed[0].FromID != bob || owed[0].ToID != ann || !owed[0].Amount.Equal(decimal.NewFromInt(500)) {
			t.Fatalf("transfers = %+v, want bob to pay ann 500", owed)
		}
		if err := repo.RecordTransfer(ctx, owed[0], time.Now()); err != nil {
			t.Fatalf("RecordTransfer() error = %v", err)
		}
		if left := settlementOf(ctx, t, repo).Transfers; len(left) != 0 {
			t.Errorf("transfers after paying = %+v, want none", left)
		}
	})

	t.Run("a receipt split by line is settled as it was split", func(t *testing.T) {
		repo, trip := newTrip(t, domain.CurrencyJPY)
		expense := expenseFor(3300, domain.CurrencyJPY)
		expense.ReceiptItems = []domain.ReceiptItem{
			{Name: "化粧水", Price: 1599, ParticipantIDs: []string{ann}},
			{Name: "目薬", Price: 700, ParticipantIDs: []string{bob}},
			{Name: "マスク", Price: 1001},
		}
		if err := repo.CreateExpense(ctx, expense); err != nil {
			t.Fatalf("CreateExpense() error = %v", err)
		}

		stored := liveReadByID(t, repo, expense.ID)
		if !stored.SplitLocked || stored.Price != 3300 || len(stored.ReceiptItems) != 3 {
			t.Errorf("read back %+v, want 3300 with three lines and amounts per person", stored)
		}
		// Bob's 700 and half of 1001.
		owed := settlementOf(ctx, t, repo).Transfers
		if len(owed) != 1 || owed[0].FromID != bob || !owed[0].Amount.Sub(decimal.RequireFromString("1200.5")).Abs().LessThanOrEqual(decimal.RequireFromString("0.5")) {
			t.Errorf("transfers = %+v, want bob to pay ann 1200.5, or that to the yen", owed)
		}

		before := liveRawItem(t, service, trip.ID, expense.ID)
		stored.Name = "藥妝"
		if err := repo.UpdateExpense(ctx, &stored); err != nil {
			t.Fatalf("UpdateExpense() error = %v", err)
		}
		after := liveRawItem(t, service, trip.ID, expense.ID)
		for _, field := range []string{"total_price", "payers", "members", "ticket_json"} {
			if got, want := fieldOf(t, after, field), fieldOf(t, before, field); !reflect.DeepEqual(got, want) {
				t.Errorf("a new name changed %s from %v to %v", field, want, got)
			}
		}
	})

	t.Run("an edit leaves what each of several payers paid", func(t *testing.T) {
		repo, trip := newTrip(t, domain.CurrencyTWD)
		id := addRawExpense(ctx, t, service, trip, "", 1200.75)
		annID, bobID := trekID(t, ann), trekID(t, bob)
		paid := map[string]any{
			"payers":     []TrekPayer{{UserID: annID, Amount: 800.5}, {UserID: bobID, Amount: 400.25}},
			"member_ids": []int64{annID, bobID},
		}
		if err := service.do(ctx, http.MethodPut, tripPath(trip.ID, budgetPathSuffix+"/"+id), paid, nil); err != nil {
			t.Fatalf("giving the expense two payers: %v", err)
		}
		before := liveRawItem(t, service, trip.ID, id)
		if payers, _ := fieldOf(t, before, "payers").([]any); len(payers) != 2 || fieldOf(t, before, "total_price") != 1200.75 {
			t.Fatalf("TREK holds %s, want 1200.75 paid by two", before)
		}

		stored := liveReadByID(t, repo, id)
		var payments []string
		for _, payment := range stored.Payments {
			payments = append(payments, payment.UserID+":"+payment.Amount.String())
		}
		if want := []string{ann + ":801", bob + ":400"}; !slices.Equal(payments, want) {
			t.Errorf("payments = %v, want %v, which add up to 1201", payments, want)
		}
		stored.Name, stored.Category, stored.Method = "居酒屋", domain.CategoryActivities, domain.PaymentMethodCreditCard
		stored.ShoppedAt = stored.ShoppedAt.AddDate(0, 0, 1)
		if err := repo.UpdateExpense(ctx, &stored); err != nil {
			t.Fatalf("UpdateExpense() error = %v", err)
		}
		after := liveRawItem(t, service, trip.ID, id)
		if fieldOf(t, after, "name") != "居酒屋" || fieldOf(t, after, "expense_date") != "2026-12-04" {
			t.Errorf("after the edit TREK holds %s, want the new name and day", after)
		}
		for _, field := range []string{"total_price", "payers", "members"} {
			if got, want := fieldOf(t, after, field), fieldOf(t, before, field); !reflect.DeepEqual(got, want) {
				t.Errorf("the edit changed %s from %v to %v", field, want, got)
			}
		}

		stored = liveReadByID(t, repo, id)
		stored.ParticipantIDs = []string{bob}
		if err := repo.UpdateExpense(ctx, &stored); err != nil {
			t.Fatalf("UpdateExpense() with new people error = %v", err)
		}
		shared := liveRawItem(t, service, trip.ID, id)
		if members, _ := fieldOf(t, shared, "members").([]any); len(members) != 1 {
			t.Errorf("members = %v, want only bob", members)
		}
		stored.Price = 1500
		if err := repo.UpdateExpense(ctx, &stored); !errors.Is(err, domain.ErrSeveralPayers) {
			t.Errorf("UpdateExpense() with a new total error = %v, want ErrSeveralPayers", err)
		}
		final := liveRawItem(t, service, trip.ID, id)
		for _, field := range []string{"total_price", "payers"} {
			if got, want := fieldOf(t, final, field), fieldOf(t, before, field); !reflect.DeepEqual(got, want) {
				t.Errorf("new people changed %s from %v to %v", field, want, got)
			}
		}
	})

	t.Run("an edit leaves an expense nobody shares out of the settlement", func(t *testing.T) {
		repo, trip := newTrip(t, domain.CurrencyTWD)
		id := addRawExpense(ctx, t, service, trip, "", 1200)
		paid := map[string]any{"payers": []TrekPayer{{UserID: trekID(t, ann), Amount: 1200}}, "persons": 3}
		if err := service.do(ctx, http.MethodPut, tripPath(trip.ID, budgetPathSuffix+"/"+id), paid, nil); err != nil {
			t.Fatalf("giving the expense a payer: %v", err)
		}
		before := liveRawItem(t, service, trip.ID, id)
		if fieldOf(t, before, "persons") != 3.0 {
			t.Fatalf("TREK holds %s, want it planned for 3", before)
		}

		// Through the service, which gives a new expense everyone on the trip.
		expenses := expense.NewService(NewRepo(service, nil), nil, nil)
		stored, err := expenses.GetExpense(ctx, trip, id)
		if err != nil {
			t.Fatalf("GetExpense() error = %v", err)
		}
		if len(stored.ParticipantIDs) != 0 {
			t.Fatalf("read as shared by %v, want nobody", stored.ParticipantIDs)
		}
		stored.Name = "機場接送"
		if err := expenses.UpdateExpense(ctx, trip, stored); err != nil {
			t.Fatalf("UpdateExpense() error = %v", err)
		}
		after := liveRawItem(t, service, trip.ID, id)
		if fieldOf(t, after, "name") != "機場接送" {
			t.Errorf("after the edit TREK holds %s, want the new name", after)
		}
		for _, field := range []string{"total_price", "payers", "members", "persons"} {
			if got, want := fieldOf(t, after, field), fieldOf(t, before, field); !reflect.DeepEqual(got, want) {
				t.Errorf("the edit changed %s from %v to %v", field, want, got)
			}
		}
		if owed := settlementOf(ctx, t, repo).Transfers; len(owed) != 0 {
			t.Errorf("transfers = %+v, want none", owed)
		}

		stored.ParticipantIDs = []string{ann, bob}
		if err := expenses.UpdateExpense(ctx, trip, stored); err != nil {
			t.Fatalf("UpdateExpense() with people error = %v", err)
		}
		owed := settlementOf(ctx, t, repo).Transfers
		if len(owed) != 1 || owed[0].FromID != bob || !owed[0].Amount.Equal(decimal.NewFromInt(600)) {
			t.Errorf("transfers = %+v, want bob to pay ann 600", owed)
		}
	})

	t.Run("an amount in TWD is kept to the hundredth, also when the expense is renamed", func(t *testing.T) {
		repo, trip := newTrip(t, domain.CurrencyTWD)
		id := addRawExpense(ctx, t, service, trip, "", 897.43)

		if got := fieldOf(t, liveRawItem(t, service, trip.ID, id), "total_price"); got != 897.43 {
			t.Errorf("total_price = %v, want 897.43", got)
		}

		stored := liveReadByID(t, repo, id)
		stored.Name, stored.PaidByID, stored.ParticipantIDs = "牛肉麵", ann, []string{ann, bob}
		if err := repo.UpdateExpense(ctx, &stored); err != nil {
			t.Fatalf("UpdateExpense() error = %v", err)
		}
		after := liveRawItem(t, service, trip.ID, id)
		if fieldOf(t, after, "name") != "牛肉麵" || fieldOf(t, after, "total_price") != 897.43 {
			t.Errorf("after a new name TREK holds %s, want 牛肉麵 at 897.43", after)
		}
	})

	t.Run("a key sent again files nothing new, even after the expense was deleted", func(t *testing.T) {
		repo, trip := newTrip(t, domain.CurrencyTWD)
		keyed := idempotency.WithKey(ctx, "contract-key")
		first, second := expenseFor(1000, domain.CurrencyTWD), expenseFor(1000, domain.CurrencyTWD)
		for _, expense := range []*domain.Expense{first, second} {
			if err := repo.CreateExpense(keyed, expense); err != nil {
				t.Fatalf("CreateExpense() error = %v", err)
			}
		}
		if first.ID != second.ID || len(allExpenses(ctx, t, repo)) != 1 {
			t.Errorf("filed %q and %q, want one expense for one key", first.ID, second.ID)
		}

		const key = "contract-key-deleted"
		id := addRawExpense(ctx, t, service, trip, key, 500)
		if err := repo.DeleteExpense(ctx, id); err != nil {
			t.Fatalf("DeleteExpense() error = %v", err)
		}
		// TREK answers with the deleted row, as if it were still there.
		if again := addRawExpense(ctx, t, service, trip, key, 500); again != id {
			t.Errorf("TREK filed %s for the key of the deleted %s; it no longer repeats its first answer", again, id)
		}
	})

	t.Run("filing again after a lost answer and a delete files it anew", func(t *testing.T) {
		repo, _ := newTrip(t, domain.CurrencyTWD)
		keyed := idempotency.WithKey(ctx, "contract-key-lost")
		lost, again := expenseFor(1000, domain.CurrencyTWD), expenseFor(1000, domain.CurrencyTWD)
		if err := repo.CreateExpense(keyed, lost); err != nil {
			t.Fatalf("CreateExpense() error = %v", err)
		}
		if err := repo.DeleteExpense(ctx, lost.ID); err != nil {
			t.Fatalf("DeleteExpense() error = %v", err)
		}

		if err := repo.CreateExpense(idempotency.WithRetry(keyed), again); err != nil {
			t.Fatalf("CreateExpense() again error = %v", err)
		}
		if left := allExpenses(ctx, t, repo); len(left) != 1 || left[0].ID != again.ID || again.ID == lost.ID {
			t.Errorf("TREK holds %+v after filing %s again as %s, want the new one", left, lost.ID, again.ID)
		}
	})

	t.Run("an expense that is gone answers 404", func(t *testing.T) {
		repo, _ := newTrip(t, domain.CurrencyTWD)
		expense := expenseFor(1000, domain.CurrencyTWD)
		if err := repo.CreateExpense(ctx, expense); err != nil {
			t.Fatalf("CreateExpense() error = %v", err)
		}
		if err := repo.DeleteExpense(ctx, expense.ID); err != nil {
			t.Fatalf("DeleteExpense() error = %v", err)
		}

		var apiErr *APIError
		if err := repo.DeleteExpense(ctx, expense.ID); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound || !errors.Is(err, domain.ErrExpenseNotFound) {
			t.Errorf("DeleteExpense() again error = %v, want TREK's 404 read as an expense that is gone", err)
		}
	})

	t.Run("a photo stays while an expense links it, and goes to the trash after", func(t *testing.T) {
		repo, _ := newTrip(t, domain.CurrencyTWD)
		photo := filepath.Join(t.TempDir(), "receipt.png")
		if err := os.WriteFile(photo, liveTinyPNG(), 0o600); err != nil {
			t.Fatal(err)
		}
		file, err := repo.UploadFile(ctx, photo)
		if err != nil {
			t.Fatalf("UploadFile() error = %v", err)
		}
		expense := expenseFor(1000, domain.CurrencyTWD)
		expense.ReceiptURL = file
		if err := repo.CreateExpense(ctx, expense); err != nil {
			t.Fatalf("CreateExpense() error = %v", err)
		}
		if image, err := repo.ReceiptImage(ctx, expense.ID); err != nil || !slices.Equal(image, liveTinyPNG()) {
			t.Errorf("ReceiptImage() = %d bytes, %v, want the photo that was uploaded", len(image), err)
		}

		if trashed, err := repo.TrashFile(ctx, file); err != nil || trashed {
			t.Errorf("TrashFile() = %t, %v, want a linked photo left alone", trashed, err)
		}
		if err := repo.DeleteExpense(ctx, expense.ID); err != nil {
			t.Fatalf("DeleteExpense() error = %v", err)
		}
		if trashed, err := repo.TrashFile(ctx, file); err != nil || !trashed {
			t.Errorf("TrashFile() = %t, %v, want the photo in the trash", trashed, err)
		}
	})
}

// trekImage is the image that testdata/Dockerfile names.
func trekImage(t *testing.T) string {
	t.Helper()
	dockerfile, err := os.ReadFile("testdata/Dockerfile")
	if err != nil {
		t.Fatalf("finding the TREK to test against: %v", err)
	}
	from := regexp.MustCompile(`(?m)^FROM (\S+)$`).FindSubmatch(dockerfile)
	if from == nil {
		t.Fatalf("testdata/Dockerfile names no image to test against:\n%s", dockerfile)
	}
	return string(from[1])
}

// startTREK runs a TREK that is gone when the test ends, and returns its URL.
func startTREK(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("starting TREK takes too long for -short")
	}
	// CI has Docker; a missing one there is a broken runner, not a reason to skip.
	if os.Getenv("CI") == "" {
		testcontainers.SkipIfProviderIsNotHealthy(t)
	}

	container, err := testcontainers.Run(t.Context(), trekImage(t),
		testcontainers.WithEnv(map[string]string{
			"ADMIN_EMAIL":         trekAdminEmail,
			"ADMIN_PASSWORD":      trekAdminPassword,
			"TREK_PLACES_ENABLED": "false",
			"TREK_SERVICES":       "off",
			// As behind an ingress, where noccounting asks the service directly.
			"FORCE_HTTPS": "true",
		}),
		testcontainers.WithExposedPorts("3000/tcp"),
		testcontainers.WithWaitStrategyAndDeadline(2*time.Minute, wait.ForHTTP("/api/health").WithPort("3000/tcp")),
	)
	// Before looking at err: a TREK that never became healthy is still running.
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatalf("starting TREK: %v", err)
	}
	url, err := container.PortEndpoint(t.Context(), "3000/tcp", "http")
	if err != nil {
		t.Fatalf("finding TREK's address: %v", err)
	}
	return url
}

// addTREKUser makes name an account and returns its id as noccounting writes it.
func addTREKUser(ctx context.Context, t *testing.T, admin *Client, name, password string) string {
	t.Helper()
	var resp struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	user := map[string]string{"username": name, "email": name + "@example.com", "password": password}
	if err := admin.do(ctx, http.MethodPost, "/api/admin/users", user, &resp); err != nil {
		t.Fatalf("adding %s: %v", name, err)
	}
	return strconv.FormatInt(resp.User.ID, 10)
}

// addTREKTrip makes owner a trip in currency with bob and service on it, and
// returns it as service lists it.
func addTREKTrip(ctx context.Context, t *testing.T, owner, service *Client, currency domain.Currency) domain.Trip {
	t.Helper()
	var resp struct {
		Trip struct {
			ID int64 `json:"id"`
		} `json:"trip"`
	}
	if err := owner.do(ctx, http.MethodPost, tripPathPrefix, map[string]any{"title": t.Name(), "currency": currency}, &resp); err != nil {
		t.Fatalf("adding a trip: %v", err)
	}
	for _, email := range []string{"bob@example.com", service.email} {
		if err := owner.do(ctx, http.MethodPost, tripPath(resp.Trip.ID, membersPathSuffix), map[string]string{"identifier": email}, nil); err != nil {
			t.Fatalf("adding %s to the trip: %v", email, err)
		}
	}

	trips, err := service.ListTrips(ctx)
	if err != nil {
		t.Fatalf("ListTrips() error = %v", err)
	}
	at := slices.IndexFunc(trips, func(trip domain.Trip) bool { return trip.ID == resp.Trip.ID })
	if at < 0 || trips[at].Currency != currency {
		t.Fatalf("ListTrips() = %+v, want trip %d in %s", trips, resp.Trip.ID, currency)
	}
	return trips[at]
}

// addRawExpense writes an amount noccounting itself never would, and returns the row's id.
func addRawExpense(ctx context.Context, t *testing.T, client *Client, trip domain.Trip, key string, total float64) string {
	t.Helper()
	var resp struct {
		Item struct {
			ID int64 `json:"id"`
		} `json:"item"`
	}
	row := map[string]any{"name": "TREK 裡記的", "category": "food", "currency": trip.Currency, "total_price": total, "expense_date": "2026-12-03"}
	if err := client.doIdempotent(ctx, http.MethodPost, tripPath(trip.ID, budgetPathSuffix), key, row, &resp); err != nil {
		t.Fatalf("adding an expense: %v", err)
	}
	return strconv.FormatInt(resp.Item.ID, 10)
}

// trekID is a user's id as TREK takes it in a body.
func trekID(t *testing.T, id string) int64 {
	t.Helper()
	parsed, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func settlementOf(ctx context.Context, t *testing.T, repo *tripRepo) *domain.Settlement {
	t.Helper()
	settlement, err := repo.Settlement(ctx)
	if err != nil {
		t.Fatalf("Settlement() error = %v", err)
	}
	return settlement
}

func allExpenses(ctx context.Context, t *testing.T, repo *tripRepo) []domain.Expense {
	t.Helper()
	expenses, err := repo.QueryExpenses(ctx)
	if err != nil {
		t.Fatalf("QueryExpenses() error = %v", err)
	}
	return expenses
}

func fieldOf(t *testing.T, raw, field string) any {
	t.Helper()
	var row map[string]any
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		t.Fatal(err)
	}
	return row[field]
}
