package bot

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strconv"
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

func TestReceiptCard_ValueTypedAgainAsItWasKeepsOneCard(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := readOne(t, h)
	var total uint64
	h.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { total = r.Analysis.Total })

	receiptTap(t, h, api, "receipt|total|"+id)
	// Telegram refuses an edit that leaves the card as it is.
	api.editErr = fmt.Errorf("telebot: %w", tele.ErrSameMessageContent)
	ctx := typeText(t, h, api, strconv.FormatUint(total, 10))

	if len(ctx.sentMsgs) != 0 {
		t.Fatalf("sent %v, want the card left as it is rather than a second card", ctx.sentMsgs)
	}
}

func TestReceiptCard_TotalTakesACurrencyMark(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := readOne(t, h)

	receiptTap(t, h, api, "receipt|total|"+id)
	typeText(t, h, api, "¥1,200")

	var total uint64
	h.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { total = r.Analysis.Total })
	if total != 1200 {
		t.Errorf("total = %d, want 1200", total)
	}
}

func TestReceiptCard_AnExpenseLineWhileATotalIsAskedSaysHowToLeave(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := readOne(t, h)

	receiptTap(t, h, api, "receipt|total|"+id)
	ctx := typeText(t, h, api, "拉麵 1200")

	if len(ctx.sentMsgs) != 1 || !strings.Contains(ctx.sentMsgs[0].(string), "/cancel") {
		t.Fatalf("sent %v, want a note on how to leave the prompt", ctx.sentMsgs)
	}
}

func TestReceiptCard_CancelWhileTypingKeepsTheOtherReceipts(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := readOne(t, h)
	api.fileReader = io.NopCloser(bytes.NewReader([]byte("jpeg")))
	if err := h.handlePhoto(newPhotoContext(api)); err != nil {
		t.Fatalf("handlePhoto: %v", err)
	}

	receiptTap(t, h, api, "receipt|total|"+id)
	cancel := func() *spyContext {
		ctx := &spyContext{sender: &tele.User{ID: testTelegramUserID}, message: &tele.Message{Text: "/cancel"}, bot: api}
		if err := h.handleCancel(ctx); err != nil {
			t.Fatalf("handleCancel: %v", err)
		}
		return ctx
	}

	cancel()
	if got := h.receipts.Count(testTelegramUserID); got != 2 {
		t.Fatalf("%d receipts waiting after /cancel during a prompt, want both kept", got)
	}
	if h.convManager.GetState(testTelegramUserID) != nil {
		t.Fatal("the prompt is still open after /cancel")
	}
	cancel()
	if got := h.receipts.Count(testTelegramUserID); got != 0 {
		t.Errorf("%d receipts waiting after a second /cancel, want none", got)
	}
}

func TestReceiptCard_CancellingTheCardEndsItsPrompt(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := readOne(t, h)

	receiptTap(t, h, api, "receipt|total|"+id)
	receiptTap(t, h, api, "receipt|cancel|"+id)
	if h.convManager.GetState(testTelegramUserID) != nil {
		t.Fatal("the total prompt outlived the card it was for")
	}

	before := len(api.sent)
	typeText(t, h, api, "拉麵 1200")
	if len(api.sent) != before+1 || h.receipts.Count(testTelegramUserID) != 1 {
		t.Errorf("sent %v with %d waiting, want the line read as a new expense card", api.sent[before:], h.receipts.Count(testTelegramUserID))
	}
}

func TestReceiptCard_FilingEndsItsPromptButNotAnotherCards(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	first, api := readOne(t, h)
	api.fileReader = io.NopCloser(bytes.NewReader([]byte("jpeg")))
	if err := h.handlePhoto(newPhotoContext(api)); err != nil {
		t.Fatalf("handlePhoto: %v", err)
	}

	receiptTap(t, h, api, "receipt|total|"+first)
	var second string
	h.receipts.mu.Lock()
	for id := range h.receipts.byUser[testTelegramUserID] {
		if id != first {
			second = id
		}
	}
	h.receipts.mu.Unlock()
	receiptTap(t, h, api, "receipt|single|"+second)

	if state := h.convManager.GetState(testTelegramUserID); state == nil || state.ReceiptID != first {
		t.Errorf("state = %+v, want the first card's prompt kept when another card is filed", state)
	}
}

func documentContext(api *spyBotAPI, doc *tele.Document, chat tele.ChatType) *spyContext {
	return &spyContext{
		sender:  &tele.User{ID: testTelegramUserID},
		message: &tele.Message{Document: doc, Chat: &tele.Chat{Type: chat}},
		bot:     api,
	}
}

func TestHandleDocument_APhotoSentAsAFileGetsACard(t *testing.T) {
	for _, doc := range []*tele.Document{
		{File: tele.File{FileID: "doc-1"}, MIME: "image/heic", FileName: "IMG_0001.HEIC"},
		{File: tele.File{FileID: "doc-2"}, FileName: "receipt.JPG"},
	} {
		t.Run(doc.FileName, func(t *testing.T) {
			h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
			api := &spyBotAPI{fileReader: io.NopCloser(bytes.NewReader([]byte("heic")))}
			if err := h.handleDocument(documentContext(api, doc, tele.ChatPrivate)); err != nil {
				t.Fatalf("handleDocument: %v", err)
			}
			if got := h.receipts.Count(testTelegramUserID); got != 1 {
				t.Errorf("%d receipts waiting, want the file read like a photo", got)
			}
		})
	}
}

func TestHandleDocument_AnotherFileIsNotRead(t *testing.T) {
	pdf := &tele.Document{File: tele.File{FileID: "doc-3"}, MIME: "application/pdf", FileName: "invoice.pdf"}

	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	ctx := documentContext(&spyBotAPI{}, pdf, tele.ChatPrivate)
	if err := h.handleDocument(ctx); err != nil {
		t.Fatalf("handleDocument: %v", err)
	}
	if len(ctx.sentMsgs) != 1 || !strings.Contains(ctx.sentMsgs[0].(string), "只能讀收據的圖片檔") || h.receipts.Count(testTelegramUserID) != 0 {
		t.Errorf("sent %v, want a note that only images are read", ctx.sentMsgs)
	}

	group := documentContext(&spyBotAPI{}, pdf, tele.ChatGroup)
	if err := h.handleDocument(group); err != nil {
		t.Fatalf("handleDocument: %v", err)
	}
	if len(group.sentMsgs) != 0 {
		t.Errorf("sent %v in a group, want silence for a file that is not a receipt", group.sentMsgs)
	}
}

func TestHandleDocument_AFileTooLargeToDownloadSaysSo(t *testing.T) {
	big := &tele.Document{File: tele.File{FileID: "doc-4", FileSize: maxDocumentBytes + 1}, MIME: "image/jpeg"}
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	ctx := documentContext(&spyBotAPI{}, big, tele.ChatPrivate)
	if err := h.handleDocument(ctx); err != nil {
		t.Fatalf("handleDocument: %v", err)
	}
	if len(ctx.sentMsgs) != 1 || !strings.Contains(ctx.sentMsgs[0].(string), "20MB") {
		t.Errorf("sent %v, want the size limit named", ctx.sentMsgs)
	}
}
