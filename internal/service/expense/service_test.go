package expense

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
)

type spyRepo struct {
	membersErr      error
	opened          []domain.Trip
	expenses        []domain.Expense
	createdExpenses []*domain.Expense
	deletedIDs      []string
	queriedFilters  []ExpenseFilter
	uploadFileFn    func(ctx context.Context, filePath string) (string, error)
	settlement      *domain.Settlement
	transfers       []domain.Transfer
}

func (m *spyRepo) RecordTransfer(_ context.Context, _ domain.Trip, transfer domain.Transfer, _ time.Time) error {
	m.transfers = append(m.transfers, transfer)
	return nil
}

func (m *spyRepo) CreateExpense(_ context.Context, trip domain.Trip, expense *domain.Expense) error {
	m.opened = append(m.opened, trip)
	m.createdExpenses = append(m.createdExpenses, expense)
	return nil
}

func (m *spyRepo) QueryExpenses(_ context.Context, trip domain.Trip) ([]domain.Expense, error) {
	m.opened = append(m.opened, trip)
	return m.expenses, nil
}

func (m *spyRepo) QueryExpensesWithFilter(_ context.Context, trip domain.Trip, f ExpenseFilter) ([]domain.Expense, error) {
	m.opened = append(m.opened, trip)
	m.queriedFilters = append(m.queriedFilters, f)
	return m.expenses, nil
}

func (m *spyRepo) UpdateExpense(_ context.Context, trip domain.Trip, _ *domain.Expense) error {
	m.opened = append(m.opened, trip)
	return nil
}

func (m *spyRepo) DeleteExpense(_ context.Context, trip domain.Trip, id string) error {
	m.opened = append(m.opened, trip)
	m.deletedIDs = append(m.deletedIDs, id)
	return nil
}

func (m *spyRepo) ReceiptImage(context.Context, domain.Trip, string) ([]byte, error) {
	return nil, errors.New("no receipt")
}

func (m *spyRepo) AttachReceipt(context.Context, domain.Trip, string, string) error {
	return nil
}

func (m *spyRepo) Settlement(_ context.Context, trip domain.Trip) (*domain.Settlement, error) {
	m.opened = append(m.opened, trip)
	if m.settlement != nil {
		return m.settlement, nil
	}
	return &domain.Settlement{Currency: domain.CurrencyTWD}, nil
}

func (m *spyRepo) Members(_ context.Context, trip domain.Trip) ([]domain.Member, error) {
	m.opened = append(m.opened, trip)
	return []domain.Member{{ID: "8", Name: "bob"}}, m.membersErr
}

func (m *spyRepo) TrashFile(_ context.Context, _ domain.Trip, _ string) (bool, error) {
	return true, nil
}

func (m *spyRepo) UploadFile(ctx context.Context, trip domain.Trip, filePath string) (string, error) {
	m.opened = append(m.opened, trip)
	if m.uploadFileFn != nil {
		return m.uploadFileFn(ctx, filePath)
	}
	return "https://example.com/receipt.jpg", nil
}

type spyRateFetcher struct {
	rate   decimal.Decimal
	err    error
	called bool
	asked  [][2]domain.Currency
}

func (m *spyRateFetcher) GetRate(_ context.Context, source, target domain.Currency) (decimal.Decimal, error) {
	m.called = true
	m.asked = append(m.asked, [2]domain.Currency{source, target})
	return m.rate, m.err
}

var testTrip = domain.Trip{ID: 3, Title: "2026 Tokyo", Currency: domain.CurrencyTWD}

type stubReceiptAnalyzer struct {
	analysis *domain.ReceiptAnalysis
	err      error
}

func (m *stubReceiptAnalyzer) Analyze(_ context.Context, _ []byte) (*domain.ReceiptAnalysis, error) {
	return m.analysis, m.err
}

func TestGetTodaySummary_EmptyExpenses(t *testing.T) {
	repo := &spyRepo{expenses: []domain.Expense{}}
	svc := NewService(repo, nil, nil)

	summary, err := svc.GetTodaySummary(context.Background(), testTrip)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(summary.Items) != 0 {
		t.Errorf("expected 0 items, got %d", len(summary.Items))
	}
	if summary.ItemCount != 0 {
		t.Errorf("expected ItemCount 0, got %d", summary.ItemCount)
	}
	if !summary.GrandTotal.IsZero() {
		t.Errorf("expected zero grand total, got %s", summary.GrandTotal)
	}
}

func TestGetTodaySummary_TWDOnly(t *testing.T) {
	repo := &spyRepo{
		expenses: []domain.Expense{
			{Name: "lunch", Price: 100, Currency: domain.CurrencyTWD, Category: domain.CategoryFood},
			{Name: "dinner", Price: 200, Currency: domain.CurrencyTWD, Category: domain.CategoryFood},
			{Name: "taxi", Price: 150, Currency: domain.CurrencyTWD, Category: domain.CategoryTransport},
		},
	}
	svc := NewService(repo, nil, nil)

	summary, err := svc.GetTodaySummary(context.Background(), testTrip)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if summary.ItemCount != 3 {
		t.Errorf("expected ItemCount 3, got %d", summary.ItemCount)
	}

	expected := decimal.NewFromInt(450)
	if !summary.GrandTotal.Equal(expected) {
		t.Errorf("expected grand total %s, got %s", expected, summary.GrandTotal)
	}

	if len(summary.Items) != 2 {
		t.Errorf("expected 2 category items, got %d", len(summary.Items))
	}

	var foodItem *CategorySummary
	for i := range summary.Items {
		if summary.Items[i].Category == domain.CategoryFood {
			foodItem = &summary.Items[i]
		}
	}
	if foodItem == nil {
		t.Fatal("expected food category in summary")
	}
	if !foodItem.Total.Equal(decimal.NewFromInt(300)) {
		t.Errorf("expected food total 300, got %s", foodItem.Total)
	}
}

