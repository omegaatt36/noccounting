package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/app/format"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/util/idempotency"
)

// renderReceiptMessage draws the receipt's card; waiting counts the person's
// receipts waiting now, this one included, and two or more offer 全部整筆記.
func (h *Handler) renderReceiptMessage(receipt *PendingReceipt, waiting int) (string, *tele.ReplyMarkup) {
	current, analysis, day := receipt.Trip, receipt.Analysis, receipt.Day
	button := func(label, action string) tele.Btn {
		return (&tele.ReplyMarkup{}).Data(label, "receipt", action, receipt.ID)
	}

	icon := "📸"
	if receipt.PhotoBytes == 0 {
		icon = "📝"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s %s\n%s\n\n", icon, analysis.Summary, tripLine(current))
	for i, item := range analysis.Items {
		fmt.Fprintf(&sb, "%d. %s %s %s\n",
			i+1, format.CategoryEmoji(item.Category), format.ReceiptName(item), format.Money(analysis.Currency, decimal.NewFromInt(item.Price)))
	}
	fmt.Fprintf(&sb, "\n💰 合計: %s\n", format.Money(analysis.Currency, decimal.NewFromUint64(analysis.Total)))
	fmt.Fprintf(&sb, "📂 分類: %s\n", format.Category(analysis.Category))
	fmt.Fprintf(&sb, "💳 付款方式: %s\n", format.PaymentLabel(analysis.PaymentMethod))
	dayNote := format.ReceiptDayNote(analysis, day)
	if dayNote != "" {
		dayNote = "（" + dayNote + "）"
	}
	if receipt.DayChosen {
		dayNote = ""
	}
	fmt.Fprintf(&sb, "📅 日期: %s%s\n", day.Format("2006/01/02"), dayNote)
	if receipt.FitsTrip != "" && !receipt.DayChosen {
		fmt.Fprintf(&sb, "🧳 這天在「%s」的旅程裡，可以按「換旅行」\n", receipt.FitsTrip)
	}
	if receipt.Duplicate != "" {
		fmt.Fprintf(&sb, "\n%s\n", receipt.Duplicate)
	}

	keyboard := &tele.ReplyMarkup{}
	lastRow := keyboard.Row(button("❌ 取消", "cancel"))
	if receipt.CanMove {
		lastRow = keyboard.Row(button("🧳 換旅行", "trip"), button("❌ 取消", "cancel"))
	}
	editRows := []tele.Row{
		keyboard.Row(button("📝 名稱", "name"), button("💰 合計", "total")),
		keyboard.Row(button("📂 分類", "category"), button("📅 日期", "date")),
	}
	if analysis.Total == 0 {
		sb.WriteString("\n⚠️ 讀不到合計，請按「💰 合計」輸入")
		keyboard.Inline(append(editRows, lastRow)...)
		return sb.String(), keyboard
	}

	actions := []tele.Btn{button("📦 整筆記", "single")}
	switch {
	case analysis.ItemsExceedTotal():
		fmt.Fprintf(&sb, "\n⚠️ 品項加總 %s 比合計多，可能有折扣沒算進去，只能整筆記\n",
			format.Money(analysis.Currency, decimal.NewFromUint64(analysis.ItemsTotal())))
	case analysis.ItemsTotal() > 0:
		actions = append(actions, button("📋 拆開記", "split"))
	}
	btnToggleMethod := button("💳 切換付款方式 ("+format.PaymentLabel(analysis.PaymentMethod)+")", "toggle_method")
	rows := []tele.Row{keyboard.Row(actions...)}
	if waiting > 1 {
		rows = append(rows, keyboard.Row(button("🗂 全部整筆記", "all")))
	}
	rows = append(rows, editRows...)
	rows = append(rows, keyboard.Row(btnToggleMethod), lastRow)
	keyboard.Inline(rows...)
	return sb.String(), keyboard
}

// receiptCategoryKeyboard picks the receipt's category in place of its buttons; 返回 brings them back unchanged.
func receiptCategoryKeyboard(id string) *tele.ReplyMarkup {
	keyboard := &tele.ReplyMarkup{}
	var rows []tele.Row
	var row []tele.Btn
	for _, cat := range domain.CategoryValues() {
		row = append(row, keyboard.Data(format.Category(cat), "receipt", "cat", id, string(cat)))
		if len(row) == 3 {
			rows = append(rows, keyboard.Row(row...))
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, keyboard.Row(row...))
	}
	rows = append(rows, keyboard.Row(keyboard.Data("↩️ 返回", "receipt", "back", id)))
	keyboard.Inline(rows...)
	return keyboard
}

// receiptPrompts are what a typed receipt field asks for.
var receiptPrompts = map[string]string{
	"name":  "請輸入這張收據的名稱：",
	"total": "請輸入合計金額（正整數）：",
	"date":  "請輸入日期，例如 2026/12/20、12/20 或「昨天」：",
}

// handleReceiptValue applies a typed name, total or day to the pending receipt and redraws its card.
func (h *Handler) handleReceiptValue(c tele.Context, state *ConversationState, text string) error {
	userID := c.Sender().ID
	field := state.EditField
	var problem string
	found := h.receipts.Update(userID, state.ReceiptID, func(r *PendingReceipt) {
		switch field {
		case "name":
			if text == "" {
				problem = "❌ 名稱不能是空的，請重新輸入："
				return
			}
			r.Analysis.Summary = text
		case "total":
			// "¥1,200" and "1200円" are a total too; the card keeps its own currency.
			amount, _, ok := parseAmountWord(text)
			if !ok {
				problem = "❌ 金額格式錯誤，請輸入大於 0 的金額，或傳 /cancel 不改了："
				if _, isExpense := parseQuickExpense(text); isExpense {
					problem = "❌ 這看起來是另一筆消費。要改這張收據的合計，請只打金額；要另記一筆，請先傳 /cancel"
				}
				return
			}
			r.Analysis.Total = amount
		case "date":
			today := h.userService.Today(userID, r.Trip)
			day, err := parseDay(text, today)
			if err != nil {
				problem = "❌ " + err.Error() + "，請重新輸入："
				return
			}
			r.Day, r.DayChosen = day, true
		}
	})
	if !found {
		h.convManager.ClearState(userID)
		return c.Send("❌ 這張收據已過期，請重新傳照片")
	}
	if problem != "" {
		return c.Send(problem)
	}

	h.convManager.ClearState(userID)
	if field == "total" || field == "date" {
		h.recheckDuplicate(userID, state.ReceiptID)
	}
	msg, keyboard, _ := h.renderPending(userID, state.ReceiptID, nil)
	return show(c, state.ReceiptCard, msg, keyboard)
}

// parseAmount reads a positive whole amount, rounding a typed decimal.
func parseAmount(text string) (uint64, bool) {
	amount, err := decimal.NewFromString(strings.ReplaceAll(strings.TrimSpace(text), ",", ""))
	if err != nil {
		return 0, false
	}
	rounded := amount.Round(0)
	if !rounded.IsPositive() || !rounded.BigInt().IsUint64() {
		return 0, false
	}
	return rounded.BigInt().Uint64(), true
}

// parseDay reads a day as the person would type it. A day without a year is
// this year's, and a day after today is refused: a receipt is never from the future.
func parseDay(text string, today time.Time) (time.Time, error) {
	text = strings.TrimSpace(text)
	switch text {
	case "今天":
		return today, nil
	case "昨天":
		return today.AddDate(0, 0, -1), nil
	case "前天":
		return today.AddDate(0, 0, -2), nil
	}

	normalized := strings.NewReplacer("-", "/", ".", "/").Replace(text)
	var day time.Time
	var err error
	if strings.Count(normalized, "/") == 1 {
		day, err = time.Parse("2006/1/2", fmt.Sprintf("%d/%s", today.Year(), normalized))
	} else {
		day, err = time.Parse("2006/1/2", normalized)
	}
	if err != nil {
		return time.Time{}, errors.New("看不懂這個日期")
	}
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, today.Location())
	if day.After(today) {
		return time.Time{}, errors.New("日期不能晚於今天")
	}
	return day, nil
}

