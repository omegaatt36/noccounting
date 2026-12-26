package bot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/service/trip"
	"github.com/omegaatt36/noccounting/internal/service/user"
	"github.com/omegaatt36/noccounting/internal/util/idempotency"
)

type spyAccountingRepo struct {
	// mu guards what the photo tests read concurrently: each photo of an album
	// looks for an earlier filing on its own goroutine.
	mu                sync.Mutex
	createErr         error
	createKeys        []string
	retries           []bool
	updateErr         error
	deleteErr         error
	trips             []domain.Trip
	uploadErr         error
	uploadResult      string
	createdExpenses   []*domain.Expense
	updatedExpenses   []*domain.Expense
	deletedExpenseIDs []string
	uploadCalls       int
	trashErr          error
	trashedFiles      []string

	expenses   []domain.Expense
	lastFilter expense.ExpenseFilter
	settlement *domain.Settlement
}

func (m *spyAccountingRepo) CreateExpense(ctx context.Context, selected domain.Trip, expense *domain.Expense) error {
	m.createKeys = append(m.createKeys, idempotency.Key(ctx))
	m.retries = append(m.retries, idempotency.Retried(ctx))
	if m.createErr != nil {
		return m.createErr
	}
	m.trips = append(m.trips, selected)
	m.createdExpenses = append(m.createdExpenses, expense)
	expense.ID = fmt.Sprintf("exp-%d", len(m.createdExpenses))
	return nil
}

func (m *spyAccountingRepo) QueryExpenses(_ context.Context, _ domain.Trip) ([]domain.Expense, error) {
	return m.expenses, nil
}

func (m *spyAccountingRepo) QueryExpensesWithFilter(_ context.Context, selected domain.Trip, filter expense.ExpenseFilter) ([]domain.Expense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.trips = append(m.trips, selected)
	m.lastFilter = filter
	return m.expenses, nil
}

func (m *spyAccountingRepo) UpdateExpense(_ context.Context, _ domain.Trip, e *domain.Expense) error {
	if m.updateErr != nil {
		return m.updateErr
	}
	m.updatedExpenses = append(m.updatedExpenses, e)
	return nil
}

func (m *spyAccountingRepo) DeleteExpense(_ context.Context, _ domain.Trip, id string) error {
	if m.deleteErr != nil {
		return m.deleteErr
	}
	m.deletedExpenseIDs = append(m.deletedExpenseIDs, id)
	return nil
}

func (m *spyAccountingRepo) RecordTransfer(context.Context, domain.Trip, domain.Transfer, time.Time) error {
	return nil
}

func (m *spyAccountingRepo) ReceiptImage(context.Context, domain.Trip, string) ([]byte, error) {
	return nil, errors.New("no receipt")
}

func (m *spyAccountingRepo) AttachReceipt(context.Context, domain.Trip, string, string) error {
	return nil
}

func (m *spyAccountingRepo) Settlement(_ context.Context, _ domain.Trip) (*domain.Settlement, error) {
	return m.settlement, nil
}

func (m *spyAccountingRepo) Members(_ context.Context, _ domain.Trip) ([]domain.Member, error) {
	return []domain.Member{{ID: testBackendUserID}}, nil
}

func (m *spyAccountingRepo) TrashFile(_ context.Context, _ domain.Trip, fileID string) (bool, error) {
	if m.trashErr != nil {
		return false, m.trashErr
	}
	m.trashedFiles = append(m.trashedFiles, fileID)
	return true, nil
}

func (m *spyAccountingRepo) UploadFile(_ context.Context, _ domain.Trip, _ string) (string, error) {
	m.uploadCalls++
	if m.uploadErr != nil {
		return "", m.uploadErr
	}
	return m.uploadResult, nil
}

type stubReceiptAnalyzer struct {
	result *domain.ReceiptAnalysis
	err    error
}

func (m *stubReceiptAnalyzer) Analyze(_ context.Context, _ []byte) (*domain.ReceiptAnalysis, error) {
	return m.result, m.err
}

type fakeUserRepo struct {
	users map[int64]*domain.User
	err   error
}

func (m *fakeUserRepo) GetUser(req domain.GetUserRequest) (*domain.User, error) {
	if m.err != nil {
		return nil, m.err
	}
	if req.TelegramID != nil {
		if u, ok := m.users[*req.TelegramID]; ok {
			return u, nil
		}
	}
	return nil, domain.ErrUserNotFound
}

func (m *fakeUserRepo) GetUsers() ([]domain.User, error) {
	users := make([]domain.User, 0, len(m.users))
	for _, u := range m.users {
		users = append(users, *u)
	}
	return users, nil
}

type stubRateFetcher struct{}

func (m *stubRateFetcher) GetRate(_ context.Context, _, _ domain.Currency) (decimal.Decimal, error) {
	return decimal.NewFromFloat(0.27), nil
}

type spyBotAPI struct {
	tele.API // embed to satisfy the interface; unused methods panic

	fileReader io.ReadCloser
	fileErr    error
	// editErr is what Edit answers with, as Telegram does for an edit that changes nothing.
	editErr   error
	editCalls int
	// sent and edited are the texts the bot posted or put on an existing message, in order.
	sent   []any
	edited []any
	// markups are the keyboards passed to Edit, nil where an edit dropped the buttons.
	markups []*tele.ReplyMarkup
	// editedIDs are the messages each edit went to, in the order of edited.
	editedIDs []int
}

func (m *spyBotAPI) Send(_ tele.Recipient, what any, _ ...any) (*tele.Message, error) {
	m.sent = append(m.sent, what)
	text, _ := what.(string)
	return &tele.Message{ID: len(m.sent), Text: text, Chat: &tele.Chat{ID: testTelegramUserID}}, nil
}

func (m *spyBotAPI) File(_ *tele.File) (io.ReadCloser, error) {
	return m.fileReader, m.fileErr
}