func TestGetTodaySummary_GroupsInNoccountingsCategoryOrder(t *testing.T) {
	repo := &spyRepo{
		expenses: []domain.Expense{
			{Name: "stationery", Price: 60, Currency: domain.CurrencyTWD, Category: domain.CategoryOther},
			{Name: "tickets", Price: 70, Currency: domain.CurrencyTWD, Category: domain.CategoryActivities},
			{Name: "souvenirs", Price: 80, Currency: domain.CurrencyTWD, Category: domain.CategoryShopping},
			{Name: "taxi", Price: 90, Currency: domain.CurrencyTWD, Category: domain.CategoryTransport},
			{Name: "hotel", Price: 100, Currency: domain.CurrencyTWD, Category: domain.CategoryAccommodation},
			{Name: "ramen", Price: 110, Currency: domain.CurrencyTWD, Category: domain.CategoryFood},
		},
	}
	svc := NewService(repo, nil, nil)

	summary, err := svc.GetTodaySummary(context.Background(), testTrip)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []domain.Category{
		domain.CategoryFood,
		domain.CategoryTransport,
		domain.CategoryShopping,
		domain.CategoryActivities,
		domain.CategoryAccommodation,
		domain.CategoryOther,
	}
	if len(summary.Items) != len(want) {
		t.Fatalf("expected %d items, got %d", len(want), len(summary.Items))
	}
	for i, category := range want {
		if summary.Items[i].Category != category {
			t.Errorf("item %d is %s, want %s — the groups must follow domain.CategoryValues()", i, summary.Items[i].Category, category)
		}
	}
}

type fakeFailOnSecondCallRepo struct {
	spyRepo
	callCount int
}

func (r *fakeFailOnSecondCallRepo) CreateExpense(ctx context.Context, trip domain.Trip, expense *domain.Expense) error {
	r.callCount++
	if r.callCount == 2 {
		return errors.New("db error on second item")
	}
	return r.spyRepo.CreateExpense(ctx, trip, expense)
}

func TestFetchExchangeRate_NoFetcher(t *testing.T) {
	svc := NewService(&spyRepo{}, nil, nil)
	rate, err := svc.FetchExchangeRate(context.Background(), domain.CurrencyJPY, domain.CurrencyTWD)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !rate.IsZero() {
		t.Errorf("expected zero rate, got %s", rate)
	}
}

func TestFetchExchangeRate_WithFetcher(t *testing.T) {
	expected := decimal.NewFromFloat(0.215)
	fetcher := &spyRateFetcher{rate: expected}
	svc := NewService(&spyRepo{}, fetcher, nil)

	rate, err := svc.FetchExchangeRate(context.Background(), domain.CurrencyJPY, domain.CurrencyTWD)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !rate.Equal(expected) {
		t.Errorf("expected rate %s, got %s", expected, rate)
	}
	if !fetcher.called {
		t.Error("expected rateFetcher to be called")
	}
}

func TestFetchExchangeRate_FetcherError(t *testing.T) {
	fetcher := &spyRateFetcher{err: errors.New("timeout")}
	svc := NewService(&spyRepo{}, fetcher, nil)

	_, err := svc.FetchExchangeRate(context.Background(), domain.CurrencyJPY, domain.CurrencyTWD)
	if err == nil || err.Error() != "timeout" {
		t.Errorf("expected 'timeout', got %v", err)
	}
}

func TestGetTodaySummary_DateFieldSet(t *testing.T) {
	repo := &spyRepo{expenses: []domain.Expense{}}
	svc := NewService(repo, nil, nil)

	now := time.Now()
	before := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	summary, err := svc.GetTodaySummary(context.Background(), testTrip)
	after := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if summary.Date.Before(before) || summary.Date.After(after) {
		t.Errorf("summary.Date %v not in expected range [%v, %v]", summary.Date, before, after)
	}
}

var receiptDay = time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)

func receipt(analysis *domain.ReceiptAnalysis, image []byte, paidBy string, split bool) ReceiptRequest {
	return ReceiptRequest{Analysis: analysis, Image: image, PaidByID: paidBy, ShoppedAt: receiptDay, SplitItems: split}
}

func TestCreateFromAnalysis_AFailureKeepsThePhotoAnEarlierTryUploaded(t *testing.T) {
	svc := NewService(&spyRepo{membersErr: errors.New("trek down")}, nil, nil)
	req := receipt(&domain.ReceiptAnalysis{Summary: "居酒屋", Total: 1100, Currency: domain.CurrencyJPY}, []byte("photo"), "8", false)
	req.ReceiptURL = "77"

	result, err := svc.CreateFromAnalysis(context.Background(), testTrip, req)

	if err == nil || result.ReceiptURL != "77" {
		t.Errorf("CreateFromAnalysis() = %q, %v, want the photo back with the error", result.ReceiptURL, err)
	}
}

