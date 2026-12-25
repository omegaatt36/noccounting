package bot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
)

func TestSplitReceiptMessage_SaysWhatWasSpread(t *testing.T) {
	trip := domain.Trip{ID: 1, Title: "Kansai", Currency: domain.CurrencyTWD}
	analysis := &domain.ReceiptAnalysis{Currency: domain.CurrencyJPY, PaymentMethod: domain.PaymentMethodCash}
	result := expense.ReceiptResult{
		Filed:  []domain.ReceiptItem{{Name: "唐揚げ", Price: 660}, {Name: "ビール", Price: 440}},
		Spread: 100,
	}

	msg := splitReceiptMessage(trip, analysis, result)

	if !strings.Contains(msg, "品項外的 ¥100（稅金、服務費）已依金額攤進各項") {
		t.Errorf("message does not say the tax was spread:\n%s", msg)
	}
	if spreadless := splitReceiptMessage(trip, analysis, expense.ReceiptResult{Filed: result.Filed}); strings.Contains(spreadless, "攤進") {
		t.Errorf("message mentions a spread when there was none:\n%s", spreadless)
	}
}

func TestHandlePhoto_WarnsOfAnEarlierFilingThatDay(t *testing.T) {
	analysis := newTestAnalysis()
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: analysis})
	today := h.userService.Today(testTelegramUserID, testTrip)
	repo.expenses = []domain.Expense{{Name: "松屋", Price: analysis.Total, Currency: analysis.Currency, ShoppedAt: today}}
	api := &spyBotAPI{fileReader: io.NopCloser(bytes.NewReader([]byte("jpeg")))}

	if err := h.handlePhoto(newPhotoContext(api)); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(api.lastEdit(), "⚠️ 這天已經有一筆一樣金額的「松屋」，可能重複了") {
		t.Errorf("card = %q, want it to warn of the earlier 松屋", api.lastEdit())
	}
	if len(repo.createdExpenses) != 0 {
		t.Errorf("filed %d expenses, want the warning to leave filing to the person", len(repo.createdExpenses))
	}
}

func TestHandlePhoto_WarnsOfTheSamePhotoSentTwice(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})

	first := &spyBotAPI{fileReader: io.NopCloser(bytes.NewReader([]byte("jpeg")))}
	if err := h.handlePhoto(newPhotoContext(first)); err != nil {
		t.Fatal(err)
	}
	second := &spyBotAPI{fileReader: io.NopCloser(bytes.NewReader([]byte("jpeg")))}
	if err := h.handlePhoto(newPhotoContext(second)); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(first.lastEdit(), "⚠️") {
		t.Errorf("first card = %q, want no warning: nothing came before it", first.lastEdit())
	}
	// The second photo's bot also redraws the first card, after its own.
	if len(second.edited) == 0 || !strings.Contains(second.edited[0].(string), "可能傳了兩次") {
		t.Errorf("second card = %v, want it to say the photo may be sent twice", second.edited)
	}
}

func TestRecheckDuplicate_FollowsAChangedTotal(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, nil)
	today := h.userService.Today(testTelegramUserID, testTrip)
	repo.expenses = []domain.Expense{{Name: "伴手禮", Price: 3000, Currency: domain.CurrencyJPY, ShoppedAt: today}}
	id, _ := h.receipts.Add(testTelegramUserID, &PendingReceipt{
		Trip:     testTrip,
		Analysis: &domain.ReceiptAnalysis{Summary: "唐吉訶德", Currency: domain.CurrencyJPY, Total: 2800},
		Day:      today,
	})

	note := func() (got string) {
		h.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { got = r.Duplicate })
		return got
	}
	h.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { r.Analysis.Total = 3000 })
	h.recheckDuplicate(testTelegramUserID, id)
	if !strings.Contains(note(), "伴手禮") {
		t.Errorf("note = %q after the total was typed as 3000, want the earlier 伴手禮", note())
	}

	h.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { r.Analysis.Total = 2800 })
	h.recheckDuplicate(testTelegramUserID, id)
	if note() != "" {
		t.Errorf("note = %q after the total was corrected, want none", note())
	}
}

// readPhotos reads each analysis as a photo, one after another, through one bot.
func readPhotos(t *testing.T, analyses ...*domain.ReceiptAnalysis) (*Handler, *spyAccountingRepo, *spyBotAPI) {
	t.Helper()
	byImage := make(map[string]*domain.ReceiptAnalysis, len(analyses))
	for _, analysis := range analyses {
		byImage["photo-"+analysis.Summary] = analysis
	}
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	h := newTestHandler(repo, stubAnalyzerOneByOne(byImage))
	api := &spyBotAPI{}
	for _, analysis := range analyses {
		api.fileReader = io.NopCloser(strings.NewReader("photo-" + analysis.Summary))
		if err := h.handlePhoto(newPhotoContext(api)); err != nil {
			t.Fatalf("handlePhoto(%s): %v", analysis.Summary, err)
		}
	}
	return h, repo, api
}