func (m *spyBotAPI) Edit(target tele.Editable, what any, opts ...any) (*tele.Message, error) {
	m.editCalls++
	if msg, ok := target.(*tele.Message); ok {
		m.editedIDs = append(m.editedIDs, msg.ID)
	}
	m.edited = append(m.edited, what)
	var markup *tele.ReplyMarkup
	for _, opt := range opts {
		if kb, ok := opt.(*tele.ReplyMarkup); ok {
			markup = kb
		}
	}
	m.markups = append(m.markups, markup)
	if m.editErr != nil {
		return nil, m.editErr
	}
	return &tele.Message{}, nil
}

// lastEdit is the text of the most recent edit, or "" when nothing was edited.
func (m *spyBotAPI) lastEdit() string {
	if len(m.edited) == 0 {
		return ""
	}
	text, _ := m.edited[len(m.edited)-1].(string)
	return text
}

type spyContext struct {
	// Embedded so the spy keeps compiling when telebot adds methods to
	// Context; calling one the spy does not override panics on the nil
	// interface, which flags a handler that started using it.
	tele.Context

	sender    *tele.User
	message   *tele.Message
	callback  *tele.Callback
	bot       tele.API
	sentMsgs  []any
	sentOpts  [][]any
	responded []*tele.CallbackResponse
	args      []string
}

func (m *spyContext) Bot() tele.API             { return m.bot }
func (m *spyContext) Update() tele.Update       { return tele.Update{} }
func (m *spyContext) Message() *tele.Message    { return m.message }
func (m *spyContext) Callback() *tele.Callback  { return m.callback }
func (m *spyContext) Sender() *tele.User        { return m.sender }
func (m *spyContext) Recipient() tele.Recipient { return m.sender }
func (m *spyContext) Args() []string            { return m.args }

func (m *spyContext) Text() string {
	if m.message != nil {
		return m.message.Text
	}
	return ""
}

func (m *spyContext) Data() string {
	if m.callback != nil {
		return m.callback.Data
	}
	return ""
}

func (m *spyContext) Send(what any, opts ...any) error {
	m.sentMsgs = append(m.sentMsgs, what)
	m.sentOpts = append(m.sentOpts, opts)
	return nil
}

func (m *spyContext) Respond(resp ...*tele.CallbackResponse) error {
	m.responded = append(m.responded, resp...)
	return nil
}

var testTrip = domain.Trip{ID: 3, Title: "2026 Tokyo", Currency: domain.CurrencyTWD}

type singleTrip struct{}

func (singleTrip) ListTrips(context.Context) ([]domain.Trip, error) {
	return []domain.Trip{testTrip}, nil
}

const (
	testTelegramUserID int64 = 12345
	testBackendUserID        = "8"
)

func newTestAnalysis() *domain.ReceiptAnalysis {
	return &domain.ReceiptAnalysis{
		Summary:  "松屋 午餐",
		Currency: domain.CurrencyJPY,
		Total:    1280,
		Items: []domain.ReceiptItem{
			{Name: "牛丼", NameZH: "", Price: 480, Category: domain.CategoryFood},
			{Name: "サラダ", NameZH: "沙拉", Price: 300, Category: domain.CategoryFood},
			{Name: "ドリンク", NameZH: "飲料", Price: 500, Category: domain.CategoryFood},
		},
	}
}

func newTestHandler(repo expense.AccountingRepo, analyzer expense.ReceiptAnalyzer) *Handler {
	userRepo := &fakeUserRepo{
		users: map[int64]*domain.User{
			testTelegramUserID: {
				ID:            1,
				TelegramID:    testTelegramUserID,
				BackendUserID: testBackendUserID,
				Nickname:      "test-user",
			},
		},
	}
	userSvc := user.NewService(userRepo)
	expenseSvc := expense.NewService(repo, &stubRateFetcher{}, analyzer)
	tripSvc := trip.NewService(singleTrip{})

	return NewHandler(userSvc, expenseSvc, tripSvc, "")
}

func newPhotoContext(botAPI tele.API) *spyContext {
	return &spyContext{
		sender: &tele.User{ID: testTelegramUserID},
		message: &tele.Message{
			Photo: &tele.Photo{
				FileID: "photo-123",
			},
		},
		bot: botAPI,
	}
}

func newCallbackContext(botAPI tele.API, data string) *spyContext {
	return &spyContext{
		sender: &tele.User{ID: testTelegramUserID},
		message: &tele.Message{
			Text: "📸 松屋 午餐\n...",
		},
		callback: &tele.Callback{
			Data: data,
		},
		bot: botAPI,
	}
}

func TestHandlePhoto_ThenSingle_CreatesOneExpense(t *testing.T) {
	analysis := newTestAnalysis()

	repo := &spyAccountingRepo{uploadResult: "uploaded-file-id"}
	analyzer := &stubReceiptAnalyzer{result: analysis}
	h := newTestHandler(repo, analyzer)

	imageData := []byte("fake-jpeg-image-data")
	botAPI := &spyBotAPI{
		fileReader: io.NopCloser(bytes.NewReader(imageData)),
	}

	photoCtx := newPhotoContext(botAPI)
	if err := h.handlePhoto(photoCtx); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}

	id := onlyPendingReceipt(t, h)
	var kept *domain.ReceiptAnalysis
	h.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { kept = r.Analysis })
	if kept != analysis {
		t.Error("expected the analysis to be kept with the pending receipt")
	}

	callbackCtx := newCallbackContext(botAPI, receiptData("single", id))
	if err := h.handleReceiptCallback(callbackCtx, receiptData("single", id)); err != nil {
		t.Fatalf("handleReceiptCallback(single) returned error: %v", err)
	}

	if repo.uploadCalls != 1 {
		t.Errorf("expected 1 UploadFile call, got %d", repo.uploadCalls)
	}

	if len(repo.createdExpenses) != 1 {
		t.Fatalf("expected 1 CreateExpense call, got %d", len(repo.createdExpenses))
	}

	exp := repo.createdExpenses[0]

	if exp.Name != "松屋 午餐" {
		t.Errorf("expected Name '松屋 午餐', got %q", exp.Name)
	}
	if exp.Price != 1280 {
		t.Errorf("expected Price 1280, got %d", exp.Price)
	}
	if exp.Currency != domain.CurrencyJPY {
		t.Errorf("expected Currency JPY, got %s", exp.Currency)
	}
	if exp.Category != domain.CategoryFood {
		t.Errorf("expected Category 食, got %s", exp.Category)
	}
	if exp.Method != domain.PaymentMethodCash {
		t.Errorf("expected Method cash, got %s", exp.Method)
	}
	if exp.PaidByID != testBackendUserID {
		t.Errorf("expected PaidByID %q, got %q", testBackendUserID, exp.PaidByID)
	}
	if exp.ReceiptURL != "uploaded-file-id" {
		t.Errorf("expected ReceiptURL 'uploaded-file-id', got %q", exp.ReceiptURL)
	}
	if len(exp.ReceiptItems) != 3 {
		t.Errorf("expected 3 ReceiptItems, got %d", len(exp.ReceiptItems))
	}
	if exp.ReceiptItems[1].Name != "サラダ（沙拉）" || exp.ReceiptItems[1].NameZH != "" {
		t.Errorf("persisted item = %+v, want translated name without duplicate suffix", exp.ReceiptItems[1])
	}
	if analysis.Items[1].Name != "サラダ" || analysis.Items[1].NameZH != "沙拉" {
		t.Fatal("recording mutated the original receipt analysis")
	}

	if h.receipts.Count(testTelegramUserID) != 0 {
		t.Error("expected the receipt to be gone after single")
	}
}

