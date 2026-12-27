package webapp

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/service/trip"
	"github.com/omegaatt36/noccounting/internal/service/user"
)

var (
	tokyoTrip = domain.Trip{ID: 3, Title: "2026 Tokyo", Currency: domain.CurrencyTWD}
	osakaTrip = domain.Trip{ID: 9, Title: "Osaka", Currency: domain.CurrencyJPY}
)

type twoTrips struct{}

func (twoTrips) ListTrips(context.Context) ([]domain.Trip, error) {
	return []domain.Trip{tokyoTrip, osakaTrip}, nil
}

type listedTrips []domain.Trip

func (l listedTrips) ListTrips(context.Context) ([]domain.Trip, error) { return l, nil }

type stubRates struct{}

func (stubRates) GetRate(_ context.Context, source, target domain.Currency) (decimal.Decimal, error) {
	if source == domain.CurrencyJPY {
		return decimal.RequireFromString("0.215"), nil
	}
	return decimal.RequireFromString("4.65"), nil
}

func devHandler(t *testing.T, repo *stubAccountingRepo, trips trip.Repository) (*Handler, *stubAccountingRepo) {
	t.Helper()

	users := &fakeUserRepo{users: map[int64]*domain.User{
		123456789: {ID: 1, TelegramID: 123456789, BackendUserID: "8", Nickname: "John"},
	}}

	handler, err := NewHandler(user.NewService(users), expense.NewService(repo, stubRates{}, nil), trip.NewService(trips), "test-token", true)
	if err != nil {
		t.Fatalf("failed to create handler: %v", err)
	}
	return handler, repo
}

func get(t *testing.T, serve http.HandlerFunc, target string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	serve(w, httptest.NewRequest("GET", target, nil))
	return w
}

func post(t *testing.T, serve http.HandlerFunc, target string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	serve(w, req)
	return w
}

func put(t *testing.T, serve http.HandlerFunc, target string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("PUT", target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	serve(w, req)
	return w
}

func expenseForm(overrides map[string]string) url.Values {
	form := url.Values{
		"trip_id": {"3"}, "name": {"Lunch"}, "price": {"100"}, "currency": {"TWD"}, "category": {"food"}, "method": {"cash"},
	}
	for key, value := range overrides {
		form.Set(key, value)
	}
	return form
}

type noTrips struct{}

func (noTrips) ListTrips(context.Context) ([]domain.Trip, error) { return nil, nil }

func TestHandleSelectTrip_MovesWhereTheNextExpenseIsFiled(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler, ledger := devHandler(t, repo, twoTrips{})

	if w := post(t, handler.handleSelectTrip, "/api/trip", url.Values{"trip_id": {"9"}}); w.Code != http.StatusOK {
		t.Fatalf("select status = %d, want 200", w.Code)
	}
	if w := post(t, handler.handleCreateExpense, "/api/expense", expenseForm(map[string]string{"trip_id": "9"})); w.Code != http.StatusOK {
		t.Fatalf("create status = %d, want 200", w.Code)
	}

	if len(ledger.trips) != 1 || ledger.trips[0].ID != osakaTrip.ID {
		t.Errorf("books opened for %+v, want the trip just chosen", ledger.trips)
	}
}

func TestHandleSelectTrip_RefusesATripThatIsGone(t *testing.T) {
	handler, _ := devHandler(t, &stubAccountingRepo{}, twoTrips{})

	if w := post(t, handler.handleSelectTrip, "/api/trip", url.Values{"trip_id": {"404"}}); w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", w.Code)
	}
	if w := post(t, handler.handleSelectTrip, "/api/trip", url.Values{"trip_id": {"x"}}); w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for a trip id that is not a number", w.Code)
	}
}

func TestHandleCreateExpense_FilesUnderTheTripThePageWasOpenedFor(t *testing.T) {
	handler, ledger := devHandler(t, &stubAccountingRepo{}, twoTrips{})
	post(t, handler.handleSelectTrip, "/api/trip", url.Values{"trip_id": {"9"}})

	if w := post(t, handler.handleCreateExpense, "/api/expense", expenseForm(map[string]string{"trip_id": "3"})); w.Code != http.StatusOK {
		t.Fatalf("create status = %d, want 200", w.Code)
	}

	if len(ledger.trips) != 1 || ledger.trips[0].ID != tokyoTrip.ID {
		t.Errorf("books opened for %+v, want the trip named in the form", ledger.trips)
	}
}

func TestHandleCreateExpense_RefusesATripThatIsGone(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler, _ := devHandler(t, repo, twoTrips{})

	w := post(t, handler.handleCreateExpense, "/api/expense", expenseForm(map[string]string{"trip_id": "404"}))

	if !strings.Contains(w.Body.String(), "找不到這趟旅行") {
		t.Errorf("body = %q, want the missing trip reported", w.Body.String())
	}
	if len(repo.created) != 0 {
		t.Error("an expense was filed under a trip that does not exist")
	}
}

func TestHandleCreateExpense_SharesWithTheParticipantsTicked(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler, _ := devHandler(t, repo, twoTrips{})

	form := expenseForm(nil)
	form["participants"] = []string{"8", " 3 ", ""}
	post(t, handler.handleCreateExpense, "/api/expense", form)

	if len(repo.created) != 1 {
		t.Fatalf("created %d expenses, want 1", len(repo.created))
	}
	got := repo.created[0].ParticipantIDs
	if len(got) != 2 || got[0] != "8" || got[1] != "3" {
		t.Errorf("ParticipantIDs = %v, want the ids ticked, trimmed and without blanks", got)
	}
}