// handleReceiptCallback acts on the receipt its button names, so the buttons under
// one photo never act on another; a button from before receipts had ids names
// none and finds the receipt gone.
func (h *Handler) handleReceiptCallback(c tele.Context, data string) error {
	parts := strings.Split(data, "|")
	if len(parts) < 3 {
		return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期，請重新傳照片"})
	}
	action, id := parts[1], parts[2]
	userID := c.Sender().ID

	switch action {
	case "name", "total", "date":
		if !h.receipts.Update(userID, id, func(*PendingReceipt) {}) {
			return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期"})
		}
		h.convManager.SetState(userID, &ConversationState{
			Step:        StepReceiptValue,
			StartedAt:   time.Now(),
			EditField:   action,
			ReceiptID:   id,
			ReceiptCard: c.Message(),
		})
		_ = c.Respond(&tele.CallbackResponse{})
		return c.Send(receiptPrompts[action])

	case "category", "back", "cat":
		msg, keyboard, ok := h.renderPending(userID, id, func(r *PendingReceipt) {
			if action == "cat" && len(parts) > 3 {
				if category := domain.Category(parts[3]); category.IsValid() {
					r.Analysis.Category = category
				}
			}
		})
		if !ok {
			return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期"})
		}
		_ = c.Respond(&tele.CallbackResponse{})
		if action == "category" {
			keyboard = receiptCategoryKeyboard(id)
		}
		return show(c, c.Message(), msg, keyboard)

	case "trip":
		return h.offerTrips(c, id)

	case "move":
		return h.moveReceipt(c, id, parts[3:])

	case "cancel":
		receipt := h.receipts.Take(userID, id)
		if receipt == nil {
			return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期"})
		}
		h.receipts.Settle(id)
		h.dropReceiptPrompt(userID, id)
		_ = c.Respond(&tele.CallbackResponse{Text: "已取消"})
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// A filing that failed may have uploaded the photo already.
		note := "❌ 已取消這張收據" + h.trashPhoto(ctx, receipt.Trip, receipt.ReceiptURL)
		return show(c, c.Message(), withNote(c.Message(), note))

	case "toggle_method":
		var method domain.PaymentMethod
		msg, keyboard, ok := h.renderPending(userID, id, func(r *PendingReceipt) {
			r.Analysis.PaymentMethod = nextPaymentMethod(r.Analysis.PaymentMethod)
			method = r.Analysis.PaymentMethod
		})
		if !ok {
			return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期"})
		}
		_ = c.Respond(&tele.CallbackResponse{Text: "付款方式切換為: " + format.PaymentLabel(method)})
		return show(c, c.Message(), msg, keyboard)

	case "single", "split":
		// A second tap on the same button finds the receipt already taken, so it
		// cannot file it twice.
		receipt := h.receipts.Take(userID, id)
		if receipt == nil {
			return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期"})
		}
		h.dropReceiptPrompt(userID, id)
		return h.fileReceipt(c, receipt, action == "split")

	case "reread":
		return h.rereadReceipt(c, id)

	case "all":
		return h.fileBatch(c)
	}

	return c.Respond(&tele.CallbackResponse{Text: "未知操作"})
}

