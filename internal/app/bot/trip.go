package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/internal/app/format"
	"github.com/omegaatt36/noccounting/internal/service/trip"
)

func (h *Handler) handleTrip(c tele.Context) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	trips, err := h.tripService.List(ctx)
	if err != nil {
		slog.Error("Failed to list the trips", "error", err)
		return c.Send("❌ 讀取旅行失敗，請稍後再試")
	}
	if len(trips) == 0 {
		return c.Send("📬 目前沒有可用的旅行\n\n請先在 TREK 把記帳帳號加入旅行")
	}

	current, err := h.tripService.Current(ctx, c.Sender().ID)
	if err != nil {
		slog.Error("Failed to read the current trip", "error", err)
		return c.Send("❌ 讀取旅行失敗，請稍後再試")
	}

	keyboard := &tele.ReplyMarkup{}
	rows := make([]tele.Row, 0, len(trips))
	for _, candidate := range trips {
		label := truncate(format.Trip(candidate), 40)
		if candidate.ID == current.ID {
			label = "✅ " + label
		}
		rows = append(rows, keyboard.Row(keyboard.Data(label, "trip", strconv.FormatInt(candidate.ID, 10))))
	}
	keyboard.Inline(rows...)

	return c.Send(fmt.Sprintf("目前記帳的旅行：\n%s\n\n切換到：", tripLine(current)), keyboard)
}

func (h *Handler) handleTripCallback(c tele.Context, data string) error {
	_, value, _ := strings.Cut(data, "|")
	tripID, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return c.Respond(&tele.CallbackResponse{Text: "無效的選擇"})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	selected, err := h.tripService.Select(ctx, c.Sender().ID, tripID)
	if err != nil {
		if errors.Is(err, trip.ErrTripNotFound) {
			return c.Respond(&tele.CallbackResponse{Text: "這趟旅行已經不在清單裡"})
		}
		slog.Error("Failed to select a trip", "error", err)
		return c.Respond(&tele.CallbackResponse{Text: "切換失敗"})
	}

	_ = c.Respond(&tele.CallbackResponse{Text: "已切換"})
	return c.Send("✅ 已切換到\n" + tripLine(selected))
}