func TestCreateFromAnalysis_SplitMode_SpreadsTaxOverTheItems(t *testing.T) {
	// A Japanese receipt that adds 10% tax after its lines.
	analysis := &domain.ReceiptAnalysis{
		Summary:  "居酒屋",
		Total:    1100,
		Currency: domain.CurrencyJPY,
		Category: domain.CategoryFood,
		Items: []domain.ReceiptItem{
			{Name: "唐揚げ", Price: 600, Category: domain.CategoryFood},
			{Name: "お土産", Price: 400, Category: domain.CategoryShopping},
		},
	}
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)

	result, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, nil, "8", true))
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, e := range repo.createdExpenses {
		got = append(got, fmt.Sprintf("%s %d %s", e.Name, e.Price, e.Category))
	}
	want := []string{"唐揚げ 660 food", "お土産 440 shopping"}
	if !slices.Equal(got, want) {
		t.Errorf("filed %q, want the tax spread over the items %q", got, want)
	}
	if result.Spread != 100 {
		t.Errorf("Spread = %d, want 100", result.Spread)
	}
}

func TestCreateFromAnalysis_SplitMode_FilesALargeGapAsALine(t *testing.T) {
	// Half again the items is no tax: more likely lines the model missed.
	analysis := &domain.ReceiptAnalysis{
		Summary:  "居酒屋",
		Total:    1500,
		Currency: domain.CurrencyJPY,
		Category: domain.CategoryFood,
		Items: []domain.ReceiptItem{
			{Name: "唐揚げ", Price: 600, Category: domain.CategoryFood},
			{Name: "ビール", Price: 400, Category: domain.CategoryFood},
		},
	}
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)

	result, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, nil, "8", true))
	if err != nil {
		t.Fatal(err)
	}

	if len(repo.createdExpenses) != 3 {
		t.Fatalf("created %d expenses, want the 2 items and the remainder", len(repo.createdExpenses))
	}
	last := repo.createdExpenses[2]
	if last.Name != RemainderName || last.Price != 500 || last.Category != domain.CategoryFood {
		t.Errorf("remainder = %+v, want %d of %s in the receipt's category", last, 500, RemainderName)
	}
	if repo.createdExpenses[0].Price != 600 || result.Spread != 0 {
		t.Errorf("first line %d, Spread %d, want the items as read and nothing spread", repo.createdExpenses[0].Price, result.Spread)
	}
	if len(result.Filed) != 3 {
		t.Errorf("filed %d lines, want the remainder reported too", len(result.Filed))
	}
}

func TestSplitLines_SpreadAddsUpToTheTotal(t *testing.T) {
	tests := []struct {
		name   string
		prices []int64
		total  uint64
		want   []int64
	}{
		{name: "even shares", prices: []int64{500, 500}, total: 1100, want: []int64{550, 550}},
		{name: "left-over units go to the largest fractions", prices: []int64{120, 150}, total: 300, want: []int64{133, 167}},
		{name: "a tie goes to the earlier line", prices: []int64{100, 100, 100}, total: 302, want: []int64{101, 101, 100}},
		{name: "exactly the limit is spread", prices: []int64{1000}, total: 1200, want: []int64{1200}},
		{name: "8% tax on three lines", prices: []int64{198, 298, 498}, total: 1073, want: []int64{214, 322, 537}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			analysis := &domain.ReceiptAnalysis{Total: tt.total}
			for _, price := range tt.prices {
				analysis.Items = append(analysis.Items, domain.ReceiptItem{Name: "x", Price: price})
			}

			lines, spread := splitLines(analysis, domain.CategoryFood)

			var got []int64
			var sum int64
			for _, line := range lines {
				got = append(got, line.Price)
				sum += line.Price
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("lines = %v, want %v", got, tt.want)
			}
			if uint64(sum) != tt.total || spread != int64(tt.total)-sumOf(tt.prices) {
				t.Errorf("lines add up to %d with %d spread, want %d", sum, spread, tt.total)
			}
		})
	}
}

func sumOf(prices []int64) int64 {
	var sum int64
	for _, price := range prices {
		sum += price
	}
	return sum
}

func TestCreateFromAnalysis_SplitMode_NoRemainderWhenItemsReachTheTotal(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{
		Summary:  "x",
		Total:    100,
		Currency: domain.CurrencyTWD,
		Items:    []domain.ReceiptItem{{Name: "a", Price: 60}, {Name: "b", Price: 40}, {Name: "discount", Price: -10}},
	}
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)

	if _, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, nil, "8", true)); err != nil {
		t.Fatal(err)
	}
	if len(repo.createdExpenses) != 2 {
		t.Fatalf("created %d expenses, want 2: no remainder and no negative line", len(repo.createdExpenses))
	}
}