// dropReceiptPrompt ends a typed-value prompt for a receipt that was just
// cancelled or filed, so the next line the person types is read as itself and
// not as a value for a card that is gone. A prompt for another card stays.
func (h *Handler) dropReceiptPrompt(userID int64, id string) {
	h.convManager.Take(userID, func(state *ConversationState) bool {
		return state.Step == StepReceiptValue && state.ReceiptID == id
	})
}

func nextPaymentMethod(current domain.PaymentMethod) domain.PaymentMethod {
	switch current {
	case domain.PaymentMethodCash:
		return domain.PaymentMethodCreditCard
	case domain.PaymentMethodCreditCard:
		return domain.PaymentMethodIcCard
	case domain.PaymentMethodIcCard:
		return domain.PaymentMethodEPay
	case domain.PaymentMethodEPay:
		return domain.PaymentMethodCash
	}
	return domain.PaymentMethodCash
}

// fileReceipt turns the receipt's card into what was filed, with buttons to edit
// or undo it, so the outcome sits where the choice was made.
func (h *Handler) fileReceipt(c tele.Context, receipt *PendingReceipt, split bool) error {
	card := c.Message()
	msg, keyboard, err := h.fileOnCard(c.Sender().ID, receipt, split)
	if err != nil {
		_ = c.Respond(&tele.CallbackResponse{Text: "新增失敗"})
		return show(c, card, msg, keyboard)
	}
	_ = c.Respond(&tele.CallbackResponse{Text: "新增成功！"})
	return show(c, card, msg, keyboard)
}

