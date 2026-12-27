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

const (
	splitLockedText   = "這筆是每個人各自的金額，金額請到 TREK 修改"
	severalPayersText = "這筆是多人一起付的，金額請到 TREK 修改"
)

// amountLock says why an expense's amount cannot be changed here, empty when it can.
func amountLock(e *domain.Expense) string {
	switch {
	case e.SplitLocked:
		return splitLockedText
	case e.SeveralPayers():
		return severalPayersText
	default:
		return ""
	}
}

func (h *Handler) handleEdit(c tele.Context) error {
	current, ok := h.currentTrip(c)
	if !ok {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	limit := 5
	expenses, err := h.expenseService.QueryExpensesWithFilter(ctx, current, expense.ExpenseFilter{Limit: &limit})
	if err != nil {
		slog.Error("Failed to query expenses for edit", "error", err)
		return c.Send("❌ 查詢失敗，連線資料庫錯誤，請稍後再試")
	}

	if len(expenses) == 0 {
		return c.Send("📬 目前沒有消費記錄可編輯")
	}

	keyboard := &tele.ReplyMarkup{}
	var rows []tele.Row

	for _, exp := range expenses {
		label := truncate(fmt.Sprintf("%s %s (%s)", exp.Name, format.Money(exp.Currency, exp.PriceDecimal()), format.CategoryLabel(exp.Category)), 36)
		btn := keyboard.Data(label, "edit_select", exp.ID)
		rows = append(rows, keyboard.Row(btn))
	}

	rows = append(rows, keyboard.Row(keyboard.Data("❌ 取消", "edit_select", "cancel")))
	keyboard.Inline(rows...)

	return c.Send(fmt.Sprintf("📝 請選擇要編輯的消費記錄：\n%s", tripLine(current)), keyboard)
}

func (h *Handler) handleEditSelectCallback(c tele.Context, data string) error {
	parts := strings.Split(data, "|")
	if len(parts) < 2 {
		return c.Respond(&tele.CallbackResponse{Text: "無效的選擇"})
	}

	expenseID := parts[1]

	if expenseID == "cancel" {
		h.convManager.ClearState(c.Sender().ID)
		_ = c.Respond(&tele.CallbackResponse{Text: "已取消"})
		return c.Send("❌ 已取消編輯")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	current, err := h.tripService.Current(ctx, c.Sender().ID)
	if err != nil {
		return c.Respond(&tele.CallbackResponse{Text: "讀取旅行失敗"})
	}

	// Looked up by id rather than among the latest few, since a receipt card can
	// name an expense filed under an earlier day.
	targetExpense, err := h.expenseService.GetExpense(ctx, current, expenseID)
	if errors.Is(err, domain.ErrExpenseNotFound) {
		return c.Respond(&tele.CallbackResponse{Text: "找不到該消費記錄"})
	}
	if err != nil {
		return c.Respond(&tele.CallbackResponse{Text: "查詢失敗"})
	}

	h.convManager.StartEditFlow(c.Sender().ID, current, targetExpense)

	_ = c.Respond(&tele.CallbackResponse{Text: "已選擇"})

	keyboard := &tele.ReplyMarkup{}
	first := keyboard.Row(keyboard.Data("📝 名稱", "edit_field", "name"))
	locked := ""
	if lock := amountLock(targetExpense); lock != "" {
		locked = "\n\n🔒 " + lock
	} else {
		first = append(first, keyboard.Data("💰 金額", "edit_field", "price"))
	}
	keyboard.Inline(
		first,
		keyboard.Row(
			keyboard.Data("📂 分類", "edit_field", "category"),
			keyboard.Data("💳 付款方式", "edit_field", "method"),
		),
		keyboard.Row(
			keyboard.Data("🗑️ 刪除此筆", "edit_field", "delete"),
			keyboard.Data("❌ 取消", "edit_field", "cancel"),
		),
	)

	exp := targetExpense
	msg := fmt.Sprintf(`📋 編輯消費記錄
%s

📝 名稱: %s
💰 金額: %s%s
📂 分類: %s
💳 付款: %s
📅 日期: %s%s

請選擇要修改的欄位：`, tripLine(current), exp.Name, format.Money(exp.Currency, exp.PriceDecimal()), convertedSuffix(current, exp),
		format.Category(exp.Category), format.PaymentLabel(exp.Method), exp.ShoppedAt.Format("2006/01/02"), locked)

	return c.Send(msg, keyboard)
}

func (h *Handler) handleEditFieldCallback(c tele.Context, state *ConversationState, data string) error {
	parts := strings.Split(data, "|")
	if len(parts) < 2 {
		return c.Respond(&tele.CallbackResponse{Text: "無效的選擇"})
	}

	field := parts[1]

	if field == "cancel" {
		h.convManager.ClearState(c.Sender().ID)
		_ = c.Respond(&tele.CallbackResponse{Text: "已取消"})
		return c.Send("❌ 已取消編輯")
	}

	if field == typedAsName || field == typedAsExpense {
		return h.settleTypedName(c, state, field)
	}

	if field == "delete" {
		return h.confirmEditDelete(c, state)
	}

	if field == "delete_confirm" {
		return h.handleEditDelete(c)
	}

	if state == nil || state.EditingExpense == nil {
		return c.Respond(&tele.CallbackResponse{Text: "會話已過期，請重新開始"})
	}

	if lock := amountLock(state.EditingExpense); field == "price" && lock != "" {
		return c.Respond(&tele.CallbackResponse{Text: lock})
	}

	state.EditField = field
	state.Step = StepEditValue

	_ = c.Respond(&tele.CallbackResponse{Text: "已選擇"})

	switch field {
	case "name":
		return c.Send("請輸入新的名稱：")
	case "price":
		return c.Send("請輸入新的金額（正整數）：")
	case "category":
		return c.Send("請選擇新的分類：", makeCategoryKeyboard("edit_cat"))
	case "method":
		return c.Send("請選擇新的付款方式：", makePaymentMethodKeyboard("edit_method"))
	}

	return nil
}

func (h *Handler) handleEditValue(c tele.Context, state *ConversationState, text string) error {
	if state == nil || state.EditingExpense == nil {
		return c.Send("❌ 會話已過期，請使用 /edit 重新開始")
	}

	exp := state.EditingExpense
	_, isExpense := parseQuickExpense(text)

	switch state.EditField {
	case "name":
		if isExpense {
			return h.askTypedName(c, state, text)
		}
		exp.Name = text
	case "price":
		price, ok := parseAmount(text)
		if !ok {
			if isExpense {
				return c.Send("❌ 這看起來是另一筆消費。要改金額，請只打金額；要另記一筆，請先傳 /cancel")
			}
			return c.Send("❌ 金額格式錯誤，請輸入大於 0 的金額：")
		}
		exp.Price = price
	default:
		// A category or a payment method is picked with a button.
		return h.handleQuickExpense(c, text)
	}

	return h.saveEdit(c, state, "更新失敗")
}

// The answers to askTypedName.
const (
	typedAsName    = "typed_name"
	typedAsExpense = "typed_expense"
)

// askTypedName asks what a line such as "拉麵 1200" is, typed where a new name
// was asked for: "7-11 2 號店" is a name too, so neither reading is safe to assume.
func (h *Handler) askTypedName(c tele.Context, state *ConversationState, text string) error {
	state.TypedName = text
	keyboard := &tele.ReplyMarkup{}
	keyboard.Inline(
		keyboard.Row(keyboard.Data("📝 改成這個名稱", "edit_field", typedAsName)),
		keyboard.Row(keyboard.Data("➕ 另外記一筆", "edit_field", typedAsExpense)),
	)
	return c.Send(fmt.Sprintf("「%s」是「%s」的新名稱，還是另一筆消費？", text, state.EditingExpense.Name), keyboard)
}

func (h *Handler) settleTypedName(c tele.Context, state *ConversationState, answer string) error {
	if state == nil || state.EditingExpense == nil || state.TypedName == "" {
		return c.Respond(&tele.CallbackResponse{Text: "會話已過期，請重新開始"})
	}
	text := state.TypedName
	state.TypedName = ""

	if answer == typedAsExpense {
		h.convManager.ClearState(c.Sender().ID)
		_ = c.Respond(&tele.CallbackResponse{})
		return h.showQuickExpense(c, text)
	}
	state.EditingExpense.Name = text
	return h.saveEdit(c, state, "更新失敗")
}

func (h *Handler) saveEdit(c tele.Context, state *ConversationState, failure string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	exp := state.EditingExpense
	if err := h.expenseService.UpdateExpense(ctx, state.Trip, exp); err != nil {
		if errors.Is(err, domain.ErrUnsupportedSplit) {
			return c.Send(splitLockedText)
		}
		if errors.Is(err, domain.ErrSeveralPayers) {
			return c.Send(severalPayersText)
		}
		slog.Error("Failed to update expense", "error", err)
		if c.Callback() != nil {
			_ = c.Respond(&tele.CallbackResponse{Text: failure})
		}
		return c.Send(writeFailure(err, "❌ 更新失敗，請稍後再試"))
	}

	h.convManager.ClearState(c.Sender().ID)
	if c.Callback() != nil {
		_ = c.Respond(&tele.CallbackResponse{Text: "已更新"})
	}

	return c.Send(expenseCard("✅ 已更新消費記錄", state.Trip, exp))
}

// confirmEditDelete asks again: TREK deletes for good, and the delete button sits next to cancel.
func (h *Handler) confirmEditDelete(c tele.Context, state *ConversationState) error {
	if state == nil || state.EditingExpense == nil {
		return c.Respond(&tele.CallbackResponse{Text: "會話已過期"})
	}
	exp := state.EditingExpense

	keyboard := &tele.ReplyMarkup{}
	keyboard.Inline(keyboard.Row(
		keyboard.Data("🗑️ 確定刪除", "edit_field", "delete_confirm"),
		keyboard.Data("↩️ 不刪除", "edit_field", "cancel"),
	))

	_ = c.Respond(&tele.CallbackResponse{})
	return c.Send(fmt.Sprintf("⚠️ 確定要刪除這筆消費嗎？此動作無法復原\n\n%s %s", exp.Name, format.Money(exp.Currency, exp.PriceDecimal())), keyboard)
}

func (h *Handler) handleEditDelete(c tele.Context) error {
	userID := c.Sender().ID
	state := h.convManager.Take(userID, func(s *ConversationState) bool { return s.EditingExpense != nil })
	if state == nil {
		return c.Respond(&tele.CallbackResponse{Text: "會話已過期"})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	exp := state.EditingExpense
	if err := h.expenseService.DeleteExpense(ctx, state.Trip, exp.ID); err != nil {
		slog.Error("Failed to delete expense", "error", err)
		h.convManager.SetState(userID, state)
		_ = c.Respond(&tele.CallbackResponse{Text: "刪除失敗"})
		return c.Send("❌ 刪除失敗，請稍後再試")
	}

	_ = c.Respond(&tele.CallbackResponse{Text: "已刪除"})

	return c.Send(fmt.Sprintf("✅ 已刪除消費記錄：%s %s", exp.Name, format.Money(exp.Currency, exp.PriceDecimal())))
}

func (h *Handler) handleEditCategory(c tele.Context, state *ConversationState, value string) error {
	if state == nil || state.EditingExpense == nil {
		return c.Respond(&tele.CallbackResponse{Text: "會話已過期"})
	}

	category := domain.Category(value)
	if !category.IsValid() {
		return c.Respond(&tele.CallbackResponse{Text: "無效的分類"})
	}

	state.EditingExpense.Category = category
	return h.saveEdit(c, state, "更新失敗")
}

func (h *Handler) handleEditMethod(c tele.Context, state *ConversationState, value string) error {
	if state == nil || state.EditingExpense == nil {
		return c.Respond(&tele.CallbackResponse{Text: "會話已過期"})
	}

	method := domain.PaymentMethod(value)
	if !method.IsValid() {
		return c.Respond(&tele.CallbackResponse{Text: "無效的付款方式"})
	}

	state.EditingExpense.Method = method
	return h.saveEdit(c, state, "更新失敗")
}

func makeCategoryKeyboard(actionPrefix string) *tele.ReplyMarkup {
	keyboard := &tele.ReplyMarkup{}
	categories := domain.CategoryValues()
	var rows []tele.Row
	var currentRow []tele.Btn

	for i, cat := range categories {
		btn := keyboard.Data(
			format.Category(cat),
			actionPrefix,
			string(cat),
		)
		currentRow = append(currentRow, btn)

		if len(currentRow) == 3 || i == len(categories)-1 {
			rows = append(rows, keyboard.Row(currentRow...))
			currentRow = []tele.Btn{}
		}
	}
	keyboard.Inline(rows...)
	return keyboard
}

func makePaymentMethodKeyboard(actionPrefix string) *tele.ReplyMarkup {
	keyboard := &tele.ReplyMarkup{}
	methods := domain.PaymentMethodValues()
	var rows []tele.Row
	var currentRow []tele.Btn

	for i, method := range methods {
		btn := keyboard.Data(
			format.PaymentEmoji(method)+" "+format.PaymentLabel(method),
			actionPrefix,
			string(method),
		)
		currentRow = append(currentRow, btn)

		if len(currentRow) == 2 || i == len(methods)-1 {
			rows = append(rows, keyboard.Row(currentRow...))
			currentRow = []tele.Btn{}
		}
	}
	keyboard.Inline(rows...)
	return keyboard
}
