package bot

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/app/format"
)

// readOne reads a photo into a pending receipt and returns its id and the bot its card went through.
func readOne(t *testing.T, h *Handler) (string, *spyBotAPI) {
	t.Helper()
	api := &spyBotAPI{fileReader: io.NopCloser(bytes.NewReader([]byte("jpeg")))}
	if err := h.handlePhoto(newPhotoContext(api)); err != nil {
		t.Fatalf("handlePhoto: %v", err)
	}
	return onlyPendingReceipt(t, h), api
}

func receiptTap(t *testing.T, h *Handler, api *spyBotAPI, data string) *spyContext {
	t.Helper()
	ctx := newCallbackContext(api, data)
	if err := h.handleCallback(ctx); err != nil {
		t.Fatalf("handleCallback(%s): %v", data, err)
	}
	return ctx
}

func typeText(t *testing.T, h *Handler, api *spyBotAPI, text string) *spyContext {
	t.Helper()
	ctx := &spyContext{sender: &tele.User{ID: testTelegramUserID}, message: &tele.Message{Text: text}, bot: api}
	if err := h.handleText(ctx); err != nil {
		t.Fatalf("handleText(%q): %v", text, err)
	}
	return ctx
}

func TestReceiptCard_TypedTotalFilesAReceiptTheModelCouldNotTotal(t *testing.T) {
	analysis := newTestAnalysis()
	analysis.Total = 0
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: analysis})
	id, api := readOne(t, h)

	receiptTap(t, h, api, "receipt|total|"+id)
	typeText(t, h, api, "1,350")

	if !strings.Contains(api.lastEdit(), "合計: "+format.Money(domain.CurrencyJPY, decimal.NewFromInt(1350))) {
		t.Fatalf("card = %q, want it to show the typed total", api.lastEdit())
	}
	if got := buttonData(lastMarkup(api)); !slices.Contains(got, "receipt|single|"+id) {
		t.Fatalf("buttons = %v, want 整筆記 once there is a total", got)
	}

	receiptTap(t, h, api, "receipt|single|"+id)
	if len(repo.createdExpenses) != 1 || repo.createdExpenses[0].Price != 1350 {
		t.Fatalf("filed %+v, want one expense of 1350", repo.createdExpenses)
	}
}

func TestReceiptCard_TypedDayIsTheDayItFilesUnder(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := readOne(t, h)
	yesterday := h.userService.Today(testTelegramUserID, testTrip).AddDate(0, 0, -1)

	receiptTap(t, h, api, "receipt|date|"+id)
	typeText(t, h, api, "昨天")

	if card := api.lastEdit(); !strings.Contains(card, yesterday.Format("2006/01/02")) || strings.Contains(card, "記成今天") {
		t.Fatalf("card = %q, want yesterday without the note on how the day was picked", card)
	}
	receiptTap(t, h, api, "receipt|single|"+id)
	if got := repo.createdExpenses[0].ShoppedAt; !got.Equal(yesterday) {
		t.Errorf("filed under %v, want %v", got, yesterday)
	}
}

func TestReceiptCard_ABadValueAsksAgainAndKeepsTheReceipt(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := readOne(t, h)

	receiptTap(t, h, api, "receipt|total|"+id)
	ctx := typeText(t, h, api, "abc")

	if len(ctx.sentMsgs) != 1 || !strings.Contains(ctx.sentMsgs[0].(string), "金額格式錯誤") {
		t.Fatalf("sent %v, want the amount asked for again", ctx.sentMsgs)
	}
	typeText(t, h, api, "900")
	var total uint64
	h.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { total = r.Analysis.Total })
	if total != 900 {
		t.Errorf("total = %d after a retry, want 900", total)
	}
}

func TestReceiptCard_CategoryIsPickedInPlace(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := readOne(t, h)

	receiptTap(t, h, api, "receipt|category|"+id)
	if got := buttonData(lastMarkup(api)); !slices.Contains(got, "receipt|cat|"+id+"|groceries") {
		t.Fatalf("buttons = %v, want the categories", got)
	}
	receiptTap(t, h, api, "receipt|cat|"+id+"|groceries")
	receiptTap(t, h, api, "receipt|single|"+id)

	if got := repo.createdExpenses[0].Category; got != domain.CategoryGroceries {
		t.Errorf("filed as %s, want groceries", got)
	}
}

func TestParseDay(t *testing.T) {
	today := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		in      string
		want    time.Time
		wantErr bool
	}{
		{in: "今天", want: today},
		{in: "昨天", want: today.AddDate(0, 0, -1)},
		{in: "2026/12/20", want: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
		{in: "2026-12-3", want: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)},
		{in: "12/1", want: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
		{in: "12/25", wantErr: true},
		{in: "13/1", wantErr: true},
		{in: "拉麵", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := parseDay(tt.in, today)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseDay(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
			if !tt.wantErr && !got.Equal(tt.want) {
				t.Errorf("parseDay(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}