// fileOnCard files the receipt and returns what its card becomes: the filed
// expense with its buttons, or, with the error, the same card with why it
// failed, its buttons ready to file it again.
func (h *Handler) fileOnCard(telegramUserID int64, receipt *PendingReceipt, split bool) (string, *tele.ReplyMarkup, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	u, err := h.userService.GetUser(domain.GetUserRequest{
		TelegramID: &telegramUserID,
	})
	if err != nil {
		msg, keyboard := h.keepUnfiled(telegramUserID, receipt, "❌ 無法取得用戶資訊")
		return msg, keyboard, err
	}

	analysis := receipt.Analysis
	day := receipt.Day
	if day.IsZero() {
		day = h.userService.Today(telegramUserID, receipt.Trip)
	}
	// A filing whose answer was lost may have gone through; under the same key
	// TREK answers the next try with it instead of filing the receipt twice.
	ctx = idempotency.WithKey(ctx, filingKey(receipt, day, split))
	if receipt.Tried {
		ctx = idempotency.WithRetry(ctx)
	}
	image, err := h.receipts.Photo(receipt)
	photoLost := err != nil
	if photoLost {
		slog.Error("Failed to read a waiting receipt's photo; filing without it", "error", err, "receipt_id", receipt.ID)
	}
	result, err := h.expenseService.CreateFromAnalysis(ctx, receipt.Trip, expense.ReceiptRequest{
		Analysis:   receiptCommand(analysis),
		Image:      image,
		ReceiptURL: receipt.ReceiptURL,
		Uploaded:   func(fileID string) { h.receipts.Uploaded(telegramUserID, receipt, fileID) },
		PaidByID:   u.BackendUserID,
		ShoppedAt:  day,
		SplitItems: split,
	})
	if err != nil {
		slog.Error("Failed to create expense from receipt", "error", err, "split", split)
		receipt.ReceiptURL = result.ReceiptURL
		msg, keyboard := h.keepUnfiled(telegramUserID, receipt, writeFailure(err, "❌ 新增失敗，這張收據還在，請稍後再按一次"))
		return msg, keyboard, err
	}

	var msg string
	if split {
		msg = splitReceiptMessage(receipt.Trip, analysis, result)
	} else {
		msg = expenseCard("✅ 已新增消費記錄", receipt.Trip, &domain.Expense{
			Name:     analysis.Summary,
			Price:    analysis.Total,
			Currency: analysis.Currency,
			Category: analysis.Category,
			Method:   analysis.PaymentMethod,
		})
	}
	if result.ReceiptMissing {
		msg += "\n\n⚠️ 收據圖片上傳失敗，沒有附在消費上"
	}
	if photoLost && result.ReceiptURL == "" {
		msg += "\n\n⚠️ 收據圖片讀不到了，沒有附在消費上"
	}

	// Kept as filed before it is let go as waiting, so a restart in between finds one of the two.
	defer h.receipts.Settle(receipt.ID)
	filed := filedReceipt(receipt.Trip, analysis.Currency, result)
	if filed == nil {
		return msg, nil, nil
	}
	h.filed.Put(telegramUserID, receipt.ID, filed)
	return msg, filedKeyboard(receipt.ID, filed), nil
}

// keepUnfiled puts a receipt that could not be filed back among the waiting
// ones and draws its card with why. Filed under the same day and total already,
// as when only the answer was lost, the card warns of that too.
func (h *Handler) keepUnfiled(userID int64, receipt *PendingReceipt, why string) (string, *tele.ReplyMarkup) {
	receipt.Tried = true
	h.receipts.Restore(userID, receipt)
	h.recheckDuplicate(userID, receipt.ID)
	msg, keyboard, _ := h.renderPending(userID, receipt.ID, nil)
	return strings.TrimRight(msg, "\n") + "\n\n" + why, keyboard
}

