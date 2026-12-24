package bot

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/app/format"
	"github.com/omegaatt36/noccounting/internal/service/expense"
)

const tripListTimeout = 15 * time.Second

// checkTrips works out what the receipt's card says about other trips. Without
// the list the card is only missing the button to move it.
func (h *Handler) checkTrips(userID int64, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), tripListTimeout)
	defer cancel()
	trips, err := h.tripService.List(ctx)
	if err != nil {
		slog.Warn("Failed to list the trips a receipt can move to", "error", err)
		return
	}
	h.receipts.Update(userID, id, func(r *PendingReceipt) {
		r.CanMove, r.FitsTrip = false, ""
		day := r.Analysis.Date
		misfit := !r.DayChosen && !day.IsZero() && r.Trip.HasDates() && !r.Trip.Contains(day)
		for _, other := range trips {
			if other.ID == r.Trip.ID {
				continue
			}
			r.CanMove = true
			if misfit && r.FitsTrip == "" && other.Contains(day) {
				r.FitsTrip = other.Title
			}
		}
	})
}

// offerTrips puts the other trips on the card in place of its buttons; 返回 brings them back.
func (h *Handler) offerTrips(c tele.Context, id string) error {
	userID := c.Sender().ID
	ctx, cancel := context.WithTimeout(context.Background(), tripListTimeout)
	defer cancel()
	trips, err := h.tripService.List(ctx)
	if err != nil {
		slog.Error("Failed to list the trips", "error", err)
		return c.Respond(&tele.CallbackResponse{Text: "讀取旅行失敗，請稍後再試"})
	}

	var current domain.Trip
	msg, _, ok := h.renderPending(userID, id, func(r *PendingReceipt) { current = r.Trip })
	if !ok {
		return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期"})
	}
	_ = c.Respond(&tele.CallbackResponse{})

	keyboard := &tele.ReplyMarkup{}
	var rows []tele.Row
	for _, other := range trips {
		if other.ID != current.ID {
			label := truncate(format.Trip(other), 40)
			rows = append(rows, keyboard.Row(keyboard.Data(label, "receipt", "move", id, strconv.FormatInt(other.ID, 10))))
		}
	}
	rows = append(rows, keyboard.Row(keyboard.Data("↩️ 返回", "receipt", "back", id)))
	keyboard.Inline(rows...)
	return show(c, c.Message(), msg, keyboard)
}

// moveReceipt puts a waiting receipt under another trip, as if it had been sent
// with that one picked. Only this receipt moves: /trip is for the ones to come.
func (h *Handler) moveReceipt(c tele.Context, id string, args []string) error {
	userID := c.Sender().ID
	if len(args) == 0 {
		return c.Respond(&tele.CallbackResponse{Text: "無效的選擇"})
	}
	tripID, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return c.Respond(&tele.CallbackResponse{Text: "無效的選擇"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), tripListTimeout)
	defer cancel()
	target, err := h.tripService.Get(ctx, tripID)
	if err != nil {
		slog.Error("Failed to read the trip to move a receipt to", "error", err)
		return c.Respond(&tele.CallbackResponse{Text: "這趟旅行已經不在清單裡"})
	}

	var from domain.Trip
	var uploaded string
	found := h.receipts.Update(userID, id, func(r *PendingReceipt) {
		if r.Trip.ID == target.ID {
			return
		}
		// A photo uploaded by a filing that failed is on the trip it is leaving.
		from, uploaded, r.ReceiptURL = r.Trip, r.ReceiptURL, ""
		r.Trip = target
		if !r.DayChosen {
			r.Day = expense.ReceiptDay(r.Analysis, target, h.userService.Today(userID, target))
		}
		if r.TripCurrency && target.Currency.IsValid() {
			r.Analysis.Currency = target.Currency
		}
	})
	if !found {
		return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期"})
	}
	_ = c.Respond(&tele.CallbackResponse{Text: "已換到「" + truncate(target.Title, 40) + "」，之後的收據請用 /trip 切換"})

	if uploaded != "" {
		if _, err := h.expenseService.TrashReceipt(ctx, from, uploaded); err != nil {
			slog.Warn("Failed to trash the photo of a receipt that moved to another trip", "error", err, "file_id", uploaded)
		}
	}
	h.checkTrips(userID, id)
	h.recheckDuplicate(userID, id)
	msg, keyboard, ok := h.renderPending(userID, id, nil)
	if !ok {
		return nil
	}
	return show(c, c.Message(), msg, keyboard)
}