func TestHandleCreateExpense_DefaultsToAllMembers(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler, _ := devHandler(t, repo, twoTrips{})

	post(t, handler.handleCreateExpense, "/api/expense", expenseForm(nil))

	if len(repo.created) != 1 || len(repo.created[0].ParticipantIDs) != 1 || repo.created[0].ParticipantIDs[0] != "8" {
		t.Errorf("created = %+v, want all members as participants", repo.created)
	}
}

func TestHandleCreateExpense_OnlyAForeignExpenseCarriesTheRate(t *testing.T) {
	tests := []struct {
		name     string
		tripID   string
		currency string
		wantRate bool
	}{
		{"JPY on a TWD trip", "3", "JPY", true},
		{"TWD on a TWD trip", "3", "TWD", false},
		{"TWD on a JPY trip", "9", "TWD", true},
		{"JPY on a JPY trip", "9", "JPY", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &stubAccountingRepo{}
			handler, _ := devHandler(t, repo, twoTrips{})

			post(t, handler.handleCreateExpense, "/api/expense", expenseForm(map[string]string{
				"trip_id": tt.tripID, "currency": tt.currency, "exchange_rate": "4.65",
			}))

			if len(repo.created) != 1 {
				t.Fatalf("created %d expenses, want 1", len(repo.created))
			}
			if got := !repo.created[0].ExchangeRate.IsZero(); got != tt.wantRate {
				t.Errorf("carries a rate = %v, want %v", got, tt.wantRate)
			}
		})
	}
}

func TestHandleCreateExpense_SaysWhenSomeoneIsNotOnTheTrip(t *testing.T) {
	repo := &stubAccountingRepo{createErr: domain.ErrNotOnTrip}
	handler, _ := devHandler(t, repo, twoTrips{})

	w := post(t, handler.handleCreateExpense, "/api/expense", expenseForm(nil))

	if !strings.Contains(w.Body.String(), "不在這趟旅行裡") {
		t.Errorf("body = %q, want the person told who to fix", w.Body.String())
	}
}

func TestHandleCreateExpense_AcceptsDecimalPriceAndRoundsToWholeUnits(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler, _ := devHandler(t, repo, twoTrips{})

	w := post(t, handler.handleCreateExpense, "/api/expense", expenseForm(map[string]string{
		"price": "120.6",
	}))

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if len(repo.created) != 1 {
		t.Fatalf("created %d expenses, want 1", len(repo.created))
	}
	if repo.created[0].Price != 121 {
		t.Errorf("Price = %d, want 121 (rounded from 120.6)", repo.created[0].Price)
	}
}

func TestHandleGetRates_QuotesBothDirections(t *testing.T) {
	handler, _ := devHandler(t, &stubAccountingRepo{}, twoTrips{})

	w := get(t, handler.handleGetRates, "/api/rates")

	var got RatesResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("response is not JSON: %v", err)
	}
	seen := map[string]string{}
	for _, quote := range got.Quotes {
		seen[quote.From+">"+quote.To] = quote.Rate
	}
	if seen["JPY>TWD"] != "0.215" || seen["TWD>JPY"] != "4.65" {
		t.Errorf("quotes = %+v, want JPY to TWD and TWD to JPY", got.Quotes)
	}
}

func TestHandleDashboard_ShowsSpendingByCategoryAndPaymentMethod(t *testing.T) {
	repo := &stubAccountingRepo{
		expenses: []domain.Expense{
			{ID: "1", Name: "拉麵", Price: 1200, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, Method: domain.PaymentMethodCash, PaidByID: "8", ShoppedAt: time.Now()},
			{ID: "2", Name: "車票", Price: 3000, Currency: domain.CurrencyTWD, Category: domain.CategoryFlights, Method: domain.PaymentMethodCreditCard, PaidByID: "8", ShoppedAt: time.Now()},
			{ID: "3", Name: "沒標的", Price: 10, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, ShoppedAt: time.Now()},
		},
	}
	handler, _ := devHandler(t, repo, twoTrips{})

	w := get(t, handler.handleDashboardContent, "/partial/dashboard?range=all&trip_id=3")

	body := w.Body.String()
	for _, want := range []string{
		"2026 Tokyo",
		"NT$4,210",
		"機票",
		"付款方式明細", "信用卡",
		`data-list-category="flights"`,
		`data-list-method="credit_card"`,
		`data-range="all"`,
		"未標示",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard does not contain %q", want)
		}
	}
	if strings.Contains(body, "結算") {
		t.Error("the settlement has a tab of its own and is not on the statistics")
	}
	if strings.Contains(body, `data-list-method=""`) {
		t.Error("an expense that records no method has no list to open")
	}
}

func TestHandleDashboard_PeriodRangeQueriesRepositoryOnceAndUsesCallerTimezone(t *testing.T) {
	// 2026-10-13 17:00 UTC is 2026-10-14 01:00 in Asia/Taipei (UTC+8).
	utcNow := time.Date(2026, 10, 13, 17, 0, 0, 0, time.UTC)
	repo := &stubAccountingRepo{
		expenses: []domain.Expense{
			{ID: "1", Name: "前一天", Price: 500, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, Method: domain.PaymentMethodCash, PaidByID: "8", ShoppedAt: time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)},
			{ID: "2", Name: "台北今天", Price: 1000, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, Method: domain.PaymentMethodCash, PaidByID: "8", ShoppedAt: time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)},
		},
	}
	handler, _ := devHandler(t, repo, twoTrips{})
	handler.now = func() time.Time { return utcNow }

	w := get(t, handler.handleDashboardContent, "/partial/dashboard?range=today&trip_id=3")

	if repo.queries != 1 {
		t.Errorf("repository queries = %d, want 1 (merged current + previous period in one call)", repo.queries)
	}
	body := w.Body.String()
	if !strings.Contains(body, "NT$1,000") || !strings.Contains(body, "100% vs 上期") {
		t.Errorf("dashboard for today in Asia/Taipei did not show today's NT$1,000 (+100%% vs yesterday):\n%s", body)
	}
}