func TestHandlePhoto_ThenSplit_CreatesMultipleExpenses(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{
		Summary:  "松屋 午餐",
		Currency: domain.CurrencyJPY,
		Total:    1280,
		Items: []domain.ReceiptItem{
			{Name: "牛丼", NameZH: "", Price: 480, Category: domain.CategoryFood},
			{Name: "お土産", NameZH: "伴手禮", Price: 300, Category: domain.CategoryShopping},
			{Name: "タクシー", NameZH: "計程車", Price: 500, Category: domain.CategoryTransport},
		},
	}

	repo := &spyAccountingRepo{uploadResult: "uploaded-file-id"}
	analyzer := &stubReceiptAnalyzer{result: analysis}
	h := newTestHandler(repo, analyzer)

	imageData := []byte("fake-jpeg-image-data")
	botAPI := &spyBotAPI{
		fileReader: io.NopCloser(bytes.NewReader(imageData)),
	}

	photoCtx := newPhotoContext(botAPI)
	if err := h.handlePhoto(photoCtx); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}

	id := onlyPendingReceipt(t, h)

	callbackCtx := newCallbackContext(botAPI, receiptData("split", id))
	if err := h.handleReceiptCallback(callbackCtx, receiptData("split", id)); err != nil {
		t.Fatalf("handleReceiptCallback(split) returned error: %v", err)
	}

	if repo.uploadCalls != 1 {
		t.Errorf("expected 1 UploadFile call, got %d", repo.uploadCalls)
	}

	if len(repo.createdExpenses) != 3 {
		t.Fatalf("expected 3 CreateExpense calls, got %d", len(repo.createdExpenses))
	}

	expectations := []struct {
		name     string
		price    uint64
		category domain.Category
	}{
		{"牛丼", 480, domain.CategoryFood},
		{"お土産（伴手禮）", 300, domain.CategoryShopping},
		{"タクシー（計程車）", 500, domain.CategoryTransport},
	}

	for i, want := range expectations {
		got := repo.createdExpenses[i]
		if got.Name != want.name {
			t.Errorf("item %d: expected Name %q, got %q", i, want.name, got.Name)
		}
		if got.Price != want.price {
			t.Errorf("item %d: expected Price %d, got %d", i, want.price, got.Price)
		}
		if got.Category != want.category {
			t.Errorf("item %d: expected Category %s, got %s", i, want.category, got.Category)
		}
		if got.Currency != domain.CurrencyJPY {
			t.Errorf("item %d: expected Currency JPY, got %s", i, got.Currency)
		}
		if got.Method != domain.PaymentMethodCash {
			t.Errorf("item %d: expected Method cash, got %s", i, got.Method)
		}
		if got.PaidByID != testBackendUserID {
			t.Errorf("item %d: expected PaidByID %q, got %q", i, testBackendUserID, got.PaidByID)
		}
		if got.ReceiptURL != "uploaded-file-id" {
			t.Errorf("item %d: expected ReceiptURL 'uploaded-file-id', got %q", i, got.ReceiptURL)
		}
	}

	if h.receipts.Count(testTelegramUserID) != 0 {
		t.Error("expected the receipt to be gone after split")
	}
}

func TestHandlePhoto_ThenCancel_NoExpenseCreated(t *testing.T) {
	analysis := newTestAnalysis()

	repo := &spyAccountingRepo{uploadResult: "uploaded-file-id"}
	analyzer := &stubReceiptAnalyzer{result: analysis}
	h := newTestHandler(repo, analyzer)

	imageData := []byte("fake-jpeg-image-data")
	botAPI := &spyBotAPI{
		fileReader: io.NopCloser(bytes.NewReader(imageData)),
	}

	photoCtx := newPhotoContext(botAPI)
	if err := h.handlePhoto(photoCtx); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}

	id := onlyPendingReceipt(t, h)

	callbackCtx := newCallbackContext(botAPI, receiptData("cancel", id))
	if err := h.handleReceiptCallback(callbackCtx, receiptData("cancel", id)); err != nil {
		t.Fatalf("handleReceiptCallback(cancel) returned error: %v", err)
	}

	if repo.uploadCalls != 0 {
		t.Errorf("expected 0 UploadFile calls, got %d", repo.uploadCalls)
	}
	if len(repo.createdExpenses) != 0 {
		t.Errorf("expected 0 CreateExpense calls, got %d", len(repo.createdExpenses))
	}

	if h.receipts.Count(testTelegramUserID) != 0 {
		t.Error("expected the receipt to be gone after cancel")
	}
}

