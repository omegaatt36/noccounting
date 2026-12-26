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

// unreadReceipt is a photo with nothing filled in: it can be read again, or
// filled in by hand and filed with its photo. status becomes its card.
func (h *Handler) unreadReceipt(userID int64, current domain.Trip, status *tele.Message, image []byte) *PendingReceipt {
	return &PendingReceipt{
		Trip: current,
		Analysis: &domain.ReceiptAnalysis{
			Summary:       "收據",
			Currency:      tripCurrency(current),
			Category:      domain.CategoryFood,
			PaymentMethod: domain.PaymentMethodCash,
		},
		Image: image,
		Day:   h.userService.Today(userID, current),
		Card:  status,
	}
}

// unreadCard adds to the card of a photo that could not be read why, and what
// can be done. Reading a currency noccounting has no rate for again changes nothing.
func unreadCard(receipt *PendingReceipt, msg string, keyboard *tele.ReplyMarkup) (string, *tele.ReplyMarkup) {
	if errors.Is(receipt.Unread, domain.ErrUnsupportedCurrency) {
		return msg + fmt.Sprintf("\n\n❌ 收據的幣別不是 TWD 或 JPY。請換算成 %s 再填合計，記下時會附上照片", format.CurrencySymbol(receipt.Analysis.Currency)), keyboard
	}
	again := (&tele.ReplyMarkup{}).Data("🔄 再辨識一次", "receipt", "reread", receipt.ID)
	keyboard.InlineKeyboard = append([][]tele.InlineButton{{*again.Inline()}}, keyboard.InlineKeyboard...)
	why := "❌ 無法辨識這張收據，照片還留著"
	if errors.Is(receipt.Unread, errReadCutShort) {
		why = "⚠️ 辨識到一半時 bot 重新啟動了，照片還留著"
	}
	return msg + "\n\n" + why + "。可以再辨識一次，或自己填名稱和合計，記下時會附上照片", keyboard
}

// rereadReceipt reads the photo of an unread receipt again and draws its card anew.
func (h *Handler) rereadReceipt(c tele.Context, id string) error {
	userID := c.Sender().ID
	var (
		waiting PendingReceipt
		busy    bool
	)
	found := h.receipts.Update(userID, id, func(r *PendingReceipt) {
		busy, waiting = r.Rereading, *r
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
	var analysis *domain.ReceiptAnalysis
	image, err := h.receipts.Photo(&waiting)
	if err == nil {
		analysis, err = h.expenseService.AnalyzeReceipt(ctx, image)
	}
	if err != nil {
		slog.Error("Receipt analysis failed again", "error", err)
	}
	found = h.receipts.Update(userID, id, func(r *PendingReceipt) {
		r.Rereading, r.CutShort, r.Unread = false, workNone, err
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