func TestHandleSettlement_ShowsWhoOwesWhomUnderTheirNicknames(t *testing.T) {
	repo := &stubAccountingRepo{settlement: &domain.Settlement{
		Currency: domain.CurrencyTWD,
		Balances: []domain.Balance{{UserID: "8", Name: "bob", Amount: decimal.NewFromInt(-1500)}},
		Transfers: []domain.Transfer{
			{FromID: "8", FromName: "bob", ToID: "3", ToName: "owner-trek", Amount: decimal.NewFromInt(1500)},
		},
		Unconverted: 1,
	}}
	handler, _ := devHandler(t, repo, twoTrips{})

	w := get(t, handler.handleSettlement, "/partial/settlement?trip_id=3")

	body := w.Body.String()
	for _, want := range []string{"2026 Tokyo", "John", "-NT$1,500", "owner-trek", "NT$1,500", "有 1 筆因為缺少匯率沒有計入"} {
		if !strings.Contains(body, want) {
			t.Errorf("settlement does not contain %q:\n%s", want, body)
		}
	}
}

func TestHandleSettlement_NobodyOwingIsSaidSo(t *testing.T) {
	handler, _ := devHandler(t, &stubAccountingRepo{}, twoTrips{})

	body := get(t, handler.handleSettlement, "/partial/settlement?trip_id=3").Body.String()

	if !strings.Contains(body, "目前沒有任何人欠款") {
		t.Errorf("settlement = %q, want it to say nobody owes anything", body)
	}
}

func TestHandleDashboard_ReportsInAJPYTripsCurrency(t *testing.T) {
	repo := &stubAccountingRepo{expenses: []domain.Expense{
		{ID: "1", Name: "ramen", Price: 1000, Currency: domain.CurrencyJPY, Category: domain.CategoryFood, Method: domain.PaymentMethodCash, ShoppedAt: time.Now()},
	}}
	handler, _ := devHandler(t, repo, twoTrips{})

	w := get(t, handler.handleDashboardContent, "/partial/dashboard?range=all&trip_id=9")

	if body := w.Body.String(); !strings.Contains(body, "¥1,000") {
		t.Errorf("dashboard should total in yen, got %q", body)
	}
}

func TestHandleExportCSV_WritesLabelsAndTheTripsCurrency(t *testing.T) {
	repo := &stubAccountingRepo{expenses: []domain.Expense{
		{
			ID: "1", Name: "ramen", Price: 1000, Currency: domain.CurrencyJPY, ExchangeRate: decimal.RequireFromString("0.22"),
			Category: domain.CategoryFlights, Method: domain.PaymentMethodCreditCard, PaidByID: "8", ShoppedAt: time.Date(2026, 2, 22, 0, 0, 0, 0, time.UTC),
		},
	}}
	handler, _ := devHandler(t, repo, twoTrips{})

	body := get(t, handler.handleExportCSV, "/api/export/csv?range=all&trip_id=3").Body.String()

	for _, want := range []string{"金額（TWD）", "機票", "信用卡", "John", "220"} {
		if !strings.Contains(body, want) {
			t.Errorf("CSV does not contain %q: %q", want, body)
		}
	}
}

func TestHandleCreateExpense_RequiresExplicitTrip(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler, _ := devHandler(t, repo, twoTrips{})
	post(t, handler.handleSelectTrip, "/api/trip", url.Values{"trip_id": {"9"}})
	form := expenseForm(nil)
	form.Del("trip_id")
	w := post(t, handler.handleCreateExpense, "/api/expense", form)
	if !strings.Contains(w.Body.String(), "找不到這趟旅行") {
		t.Errorf("missing trip was not rejected: %s", w.Body.String())
	}
	if len(repo.created) != 0 {
		t.Fatal("expense was written without an explicit trip")
	}
}

func TestTripScopedReads_RequireExplicitTrip(t *testing.T) {
	handler, _ := devHandler(t, &stubAccountingRepo{}, twoTrips{})
	tests := []struct {
		path  string
		serve http.HandlerFunc
	}{
		{"/partial/dashboard", handler.handleDashboardContent},
		{"/partial/settlement", handler.handleSettlement},
		{"/partial/expenses", handler.handleExpenseList},
		{"/api/export/csv", handler.handleExportCSV},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if w := get(t, tt.serve, tt.path); w.Code != http.StatusNotFound {
				t.Errorf("status = %d, want missing-trip rejection", w.Code)
			}
		})
	}
}

func TestHandleDeleteExpense(t *testing.T) {
	repo := &stubAccountingRepo{expenses: []domain.Expense{
		{ID: "exp-123", Name: "ramen", Price: 1000, Currency: domain.CurrencyJPY, ShoppedAt: time.Now()},
	}}
	handler, _ := devHandler(t, repo, twoTrips{})

	req := httptest.NewRequest(http.MethodDelete, "/api/expense?id=exp-123&trip_id=3", nil)
	w := httptest.NewRecorder()
	handler.handleDeleteExpense(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", w.Code)
	}
	if len(repo.deleted) != 1 || repo.deleted[0] != "exp-123" {
		t.Errorf("deleted = %v, want exp-123", repo.deleted)
	}
}

type stubAnalyzer struct {
	delay  time.Duration
	result *domain.ReceiptAnalysis
	err    error
}