func TestHandlePhoto_AnalyzerDisabled_ReturnsMessage(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, nil)

	botAPI := &spyBotAPI{}
	photoCtx := newPhotoContext(botAPI)

	if err := h.handlePhoto(photoCtx); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}

	if len(photoCtx.sentMsgs) == 0 {
		t.Fatal("expected a message to be sent")
	}

	msg, ok := photoCtx.sentMsgs[0].(string)
	if !ok || msg != "📸 收據分析功能尚未啟用" {
		t.Errorf("expected disabled message, got %v", photoCtx.sentMsgs[0])
	}
}

func TestHandlePhoto_AnalyzerFails_ReturnsErrorMessage(t *testing.T) {
	repo := &spyAccountingRepo{}
	analyzer := &stubReceiptAnalyzer{err: errors.New("LLM timeout")}
	h := newTestHandler(repo, analyzer)

	imageData := []byte("fake-jpeg-image-data")
	botAPI := &spyBotAPI{
		fileReader: io.NopCloser(bytes.NewReader(imageData)),
	}

	photoCtx := newPhotoContext(botAPI)
	if err := h.handlePhoto(photoCtx); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}

	found := false
	for _, msg := range shownBy(photoCtx) {
		if s, ok := msg.(string); ok && strings.Contains(s, "無法辨識這張收據") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected analysis failure message, got %v", shownBy(photoCtx))
	}

	if len(repo.createdExpenses) != 0 {
		t.Error("expected 0 expenses after analyzer failure")
	}
}

func TestHandlePhoto_ThenSplit_PartialFailure(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{
		Summary:  "便利商店",
		Currency: domain.CurrencyTWD,
		Total:    200,
		Items: []domain.ReceiptItem{
			{Name: "飯糰", Price: 35, Category: domain.CategoryFood},
			{Name: "牛奶", Price: 65, Category: domain.CategoryFood},
			{Name: "雜誌", Price: 100, Category: domain.CategoryOther},
		},
	}

	repo := &spyPartialFailRepo{
		uploadResult: "file-id",
		failOnCall:   2,
	}

	analyzer := &stubReceiptAnalyzer{result: analysis}
	h := newTestHandler(repo, analyzer)

	imageData := []byte("fake-jpeg-image-data")
	botAPI := &spyBotAPI{
		fileReader: io.NopCloser(bytes.NewReader(imageData)),
	}

	photoCtx := newPhotoContext(botAPI)
	if err := h.handlePhoto(photoCtx); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}

	id := onlyPendingReceipt(t, h)
	callbackCtx := newCallbackContext(botAPI, receiptData("split", id))
	if err := h.handleReceiptCallback(callbackCtx, receiptData("split", id)); err != nil {
		t.Fatalf("handleReceiptCallback(split) returned error: %v", err)
	}

	if len(repo.createdExpenses) != 2 {
		t.Errorf("expected 2 successful CreateExpense calls, got %d", len(repo.createdExpenses))
	}

	var report string
	for _, msg := range shownBy(callbackCtx) {
		if text, ok := msg.(string); ok {
			report = text
		}
	}
	for _, want := range []string{"已拆開新增 2 項", "1 項新增失敗", "牛奶"} {
		if !strings.Contains(report, want) {
			t.Errorf("report %q does not contain %q", report, want)
		}
	}
	for _, want := range []string{"飯糰", "雜誌"} {
		if !strings.Contains(report, want) {
			t.Errorf("report %q does not list the filed line %q", report, want)
		}
	}
}

type spyPartialFailRepo struct {
	uploadResult    string
	failOnCall      int
	callCount       int
	createdExpenses []*domain.Expense
}

func (m *spyPartialFailRepo) CreateExpense(_ context.Context, selected domain.Trip, expense *domain.Expense) error {
	m.callCount++
	if m.callCount == m.failOnCall {
		return errors.New("simulated failure")
	}
	m.createdExpenses = append(m.createdExpenses, expense)
	return nil
}

func (m *spyPartialFailRepo) QueryExpenses(_ context.Context, _ domain.Trip) ([]domain.Expense, error) {
	return nil, nil
}

func (m *spyPartialFailRepo) QueryExpensesWithFilter(_ context.Context, _ domain.Trip, _ expense.ExpenseFilter) ([]domain.Expense, error) {
	return nil, nil
}

func (m *spyPartialFailRepo) UpdateExpense(_ context.Context, _ domain.Trip, _ *domain.Expense) error {
	return nil
}

func (m *spyPartialFailRepo) DeleteExpense(_ context.Context, _ domain.Trip, _ string) error {
	return nil
}

func (m *spyPartialFailRepo) RecordTransfer(context.Context, domain.Trip, domain.Transfer, time.Time) error {
	return nil
}

func (m *spyPartialFailRepo) ReceiptImage(context.Context, domain.Trip, string) ([]byte, error) {
	return nil, errors.New("no receipt")
}

func (m *spyPartialFailRepo) AttachReceipt(context.Context, domain.Trip, string, string) error {
	return nil
}

func (m *spyPartialFailRepo) Settlement(_ context.Context, _ domain.Trip) (*domain.Settlement, error) {
	return nil, nil
}

func (m *spyPartialFailRepo) Members(_ context.Context, _ domain.Trip) ([]domain.Member, error) {
	return []domain.Member{{ID: testBackendUserID}}, nil
}

func (m *spyPartialFailRepo) TrashFile(_ context.Context, _ domain.Trip, _ string) (bool, error) {
	return true, nil
}

func (m *spyPartialFailRepo) UploadFile(_ context.Context, _ domain.Trip, _ string) (string, error) {
	return m.uploadResult, nil
}

func newTestHandlerWithUserRepo(repo expense.AccountingRepo, analyzer expense.ReceiptAnalyzer, userRepo user.UserRepo) *Handler {
	userSvc := user.NewService(userRepo)
	expenseSvc := expense.NewService(repo, &stubRateFetcher{}, analyzer)
	return NewHandler(userSvc, expenseSvc, trip.NewService(singleTrip{}), "")
}

