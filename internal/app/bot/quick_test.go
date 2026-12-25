package bot

import (
	"context"
	"strings"
	"testing"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/trip"
)

func TestParseQuickExpense(t *testing.T) {
	tests := []struct {
		line   string
		want   quickExpense
		wantOK bool
	}{
		{line: "拉麵 1200", want: quickExpense{Name: "拉麵", Amount: 1200}, wantOK: true},
		{line: "1200 拉麵", want: quickExpense{Name: "拉麵", Amount: 1200}, wantOK: true},
		{line: "計程車 ¥2,300", want: quickExpense{Name: "計程車", Amount: 2300, Currency: domain.CurrencyJPY}, wantOK: true},
		{line: "珍奶 65元", want: quickExpense{Name: "珍奶", Amount: 65, Currency: domain.CurrencyTWD}, wantOK: true},
		{line: "伴手禮 NT$450", want: quickExpense{Name: "伴手禮", Amount: 450, Currency: domain.CurrencyTWD}, wantOK: true},
		{line: "Suica 加值 3000 yen", want: quickExpense{Name: "Suica 加值", Amount: 3000, Currency: domain.CurrencyJPY}, wantOK: true},
		{line: "711 85", want: quickExpense{Name: "711", Amount: 85}, wantOK: true},
		{line: "咖啡 12.6", want: quickExpense{Name: "咖啡", Amount: 13}, wantOK: true},
		{line: "1200", wantOK: false},
		{line: "今天好累", wantOK: false},
		{line: "拉麵 0", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.line, func(t *testing.T) {
			got, ok := parseQuickExpense(tt.line)
			if ok != tt.wantOK {
				t.Fatalf("parseQuickExpense(%q) ok = %v, want %v", tt.line, ok, tt.wantOK)
			}
			if ok && got != tt.want {
				t.Errorf("parseQuickExpense(%q) = %+v, want %+v", tt.line, got, tt.want)
			}
		})
	}
}

func TestHandleText_ALineBecomesACardThatFilesIt(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, nil)
	api := &spyBotAPI{}

	typeText(t, h, api, "拉麵 1200")

	if len(api.sent) != 1 || !strings.HasPrefix(api.sent[0].(string), "📝 拉麵") {
		t.Fatalf("sent %v, want the card for 拉麵", api.sent)
	}
	if strings.Contains(api.sent[0].(string), "讀不到收據日期") {
		t.Error("a typed line was described as an unreadable receipt")
	}
	id := onlyPendingReceipt(t, h)
	receiptTap(t, h, api, "receipt|single|"+id)

	if len(repo.createdExpenses) != 1 {
		t.Fatalf("filed %d expenses, want 1", len(repo.createdExpenses))
	}
	got := repo.createdExpenses[0]
	if got.Name != "拉麵" || got.Price != 1200 || got.Currency != testTrip.Currency || got.ReceiptURL != "" {
		t.Errorf("filed %+v, want 拉麵 1200 in the trip's currency with no receipt", got)
	}
	if repo.uploadCalls != 0 {
		t.Errorf("uploaded %d files for a typed line", repo.uploadCalls)
	}
}

func TestHandleText_GroupMessagesAreNotExpenses(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, nil)
	ctx := &spyContext{
		sender:  &tele.User{ID: testTelegramUserID},
		message: &tele.Message{Text: "晚餐 2400", Chat: &tele.Chat{Type: tele.ChatGroup}},
		bot:     &spyBotAPI{},
	}

	if err := h.handleText(ctx); err != nil {
		t.Fatalf("handleText: %v", err)
	}
	if len(ctx.sentMsgs) != 0 || h.receipts.Count(testTelegramUserID) != 0 {
		t.Errorf("a group message became a card: %v", ctx.sentMsgs)
	}
}

type yenTrip struct{}

func (yenTrip) ListTrips(context.Context) ([]domain.Trip, error) {
	return []domain.Trip{{ID: 9, Title: "關西", Currency: domain.CurrencyJPY}}, nil
}

func TestHandleText_ALineIsInTheTripsCurrencyUnlessItSaysAnother(t *testing.T) {
	for line, want := range map[string]domain.Currency{
		"拉麵 1200":     domain.CurrencyJPY,
		"拉麵 1200 TWD": domain.CurrencyTWD,
	} {
		repo := &spyAccountingRepo{}
		h := newTestHandler(repo, nil)
		h.tripService = trip.NewService(yenTrip{})
		api := &spyBotAPI{}

		typeText(t, h, api, line)
		receiptTap(t, h, api, receiptData("single", onlyPendingReceipt(t, h)))

		if len(repo.createdExpenses) != 1 || repo.createdExpenses[0].Currency != want {
			t.Errorf("%q filed %+v, want one expense in %s", line, repo.createdExpenses, want)
		}
	}
}

func TestHandleText_ALineLikeOneAlreadyFiledSaysSo(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, nil)
	today := h.userService.Today(testTelegramUserID, testTrip)
	repo.expenses = []domain.Expense{{Name: "松屋", Price: 1200, Currency: testTrip.Currency, ShoppedAt: today}}
	api := &spyBotAPI{}

	typeText(t, h, api, "拉麵 1200")

	if len(api.sent) != 1 || !strings.Contains(api.sent[0].(string), "已經有一筆一樣金額的「松屋」") {
		t.Errorf("sent %v, want the card to warn of 松屋", api.sent)
	}
}