func (s stubAnalyzer) Analyze(_ context.Context, _ []byte) (*domain.ReceiptAnalysis, error) {
	time.Sleep(s.delay) //nolint:forbidigo // A slow model, for the server's own timeouts to run into.
	return s.result, s.err
}

func scanReceipt(t *testing.T, handler *Handler) analyzeReceiptResponse {
	t.Helper()
	body := new(strings.Builder)
	body.WriteString("--boundary\r\n")
	body.WriteString("Content-Disposition: form-data; name=\"trip_id\"\r\n\r\n3\r\n")
	body.WriteString("--boundary\r\n")
	body.WriteString("Content-Disposition: form-data; name=\"receipt\"; filename=\"receipt.jpg\"\r\n")
	body.WriteString("Content-Type: image/jpeg\r\n\r\n")
	body.WriteString("fake-image-bytes\r\n")
	body.WriteString("--boundary--\r\n")

	req := httptest.NewRequest(http.MethodPost, "/api/receipt/analyze", strings.NewReader(body.String()))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
	w := httptest.NewRecorder()
	handler.handleAnalyzeReceipt(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	var resp analyzeReceiptResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func receiptHandler(t *testing.T, repo *stubAccountingRepo) *Handler {
	t.Helper()
	return receiptHandlerFor(t, repo, matsuya())
}

func matsuya() *domain.ReceiptAnalysis {
	return &domain.ReceiptAnalysis{
		Summary:       "Matsuya",
		Total:         650,
		Currency:      domain.CurrencyJPY,
		Category:      domain.CategoryFood,
		PaymentMethod: domain.PaymentMethodCash,
		Items: []domain.ReceiptItem{
			{Name: "牛めし", NameZH: "牛肉飯", Price: 450, Category: domain.CategoryFood},
			{Name: "生野菜", NameZH: "沙拉", Price: 200, Category: domain.CategoryFood},
		},
	}
}

func receiptHandlerFor(t *testing.T, repo *stubAccountingRepo, analysis *domain.ReceiptAnalysis) *Handler {
	t.Helper()
	users := &fakeUserRepo{users: map[int64]*domain.User{
		123456789: {ID: 1, TelegramID: 123456789, BackendUserID: "8", Nickname: "John"},
	}}
	expSvc := expense.NewService(repo, stubRates{}, stubAnalyzer{result: analysis})
	handler, err := NewHandler(user.NewService(users), expSvc, trip.NewService(twoTrips{}), "test-token", true)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func TestHandleAnalyzeReceipt(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler := receiptHandler(t, repo)

	resp := scanReceipt(t, handler)
	if !resp.Success || resp.Summary != "Matsuya" || resp.Total != 650 || resp.Currency != domain.CurrencyJPY || resp.ReceiptToken == "" || len(resp.ReceiptItems) != 2 {
		t.Errorf("unexpected response: %+v", resp)
	}
	if repo.uploads != 0 {
		t.Fatalf("scanning uploaded %d files, want none until an expense is saved", repo.uploads)
	}

	itemsJSON, err := json.Marshal(resp.ReceiptItems)
	if err != nil {
		t.Fatal(err)
	}
	post(t, handler.handleCreateExpense, "/api/expense", expenseForm(map[string]string{
		"name":          resp.Summary,
		"price":         "650",
		"currency":      "JPY",
		"receipt_token": resp.ReceiptToken,
		"receipt_items": string(itemsJSON),
	}))
	if len(repo.created) != 1 || repo.created[0].ReceiptURL != "file-id" || len(repo.created[0].ReceiptItems) != 2 {
		t.Errorf("created expense = %+v, want the receipt linked and 2 receipt_items preserved", repo.created)
	}
	if repo.uploads != 1 {
		t.Errorf("uploaded %d files, want the one receipt", repo.uploads)
	}
	if _, _, found := handler.receipts.get(resp.ReceiptToken, 3); found {
		t.Error("the photo stayed in the stash after the expense was saved")
	}
}

func TestHandleReceiptDay_FollowsTheTrip(t *testing.T) {
	utc := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC) }
	kansai := domain.Trip{ID: 3, Title: "關西", Currency: domain.CurrencyJPY, StartDate: utc(9, 1), EndDate: utc(9, 5)}
	xitou := domain.Trip{ID: 9, Title: "溪頭", Currency: domain.CurrencyTWD, StartDate: utc(10, 1), EndDate: utc(10, 3)}
	handler, _ := devHandler(t, &stubAccountingRepo{}, listedTrips{kansai, xitou})

	tests := []struct{ query, day, note string }{
		{"printed=2026-09-03&trip_id=3", "2026-09-03", ""},
		{"printed=2026-09-03&trip_id=9", "", "不像這趟旅行的日期"},
		{"printed=&trip_id=3", "", "讀不到收據日期"},
	}
	for _, tt := range tests {
		w := get(t, handler.handleReceiptDay, "/api/receipt/day?"+tt.query)
		var answer map[string]string
		if err := json.NewDecoder(w.Body).Decode(&answer); err != nil {
			t.Fatal(err)
		}
		if answer["shopped_at"] != tt.day || !strings.Contains(answer["day_note"], tt.note) || (tt.note == "") != (answer["day_note"] == "") {
			t.Errorf("%s: %v, want day %q and a note with %q", tt.query, answer, tt.day, tt.note)
		}
	}
	if w := get(t, handler.handleReceiptDay, "/api/receipt/day?printed=yesterday&trip_id=3"); w.Code != http.StatusBadRequest {
		t.Errorf("a day that is none = %d, want 400", w.Code)
	}
}

func TestHandleAnalyzeReceipt_GivesThePrintedDayWhenItCanBeRight(t *testing.T) {
	today := time.Now().In(user.DefaultTimezone())
	day := func(offset int) time.Time {
		return time.Date(today.Year(), today.Month(), today.Day()+offset, 0, 0, 0, 0, time.UTC)
	}
	tests := []struct {
		name    string
		printed time.Time
		want    string
	}{
		{name: "a recent day", printed: day(-3), want: day(-3).Format(time.DateOnly)},
		{name: "a day after today", printed: day(2), want: ""},
		{name: "no day", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			analysis := matsuya()
			analysis.Date = tt.printed

			resp := scanReceipt(t, receiptHandlerFor(t, &stubAccountingRepo{}, analysis))

			if resp.ShoppedAt != tt.want {
				t.Errorf("shopped_at = %q, want %q", resp.ShoppedAt, tt.want)
			}
		})
	}
}