func TestRequireAuthorized_StopsSomeoneNotInTheUserMapping(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandlerWithUserRepo(repo, &stubReceiptAnalyzer{result: newTestAnalysis()}, &fakeUserRepo{
		users: map[int64]*domain.User{},
	})

	reached := false
	guarded := h.requireAuthorized(func(tele.Context) error {
		reached = true
		return nil
	})

	photoCtx := newPhotoContext(&spyBotAPI{})
	if err := guarded(photoCtx); err != nil {
		t.Fatalf("guarded handler returned error: %v", err)
	}

	if reached {
		t.Error("the handler ran for someone who is not in the user mapping")
	}
	if len(photoCtx.sentMsgs) != 1 {
		t.Fatalf("expected one message, got %v", photoCtx.sentMsgs)
	}
	if msg, ok := photoCtx.sentMsgs[0].(string); !ok || msg != "❌ 未授權的使用者" {
		t.Errorf("expected unauthorized message, got %v", photoCtx.sentMsgs[0])
	}
	if len(repo.createdExpenses) != 0 {
		t.Error("expected 0 expenses for unauthorized user")
	}
}

func TestRequireAuthorized_LetsAKnownUserThrough(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, nil)

	reached := false
	guarded := h.requireAuthorized(func(tele.Context) error {
		reached = true
		return nil
	})

	if err := guarded(newPhotoContext(&spyBotAPI{})); err != nil {
		t.Fatalf("guarded handler returned error: %v", err)
	}
	if !reached {
		t.Error("the handler did not run for someone in the user mapping")
	}
}

func TestRequireAuthorized_AnswersAnUnauthorizedCallback(t *testing.T) {
	h := newTestHandlerWithUserRepo(&spyAccountingRepo{}, nil, &fakeUserRepo{users: map[int64]*domain.User{}})

	guarded := h.requireAuthorized(func(tele.Context) error {
		t.Error("the handler ran for someone who is not in the user mapping")
		return nil
	})

	callbackCtx := newCallbackContext(&spyBotAPI{}, "edit_field|delete")
	if err := guarded(callbackCtx); err != nil {
		t.Fatalf("guarded handler returned error: %v", err)
	}
	if len(callbackCtx.responded) != 1 || callbackCtx.responded[0].Text != "未授權的使用者" {
		t.Errorf("expected the callback to be answered as unauthorized, got %v", callbackCtx.responded)
	}
}

func TestHandlePhoto_FileDownloadFails_ReturnsError(t *testing.T) {
	analysis := newTestAnalysis()
	repo := &spyAccountingRepo{}
	analyzer := &stubReceiptAnalyzer{result: analysis}
	h := newTestHandler(repo, analyzer)

	botAPI := &spyBotAPI{
		fileErr: errors.New("telegram file download failed"),
	}

	photoCtx := newPhotoContext(botAPI)
	if err := h.handlePhoto(photoCtx); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}

	found := false
	for _, msg := range shownBy(photoCtx) {
		if s, ok := msg.(string); ok && s == "❌ 無法下載照片" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected download failure message, got %v", shownBy(photoCtx))
	}

	if len(repo.createdExpenses) != 0 {
		t.Error("expected 0 expenses after download failure")
	}
}

func TestHandlePhoto_ThenSingle_UploadFails_StillCreatesExpenseWithoutReceiptURL(t *testing.T) {
	analysis := newTestAnalysis()

	repo := &spyAccountingRepo{
		uploadErr: errors.New("TREK upload failed"),
	}
	analyzer := &stubReceiptAnalyzer{result: analysis}
	h := newTestHandler(repo, analyzer)

	imageData := []byte("fake-jpeg-image-data")
	botAPI := &spyBotAPI{
		fileReader: io.NopCloser(bytes.NewReader(imageData)),
	}

	photoCtx := newPhotoContext(botAPI)
	if err := h.handlePhoto(photoCtx); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}

	id := onlyPendingReceipt(t, h)
	callbackCtx := newCallbackContext(botAPI, receiptData("single", id))
	if err := h.handleReceiptCallback(callbackCtx, receiptData("single", id)); err != nil {
		t.Fatalf("handleReceiptCallback(single) returned error: %v", err)
	}

	if len(repo.createdExpenses) != 1 {
		t.Fatalf("expected 1 CreateExpense call, got %d", len(repo.createdExpenses))
	}

	exp := repo.createdExpenses[0]

	if exp.ReceiptURL != "" {
		t.Errorf("expected empty ReceiptURL after upload failure, got %q", exp.ReceiptURL)
	}

	if exp.Name != "松屋 午餐" {
		t.Errorf("expected Name '松屋 午餐', got %q", exp.Name)
	}
	if exp.Price != 1280 {
		t.Errorf("expected Price 1280, got %d", exp.Price)
	}

	all := shownBy(callbackCtx)
	last, _ := all[len(all)-1].(string)
	if !strings.Contains(last, "收據圖片上傳失敗") {
		t.Errorf("reply %q does not say the receipt image was not attached", last)
	}
}

func TestHandleReceiptCallback_DoubleTapFilesOnce(t *testing.T) {
	for _, action := range []string{"single", "split"} {
		t.Run(action, func(t *testing.T) {
			repo := &spyAccountingRepo{uploadResult: "file-id"}
			h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
			botAPI := &spyBotAPI{fileReader: io.NopCloser(bytes.NewReader([]byte("fake-jpeg-image-data")))}
			if err := h.handlePhoto(newPhotoContext(botAPI)); err != nil {
				t.Fatalf("handlePhoto returned error: %v", err)
			}

			data := receiptData(action, onlyPendingReceipt(t, h))
			first, second := newCallbackContext(botAPI, data), newCallbackContext(botAPI, data)
			if err := h.handleReceiptCallback(first, data); err != nil {
				t.Fatal(err)
			}
			if err := h.handleReceiptCallback(second, data); err != nil {
				t.Fatal(err)
			}

			want := 1
			if action == "split" {
				want = 3
			}
			if len(repo.createdExpenses) != want {
				t.Errorf("created %d expenses, want %d: the second tap must not file again", len(repo.createdExpenses), want)
			}
			if len(second.responded) == 0 || second.responded[0].Text != "這張收據已過期" {
				t.Errorf("second tap was answered %v, want it told the receipt is gone", second.responded)
			}
		})
	}
}