func TestCreateFromAnalysis_RefusesWhatWouldRecordTheWrongAmount(t *testing.T) {
	tests := []struct {
		name     string
		analysis *domain.ReceiptAnalysis
		split    bool
		want     error
	}{
		{
			name:     "a receipt without a total",
			analysis: &domain.ReceiptAnalysis{Summary: "x", Currency: domain.CurrencyTWD},
			want:     domain.ErrReceiptWithoutTotal,
		},
		{
			name: "a split whose lines add up to more than was paid",
			analysis: &domain.ReceiptAnalysis{
				Summary: "x", Total: 900, Currency: domain.CurrencyTWD,
				Items: []domain.ReceiptItem{{Name: "a", Price: 600}, {Name: "b", Price: 400}},
			},
			split: true,
			want:  domain.ErrReceiptItemsExceedTotal,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uploaded := false
			repo := &spyRepo{uploadFileFn: func(context.Context, string) (string, error) {
				uploaded = true
				return "77", nil
			}}
			svc := NewService(repo, nil, nil)

			_, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(tt.analysis, []byte("jpeg"), "8", tt.split))

			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if len(repo.createdExpenses) != 0 {
				t.Errorf("created %d expenses, want none", len(repo.createdExpenses))
			}
			if uploaded {
				t.Error("the image was uploaded, and would be left on the trip attached to nothing")
			}
		})
	}
}

func TestCreateFromAnalysis_LinesOverTheTotalAreFiledWhole(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{
		Summary: "藥妝店", Total: 900, Currency: domain.CurrencyJPY,
		Items: []domain.ReceiptItem{{Name: "a", Price: 600}, {Name: "b", Price: 400}},
	}
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)

	if _, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, nil, "8", false)); err != nil {
		t.Fatal(err)
	}
	if len(repo.createdExpenses) != 1 || repo.createdExpenses[0].Price != 900 {
		t.Fatalf("created %+v, want one expense of the 900 that was paid", repo.createdExpenses)
	}
}

func TestCreateFromAnalysis_SplitWithoutPricedLinesFilesTheWhole(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{
		Summary: "x", Total: 500, Currency: domain.CurrencyTWD,
		Items: []domain.ReceiptItem{{Name: "discount", Price: -10}},
	}
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)

	result, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, nil, "8", true))
	if err != nil {
		t.Fatal(err)
	}
	if len(repo.createdExpenses) != 1 || repo.createdExpenses[0].Price != 500 {
		t.Fatalf("created %+v, want the receipt filed whole rather than nothing", repo.createdExpenses)
	}
	if len(result.Filed) != 1 {
		t.Errorf("filed %d lines, want 1", len(result.Filed))
	}
}

func TestCreateFromAnalysis_SplitMode_AllFailIsAnError(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{
		Summary: "x", Total: 100, Currency: domain.CurrencyTWD,
		Items: []domain.ReceiptItem{{Name: "a", Price: 100}},
	}
	want := errors.New("trek is down")
	repo := &failingCreateRepo{err: want}
	svc := NewService(repo, nil, nil)

	result, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, nil, "8", true))
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want the create error when nothing was filed", err)
	}
	if len(result.Filed) != 0 || len(result.Failed) != 1 {
		t.Errorf("result = %+v, want the one line reported failed", result)
	}
}

type failingCreateRepo struct {
	spyRepo
	err error
}

func (r *failingCreateRepo) CreateExpense(context.Context, domain.Trip, *domain.Expense) error {
	return r.err
}

func TestCreateFromAnalysis_SingleMode(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{
		Summary:  "松屋 午餐",
		Total:    850,
		Currency: domain.CurrencyJPY,
		Items: []domain.ReceiptItem{
			{Name: "牛丼", Price: 500, Category: domain.CategoryFood},
			{Name: "味噌湯", Price: 350, Category: domain.CategoryFood},
		},
	}
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)

	result, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, []byte("imagedata"), "userXYZ", false))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(repo.createdExpenses) != 1 {
		t.Fatalf("expected 1 created expense, got %d", len(repo.createdExpenses))
	}

	exp := repo.createdExpenses[0]
	if exp.Name != "松屋 午餐" {
		t.Errorf("expected name '松屋 午餐', got '%s'", exp.Name)
	}
	if exp.Price != 850 {
		t.Errorf("expected price 850, got %d", exp.Price)
	}
	if exp.Category != domain.CategoryFood {
		t.Errorf("expected category food, got %s", exp.Category)
	}
	if exp.Method != domain.PaymentMethodCash {
		t.Errorf("expected method cash, got %s", exp.Method)
	}
	if exp.PaidByID != "userXYZ" {
		t.Errorf("expected PaidByID 'userXYZ', got '%s'", exp.PaidByID)
	}
	if exp.ReceiptURL != "https://example.com/receipt.jpg" {
		t.Errorf("unexpected ReceiptURL: %s", exp.ReceiptURL)
	}
	if !exp.ShoppedAt.Equal(receiptDay) {
		t.Errorf("ShoppedAt = %v, want the day the request names, %v", exp.ShoppedAt, receiptDay)
	}
	if len(result.Filed) != 1 || result.ReceiptMissing {
		t.Errorf("result = %+v, want one filed line and the receipt attached", result)
	}
}