func TestHandleAnalyzeReceipt_AbandonedScanUploadsNothing(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler := receiptHandler(t, repo)

	scanReceipt(t, handler)
	scanReceipt(t, handler)

	if repo.uploads != 0 || len(repo.created) != 0 {
		t.Errorf("uploads=%d created=%d, want a scan that is never saved to leave nothing on the trip", repo.uploads, len(repo.created))
	}
}

func TestHandleCreateExpense_ReceiptThatCannotBeAttachedIsToldNotDropped(t *testing.T) {
	t.Run("upload fails", func(t *testing.T) {
		repo := &stubAccountingRepo{uploadErr: errors.New("trek: 500")}
		handler := receiptHandler(t, repo)
		token := scanReceipt(t, handler).ReceiptToken

		w := post(t, handler.handleCreateExpense, "/api/expense", expenseForm(map[string]string{"receipt_token": token}))
		if len(repo.created) != 1 || repo.created[0].ReceiptURL != "" {
			t.Fatalf("created = %+v, want the expense saved without a receipt", repo.created)
		}
		if !strings.Contains(w.Body.String(), "收據圖片上傳失敗") {
			t.Errorf("answer does not say the receipt image was not attached: %s", w.Body.String())
		}
	})

	t.Run("token is unknown", func(t *testing.T) {
		repo := &stubAccountingRepo{}
		handler := receiptHandler(t, repo)

		w := post(t, handler.handleCreateExpense, "/api/expense", expenseForm(map[string]string{"receipt_token": "gone"}))
		if len(repo.created) != 1 || repo.uploads != 0 {
			t.Fatalf("created=%d uploads=%d, want the expense saved and nothing uploaded", len(repo.created), repo.uploads)
		}
		if !strings.Contains(w.Body.String(), "收據圖片已過期") {
			t.Errorf("answer does not say the receipt image expired: %s", w.Body.String())
		}
	})
}

func TestHandleCreateExpense_RetryAfterFailureDoesNotUploadTheReceiptAgain(t *testing.T) {
	repo := &stubAccountingRepo{createErr: errors.New("trek: 500")}
	handler := receiptHandler(t, repo)
	token := scanReceipt(t, handler).ReceiptToken
	form := expenseForm(map[string]string{"receipt_token": token, "request_id": "req-1"})

	post(t, handler.handleCreateExpense, "/api/expense", form)
	repo.createErr = nil
	post(t, handler.handleCreateExpense, "/api/expense", form)

	if len(repo.created) != 1 || repo.created[0].ReceiptURL != "file-id" {
		t.Fatalf("created = %+v, want the retry to file the expense with its receipt", repo.created)
	}
	if repo.uploads != 1 {
		t.Errorf("uploaded %d times, want the receipt uploaded once across both tries", repo.uploads)
	}
}

func TestHandleCreateExpense_SameRequestIDFilesOnce(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler, _ := devHandler(t, repo, twoTrips{})
	form := expenseForm(map[string]string{"request_id": "req-1"})

	first := post(t, handler.handleCreateExpense, "/api/expense", form)
	second := post(t, handler.handleCreateExpense, "/api/expense", form)

	if len(repo.created) != 1 {
		t.Fatalf("created %d expenses, want a repeated form to file once", len(repo.created))
	}
	if !strings.Contains(first.Body.String(), `data-success="true"`) || !strings.Contains(second.Body.String(), `data-success="true"`) {
		t.Errorf("both answers should be successes:\nfirst: %s\nsecond: %s", first.Body.String(), second.Body.String())
	}
	if !strings.Contains(second.Body.String(), "重複送出已略過") {
		t.Errorf("second answer does not say it was a repeat: %s", second.Body.String())
	}

	post(t, handler.handleCreateExpense, "/api/expense", expenseForm(map[string]string{"request_id": "req-2"}))
	if len(repo.created) != 2 {
		t.Errorf("created %d expenses, want a new request id to file", len(repo.created))
	}
}

func TestHandleCreateExpense_NamesTheWriteByItsRequestID(t *testing.T) {
	repo := &stubAccountingRepo{}
	form := expenseForm(map[string]string{"request_id": "req-1"})

	// Two handlers stand for the process before and after a restart: the second
	// has no memory of the first answer, so only TREK can tell the form is a repeat.
	before, _ := devHandler(t, repo, twoTrips{})
	post(t, before.handleCreateExpense, "/api/expense", form)
	after, _ := devHandler(t, repo, twoTrips{})
	post(t, after.handleCreateExpense, "/api/expense", form)

	if want := []string{"req-1", "req-1"}; !slices.Equal(repo.createKeys, want) {
		t.Errorf("idempotency keys = %q, want %q", repo.createKeys, want)
	}
}