func TestHandleReceiptCallback_FilesUnderTheUsersDay(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	h.userService.SetTimezone(testTelegramUserID, time.FixedZone("far-east", 14*3600))
	botAPI := &spyBotAPI{fileReader: io.NopCloser(bytes.NewReader([]byte("fake-jpeg-image-data")))}
	if err := h.handlePhoto(newPhotoContext(botAPI)); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}

	id := onlyPendingReceipt(t, h)
	if err := h.handleReceiptCallback(newCallbackContext(botAPI, receiptData("single", id)), receiptData("single", id)); err != nil {
		t.Fatal(err)
	}

	local := time.Now().In(time.FixedZone("far-east", 14*3600))
	want := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	if got := repo.createdExpenses[0].ShoppedAt; !got.Equal(want) {
		t.Errorf("ShoppedAt = %v, want the user's own day %v, not the server's", got, want)
	}
}

func TestHandlePhoto_ThenSingle_CreateExpenseFails_ReturnsError(t *testing.T) {
	analysis := newTestAnalysis()

	repo := &spyAccountingRepo{
		uploadResult: "file-id",
		createErr:    errors.New("TREK API error"),
	}
	analyzer := &stubReceiptAnalyzer{result: analysis}
	h := newTestHandler(repo, analyzer)

	imageData := []byte("fake-jpeg-image-data")
	botAPI := &spyBotAPI{
		fileReader: io.NopCloser(bytes.NewReader(imageData)),
	}

	photoCtx := newPhotoContext(botAPI)
	if err := h.handlePhoto(photoCtx); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}

	id := onlyPendingReceipt(t, h)
	callbackCtx := newCallbackContext(botAPI, receiptData("single", id))
	if err := h.handleReceiptCallback(callbackCtx, receiptData("single", id)); err != nil {
		t.Fatalf("handleReceiptCallback(single) returned error: %v", err)
	}

	found := false
	for _, msg := range shownBy(callbackCtx) {
		if s, ok := msg.(string); ok && strings.HasSuffix(s, "❌ 新增失敗，這張收據還在，請稍後再按一次") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected create failure message, got %v", shownBy(callbackCtx))
	}

	if len(repo.createdExpenses) != 0 {
		t.Errorf("expected 0 stored expenses, got %d", len(repo.createdExpenses))
	}
}

func TestHandlePhoto_ThenSingle_GetUserFails_ReturnsError(t *testing.T) {
	analysis := newTestAnalysis()

	repo := &spyAccountingRepo{uploadResult: "file-id"}
	analyzer := &stubReceiptAnalyzer{result: analysis}

	failUserRepo := &fakeUserRepo{
		users: map[int64]*domain.User{
			testTelegramUserID: {
				ID:            1,
				TelegramID:    testTelegramUserID,
				BackendUserID: testBackendUserID,
				Nickname:      "test-user",
			},
		},
	}
	h := newTestHandlerWithUserRepo(repo, analyzer, failUserRepo)

	imageData := []byte("fake-jpeg-image-data")
	botAPI := &spyBotAPI{
		fileReader: io.NopCloser(bytes.NewReader(imageData)),
	}

	photoCtx := newPhotoContext(botAPI)
	if err := h.handlePhoto(photoCtx); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}

	id := onlyPendingReceipt(t, h)

	failUserRepo.err = errors.New("database connection lost")

	callbackCtx := newCallbackContext(botAPI, receiptData("single", id))
	if err := h.handleReceiptCallback(callbackCtx, receiptData("single", id)); err != nil {
		t.Fatalf("handleReceiptCallback(single) returned error: %v", err)
	}

	found := false
	for _, msg := range shownBy(callbackCtx) {
		if s, ok := msg.(string); ok && strings.HasSuffix(s, "❌ 無法取得用戶資訊") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected user lookup failure message, got %v", shownBy(callbackCtx))
	}

	if len(repo.createdExpenses) != 0 {
		t.Error("expected 0 expenses after GetUser failure")
	}
}

// retiredLedgerCommands are the routes of the retired Notion and SQLite backends; the tests below are what keeps them gone.
var retiredLedgerCommands = []string{"/ledgers", "/ledger_add", "/ledger_use"}

func newOfflineBot(t *testing.T) *tele.Bot {
	t.Helper()

	bot, err := tele.NewBot(tele.Settings{Token: "test", Offline: true})
	if err != nil {
		t.Fatalf("building an offline bot: %v", err)
	}
	return bot
}

func TestRegisterHandlers_RegistersNoLedgerCommand(t *testing.T) {
	handler := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{})
	bot := newOfflineBot(t)
	handler.RegisterHandlers(bot)

	for _, command := range retiredLedgerCommands {
		if err := bot.Trigger(command, &spyContext{}); err == nil {
			t.Errorf("the bot answers %s; R12 says it registers no ledger command", command)
		}
	}

	// A live command as the control: without it, the loop above would also pass
	// on a handler that registered nothing at all.
	if err := bot.Trigger("/help", &spyContext{}); err != nil {
		t.Errorf("/help is not registered, so the assertions above prove nothing: %v", err)
	}
}

func TestHandleHelp_AdvertisesNoLedgerCommand(t *testing.T) {
	handler := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{})

	ctx := &spyContext{}
	if err := handler.handleHelp(ctx); err != nil {
		t.Fatalf("handleHelp: %v", err)
	}

	if len(ctx.sentMsgs) != 1 {
		t.Fatalf("handleHelp sent %d messages, want 1", len(ctx.sentMsgs))
	}
	help, ok := ctx.sentMsgs[0].(string)
	if !ok {
		t.Fatalf("handleHelp sent %T, want the help text as a string", ctx.sentMsgs[0])
	}

	for _, command := range retiredLedgerCommands {
		if strings.Contains(help, command) {
			t.Errorf("the help text advertises %s; R12 says the bot lists no ledger command", command)
		}
	}
	// The control again: help that listed nothing would satisfy the loop above.
	if !strings.Contains(help, "/trip") {
		t.Errorf("the help text no longer documents /trip, so it lists nothing at all: %q", help)
	}
}