// stubAnalyzerOneByOne reads each photo as the receipt named by its bytes, as
// soon as it comes: the photos of readPhotos are sent one after another.
type stubAnalyzerOneByOne map[string]*domain.ReceiptAnalysis

func (s stubAnalyzerOneByOne) Analyze(_ context.Context, image []byte) (*domain.ReceiptAnalysis, error) {
	return s[string(image)], nil
}

func receiptNamed(summary string, total uint64) *domain.ReceiptAnalysis {
	return &domain.ReceiptAnalysis{Summary: summary, Currency: domain.CurrencyJPY, Total: total, Category: domain.CategoryFood}
}

func TestReceiptCard_OffersFileAllOnceAnotherWaits(t *testing.T) {
	_, _, api := readPhotos(t, receiptNamed("松屋", 800), receiptNamed("ローソン", 450))

	if got := buttonData(api.markups[0]); slices.Contains(got, "receipt|all|"+cardID(got)) {
		t.Errorf("first card first drawn with %v, want no 全部整筆記 while it was alone", got)
	}
	if got := buttonData(api.markups[1]); !slices.Contains(got, "receipt|all|"+cardID(got)) {
		t.Errorf("second card buttons = %v, want 全部整筆記 with two waiting", got)
	}
	if len(api.editedIDs) != 3 || api.editedIDs[2] != 1 {
		t.Fatalf("edited messages %v, want the first card drawn again after the second", api.editedIDs)
	}
	if got := buttonData(api.markups[2]); !slices.Contains(got, "receipt|all|"+cardID(got)) {
		t.Errorf("first card redrawn with %v, want 全部整筆記 on it too", got)
	}
}

// cardID is the receipt id the card's buttons carry.
func cardID(buttons []string) string {
	if len(buttons) == 0 {
		return ""
	}
	parts := strings.Split(buttons[0], "|")
	return parts[len(parts)-1]
}

func TestFileAll_FilesEveryWaitingReceiptOnItsOwnCard(t *testing.T) {
	h, repo, api := readPhotos(t, receiptNamed("松屋", 800), receiptNamed("ローソン", 450))
	id := cardID(buttonData(lastMarkup(api)))
	api.edited, api.editedIDs = nil, nil

	ctx := receiptTap(t, h, api, "receipt|all|"+id)

	var names []string
	for _, e := range repo.createdExpenses {
		names = append(names, fmt.Sprintf("%s %d", e.Name, e.Price))
	}
	if want := []string{"松屋 800", "ローソン 450"}; !slices.Equal(names, want) {
		t.Fatalf("filed %q, want both receipts whole, in the order they were read %q", names, want)
	}
	if want := []int{1, 2}; !slices.Equal(api.editedIDs, want) {
		t.Errorf("edited messages %v, want each receipt's own card %v", api.editedIDs, want)
	}
	for i, text := range api.edited {
		if !strings.HasPrefix(text.(string), "✅ 已新增消費記錄") {
			t.Errorf("card %d became %q, want the filed expense", i+1, text)
		}
	}
	if h.receipts.Count(testTelegramUserID) != 0 || len(ctx.sentMsgs) != 0 {
		t.Errorf("%d still waiting, sent %v; want none left and nothing more to say", h.receipts.Count(testTelegramUserID), ctx.sentMsgs)
	}
}

func TestFileAll_LeavesWhatNeedsALook(t *testing.T) {
	noTotal := receiptNamed("読めない", 0)
	h, repo, api := readPhotos(t, receiptNamed("松屋", 800), noTotal)
	h.receipts.Update(testTelegramUserID, pendingReceiptNamed(t, h, "松屋"), func(r *PendingReceipt) { r.Duplicate = "⚠️ 可能重複" })
	ctx := receiptTap(t, h, api, "receipt|all|"+pendingReceiptNamed(t, h, "松屋"))

	if len(repo.createdExpenses) != 0 {
		t.Errorf("filed %d, want the duplicate and the one with no total left alone", len(repo.createdExpenses))
	}
	if h.receipts.Count(testTelegramUserID) != 2 {
		t.Errorf("%d waiting, want both still there", h.receipts.Count(testTelegramUserID))
	}
	if len(ctx.responded) == 0 || !strings.Contains(ctx.responded[0].Text, "一張張確認") {
		t.Errorf("answered %v, want it to say they need a look one by one", ctx.responded)
	}
}