func TestHandleCreateExpense_FailedRequestMayBeSentAgain(t *testing.T) {
	repo := &stubAccountingRepo{createErr: errors.New("trek: 500")}
	handler, _ := devHandler(t, repo, twoTrips{})
	form := expenseForm(map[string]string{"request_id": "req-1"})

	post(t, handler.handleCreateExpense, "/api/expense", form)
	repo.createErr = nil
	retry := post(t, handler.handleCreateExpense, "/api/expense", form)

	if len(repo.created) != 1 {
		t.Fatalf("created %d expenses, want the retry of a failed request to file it", len(repo.created))
	}
	if strings.Contains(retry.Body.String(), "重複送出已略過") {
		t.Error("a retry of a request that failed was taken for a repeat")
	}
	if !slices.Equal(repo.retries, []bool{false, true}) {
		t.Errorf("sent as retries: %v, want only the second", repo.retries)
	}
}

func TestHandleDashboard_ShowsATinyShareInsteadOfHidingIt(t *testing.T) {
	repo := &stubAccountingRepo{
		expenses: []domain.Expense{
			{ID: "1", Name: "機票", Price: 100000, Currency: domain.CurrencyTWD, Category: domain.CategoryFlights, Method: domain.PaymentMethodCash, PaidByID: "8", ShoppedAt: time.Now()},
			{ID: "2", Name: "咖啡", Price: 300, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, Method: domain.PaymentMethodCash, PaidByID: "8", ShoppedAt: time.Now()},
		},
	}
	handler, _ := devHandler(t, repo, twoTrips{})

	body := get(t, handler.handleDashboardContent, "/partial/dashboard?range=all&trip_id=3").Body.String()

	for _, want := range []string{`data-list-category="food"`, "NT$300", "&lt;1%"} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard does not contain %q: a 0.3%% category was dropped", want)
		}
	}
}

func TestHandleDashboard_NamesPayersTheMappingDoesNotKnow(t *testing.T) {
	repo := &stubAccountingRepo{
		members: []domain.Member{{ID: "8", Name: "john-trek"}, {ID: "42", Name: "Mei"}},
		expenses: []domain.Expense{
			{ID: "1", Name: "a", Price: 300, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, PaidByID: "8", ShoppedAt: time.Now()},
			{ID: "2", Name: "b", Price: 200, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, PaidByID: "42", ShoppedAt: time.Now()},
			{ID: "3", Name: "c", Price: 100, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, ShoppedAt: time.Now()},
		},
	}
	handler, _ := devHandler(t, repo, twoTrips{})

	body := get(t, handler.handleDashboardContent, "/partial/dashboard?range=all&trip_id=3").Body.String()

	for want, why := range map[string]string{
		"John":                 "the user mapping's nickname wins over TREK's name",
		"Mei":                  "someone outside the mapping goes by the name TREK has, not by id 42",
		`data-list-payer="42"`: "and still opens their expenses",
		"未標示":                  "an expense nobody paid is named, not blank",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard does not contain %q: %s", want, why)
		}
	}
	if strings.Contains(body, "john-trek") {
		t.Error("TREK's name for John showed where his nickname belongs")
	}
}