func TestCreateFromAnalysis_SplitMode(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{
		Summary:  "全家便利商店",
		Total:    144,
		Currency: domain.CurrencyTWD,
		Items: []domain.ReceiptItem{
			{Name: "茶葉蛋", Price: 10, Category: domain.CategoryFood},
			{Name: "御飯糰", Price: 35, Category: domain.CategoryFood},
			{Name: "洗衣精", Price: 99, Category: domain.CategoryOther},
		},
	}
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)

	result, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, []byte("imagedata"), "userABC", true))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(repo.createdExpenses) != 3 {
		t.Fatalf("expected 3 created expenses, got %d", len(repo.createdExpenses))
	}

	for i, exp := range repo.createdExpenses {
		if exp.PaidByID != "userABC" {
			t.Errorf("item %d: expected PaidByID 'userABC', got '%s'", i, exp.PaidByID)
		}
		if exp.ReceiptURL != "https://example.com/receipt.jpg" {
			t.Errorf("item %d: unexpected ReceiptURL: %s", i, exp.ReceiptURL)
		}
		if !exp.ShoppedAt.Equal(receiptDay) {
			t.Errorf("item %d: ShoppedAt = %v, want %v", i, exp.ShoppedAt, receiptDay)
		}
	}
	if len(result.Filed) != 3 {
		t.Errorf("filed %d lines, want 3", len(result.Filed))
	}

	if repo.createdExpenses[0].Name != "茶葉蛋" {
		t.Errorf("expected '茶葉蛋', got '%s'", repo.createdExpenses[0].Name)
	}
	if repo.createdExpenses[2].Category != domain.CategoryOther {
		t.Errorf("expected category other for item 2, got %s", repo.createdExpenses[2].Category)
	}
}

func TestCreateFromAnalysis_NilImageData_SkipsUpload(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{Summary: "test", Total: 100, Currency: domain.CurrencyTWD}
	uploadCalled := false
	repo := &spyRepo{
		uploadFileFn: func(_ context.Context, _ string) (string, error) {
			uploadCalled = true
			return "https://example.com/receipt.jpg", nil
		},
	}
	svc := NewService(repo, nil, nil)

	_, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, nil, "u1", false))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if uploadCalled {
		t.Error("expected upload to be skipped when imageData is nil")
	}
	if len(repo.createdExpenses) != 1 {
		t.Fatalf("expected 1 expense, got %d", len(repo.createdExpenses))
	}
	if repo.createdExpenses[0].ReceiptURL != "" {
		t.Errorf("expected empty ReceiptURL, got %q", repo.createdExpenses[0].ReceiptURL)
	}
}

func TestCreateFromAnalysis_UploadError_GracefulDegradation(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{Summary: "test", Total: 100, Currency: domain.CurrencyTWD}
	repo := &spyRepo{
		uploadFileFn: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("upload failed")
		},
	}
	svc := NewService(repo, nil, nil)
	result, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, []byte("data"), "u1", false))
	if err != nil {
		t.Fatalf("expected no error on upload failure, got %v", err)
	}
	if !result.ReceiptMissing {
		t.Error("expected the result to say the receipt image is missing")
	}
	if len(repo.createdExpenses) != 1 {
		t.Fatalf("expected expense to be created despite upload failure, got %d", len(repo.createdExpenses))
	}
	if repo.createdExpenses[0].ReceiptURL != "" {
		t.Errorf("expected empty ReceiptURL, got %q", repo.createdExpenses[0].ReceiptURL)
	}
}

func TestCreateFromAnalysis_SplitMode_PartialFailure(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{
		Summary:  "test",
		Total:    100,
		Currency: domain.CurrencyTWD,
		Items: []domain.ReceiptItem{
			{Name: "item1", Price: 50, Category: domain.CategoryFood},
			{Name: "item2", Price: 50, Category: domain.CategoryFood},
		},
	}
	repo := &fakeFailOnSecondCallRepo{}
	svc := NewService(repo, nil, nil)

	result, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, []byte("data"), "u1", true))
	if err != nil {
		t.Fatalf("expected nil error on partial failure, got: %v", err)
	}
	if len(result.Filed) != 1 || result.Filed[0].Name != "item1" || len(result.Failed) != 1 || result.Failed[0].Name != "item2" {
		t.Errorf("result = %+v, want item1 filed and item2 failed", result)
	}

	if len(repo.createdExpenses) != 1 {
		t.Errorf("expected 1 successfully created expense, got %d", len(repo.createdExpenses))
	}
	if repo.createdExpenses[0].Name != "item1" {
		t.Errorf("expected first item 'item1', got '%s'", repo.createdExpenses[0].Name)
	}
}

func TestService_CreateExpenseReachesTheRepo(t *testing.T) {
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)

	expense := &domain.Expense{Name: "x"}
	if err := svc.CreateExpense(context.Background(), testTrip, expense); err != nil {
		t.Fatalf("CreateExpense() error = %v", err)
	}
	if len(repo.createdExpenses) != 1 {
		t.Fatalf("repo got %d creates, want 1", len(repo.createdExpenses))
	}
	if repo.createdExpenses[0] != expense {
		t.Error("repo got a different expense than the one passed in")
	}
}

func TestService_PassesTheTripToEachRepositoryCall(t *testing.T) {
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)
	osaka := domain.Trip{ID: 9, Title: "Osaka", Currency: domain.CurrencyJPY}
	ctx := context.Background()

	_ = svc.CreateExpense(ctx, osaka, &domain.Expense{Name: "x"})
	_, _ = svc.QueryExpensesWithFilter(ctx, osaka, ExpenseFilter{})
	_, _ = svc.Settlement(ctx, osaka)
	_, _ = svc.Members(ctx, osaka)

	if len(repo.opened) != 5 {
		t.Fatalf("books opened %d times, want once per call", len(repo.opened))
	}
	for _, opened := range repo.opened {
		if opened != osaka {
			t.Errorf("books opened for %+v, want the trip passed in", opened)
		}
	}
}

