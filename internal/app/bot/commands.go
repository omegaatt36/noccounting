package bot

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/app/format"
)

func (h *Handler) handleStart(c tele.Context) error {
	msg := `🧾 旅行記帳 Bot

使用 /help 查看所有指令`

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if current, err := h.tripService.Current(ctx, c.Sender().ID); err == nil {
		msg += "\n\n" + tripLine(current) + "\n使用 /trip 切換旅行"
	}

	if h.webAppURL != "" {
		webapp := &tele.WebApp{URL: h.webAppURL}
		btn := tele.InlineButton{
			Text:   "📝 開啟記帳 App",
			WebApp: webapp,
		}
		keyboard := &tele.ReplyMarkup{
			InlineKeyboard: [][]tele.InlineButton{{btn}},
		}
		return c.Send(msg, keyboard)
	}

	return c.Send(msg)
}

func (h *Handler) handleHelp(c tele.Context) error {
	labels := make([]string, 0, len(domain.CategoryValues()))
	for _, category := range domain.CategoryValues() {
		labels = append(labels, format.CategoryLabel(category))
	}
	methods := make([]string, 0, len(domain.PaymentMethodValues()))
	for _, method := range domain.PaymentMethodValues() {
		methods = append(methods, format.PaymentLabel(method))
	}

	help := fmt.Sprintf(`📖 指令說明

/trip
  查看並切換目前記帳的旅行

/today
  查看今日消費統計

/edit
  編輯最近的消費記錄

/summary
  查看結算：誰該付給誰

/rate
  查看目前匯率

/tz [時區]
  查看並切換統計時區，預設跟著旅程（日圓的旅程用日本時間）

/cancel
  取消目前的編輯操作

📸 傳送收據照片
  直接發送收據照片自動辨識記帳

📝 傳一句話記帳
  例如「拉麵 1200」或「計程車 ¥2,300」，確認後再記

💡 新增消費與完整圖表請使用 Mini App 操作。

📌 分類: %s
💳 付款方式: %s
💰 幣別: %s`, strings.Join(labels, ", "), strings.Join(methods, ", "), strings.Join(domain.CurrencyNames(), ", "))

	return c.Send(help)
}

func (h *Handler) handleRate(c tele.Context) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	return c.Send(rateMessage(h.expenseService.ExchangeRates(ctx)))
}

func (h *Handler) handleSummary(c tele.Context) error {
	current, ok := h.currentTrip(c)
	if !ok {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	settlement, err := h.expenseService.Settlement(ctx, current)
	if err != nil {
		slog.Error("Failed to get the settlement", "error", err)
		return c.Send("❌ 查詢失敗，連線資料庫錯誤，請稍後再試")
	}

	names := map[string]string{}
	if users, err := h.userService.GetAllUsers(); err == nil {
		for _, u := range users {
			names[u.BackendUserID] = u.Nickname
		}
	}

	return c.Send(settlementMessage(current, settlement, names))
}

func (h *Handler) handleCancel(c tele.Context) error {
	userID := c.Sender().ID
	// While a value is being typed, /cancel leaves that prompt alone: the other
	// receipts of an album stay, and a second /cancel drops them.
	if state := h.convManager.GetState(userID); state != nil {
		h.convManager.ClearState(userID)
		if waiting := h.receipts.Count(userID); waiting > 0 {
			return c.Send(fmt.Sprintf("❌ 已取消輸入，%d 張待確認的收據還在，可以繼續按卡片上的按鈕\n再傳一次 /cancel 會全部取消", waiting))
		}
		return c.Send("❌ 已取消操作")
	}
	if dropped := h.receipts.Clear(userID); len(dropped) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, receipt := range dropped {
			h.trashPhoto(ctx, receipt.Trip, receipt.ReceiptURL)
		}
		return c.Send(fmt.Sprintf("❌ 已取消操作，%d 張待確認的收據也一併取消", len(dropped)))
	}
	return c.Send("❌ 已取消操作")
}

func (h *Handler) handleToday(c tele.Context) error {
	current, ok := h.currentTrip(c)
	if !ok {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	loc := h.userService.Timezone(c.Sender().ID, current)
	summary, err := h.expenseService.GetTodaySummary(ctx, current, loc)
	if err != nil {
		slog.Error("Failed to get today's summary", "error", err)
		return c.Send("❌ 查詢失敗，請稍後再試")
	}

	tzNotice := fmt.Sprintf("（%s）", loc.String())
	if len(summary.Items) == 0 {
		return c.Send(fmt.Sprintf("📅 %s %s消費統計\n%s\n\n📬 今日尚無消費記錄", summary.Date.Format("2006/01/02"), tzNotice, tripLine(current)))
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "📅 %s %s消費統計\n%s\n\n", summary.Date.Format("2006/01/02"), tzNotice, tripLine(current))

	for _, item := range summary.Items {
		fmt.Fprintf(&sb, "%s: %s\n", format.Category(item.Category), format.Money(summary.Currency, item.Total))
	}

	sb.WriteString("─────────────\n")
	fmt.Fprintf(&sb, "💰 今日合計: %s (%d 筆)\n", format.Money(summary.Currency, summary.GrandTotal), summary.ItemCount)

	return c.Send(sb.String())
}
