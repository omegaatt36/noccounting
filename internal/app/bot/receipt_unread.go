package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/app/format"
	"github.com/omegaatt36/noccounting/internal/service/expense"
)

func tripCurrency(trip domain.Trip) domain.Currency {
	if trip.Currency.IsValid() {
		return trip.Currency
	}
	return domain.CurrencyTWD
}

// keepUnread puts up a card for a photo that could not be read, with nothing
// filled in: it can be read again, or filled in by hand and filed with its photo.
func (h *Handler) keepUnread(c tele.Context, status *tele.Message, current domain.Trip, image []byte, why error) error {
	userID := c.Sender().ID
	id, ok := h.receipts.Add(userID, &PendingReceipt{
		Trip: current,
		Analysis: &domain.ReceiptAnalysis{
			Summary:       "收據",
			Currency:      tripCurrency(current),
			Category:      domain.CategoryFood,
			PaymentMethod: domain.PaymentMethodCash,
		},
		Image:  image,
		Day:    h.userService.Today(userID, current),
		Unread: why,
	})
	if !ok {
		return show(c, status, fmt.Sprintf("❌ 無法辨識這張收據，而且已有 %d 張待確認，所以沒有留下，請先處理後再傳", maxPendingReceipts))
	}
	return h.showReceiptCard(c, status, id)
}

// unreadCard adds to the card of a photo that could not be read why, and what
// can be done. Reading a currency noccounting has no rate for again changes nothing.
func unreadCard(receipt *PendingReceipt, msg string, keyboard *tele.ReplyMarkup) (string, *tele.ReplyMarkup) {
	if errors.Is(receipt.Unread, domain.ErrUnsupportedCurrency) {
		return msg + fmt.Sprintf("\n\n❌ 收據的幣別不是 TWD 或 JPY。請換算成 %s 再填合計，記下時會附上照片", format.CurrencySymbol(receipt.Analysis.Currency)), keyboard
	}
	again := (&tele.ReplyMarkup{}).Data("🔄 再辨識一次", "receipt", "reread", receipt.ID)
	keyboard.InlineKeyboard = append([][]tele.InlineButton{{*again.Inline()}}, keyboard.InlineKeyboard...)
	return msg + "\n\n❌ 無法辨識這張收據，照片還留著。可以再辨識一次，或自己填名稱和合計，記下時會附上照片", keyboard
}

// rereadReceipt reads the photo of an unread receipt again and draws its card anew.
func (h *Handler) rereadReceipt(c tele.Context, id string) error {
	userID := c.Sender().ID
	var (
		image []byte
		busy  bool
	)
	found := h.receipts.Update(userID, id, func(r *PendingReceipt) {
		busy, image = r.Rereading, r.Image
		r.Rereading = true
	})
	if !found {
		return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期，請重新傳照片"})
	}
	if busy {
		return c.Respond(&tele.CallbackResponse{Text: "正在辨識，請稍候"})
	}
	_ = c.Respond(&tele.CallbackResponse{})
	h.dropReceiptPrompt(userID, id)
	card := c.Message()
	if err := show(c, card, "🔍 正在重新分析收據..."); err != nil {
		slog.Warn("Failed to say a receipt is read again", "error", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	analysis, err := h.expenseService.AnalyzeReceipt(ctx, image)
	if err != nil {
		slog.Error("Receipt analysis failed again", "error", err)
	}
	found = h.receipts.Update(userID, id, func(r *PendingReceipt) {
		r.Rereading, r.Unread = false, err
		if err != nil {
			return
		}
		r.Analysis = analysis
		if !r.DayChosen {
			r.Day = expense.ReceiptDay(analysis, r.Trip, h.userService.Today(userID, r.Trip))
		}
	})
	if !found {
		// Cancelled with /cancel while it was read.
		return show(c, card, "❌ 已取消這張收據")
	}
	h.recheckDuplicate(userID, id)
	return h.showReceiptCard(c, card, id)
}