func TestService_SettlementAndMembersReachTheRepo(t *testing.T) {
	svc := NewService(&spyRepo{}, nil, nil)

	settlement, err := svc.Settlement(context.Background(), testTrip)
	if err != nil || settlement == nil {
		t.Fatalf("Settlement() = %v, %v, want the repo's", settlement, err)
	}
	members, err := svc.Members(context.Background(), testTrip)
	if err != nil || len(members) != 1 {
		t.Fatalf("Members() = %v, %v, want the repo's", members, err)
	}
}

func TestService_DeleteExpenseReachesTheRepo(t *testing.T) {
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)

	if err := svc.DeleteExpense(context.Background(), testTrip, "exp-123"); err != nil {
		t.Fatalf("DeleteExpense() error = %v", err)
	}
	if len(repo.deletedIDs) != 1 || repo.deletedIDs[0] != "exp-123" {
		t.Errorf("repo got deletedIDs %+v, want [exp-123]", repo.deletedIDs)
	}
}

func TestService_QueryExpensesWithFilterReachesTheRepo(t *testing.T) {
	repo := &spyRepo{expenses: []domain.Expense{{Name: "拉麵"}}}
	svc := NewService(repo, nil, nil)

	limit := 10
	filter := ExpenseFilter{Limit: &limit}
	expenses, err := svc.QueryExpensesWithFilter(context.Background(), testTrip, filter)
	if err != nil {
		t.Fatalf("QueryExpensesWithFilter() error = %v", err)
	}
	if len(expenses) != 1 || expenses[0].Name != "拉麵" {
		t.Errorf("QueryExpensesWithFilter() = %+v, want the repo's expenses", expenses)
	}
	if len(repo.queriedFilters) != 1 || repo.queriedFilters[0].Limit == nil || *repo.queriedFilters[0].Limit != 10 {
		t.Errorf("queriedFilters = %+v, want limit 10", repo.queriedFilters)
	}
}

func TestService_HasReceiptAnalyzer(t *testing.T) {
	svcWithout := NewService(&spyRepo{}, nil, nil)
	if svcWithout.HasReceiptAnalyzer() {
		t.Error("expected HasReceiptAnalyzer() to be false when nil")
	}

	svcWith := NewService(&spyRepo{}, nil, &stubReceiptAnalyzer{})
	if !svcWith.HasReceiptAnalyzer() {
		t.Error("expected HasReceiptAnalyzer() to be true when provided")
	}
}

func TestGetTodaySummary_ReportsInTheTripsCurrency(t *testing.T) {
	repo := &spyRepo{expenses: []domain.Expense{
		{Name: "ramen", Price: 1000, Currency: domain.CurrencyJPY, Category: domain.CategoryFood},
		{Name: "gift", Price: 100, Currency: domain.CurrencyTWD, ExchangeRate: decimal.NewFromFloat(4.65), Category: domain.CategoryShopping},
	}}
	svc := NewService(repo, nil, nil)
	osaka := domain.Trip{ID: 9, Title: "Osaka", Currency: domain.CurrencyJPY}

	summary, err := svc.GetTodaySummary(context.Background(), osaka)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if summary.Currency != domain.CurrencyJPY {
		t.Errorf("Currency = %s, want the trip's", summary.Currency)
	}
	if want := decimal.NewFromInt(1465); !summary.GrandTotal.Equal(want) {
		t.Errorf("GrandTotal = %s, want %s", summary.GrandTotal, want)
	}
}

func TestGetTodaySummary_SumsMixedCurrenciesInTheTripsCurrency(t *testing.T) {
	repo := &spyRepo{expenses: []domain.Expense{
		{Name: "twd food", Price: 100, Currency: domain.CurrencyTWD, Category: domain.CategoryFood},
		{Name: "jpy food", Price: 1000, Currency: domain.CurrencyJPY, ExchangeRate: decimal.NewFromFloat(0.22), Category: domain.CategoryFood},
	}}
	svc := NewService(repo, nil, nil)

	summary, err := svc.GetTodaySummary(context.Background(), testTrip)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(summary.Items) != 1 || !summary.Items[0].Total.Equal(decimal.NewFromInt(320)) {
		t.Errorf("Items = %+v, want one food bucket of 320 TWD", summary.Items)
	}
}

func TestExchangeRates_QuotesEveryPairBothWays(t *testing.T) {
	fetcher := &spyRateFetcher{rate: decimal.NewFromFloat(0.215)}
	svc := NewService(&spyRepo{}, fetcher, nil)

	quotes := svc.ExchangeRates(context.Background())

	if len(quotes) != 2 {
		t.Fatalf("quotes = %+v, want JPY to TWD and TWD to JPY", quotes)
	}
	seen := map[[2]domain.Currency]bool{}
	for _, quote := range quotes {
		seen[[2]domain.Currency{quote.From, quote.To}] = true
	}
	for _, pair := range [][2]domain.Currency{{domain.CurrencyJPY, domain.CurrencyTWD}, {domain.CurrencyTWD, domain.CurrencyJPY}} {
		if !seen[pair] {
			t.Errorf("no quote for %s to %s in %+v", pair[0], pair[1], quotes)
		}
	}
}

