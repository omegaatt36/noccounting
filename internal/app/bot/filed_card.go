package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/app/format"
	"github.com/omegaatt36/noccounting/internal/service/expense"
)

// filedReceipt is nil when TREK named no expense, which leaves nothing for the buttons to act on.
func filedReceipt(trip domain.Trip, currency domain.Currency, result expense.ReceiptResult) *FiledReceipt {
	if len(result.ExpenseIDs) != len(result.Filed) {
		return nil
	}
	filed := &FiledReceipt{Trip: trip, PhotoID: result.ReceiptURL}
	for i, item := range result.Filed {
		if result.ExpenseIDs[i] == "" {
			return nil
		}
		filed.Expenses = append(filed.Expenses, domain.Expense{
			ID:       result.ExpenseIDs[i],
			Name:     item.Name,
			Price:    uint64(item.Price),
			Currency: currency,
		})
	}
	if len(filed.Expenses) == 0 {
		return nil
	}
	return filed
}

// filedKeyboard edits a single expense straight away; a split one first asks which line.
func filedKeyboard(id string, filed *FiledReceipt) *tele.ReplyMarkup {
	keyboard := &tele.ReplyMarkup{}
	edit := keyboard.Data("✏️ 編輯", "filed", "edit", id)
	if len(filed.Expenses) == 1 {
		edit = keyboard.Data("✏️ 編輯", "edit_select", filed.Expenses[0].ID)
	}
	keyboard.Inline(keyboard.Row(edit, keyboard.Data("↩️ 撤銷", "filed", "undo", id)))
	return keyboard
}

// withNote keeps the card's text and adds what happened under it; with no card the note stands alone.
func withNote(card *tele.Message, note string) string {
	if card == nil || card.Text == "" {
		return note
	}
	return card.Text + "\n\n" + note
}

// handleFiledCallback acts on a filed receipt's card. Undo asks once more, because
// TREK deletes for good and the receipt photo would have to be sent again.
func (h *Handler) handleFiledCallback(c tele.Context, data string) error {
	parts := strings.Split(data, "|")
	if len(parts) < 3 {
		return c.Respond(&tele.CallbackResponse{Text: "無效的選擇"})
	}
	action, id := parts[1], parts[2]
	userID := c.Sender().ID
	card := c.Message()

	expired := func() error {
		// A second tap on undo while the first is running, or after it, finds
		// the receipt taken; it says so and leaves the card to the first tap.
		if h.filed.Undone(userID, id) {
			return c.Respond(&tele.CallbackResponse{Text: "這張已經撤銷了"})
		}
		_ = c.Respond(&tele.CallbackResponse{Text: "已超過可撤銷的時間，請用 /edit"})
		if card != nil {
			_, _ = c.Bot().Edit(card, card.Text)
		}
		return nil
	}

	switch action {
	case "edit":
		filed := h.filed.Get(userID, id)
		if filed == nil {
			return expired()
		}
		keyboard := &tele.ReplyMarkup{}
		rows := make([]tele.Row, 0, len(filed.Expenses))
		for _, exp := range filed.Expenses {
			label := truncate(fmt.Sprintf("%s %s", exp.Name, format.Money(exp.Currency, exp.PriceDecimal())), 36)
			rows = append(rows, keyboard.Row(keyboard.Data(label, "edit_select", exp.ID)))
		}
		keyboard.Inline(rows...)
		_ = c.Respond(&tele.CallbackResponse{})
		return c.Send("📝 要編輯哪一筆？", keyboard)

	case "undo":
		filed := h.filed.Get(userID, id)
		if filed == nil {
			return expired()
		}
		keyboard := &tele.ReplyMarkup{}
		keyboard.Inline(keyboard.Row(
			keyboard.Data(fmt.Sprintf("🗑️ 確定撤銷 %d 筆", len(filed.Expenses)), "filed", "undo_confirm", id),
			keyboard.Data("↩️ 保留", "filed", "keep", id),
		))
		_ = c.Respond(&tele.CallbackResponse{})
		if card == nil {
			return nil
		}
		return show(c, card, card.Text, keyboard)

	case "keep":
		filed := h.filed.Get(userID, id)
		if filed == nil {
			return expired()
		}
		_ = c.Respond(&tele.CallbackResponse{Text: "已保留"})
		if card == nil {
			return nil
		}
		return show(c, card, card.Text, filedKeyboard(id, filed))

	case "undo_confirm":
		filed := h.filed.Take(userID, id)
		if filed == nil {
			return expired()
		}
		return h.undoFiled(c, id, filed)
	}

	return c.Respond(&tele.CallbackResponse{Text: "未知操作"})
}

func (h *Handler) undoFiled(c tele.Context, id string, filed *FiledReceipt) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	card := c.Message()
	var kept []domain.Expense
	for _, exp := range filed.Expenses {
		err := h.expenseService.DeleteExpense(ctx, filed.Trip, exp.ID)
		// One deleted since, with /edit or in TREK, is as undone as it gets.
		if err != nil && !errors.Is(err, domain.ErrExpenseNotFound) {
			slog.Error("Failed to undo a filed receipt line", "error", err, "expense_id", exp.ID)
			kept = append(kept, exp)
		}
	}

	if len(kept) == 0 {
		_ = c.Respond(&tele.CallbackResponse{Text: "已撤銷"})
		note := fmt.Sprintf("↩️ 已撤銷，刪除了 %d 筆", len(filed.Expenses)) + h.trashPhoto(ctx, filed.Trip, filed.PhotoID)
		h.filed.Undid(c.Sender().ID, id)
		return show(c, card, withNote(card, note))
	}

	// What could not be deleted stays undoable from the same card.
	remaining := &FiledReceipt{Trip: filed.Trip, Expenses: kept, PhotoID: filed.PhotoID, FiledAt: filed.FiledAt}
	h.filed.Restore(c.Sender().ID, id, remaining)

	var sb strings.Builder
	fmt.Fprintf(&sb, "❌ 有 %d 筆沒刪掉，可以再按一次撤銷：", len(kept))
	for _, exp := range kept {
		fmt.Fprintf(&sb, "\n• %s %s", exp.Name, format.Money(exp.Currency, exp.PriceDecimal()))
	}
	_ = c.Respond(&tele.CallbackResponse{Text: "撤銷失敗"})
	return show(c, card, withNote(card, sb.String()), filedKeyboard(id, remaining))
}

// trashPhoto moves the uploaded photo of a receipt just undone or cancelled to
// TREK's trash and says so for the card; it does nothing for one that was never
// uploaded. The receipt is gone either way, so a photo that stays is only worth
// a line.
func (h *Handler) trashPhoto(ctx context.Context, trip domain.Trip, photoID string) string {
	if photoID == "" {
		return ""
	}
	trashed, err := h.expenseService.TrashReceipt(ctx, trip, photoID)
	switch {
	case err != nil:
		slog.WarnContext(ctx, "Failed to trash a receipt photo", "error", err, "file_id", photoID)
		return "\n⚠️ 收據照片沒刪掉，還留在 TREK 的檔案裡"
	case !trashed:
		return "\n收據照片還有其他消費在用，所以留著"
	}
	return "\n收據照片已移到 TREK 的垃圾桶"
}
