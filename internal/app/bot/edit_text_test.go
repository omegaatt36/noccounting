package bot

import (
	"fmt"
	"strings"
	"testing"

	"github.com/omegaatt36/noccounting/domain"
)

// editing starts /edit on a filed expense, with field as the one being changed
// or none chosen yet.
func editing(h *Handler, field string) *ConversationState {
	state := h.convManager.StartEditFlow(testTelegramUserID, testTrip, &domain.Expense{
		ID: "7", Name: "牛丼", Price: 480, Currency: domain.CurrencyTWD,
		Category: domain.CategoryFood, Method: domain.PaymentMethodCash,
	})
	if field != "" {
		state.EditField, state.Step = field, StepEditValue
	}
	return state
}

func TestHandleText_AnExpenseTypedWhileAButtonIsAwaitedGetsItsCard(t *testing.T) {
	for _, field := range []string{"", "category", "method"} {
		t.Run("field "+field, func(t *testing.T) {
			h := newTestHandler(&spyAccountingRepo{}, nil)
			state := editing(h, field)
			api := &spyBotAPI{}

			typeText(t, h, api, "拉麵 1200")

			if len(api.sent) != 1 || !strings.HasPrefix(api.sent[0].(string), "📝 拉麵") {
				t.Fatalf("sent %v, want the card for 拉麵", api.sent)
			}
			if h.convManager.GetState(testTelegramUserID) != state || state.EditingExpense.Name != "牛丼" {
				t.Error("the expense being edited was touched")
			}
		})
	}
}

func TestHandleText_ANameThatReadsAsAnExpenseIsAskedAbout(t *testing.T) {
	ask := func(t *testing.T) (*Handler, *spyAccountingRepo, *spyBotAPI) {
		repo := &spyAccountingRepo{}
		h := newTestHandler(repo, nil)
		editing(h, "name")
		api := &spyBotAPI{}
		ctx := typeText(t, h, api, "拉麵 1200")
		if len(repo.updatedExpenses) != 0 || !strings.Contains(fmt.Sprint(ctx.sentMsgs), "還是另一筆消費") {
			t.Fatalf("sent %v after %d updates, want the question and no update", ctx.sentMsgs, len(repo.updatedExpenses))
		}
		return h, repo, api
	}
	tap := func(t *testing.T, h *Handler, api *spyBotAPI, answer string) {
		ctx := newCallbackContext(api, "edit_field|"+answer)
		if err := h.handleCallback(ctx); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("the new name", func(t *testing.T) {
		h, repo, api := ask(t)
		tap(t, h, api, typedAsName)
		if len(repo.updatedExpenses) != 1 || repo.updatedExpenses[0].Name != "拉麵 1200" {
			t.Fatalf("updated %+v, want the expense renamed", repo.updatedExpenses)
		}
	})
	t.Run("another expense", func(t *testing.T) {
		h, repo, api := ask(t)
		tap(t, h, api, typedAsExpense)
		if len(repo.updatedExpenses) != 0 || h.receipts.Count(testTelegramUserID) != 1 {
			t.Fatalf("%d updates and %d cards, want only a card", len(repo.updatedExpenses), h.receipts.Count(testTelegramUserID))
		}
		tap(t, h, api, typedAsExpense)
		if h.receipts.Count(testTelegramUserID) != 1 {
			t.Error("a second tap made a second card")
		}
	})
}

func TestHandleText_APlainNameStillRenames(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, nil)
	editing(h, "name")
	typeText(t, h, &spyBotAPI{}, "松屋 午餐")
	if len(repo.updatedExpenses) != 1 || repo.updatedExpenses[0].Name != "松屋 午餐" {
		t.Fatalf("updated %+v, want the expense renamed", repo.updatedExpenses)
	}
}

func TestHandleText_AnExpenseTypedAsThePriceSaysHowToFileIt(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, nil)
	editing(h, "price")
	ctx := typeText(t, h, &spyBotAPI{}, "拉麵 1200")
	if len(repo.updatedExpenses) != 0 || !strings.Contains(fmt.Sprint(ctx.sentMsgs), "/cancel") {
		t.Fatalf("sent %v, want how to file it as another expense", ctx.sentMsgs)
	}
}