func TestHandleExportCSV_WritesWhatEachOfSeveralPayersPaid(t *testing.T) {
	alone := listedExpenses()[0]
	nobody := listedExpenses()[2]
	repo := &stubAccountingRepo{members: []domain.Member{{ID: "42", Name: "=Mei"}}, expenses: []domain.Expense{paidByTwo(), alone, nobody}}
	handler, _ := devHandler(t, repo, twoTrips{})

	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(get(t, handler.handleExportCSV, "/api/export/csv?range=all&trip_id=3").Body.String(), "\xef\xbb\xbf"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	// Whoever reads the file by position finds every older column where it was.
	header := []string{"日期", "品名", "金額", "幣別", "分類", "付款方式", "付款人", "金額（TWD）", "各自付款"}
	if !slices.Equal(rows[0], header) {
		t.Errorf("header = %v, want %v", rows[0], header)
	}
	want := map[string][]string{
		"居酒屋":  {"John、=Mei", "300", "John 800、=Mei 400"},
		"現金拉麵": {"John", "1200", ""},
		"沒標的":  {"", "50", ""},
	}
	if len(rows) != len(want)+1 {
		t.Fatalf("rows = %v, want one for each expense", rows)
	}
	for _, row := range rows[1:] {
		if got := row[6:]; !slices.Equal(got, want[row[1]]) {
			t.Errorf("%s was paid %v, want %v", row[1], got, want[row[1]])
		}
	}
}

func TestHandleExportCSV_DefusesFormulasInText(t *testing.T) {
	repo := &stubAccountingRepo{expenses: []domain.Expense{
		{ID: "1", Name: `=HYPERLINK("http://evil.example","pay")`, Price: 100, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, PaidByID: "8", ShoppedAt: time.Date(2026, 2, 22, 0, 0, 0, 0, time.UTC)},
		{ID: "2", Name: "+cmd", Price: 100, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, PaidByID: "8", ShoppedAt: time.Date(2026, 2, 22, 0, 0, 0, 0, time.UTC)},
		{ID: "3", Name: "ramen", Price: 100, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, PaidByID: "8", ShoppedAt: time.Date(2026, 2, 22, 0, 0, 0, 0, time.UTC)},
	}}
	handler, _ := devHandler(t, repo, twoTrips{})

	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(get(t, handler.handleExportCSV, "/api/export/csv?range=all&trip_id=3").Body.String(), "\xef\xbb\xbf"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	names := map[string]bool{}
	for _, row := range rows[1:] {
		names[row[1]] = true
	}
	for _, want := range []string{`'=HYPERLINK("http://evil.example","pay")`, "'+cmd", "ramen"} {
		if !names[want] {
			t.Errorf("names = %v, want %q", names, want)
		}
	}
}

func TestServerStart_DevModeListensOnLoopbackOnly(t *testing.T) {
	for devMode, wantLoopback := range map[bool]bool{true: true, false: false} {
		users := user.NewService(&fakeUserRepo{users: map[int64]*domain.User{}})
		server, err := NewServer(users, expense.NewService(&stubAccountingRepo{}, nil, nil), newTestTrips(), "0", "token", devMode)
		if err != nil {
			t.Fatal(err)
		}
		if err := server.Start(); err != nil {
			t.Fatal(err)
		}
		addr := server.Addr().(*net.TCPAddr)
		if addr.IP.IsLoopback() != wantLoopback {
			t.Errorf("dev mode %v listens on %v, want loopback only = %v", devMode, addr, wantLoopback)
		}
		_ = server.Shutdown(t.Context())
	}
}

func owedSettlement() *domain.Settlement {
	return &domain.Settlement{
		Currency: domain.CurrencyTWD,
		Balances: []domain.Balance{{UserID: "8", Name: "bob", Amount: decimal.NewFromInt(-1500)}},
		Transfers: []domain.Transfer{
			{FromID: "8", FromName: "bob", ToID: "3", ToName: "owner-trek", Amount: decimal.NewFromInt(1500)},
		},
	}
}

func TestHandleSettlement_EachTransferCanBeRecordedAsPaid(t *testing.T) {
	handler, _ := devHandler(t, &stubAccountingRepo{settlement: owedSettlement()}, twoTrips{})

	body := get(t, handler.handleSettlement, "/partial/settlement?trip_id=3").Body.String()

	for _, want := range []string{`hx-post="/api/settlement/transfer"`, "記下已轉帳", "確定 John 已經付給 owner-trek NT$1,500 了嗎？", `&#34;from&#34;:&#34;8&#34;`} {
		if !strings.Contains(body, want) {
			t.Errorf("settlement does not contain %q:\n%s", want, body)
		}
	}
}

func TestHandleRecordTransfer_RecordsTheAmountTheSettlementOwesNow(t *testing.T) {
	repo := &stubAccountingRepo{settlement: owedSettlement()}
	handler, _ := devHandler(t, repo, twoTrips{})

	w := post(t, handler.handleRecordTransfer, "/api/settlement/transfer?trip_id=3",
		url.Values{"from": {"8"}, "to": {"3"}, "request_id": {"tap-1"}})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if len(repo.transfers) != 1 || !repo.transfers[0].Amount.Equal(decimal.NewFromInt(1500)) {
		t.Fatalf("recorded %+v, want the 1500 the settlement owes", repo.transfers)
	}
	if repo.transferKeys[0] != "transfer-tap-1" {
		t.Errorf("idempotency key = %q, want it tied to the button", repo.transferKeys[0])
	}
	if body := w.Body.String(); !strings.Contains(body, "已記下 John 付給 owner-trek NT$1,500") {
		t.Errorf("answer does not say what was recorded:\n%s", body)
	}
}

func TestHandleRecordTransfer_ATransferNoLongerOwedRecordsNothing(t *testing.T) {
	repo := &stubAccountingRepo{settlement: owedSettlement()}
	handler, _ := devHandler(t, repo, twoTrips{})

	w := post(t, handler.handleRecordTransfer, "/api/settlement/transfer?trip_id=3",
		url.Values{"from": {"3"}, "to": {"8"}, "request_id": {"tap-2"}})

	if len(repo.transfers) != 0 {
		t.Fatalf("recorded %+v for a transfer the settlement does not have", repo.transfers)
	}
	if body := w.Body.String(); !strings.Contains(body, "結算已經變了") {
		t.Errorf("answer does not say the settlement changed:\n%s", body)
	}
}

func TestHandleRecordTransfer_AFailureIsShownAboveTheSettlement(t *testing.T) {
	repo := &stubAccountingRepo{settlement: owedSettlement(), transferErr: errors.New("trek down")}
	handler, _ := devHandler(t, repo, twoTrips{})

	w := post(t, handler.handleRecordTransfer, "/api/settlement/transfer?trip_id=3",
		url.Values{"from": {"8"}, "to": {"3"}})

	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "記錄失敗，請稍後再試") {
		t.Errorf("status %d, body:\n%s\nwant a 200 that says recording failed", w.Code, w.Body.String())
	}
}

func TestHandleCreateExpense_SplitFilesEachScannedLine(t *testing.T) {
	repo := &stubAccountingRepo{members: []domain.Member{{ID: "8"}, {ID: "3"}}}
	handler, _ := devHandler(t, repo, twoTrips{})
	form := expenseForm(map[string]string{
		"name": "超商", "price": "300", "split": "1", "request_id": "req-9",
		"receipt_items": `[{"name":"飯糰","price":120,"category":"food"},{"name":"雜誌","price":150,"category":"shopping"}]`,
	})
	form["participants"] = []string{"8"}

	body := post(t, handler.handleCreateExpense, "/api/expense", form).Body.String()

	var got []string
	for _, e := range repo.created {
		got = append(got, fmt.Sprintf("%s %d %s %v", e.Name, e.Price, e.Category, e.ParticipantIDs))
	}
	want := []string{"飯糰 133 food [8]", "雜誌 167 shopping [8]"}
	if !slices.Equal(got, want) {
		t.Errorf("filed %q, want %q", got, want)
	}
	if keys := []string{"req-9-1", "req-9-2"}; !slices.Equal(repo.createKeys, keys) {
		t.Errorf("idempotency keys = %q, want one per line %q", repo.createKeys, keys)
	}
	if !strings.Contains(body, "記成 2 筆，稅金等 NT$30 已攤進各項") {
		t.Errorf("answer does not say how many lines were filed and what was spread:\n%s", body)
	}
}

func TestHandleCreateExpense_SplitRefusesLinesThatAddUpToMoreThanTheTotal(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler, _ := devHandler(t, repo, twoTrips{})
	token := handler.receipts.put([]byte("jpeg"))
	form := expenseForm(map[string]string{
		"price": "200", "split": "1", "receipt_token": token,
		"receipt_items": `[{"name":"A","price":150},{"name":"B","price":150}]`,
	})

	body := post(t, handler.handleCreateExpense, "/api/expense", form).Body.String()

	if len(repo.created) != 0 || !strings.Contains(body, "請改成整筆記") {
		t.Errorf("filed %d expenses with answer:\n%s\nwant nothing filed and a note to file it whole", len(repo.created), body)
	}
	// A refused split must not leave its photo in the trip's files with nothing linked to it.
	if repo.uploads != 0 {
		t.Errorf("uploaded %d files for a refused split, want none", repo.uploads)
	}
}

func TestHandleCreateExpense_AssignFilesOneExpenseWithEachLinesPeople(t *testing.T) {
	repo := &stubAccountingRepo{members: []domain.Member{{ID: "8"}, {ID: "3"}}}
	handler, _ := devHandler(t, repo, twoTrips{})
	form := expenseForm(map[string]string{
		"name": "藥妝", "price": "1980", "assign": "1",
		"receipt_items": `[{"name":"化粧水","price":1000,"participants":["3"]},` +
			`{"name":"目薬","price":500,"participants":["8"]},{"name":"マスク","price":300}]`,
	})
	form["participants"] = []string{"8", "3"}

	body := post(t, handler.handleCreateExpense, "/api/expense", form).Body.String()

	if len(repo.created) != 1 {
		t.Fatalf("filed %d expenses, want one for the whole receipt:\n%s", len(repo.created), body)
	}
	e := repo.created[0]
	var got []string
	for _, line := range e.ReceiptItems {
		got = append(got, fmt.Sprintf("%s %d %v", line.Name, line.Price, line.ParticipantIDs))
	}
	if want := []string{"化粧水 1100 [3]", "目薬 550 [8]", "マスク 330 []"}; !slices.Equal(got, want) {
		t.Errorf("lines = %q, want %q", got, want)
	}
	if e.Price != 1980 || !slices.Equal(e.ParticipantIDs, []string{"8", "3"}) {
		t.Errorf("expense = %d shared by %v, want 1980 shared by 8 and 3", e.Price, e.ParticipantIDs)
	}
	if !strings.Contains(body, "逐項分攤 3 項（2 項指定給人），稅金等 NT$180 已按比例攤進各項") {
		t.Errorf("answer does not say how the receipt was split:\n%s", body)
	}
}

func TestHandleCreateExpense_AssignAddsSomeoneALineNamesToTheExpense(t *testing.T) {
	repo := &stubAccountingRepo{members: []domain.Member{{ID: "8"}, {ID: "3"}}}
	handler, _ := devHandler(t, repo, twoTrips{})
	form := expenseForm(map[string]string{
		"name": "藥妝", "price": "800", "assign": "1",
		"receipt_items": `[{"name":"A","price":500,"participants":["8"]},{"name":"B","price":300}]`,
	})
	form["participants"] = []string{"3"}

	post(t, handler.handleCreateExpense, "/api/expense", form)

	if len(repo.created) != 1 || !slices.Equal(repo.created[0].ParticipantIDs, []string{"3", "8"}) {
		t.Errorf("filed %+v, want one expense shared by 3 and the 8 a line names", repo.created)
	}
}

func TestHandleCreateExpense_AssignRefusesLinesFarOverTheTotal(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler, _ := devHandler(t, repo, twoTrips{})
	token := handler.receipts.put([]byte("jpeg"))
	form := expenseForm(map[string]string{
		"price": "200", "assign": "1", "receipt_token": token,
		"receipt_items": `[{"name":"A","price":150,"participants":["3"]},{"name":"B","price":150}]`,
	})

	body := post(t, handler.handleCreateExpense, "/api/expense", form).Body.String()

	if len(repo.created) != 0 || !strings.Contains(body, "品項加總比合計多太多") {
		t.Errorf("filed %d expenses with answer:\n%s\nwant nothing filed and why", len(repo.created), body)
	}
	if repo.uploads != 0 {
		t.Errorf("uploaded %d files for a refused split, want none", repo.uploads)
	}
}

func TestHandleCreateExpense_WithoutAssignALinesPeopleAreIgnored(t *testing.T) {
	repo := &stubAccountingRepo{members: []domain.Member{{ID: "8"}, {ID: "3"}}}
	handler, _ := devHandler(t, repo, twoTrips{})
	form := expenseForm(map[string]string{
		"name": "藥妝", "price": "800",
		"receipt_items": `[{"name":"A","price":500,"participants":["8"]},{"name":"B","price":300}]`,
	})

	post(t, handler.handleCreateExpense, "/api/expense", form)

	if len(repo.created) != 1 {
		t.Fatalf("filed %d expenses, want one", len(repo.created))
	}
	for _, line := range repo.created[0].ReceiptItems {
		if line.ParticipantIDs != nil {
			t.Errorf("line %q kept %v although 逐項分攤 was off", line.Name, line.ParticipantIDs)
		}
	}
}