// filingKey names one way of filing a receipt: the same card filed the same way
// again is the same write, also after a restart into another version, and one
// changed in between is another.
func filingKey(receipt *PendingReceipt, day time.Time, split bool) string {
	content, err := json.Marshal(struct {
		Trip     int64
		Day      string
		Split    bool
		Analysis analysisRecord
	}{receipt.Trip.ID, day.Format(time.DateOnly), split, newAnalysisRecord(receipt.Analysis)})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(content)
	return "receipt-" + receipt.ID + "-" + hex.EncodeToString(sum[:8])
}

// fileBatch files whole every waiting receipt that needs no look, each on its
// own card, one after another so TREK sees no burst. A receipt with no total or
// a duplicate warning stays for the person to file by hand.
func (h *Handler) fileBatch(c tele.Context) error {
	userID := c.Sender().ID
	receipts, left := h.receipts.TakeBatch(userID)
	if len(receipts) == 0 {
		return c.Respond(&tele.CallbackResponse{Text: "沒有可以直接記的收據，請一張張確認"})
	}
	// Telegram wants the tap answered within seconds; ten receipts take longer.
	_ = c.Respond(&tele.CallbackResponse{Text: fmt.Sprintf("正在記下 %d 張…", len(receipts))})

	var failed int
	for _, receipt := range receipts {
		h.dropReceiptPrompt(userID, receipt.ID)
		msg, keyboard, err := h.fileOnCard(userID, receipt, false)
		if err != nil {
			failed++
		}
		var opts []any
		if keyboard != nil {
			opts = append(opts, keyboard)
		}
		if showErr := show(c, receipt.Card, msg, opts...); showErr != nil {
			slog.Warn("Failed to show a filed receipt", "error", showErr)
		}
	}

	var notes []string
	if failed > 0 {
		notes = append(notes, fmt.Sprintf("❌ %d 張沒有記到，原因寫在各自的卡片上", failed))
	}
	if left > 0 {
		notes = append(notes, fmt.Sprintf("⚠️ %d 張沒有合計或可能重複，還在等你一張張確認", left))
	}
	if len(notes) == 0 {
		return nil
	}
	return c.Send(strings.Join(notes, "\n"))
}

// renderPending changes the receipt, if change is given, and draws its card.
// The receipt is copied under the store's lock, so a second tap cannot change
// it while it is drawn, and drawn outside it, where the count of waiting
// receipts can be read.
func (h *Handler) renderPending(userID int64, id string, change func(*PendingReceipt)) (string, *tele.ReplyMarkup, bool) {
	var snapshot PendingReceipt
	ok := h.receipts.Update(userID, id, func(r *PendingReceipt) {
		if change != nil {
			change(r)
		}
		if r.Unread != nil {
			r.Analysis.Currency = tripCurrency(r.Trip)
		}
		analysis := *r.Analysis
		snapshot, snapshot.Analysis = *r, &analysis
	})
	if !ok {
		return "", nil, false
	}
	msg, keyboard := h.renderReceiptMessage(&snapshot, h.receipts.Count(userID))
	if snapshot.Unread != nil && snapshot.Analysis.Total == 0 {
		msg, keyboard = unreadCard(&snapshot, msg, keyboard)
	}
	return msg, keyboard, true
}

// showReceiptCard puts the receipt's card on status, or in a new message when
// there is no status line or the edit is refused, and remembers which message
// it is.
func (h *Handler) showReceiptCard(c tele.Context, status *tele.Message, id string) error {
	userID := c.Sender().ID
	h.checkTrips(userID, id)
	msg, keyboard, ok := h.renderPending(userID, id, nil)
	if !ok {
		return nil
	}
	card, err := putCard(c.Bot(), c.Recipient(), status, msg, keyboard)
	if err != nil {
		return err
	}
	h.receipts.Update(userID, id, func(r *PendingReceipt) { r.Card = card })

	// The first card was drawn alone, without 全部整筆記; the second to arrive
	// brings it the button, so the batch can be filed from either.
	if h.receipts.Count(userID) == 2 {
		for _, other := range h.receipts.IDs(userID) {
			if other != id {
				h.redrawCard(c, other)
			}
		}
	}
	return nil
}

