package bot

import (
	"bytes"
	"io"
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
	if !strings.Contains(second.lastEdit(), "可能傳了兩次") {
		t.Errorf("second card = %q, want it to say the photo may be sent twice", second.lastEdit())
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
