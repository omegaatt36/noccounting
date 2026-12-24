package bot

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	_ "time/tzdata"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/service/trip"
	"github.com/omegaatt36/noccounting/internal/service/user"
)

type Handler struct {
	userService    *user.Service
	expenseService *expense.Service
	tripService    *trip.Service
	webAppURL      string
	convManager    *ConversationManager
	receipts       *PendingReceipts
	filed          *FiledReceipts
}

func NewHandler(
	userService *user.Service,
	expenseService *expense.Service,
	tripService *trip.Service,
	webAppURL string,
) *Handler {
	return &Handler{
		userService:    userService,
		expenseService: expenseService,
		tripService:    tripService,
		webAppURL:      webAppURL,
		convManager:    NewConversationManager(),
		receipts:       NewPendingReceipts(),
		filed:          NewFiledReceipts(),
	}
}

func (h *Handler) RegisterHandlers(bot *tele.Bot) {
	bot.Use(h.requireAuthorized)

	bot.Handle("/start", h.handleStart)
	bot.Handle("/help", h.handleHelp)
	bot.Handle("/trip", h.handleTrip)
	bot.Handle("/rate", h.handleRate)
	bot.Handle("/summary", h.handleSummary)
	bot.Handle("/today", h.handleToday)
	bot.Handle("/tz", h.handleTimezone)
	bot.Handle("/timezone", h.handleTimezone)
	bot.Handle("/edit", h.handleEdit)
	bot.Handle("/cancel", h.handleCancel)

	bot.Handle(tele.OnText, h.handleText)
	bot.Handle(tele.OnPhoto, h.handlePhoto)
	bot.Handle(tele.OnDocument, h.handleDocument)
	bot.Handle(tele.OnCallback, h.handleCallback)
}

func (h *Handler) requireAuthorized(next tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		sender := c.Sender()
		if sender != nil && h.userService.IsAuthorized(sender.ID) {
			return next(c)
		}

		if sender != nil {
			slog.Warn("Ignoring an update from someone who is not in the user mapping", "telegram_id", sender.ID)
		}
		if c.Callback() != nil {
			return c.Respond(&tele.CallbackResponse{Text: "未授權的使用者"})
		}
		return c.Send("❌ 未授權的使用者")
	}
}

// currentTrip has already told the sender why when there is none, so the caller only has to stop.
func (h *Handler) currentTrip(c tele.Context) (domain.Trip, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	current, err := h.tripService.Current(ctx, c.Sender().ID)
	if err == nil {
		return current, true
	}

	if errors.Is(err, trip.ErrNoTrip) {
		_ = c.Send("📬 目前沒有可用的旅行\n\n請先在 TREK 把記帳帳號加入旅行")
		return domain.Trip{}, false
	}
	slog.Error("Failed to read the trips", "error", err)
	_ = c.Send("❌ 讀取旅行失敗，請稍後再試")
	return domain.Trip{}, false
}

func writeFailure(err error, generic string) string {
	switch {
	case errors.Is(err, domain.ErrNotOnTrip):
		return "❌ 付款人或分攤的人不在這趟旅行裡\n\n請先在 TREK 把對方加入旅行"
	case errors.Is(err, domain.ErrReceiptWithoutTotal):
		return "❌ 讀不到收據的合計，請用 Mini App 手動新增"
	case errors.Is(err, domain.ErrReceiptItemsExceedTotal):
		return "❌ 品項加總比合計多，拆開記會多記錢，請改用整筆記"
	}
	return generic
}

// show puts what on msg when there is one, and sends it as a new message when
// there is none or Telegram refuses the edit, so the reply is never lost.
func show(c tele.Context, msg *tele.Message, what any, opts ...any) error {
	if msg != nil {
		_, err := c.Bot().Edit(msg, what, opts...)
		// An edit that changes nothing, such as a total typed again as it was,
		// leaves the message as it should be; a new one would be a second card.
		if err == nil || messageUnchanged(err) {
			return nil
		}
		slog.Warn("Failed to edit message; sending a new one", "error", err)
	}
	return c.Send(what, opts...)
}

// messageUnchanged reports Telegram refusing an edit that would leave the message as it is.
func messageUnchanged(err error) bool {
	return errors.Is(err, tele.ErrSameMessageContent) ||
		errors.Is(err, tele.ErrMessageNotModified) ||
		strings.Contains(err.Error(), "message is not modified")
}

func (h *Handler) handleText(c tele.Context) error {
	userID := c.Sender().ID
	state := h.convManager.GetState(userID)
	text := strings.TrimSpace(c.Text())

	if state == nil {
		return h.handleQuickExpense(c, text)
	}

	switch state.Step {
	case StepEditValue:
		return h.handleEditValue(c, state, text)
	case StepReceiptValue:
		return h.handleReceiptValue(c, state, text)

	case StepNone, StepEditSelect, StepEditField:
	}

	// Nothing typed is being waited for, only a button, so the line stands for itself.
	return h.handleQuickExpense(c, text)
}

func (h *Handler) handleCallback(c tele.Context) error {
	userID := c.Sender().ID
	state := h.convManager.GetState(userID)
	data := c.Callback().Data

	// telebot v4 prefixes callback data with \f (form feed character)
	data = strings.TrimPrefix(data, "\f")

	if strings.HasPrefix(data, "trip|") {
		return h.handleTripCallback(c, data)
	}

	if strings.HasPrefix(data, "tz|") {
		return h.handleTimezoneCallback(c, data)
	}

	if strings.HasPrefix(data, "edit_select|") {
		return h.handleEditSelectCallback(c, data)
	}

	if strings.HasPrefix(data, "edit_field|") {
		return h.handleEditFieldCallback(c, state, data)
	}

	if strings.HasPrefix(data, "receipt|") {
		return h.handleReceiptCallback(c, data)
	}

	if strings.HasPrefix(data, "filed|") {
		return h.handleFiledCallback(c, data)
	}

	if state == nil {
		return c.Respond(&tele.CallbackResponse{Text: "會話已過期，請重新開始"})
	}

	parts := strings.Split(data, "|")
	if len(parts) < 2 {
		return c.Respond(&tele.CallbackResponse{Text: "無效的選擇"})
	}

	action, value := parts[0], parts[1]

	switch action {
	case "edit_cat":
		return h.handleEditCategory(c, state, value)
	case "edit_method":
		return h.handleEditMethod(c, state, value)
	}

	return c.Respond(&tele.CallbackResponse{Text: "未知操作"})
}