func TestFileAll_SaysWhatItLeft(t *testing.T) {
	h, repo, api := readPhotos(t, receiptNamed("松屋", 800), receiptNamed("読めない", 0))

	ctx := receiptTap(t, h, api, "receipt|all|"+pendingReceiptNamed(t, h, "松屋"))

	if len(repo.createdExpenses) != 1 || repo.createdExpenses[0].Name != "松屋" {
		t.Fatalf("filed %+v, want only 松屋", repo.createdExpenses)
	}
	if len(ctx.sentMsgs) != 1 || !strings.Contains(ctx.sentMsgs[0].(string), "1 張沒有合計或可能重複") {
		t.Errorf("sent %v, want a note that one receipt still waits", ctx.sentMsgs)
	}
	if h.receipts.Count(testTelegramUserID) != 1 {
		t.Errorf("%d waiting, want the one with no total", h.receipts.Count(testTelegramUserID))
	}
}

func TestFileReceipt_AFailureKeepsTheCardToPressAgain(t *testing.T) {
	repo := &spyAccountingRepo{createErr: errors.New("trek down"), uploadResult: "77"}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := fileOne(t, h, "single")

	if !strings.HasSuffix(api.lastEdit(), "❌ 新增失敗，這張收據還在，請稍後再按一次") {
		t.Fatalf("card became %q, want the receipt with why it failed", api.lastEdit())
	}
	if got := buttonData(lastMarkup(api)); !slices.Contains(got, receiptData("single", id)) {
		t.Fatalf("buttons = %v, want 整筆記 to press again", got)
	}

	repo.createErr = nil
	press := func(action string) {
		t.Helper()
		if err := h.handleReceiptCallback(newCallbackContext(api, receiptData(action, id)), receiptData(action, id)); err != nil {
			t.Fatalf("handleReceiptCallback(%s): %v", action, err)
		}
	}
	press("single")

	if len(repo.createdExpenses) != 1 || !strings.HasPrefix(api.lastEdit(), "✅ 已新增消費記錄") {
		t.Fatalf("created %d expenses and the card became %q, want it filed", len(repo.createdExpenses), api.lastEdit())
	}
	if repo.uploadCalls != 1 || repo.createdExpenses[0].ReceiptURL != "77" {
		t.Errorf("uploaded %d times, filed with %q, want the photo from the first try", repo.uploadCalls, repo.createdExpenses[0].ReceiptURL)
	}
	if len(repo.createKeys) != 2 || repo.createKeys[0] == "" || repo.createKeys[0] != repo.createKeys[1] {
		t.Errorf("keys = %q, want the same one for the same write", repo.createKeys)
	}
	if !slices.Equal(repo.retries, []bool{false, true}) {
		t.Errorf("sent as retries: %v, want only the second", repo.retries)
	}
}

func TestFileReceipt_AChangedCardIsAnotherWrite(t *testing.T) {
	repo := &spyAccountingRepo{createErr: errors.New("trek down")}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := fileOne(t, h, "single")

	h.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { r.Analysis.Total++ })
	repo.createErr = nil
	if err := h.handleReceiptCallback(newCallbackContext(api, receiptData("single", id)), receiptData("single", id)); err != nil {
		t.Fatal(err)
	}

	if len(repo.createKeys) != 2 || repo.createKeys[0] == repo.createKeys[1] {
		t.Errorf("keys = %q, want TREK not to answer the new amount with the old filing", repo.createKeys)
	}
}

func TestCancelReceipt_TrashesThePhotoAFailedFilingUploaded(t *testing.T) {
	tests := []struct {
		name   string
		cancel func(h *Handler, api *spyBotAPI, id string) error
	}{
		{name: "from its card", cancel: func(h *Handler, api *spyBotAPI, id string) error {
			return h.handleReceiptCallback(newCallbackContext(api, receiptData("cancel", id)), receiptData("cancel", id))
		}},
		{name: "with /cancel", cancel: func(h *Handler, api *spyBotAPI, _ string) error {
			return h.handleCancel(newCallbackContext(api, ""))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &spyAccountingRepo{createErr: errors.New("trek down"), uploadResult: "77"}
			h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
			id, api := fileOne(t, h, "single")

			if err := tt.cancel(h, api, id); err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(repo.trashedFiles, []string{"77"}) {
				t.Errorf("trashed %v, want the photo nothing links", repo.trashedFiles)
			}
		})
	}
}