// stubAnalyzerByImage reads each photo as the receipt named by its bytes, and
// answers none until every photo it expects has arrived, so the photos are read
// at the same time, as an album's are.
type stubAnalyzerByImage struct {
	receipts map[string]*domain.ReceiptAnalysis
	arrived  sync.WaitGroup
}

func newStubAnalyzerByImage(receipts map[string]*domain.ReceiptAnalysis) *stubAnalyzerByImage {
	stub := &stubAnalyzerByImage{receipts: receipts}
	stub.arrived.Add(len(receipts))
	return stub
}

func (s *stubAnalyzerByImage) Analyze(_ context.Context, image []byte) (*domain.ReceiptAnalysis, error) {
	s.arrived.Done()
	s.arrived.Wait()
	return s.receipts[string(image)], nil
}

func photoOf(image string) *spyContext {
	return newPhotoContext(&spyBotAPI{fileReader: io.NopCloser(strings.NewReader(image))})
}

func pendingReceiptNamed(t *testing.T, h *Handler, summary string) string {
	t.Helper()
	h.receipts.mu.Lock()
	defer h.receipts.mu.Unlock()
	for id, receipt := range h.receipts.byUser[testTelegramUserID] {
		if receipt.Analysis.Summary == summary {
			return id
		}
	}
	t.Fatalf("no receipt %q pending", summary)
	return ""
}

func TestHandlePhoto_PhotosSentTogetherEachKeepTheirReceipt(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	lunch, souvenir := newTestAnalysis(), newTestAnalysis()
	souvenir.Summary, souvenir.Total = "唐吉訶德 伴手禮", 3000
	souvenir.Items = []domain.ReceiptItem{{Name: "KitKat", Price: 3000, Category: domain.CategoryShopping}}
	h := newTestHandler(repo, newStubAnalyzerByImage(map[string]*domain.ReceiptAnalysis{
		"photo-lunch": lunch, "photo-souvenir": souvenir,
	}))

	var wg sync.WaitGroup
	for _, image := range []string{"photo-lunch", "photo-souvenir"} {
		wg.Go(func() {
			if err := h.handlePhoto(photoOf(image)); err != nil {
				t.Errorf("handlePhoto(%s) returned error: %v", image, err)
			}
		})
	}
	wg.Wait()

	if got := h.receipts.Count(testTelegramUserID); got != 2 {
		t.Fatalf("%d receipts pending, want both photos kept", got)
	}

	data := receiptData("single", pendingReceiptNamed(t, h, lunch.Summary))
	if err := h.handleReceiptCallback(newCallbackContext(&spyBotAPI{}, data), data); err != nil {
		t.Fatal(err)
	}
	if len(repo.createdExpenses) != 1 || repo.createdExpenses[0].Name != lunch.Summary || repo.createdExpenses[0].Price != lunch.Total {
		t.Fatalf("created %+v, want the lunch receipt whose button was tapped", repo.createdExpenses)
	}

	data = receiptData("single", pendingReceiptNamed(t, h, souvenir.Summary))
	if err := h.handleReceiptCallback(newCallbackContext(&spyBotAPI{}, data), data); err != nil {
		t.Fatal(err)
	}
	if len(repo.createdExpenses) != 2 || repo.createdExpenses[1].Name != souvenir.Summary {
		t.Fatalf("created %+v, want the souvenir receipt filed second", repo.createdExpenses)
	}
}

func TestHandleReceiptCallback_AButtonWithoutAnIDFilesNothing(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	if err := h.handlePhoto(photoOf("image")); err != nil {
		t.Fatal(err)
	}

	// A button sent before receipts had ids names none.
	ctx := newCallbackContext(&spyBotAPI{}, "receipt|single")
	if err := h.handleReceiptCallback(ctx, "receipt|single"); err != nil {
		t.Fatal(err)
	}
	if len(repo.createdExpenses) != 0 {
		t.Errorf("created %d expenses, want none for a button that names no receipt", len(repo.createdExpenses))
	}
	if h.receipts.Count(testTelegramUserID) != 1 {
		t.Error("the pending receipt was dropped by a button that did not name it")
	}
}

func TestHandlePhoto_RefusesPastTheLimit(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	for range maxPendingReceipts {
		if err := h.handlePhoto(photoOf("image")); err != nil {
			t.Fatal(err)
		}
	}

	ctx := photoOf("image")
	if err := h.handlePhoto(ctx); err != nil {
		t.Fatal(err)
	}
	if got := h.receipts.Count(testTelegramUserID); got != maxPendingReceipts {
		t.Errorf("%d receipts pending, want the limit of %d", got, maxPendingReceipts)
	}
	if len(ctx.sentMsgs) != 1 || !strings.Contains(ctx.sentMsgs[0].(string), "待確認") {
		t.Fatalf("messages: %v", ctx.sentMsgs)
	}
}

func TestHandleCancel_DropsEveryPendingReceipt(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	for range 2 {
		if err := h.handlePhoto(photoOf("image")); err != nil {
			t.Fatal(err)
		}
	}

	ctx := newCallbackContext(&spyBotAPI{}, "")
	if err := h.handleCancel(ctx); err != nil {
		t.Fatal(err)
	}
	if got := h.receipts.Count(testTelegramUserID); got != 0 {
		t.Errorf("%d receipts pending after /cancel, want none", got)
	}
}