func TestExchangeRates_LeavesOutAPairThatCannotBeQuoted(t *testing.T) {
	svc := NewService(&spyRepo{}, &spyRateFetcher{err: errors.New("down")}, nil)

	if quotes := svc.ExchangeRates(context.Background()); len(quotes) != 0 {
		t.Errorf("quotes = %+v, want none when the provider is down", quotes)
	}
}

func TestExchangeRates_NoFetcher(t *testing.T) {
	svc := NewService(&spyRepo{}, nil, nil)

	if quotes := svc.ExchangeRates(context.Background()); len(quotes) != 0 {
		t.Errorf("quotes = %+v, want none without a rate fetcher", quotes)
	}
}

func TestCreateExpense_DefaultsParticipantsToAllTripMembers(t *testing.T) {
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)
	e := &domain.Expense{Name: "dinner"}
	if err := svc.CreateExpense(context.Background(), testTrip, e); err != nil {
		t.Fatal(err)
	}
	if len(e.ParticipantIDs) != 1 || e.ParticipantIDs[0] != "8" {
		t.Fatalf("participants = %v, want all trip members", e.ParticipantIDs)
	}
}

func TestUpdateExpense_DefaultsParticipantsToAllTripMembers(t *testing.T) {
	repo := &spyRepo{}
	svc := NewService(repo, nil, nil)
	e := &domain.Expense{Name: "dinner"}
	if err := svc.UpdateExpense(context.Background(), testTrip, e); err != nil {
		t.Fatal(err)
	}
	if len(e.ParticipantIDs) != 1 || e.ParticipantIDs[0] != "8" {
		t.Fatalf("participants = %v, want all trip members", e.ParticipantIDs)
	}
}

func TestCreateFromAnalysis_DefaultsParticipantsForEveryReceiptItem(t *testing.T) {
	for _, split := range []bool{false, true} {
		repo := &spyRepo{}
		svc := NewService(repo, nil, nil)
		analysis := &domain.ReceiptAnalysis{Summary: "dinner", Total: 100, Currency: domain.CurrencyTWD, Items: []domain.ReceiptItem{{Name: "soup", Price: 40}, {Name: "rice", Price: 60}}}
		if _, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, nil, "8", split)); err != nil {
			t.Fatal(err)
		}
		for _, e := range repo.createdExpenses {
			if len(e.ParticipantIDs) != 1 || e.ParticipantIDs[0] != "8" {
				t.Fatalf("split=%v, participants=%v, want all members", split, e.ParticipantIDs)
			}
		}
	}
}

func TestCreateFromAnalysis_StopsWhenRosterCannotBeRead(t *testing.T) {
	for _, split := range []bool{false, true} {
		want := errors.New("roster unavailable")
		repo := &spyRepo{membersErr: want}
		svc := NewService(repo, nil, nil)
		analysis := &domain.ReceiptAnalysis{
			Summary: "x", Total: 100, Currency: domain.CurrencyTWD,
			Items: []domain.ReceiptItem{{Name: "a", Price: 100}},
		}
		_, err := svc.CreateFromAnalysis(context.Background(), testTrip, receipt(analysis, nil, "8", split))
		if !errors.Is(err, want) {
			t.Fatalf("split=%v, error=%v, want roster error", split, err)
		}
		if len(repo.createdExpenses) != 0 {
			t.Fatal("receipt created expenses without a roster")
		}
	}
}

func TestGetExpense(t *testing.T) {
	trip := domain.Trip{ID: 3, Currency: domain.CurrencyTWD}
	repo := &spyRepo{expenses: []domain.Expense{{ID: "1", Name: "ramen"}, {ID: "2", Name: "ticket"}}}
	service := NewService(repo, nil, nil)

	got, err := service.GetExpense(context.Background(), trip, "2")
	if err != nil {
		t.Fatalf("GetExpense() error = %v", err)
	}
	if got.Name != "ticket" {
		t.Errorf("GetExpense() = %q, want the expense with that id", got.Name)
	}
	if len(repo.opened) != 1 || repo.opened[0].ID != trip.ID {
		t.Errorf("books opened for %+v, want the trip asked about", repo.opened)
	}

	if _, err := service.GetExpense(context.Background(), trip, "9"); !errors.Is(err, domain.ErrExpenseNotFound) {
		t.Errorf("GetExpense() of a missing id error = %v, want ErrExpenseNotFound", err)
	}
}