// putCard draws a card on the message it stands on, or in a new one when there is
// none or the edit is refused, and returns which.
func putCard(api tele.API, to tele.Recipient, card *tele.Message, msg string, keyboard *tele.ReplyMarkup) (*tele.Message, error) {
	if card != nil {
		_, err := api.Edit(card, msg, keyboard)
		if err == nil || messageUnchanged(err) {
			return card, nil
		}
		slog.Warn("Failed to edit message; sending a new one", "error", err)
	}
	return api.Send(to, msg, keyboard)
}

// redrawCard draws a waiting receipt's card again where it already stands.
func (h *Handler) redrawCard(c tele.Context, id string) {
	userID := c.Sender().ID
	var card *tele.Message
	msg, keyboard, ok := h.renderPending(userID, id, func(r *PendingReceipt) { card = r.Card })
	if !ok || card == nil {
		return
	}
	if _, err := c.Bot().Edit(card, msg, keyboard); err != nil && !messageUnchanged(err) {
		slog.Warn("Failed to redraw a receipt card", "error", err)
	}
}

func splitReceiptMessage(trip domain.Trip, analysis *domain.ReceiptAnalysis, result expense.ReceiptResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "✅ 已拆開新增 %d 項消費\n%s\n\n", len(result.Filed), tripLine(trip))
	for i, item := range result.Filed {
		fmt.Fprintf(&sb, "%d. %s %s %s\n",
			i+1, format.CategoryEmoji(item.Category), item.Name, format.Money(analysis.Currency, decimal.NewFromInt(item.Price)))
	}
	if result.Spread > 0 {
		fmt.Fprintf(&sb, "\n🧾 品項外的 %s（稅金、服務費）已依金額攤進各項\n", format.Money(analysis.Currency, decimal.NewFromInt(result.Spread)))
	}
	if len(result.Failed) > 0 {
		fmt.Fprintf(&sb, "\n❌ %d 項新增失敗，請用 Mini App 補記：\n", len(result.Failed))
		for _, item := range result.Failed {
			fmt.Fprintf(&sb, "• %s %s\n", item.Name, format.Money(analysis.Currency, decimal.NewFromInt(item.Price)))
		}
	}
	fmt.Fprintf(&sb, "\n💳 付款方式: %s", format.PaymentLabel(analysis.PaymentMethod))
	return sb.String()
}

func receiptCommand(analysis *domain.ReceiptAnalysis) *domain.ReceiptAnalysis {
	command := *analysis
	command.Items = slices.Clone(analysis.Items)
	for i, item := range analysis.Items {
		command.Items[i].Name = format.ReceiptName(item)
		command.Items[i].NameZH = ""
	}
	return &command
}

// duplicateCheckTimeout bounds the look for an earlier filing, which only adds
// a note: a slow TREK should not hold up the card.
const duplicateCheckTimeout = 10 * time.Second

// duplicateNote is the card's warning that the receipt looks filed already, on
// the trip or among the person's other waiting receipts; empty when it does not.
func (h *Handler) duplicateNote(userID int64, id string, trip domain.Trip, day time.Time, analysis domain.ReceiptAnalysis) string {
	if analysis.Total == 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), duplicateCheckTimeout)
	defer cancel()
	found, err := h.expenseService.FindDuplicate(ctx, trip, day, analysis.Currency, analysis.Total)
	if err != nil {
		slog.Warn("Failed to look for an earlier filing of the receipt", "error", err)
	}
	switch {
	case found != nil:
		return format.DuplicateNote(found.Name, found.Lines)
	case h.receipts.Similar(userID, id, day, analysis.Currency, analysis.Total):
		return "⚠️ 還有一張一樣日期和合計的收據在等確認，可能傳了兩次"
	}
	return ""
}

// recheckDuplicate brings the warning in line with a total or day the person changed.
func (h *Handler) recheckDuplicate(userID int64, id string) {
	var (
		trip     domain.Trip
		day      time.Time
		analysis domain.ReceiptAnalysis
	)
	if !h.receipts.Update(userID, id, func(r *PendingReceipt) { trip, day, analysis = r.Trip, r.Day, *r.Analysis }) {
		return
	}
	note := h.duplicateNote(userID, id, trip, day, analysis)
	h.receipts.Update(userID, id, func(r *PendingReceipt) { r.Duplicate = note })
}