func TestRenderReceiptMessage_OffersOnlyWhatFilesTheRightAmount(t *testing.T) {
	tests := []struct {
		name        string
		analysis    *domain.ReceiptAnalysis
		wantActions []string
		wantWarning string
	}{
		{
			name:        "lines within the total may be split",
			analysis:    newTestAnalysis(),
			wantActions: []string{"single", "split", "name", "total", "category", "date", "toggle_method", "cancel"},
		},
		{
			name: "lines over the total are filed whole",
			analysis: &domain.ReceiptAnalysis{
				Summary: "藥妝店", Currency: domain.CurrencyJPY, Total: 900,
				Items: []domain.ReceiptItem{{Name: "a", Price: 600}, {Name: "b", Price: 400}},
			},
			wantActions: []string{"single", "name", "total", "category", "date", "toggle_method", "cancel"},
			wantWarning: "品項加總",
		},
		{
			name:        "no lines leaves nothing to split",
			analysis:    &domain.ReceiptAnalysis{Summary: "x", Currency: domain.CurrencyJPY, Total: 900},
			wantActions: []string{"single", "name", "total", "category", "date", "toggle_method", "cancel"},
		},
		{
			name:        "no total can only be cancelled",
			analysis:    &domain.ReceiptAnalysis{Summary: "x", Currency: domain.CurrencyJPY},
			wantActions: []string{"name", "total", "category", "date", "cancel"},
			wantWarning: "讀不到合計",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHandler(&spyAccountingRepo{}, nil)
			receipt := &PendingReceipt{ID: "r1", Trip: domain.Trip{Title: "Tokyo", Currency: domain.CurrencyTWD}, Analysis: tt.analysis, Day: time.Now()}

			text, keyboard := h.renderReceiptMessage(receipt, 1)

			var actions []string
			for _, row := range keyboard.InlineKeyboard {
				for _, btn := range row {
					action, id, _ := strings.Cut(btn.Data, "|")
					if id != receipt.ID {
						t.Errorf("button %q names receipt %q, want %q", btn.Text, id, receipt.ID)
					}
					actions = append(actions, action)
				}
			}
			if !slices.Equal(actions, tt.wantActions) {
				t.Errorf("actions = %q, want %q", actions, tt.wantActions)
			}
			if tt.wantWarning != "" && !strings.Contains(text, tt.wantWarning) {
				t.Errorf("message %q does not warn %q", text, tt.wantWarning)
			}
		})
	}
}

func TestHandlePhoto_FilesUnderThePrintedDay(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	analysis := newTestAnalysis()
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: analysis})
	analysis.Date = h.userService.Today(testTelegramUserID, testTrip).AddDate(0, 0, -2)
	botAPI := &spyBotAPI{fileReader: io.NopCloser(bytes.NewReader([]byte("fake-jpeg-image-data")))}

	photoCtx := newPhotoContext(botAPI)
	if err := h.handlePhoto(photoCtx); err != nil {
		t.Fatalf("handlePhoto returned error: %v", err)
	}
	all := shownBy(photoCtx)
	shown, _ := all[len(all)-1].(string)
	if !strings.Contains(shown, analysis.Date.Format("2006/01/02")) {
		t.Errorf("confirmation %q does not show the day it will file under", shown)
	}

	id := onlyPendingReceipt(t, h)
	if err := h.handleReceiptCallback(newCallbackContext(botAPI, receiptData("single", id)), receiptData("single", id)); err != nil {
		t.Fatal(err)
	}
	if got := repo.createdExpenses[0].ShoppedAt; !got.Equal(analysis.Date) {
		t.Errorf("ShoppedAt = %v, want the day printed on the receipt %v", got, analysis.Date)
	}
}

// onlyPendingReceipt is the id of the one receipt the test user has waiting.
func onlyPendingReceipt(t *testing.T, h *Handler) string {
	t.Helper()
	h.receipts.mu.Lock()
	defer h.receipts.mu.Unlock()
	pending := h.receipts.byUser[testTelegramUserID]
	if len(pending) != 1 {
		t.Fatalf("%d receipts pending, want 1", len(pending))
	}
	for id := range pending {
		return id
	}
	return ""
}

func receiptData(action, id string) string { return "receipt|" + action + "|" + id }

func TestHandleReceiptCallback_ToggleMethodChangesOnlyThatReceipt(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	lunch, dinner := newTestAnalysis(), newTestAnalysis()
	lunch.PaymentMethod, dinner.PaymentMethod = domain.PaymentMethodCash, domain.PaymentMethodCash
	dinner.Summary = "居酒屋"
	h := newTestHandler(repo, newStubAnalyzerByImage(map[string]*domain.ReceiptAnalysis{"photo-lunch": lunch, "photo-dinner": dinner}))
	var wg sync.WaitGroup
	for _, image := range []string{"photo-lunch", "photo-dinner"} {
		wg.Go(func() { _ = h.handlePhoto(photoOf(image)) })
	}
	wg.Wait()

	toggle := receiptData("toggle_method", pendingReceiptNamed(t, h, lunch.Summary))
	if err := h.handleReceiptCallback(newCallbackContext(&spyBotAPI{}, toggle), toggle); err != nil {
		t.Fatal(err)
	}
	for _, summary := range []string{lunch.Summary, dinner.Summary} {
		data := receiptData("single", pendingReceiptNamed(t, h, summary))
		if err := h.handleReceiptCallback(newCallbackContext(&spyBotAPI{}, data), data); err != nil {
			t.Fatal(err)
		}
	}

	if got := repo.createdExpenses[0].Method; got != domain.PaymentMethodCreditCard {
		t.Errorf("lunch filed as %q, want the method it was switched to", got)
	}
	if got := repo.createdExpenses[1].Method; got != domain.PaymentMethodCash {
		t.Errorf("dinner filed as %q, want it left as read", got)
	}
}

// shownBy is every text the handler put in front of the person: new messages
// through the context or the bot, and edits to an existing one.
func shownBy(ctx *spyContext) []any {
	shown := append([]any{}, ctx.sentMsgs...)
	if api, ok := ctx.bot.(*spyBotAPI); ok {
		shown = append(shown, api.sent...)
		shown = append(shown, api.edited...)
	}
	return shown
}