func TestReceiptDay(t *testing.T) {
	today := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	day := func(month time.Month, d int) time.Time { return time.Date(2026, month, d, 0, 0, 0, 0, time.UTC) }
	dated := domain.Trip{StartDate: day(12, 15), EndDate: day(12, 25)}

	tests := []struct {
		name    string
		printed time.Time
		trip    domain.Trip
		want    time.Time
	}{
		{name: "no day printed", trip: dated, want: today},
		{name: "a day on the trip", printed: day(12, 18), trip: dated, want: day(12, 18)},
		{name: "a day before the trip", printed: day(11, 18), trip: dated, want: today},
		{name: "a day after today", printed: day(12, 23), trip: dated, want: today},
		{name: "today itself", printed: today, trip: dated, want: today},
		{name: "a recent day on an undated trip", printed: day(10, 1), want: day(10, 1)},
		{name: "a year and a day ago on an undated trip", printed: time.Date(2025, 12, 20, 0, 0, 0, 0, time.UTC), want: time.Date(2025, 12, 20, 0, 0, 0, 0, time.UTC)},
		{name: "a day longer ago than that", printed: time.Date(2025, 12, 19, 0, 0, 0, 0, time.UTC), want: today},
		{name: "a misread year on an undated trip", printed: time.Date(2016, 12, 18, 0, 0, 0, 0, time.UTC), want: today},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ReceiptDay(&domain.ReceiptAnalysis{Date: tt.printed}, tt.trip, today)
			if !got.Equal(tt.want) {
				t.Errorf("ReceiptDay() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAssignedLines_SpreadsAddedTaxAndKeepsWhoEachLineIsFor(t *testing.T) {
	items := []domain.ReceiptItem{
		{Name: "化粧水", Price: 1000, ParticipantIDs: []string{"3"}},
		{Name: "目薬", Price: 500, ParticipantIDs: []string{"8"}},
		{Name: "マスク", Price: 300},
	}

	lines, spread, err := AssignedLines(items, 1980)
	if err != nil {
		t.Fatalf("AssignedLines() error = %v", err)
	}
	if spread != 180 {
		t.Errorf("spread = %d, want 180", spread)
	}
	if got := []int64{lines[0].Price, lines[1].Price, lines[2].Price}; !slices.Equal(got, []int64{1100, 550, 330}) {
		t.Errorf("prices = %v, want each line with its 10%%", got)
	}
	if !slices.Equal(lines[0].ParticipantIDs, []string{"3"}) || !slices.Equal(lines[1].ParticipantIDs, []string{"8"}) || lines[2].ParticipantIDs != nil {
		t.Errorf("people = %v / %v / %v, want each line's own", lines[0].ParticipantIDs, lines[1].ParticipantIDs, lines[2].ParticipantIDs)
	}
}

func TestAssignedLines_TakesADiscountOnTheWholeReceiptOffInProportion(t *testing.T) {
	// A tax-free drugstore receipt: lines at the shelf price, the total without tax.
	items := []domain.ReceiptItem{
		{Name: "A", Price: 1100, ParticipantIDs: []string{"3"}},
		{Name: "B", Price: 2200, ParticipantIDs: []string{"8"}},
		{Name: "C", Price: 333},
	}

	lines, spread, err := AssignedLines(items, 3303)
	if err != nil {
		t.Fatalf("AssignedLines() error = %v", err)
	}
	if spread != -330 {
		t.Errorf("spread = %d, want -330", spread)
	}
	var sum int64
	for _, line := range lines {
		sum += line.Price
	}
	if sum != 3303 {
		t.Errorf("lines add up to %d, want the total 3303", sum)
	}
	if lines[0].Price != 1000 || lines[1].Price != 2000 {
		t.Errorf("prices = %d, %d, want each less its share of the discount", lines[0].Price, lines[1].Price)
	}
}

func TestAssignedLines_ALargeShortfallGetsASharedLine(t *testing.T) {
	items := []domain.ReceiptItem{{Name: "A", Price: 500, ParticipantIDs: []string{"3"}, Category: domain.CategoryShopping}, {Name: "B", Price: 500}}

	lines, spread, err := AssignedLines(items, 2000)
	if err != nil {
		t.Fatalf("AssignedLines() error = %v", err)
	}
	if spread != 0 || len(lines) != 3 {
		t.Fatalf("lines = %v, spread = %d, want a third line and nothing spread", lines, spread)
	}
	if last := lines[2]; last.Name != RemainderName || last.Price != 1000 || last.ParticipantIDs != nil || last.Category != domain.CategoryShopping {
		t.Errorf("remainder = %+v, want %s of 1000 for everyone", last, RemainderName)
	}
}

func TestAssignedLines_LinesFarOverTheTotalAreRefused(t *testing.T) {
	items := []domain.ReceiptItem{{Name: "A", Price: 1000}, {Name: "B", Price: 1000}}

	if _, _, err := AssignedLines(items, 1500); !errors.Is(err, domain.ErrReceiptItemsExceedTotal) {
		t.Errorf("AssignedLines() error = %v, want ErrReceiptItemsExceedTotal", err)
	}
}

func TestAssignedLines_SkipsLinesWithoutAPriceAndDoesNotTouchTheInput(t *testing.T) {
	items := []domain.ReceiptItem{
		{Name: "A", Price: 1000, ParticipantIDs: []string{"3"}},
		{Name: "セット値引き", Price: -100},
		{Name: "B", Price: 1000},
	}

	lines, _, err := AssignedLines(items, 1900)
	if err != nil {
		t.Fatalf("AssignedLines() error = %v", err)
	}
	if len(lines) != 2 || lines[0].Price+lines[1].Price != 1900 {
		t.Errorf("lines = %+v, want the two priced lines making up 1900", lines)
	}
	lines[0].ParticipantIDs[0] = "changed"
	if items[0].Price != 1000 || items[0].ParticipantIDs[0] != "3" {
		t.Errorf("the scanned lines were changed: %+v", items[0])
	}
	if _, _, err := AssignedLines([]domain.ReceiptItem{{Name: "x", Price: 0}}, 100); !errors.Is(err, domain.ErrReceiptWithoutItems) {
		t.Errorf("no priced line: error = %v, want ErrReceiptWithoutItems", err)
	}
}
