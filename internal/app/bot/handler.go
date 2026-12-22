package bot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/shopspring/decimal"
	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/app/format"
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
	if dropped := h.receipts.Clear(userID); dropped > 0 {
		return c.Send(fmt.Sprintf("❌ 已取消操作，%d 張待確認的收據也一併取消", dropped))
	}
	return c.Send("❌ 已取消操作")
}

func (h *Handler) renderReceiptMessage(receipt *PendingReceipt) (string, *tele.ReplyMarkup) {
	current, analysis, day := receipt.Trip, receipt.Analysis, receipt.Day
	button := func(label, action string) tele.Btn {
		return (&tele.ReplyMarkup{}).Data(label, "receipt", action, receipt.ID)
	}

	icon := "📸"
	if len(receipt.Image) == 0 {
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
	dayNote := receiptDayNote(analysis, day)
	if receipt.DayChosen {
		dayNote = ""
	}
	fmt.Fprintf(&sb, "📅 日期: %s%s\n", day.Format("2006/01/02"), dayNote)

	keyboard := &tele.ReplyMarkup{}
	btnCancel := button("❌ 取消", "cancel")
	editRows := []tele.Row{
		keyboard.Row(button("📝 名稱", "name"), button("💰 合計", "total")),
		keyboard.Row(button("📂 分類", "category"), button("📅 日期", "date")),
	}
	if analysis.Total == 0 {
		sb.WriteString("\n⚠️ 讀不到合計，請按「💰 合計」輸入")
		keyboard.Inline(append(editRows, keyboard.Row(btnCancel))...)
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
	rows := append([]tele.Row{keyboard.Row(actions...)}, editRows...)
	rows = append(rows, keyboard.Row(btnToggleMethod), keyboard.Row(btnCancel))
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
	var (
		msg      string
		keyboard *tele.ReplyMarkup
	)
	h.receipts.Update(userID, state.ReceiptID, func(r *PendingReceipt) { msg, keyboard = h.renderReceiptMessage(r) })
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

// receiptDayNote says when the day shown is not the one printed on the receipt, so a misread day does not pass unnoticed.
func receiptDayNote(analysis *domain.ReceiptAnalysis, day time.Time) string {
	switch {
	case analysis.Date.IsZero():
		return "（讀不到收據日期，記成今天）"
	case !analysis.Date.Equal(day):
		return fmt.Sprintf("（收據上的 %s 不像這趟旅行的日期，記成今天）", analysis.Date.Format("2006/01/02"))
	}
	return ""
}

func (h *Handler) handlePhoto(c tele.Context) error {
	photo := c.Message().Photo
	if photo == nil {
		return c.Send("❌ 無法取得照片")
	}
	return h.readReceipt(c, &photo.File)
}

// maxDocumentBytes is the largest file Telegram lets a bot download.
const maxDocumentBytes = 20 << 20

// receiptFileExtensions name image files a phone or computer sends as a
// document when Telegram does not say their type.
var receiptFileExtensions = []string{".jpg", ".jpeg", ".png", ".webp", ".heic", ".heif"}

// handleDocument reads a receipt photo sent as a file, as Telegram does when
// "send as file" is picked or the photo comes from a computer. An iPhone sends
// its original HEIC that way. Any other file is not a receipt this can read.
func (h *Handler) handleDocument(c tele.Context) error {
	doc := c.Message().Document
	if doc == nil {
		return nil
	}
	name := strings.ToLower(doc.FileName)
	isImage := strings.HasPrefix(doc.MIME, "image/") ||
		slices.ContainsFunc(receiptFileExtensions, func(ext string) bool { return strings.HasSuffix(name, ext) })
	if !isImage {
		// In a group, files are shared for other reasons; only a private chat hears why.
		if chat := c.Message().Chat; chat != nil && chat.Type != tele.ChatPrivate {
			return nil
		}
		return c.Send("📎 只能讀收據的圖片檔（JPEG、PNG、HEIC），其他檔案請用 Mini App 手動新增")
	}
	if doc.FileSize > maxDocumentBytes {
		return c.Send("❌ 這個檔案超過 20MB，Telegram 不讓 bot 下載，請改用「照片」傳")
	}
	return h.readReceipt(c, &doc.File)
}

// readReceipt downloads a receipt image, reads it and puts up its card.
func (h *Handler) readReceipt(c tele.Context, file *tele.File) error {
	if !h.expenseService.HasReceiptAnalyzer() {
		return c.Send("📸 收據分析功能尚未啟用")
	}

	if h.receipts.Count(c.Sender().ID) >= maxPendingReceipts {
		return c.Send(fmt.Sprintf("⚠️ 已有 %d 張收據待確認，請先記好或取消幾張再傳\n/cancel 會全部取消", maxPendingReceipts))
	}

	current, ok := h.currentTrip(c)
	if !ok {
		return nil
	}

	// The status line is edited into the receipt card, so a photo leaves one message in the chat.
	status, err := c.Bot().Send(c.Recipient(), "🔍 正在分析收據...")
	if err != nil {
		slog.Warn("Failed to send analysis message", "error", err)
		status = nil
	}

	reader, err := c.Bot().File(file)
	if err != nil {
		slog.Error("Failed to download photo", "error", err)
		return show(c, status, "❌ 無法下載照片")
	}

	imageData, err := io.ReadAll(reader)
	if err != nil {
		slog.Error("Failed to read photo data", "error", err)
		return show(c, status, "❌ 無法讀取照片")
	}
	if len(imageData) == 0 {
		return show(c, status, "❌ 無法讀取照片")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()

	slog.Debug("Downloaded photo from Telegram", "bytes", len(imageData))

	analysis, err := h.expenseService.AnalyzeReceipt(ctx, imageData)
	if err != nil {
		slog.Error("Receipt analysis failed", "error", err)
		if errors.Is(err, domain.ErrUnsupportedCurrency) {
			return show(c, status, "❌ 收據的幣別不是 TWD 或 JPY，請使用 Mini App 手動新增")
		}
		return show(c, status, "❌ 無法辨識收據，請使用 Mini App 手動新增")
	}

	receipt := &PendingReceipt{
		Trip:     current,
		Analysis: analysis,
		Image:    imageData,
		Day:      expense.ReceiptDay(analysis, current, h.userService.Today(c.Sender().ID, current)),
	}
	// The count above is checked before the photo is read; photos of one album
	// pass it together, so the store has the last word.
	if _, ok := h.receipts.Add(c.Sender().ID, receipt); !ok {
		return show(c, status, fmt.Sprintf("⚠️ 已有 %d 張收據待確認，這張沒有記下，請先處理後再傳", maxPendingReceipts))
	}

	msg, keyboard := h.renderReceiptMessage(receipt)
	return show(c, status, msg, keyboard)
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
		return nil
	}

	return nil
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
	keyboard.Inline(
		keyboard.Row(
			keyboard.Data("📝 名稱", "edit_field", "name"),
			keyboard.Data("💰 金額", "edit_field", "price"),
		),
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
📅 日期: %s

請選擇要修改的欄位：`, tripLine(current), exp.Name, format.Money(exp.Currency, exp.PriceDecimal()), convertedSuffix(current, exp),
		format.Category(exp.Category), format.PaymentLabel(exp.Method), exp.ShoppedAt.Format("2006/01/02"))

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

	if field == "delete" {
		return h.confirmEditDelete(c, state)
	}

	if field == "delete_confirm" {
		return h.handleEditDelete(c)
	}

	if state == nil || state.EditingExpense == nil {
		return c.Respond(&tele.CallbackResponse{Text: "會話已過期，請重新開始"})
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

	switch state.EditField {
	case "name":
		exp.Name = text
	case "price":
		price, ok := parseAmount(text)
		if !ok {
			return c.Send("❌ 金額格式錯誤，請輸入大於 0 的金額：")
		}
		exp.Price = price
	default:
		return c.Send("❌ 未知的欄位")
	}

	return h.saveEdit(c, state, "更新失敗")
}

func (h *Handler) saveEdit(c tele.Context, state *ConversationState, failure string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	exp := state.EditingExpense
	if err := h.expenseService.UpdateExpense(ctx, state.Trip, exp); err != nil {
		if errors.Is(err, domain.ErrUnsupportedSplit) {
			return c.Send("這筆消費使用自訂分攤，請到 TREK 修改")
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
		var (
			msg      string
			keyboard *tele.ReplyMarkup
		)
		ok := h.receipts.Update(userID, id, func(r *PendingReceipt) {
			if action == "cat" && len(parts) > 3 {
				if category := domain.Category(parts[3]); category.IsValid() {
					r.Analysis.Category = category
				}
			}
			msg, keyboard = h.renderReceiptMessage(r)
		})
		if !ok {
			return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期"})
		}
		_ = c.Respond(&tele.CallbackResponse{})
		if action == "category" {
			keyboard = receiptCategoryKeyboard(id)
		}
		return show(c, c.Message(), msg, keyboard)

	case "cancel":
		if h.receipts.Take(userID, id) == nil {
			return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期"})
		}
		h.dropReceiptPrompt(userID, id)
		_ = c.Respond(&tele.CallbackResponse{Text: "已取消"})
		return show(c, c.Message(), withNote(c.Message(), "❌ 已取消這張收據"))

	case "toggle_method":
		var (
			method   domain.PaymentMethod
			msg      string
			keyboard *tele.ReplyMarkup
		)
		// Rendered under the store's lock, so a second tap cannot change the receipt while it is read.
		if ok := h.receipts.Update(userID, id, func(r *PendingReceipt) {
			r.Analysis.PaymentMethod = nextPaymentMethod(r.Analysis.PaymentMethod)
			method = r.Analysis.PaymentMethod
			msg, keyboard = h.renderReceiptMessage(r)
		}); !ok {
			return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期"})
		}
		_ = c.Respond(&tele.CallbackResponse{Text: "付款方式切換為: " + format.PaymentLabel(method)})
		if originalMsg := c.Message(); originalMsg != nil {
			_, err := c.Bot().Edit(originalMsg, msg, keyboard)
			return err
		}
		return c.Send(msg, keyboard)

	case "single", "split":
		// A second tap on the same button finds the receipt already taken, so it
		// cannot file it twice.
		receipt := h.receipts.Take(userID, id)
		if receipt == nil {
			return c.Respond(&tele.CallbackResponse{Text: "這張收據已過期"})
		}
		h.dropReceiptPrompt(userID, id)
		return h.fileReceipt(c, receipt, action == "split")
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	card := c.Message()
	telegramUserID := c.Sender().ID
	u, err := h.userService.GetUser(domain.GetUserRequest{
		TelegramID: &telegramUserID,
	})
	if err != nil {
		_ = c.Respond(&tele.CallbackResponse{Text: "取得用戶失敗"})
		return show(c, card, withNote(card, "❌ 無法取得用戶資訊"))
	}

	analysis := receipt.Analysis
	day := receipt.Day
	if day.IsZero() {
		day = h.userService.Today(telegramUserID, receipt.Trip)
	}
	result, err := h.expenseService.CreateFromAnalysis(ctx, receipt.Trip, expense.ReceiptRequest{
		Analysis:   receiptCommand(analysis),
		Image:      receipt.Image,
		PaidByID:   u.BackendUserID,
		ShoppedAt:  day,
		SplitItems: split,
	})
	if err != nil {
		slog.Error("Failed to create expense from receipt", "error", err, "split", split)
		_ = c.Respond(&tele.CallbackResponse{Text: "新增失敗"})
		return show(c, card, withNote(card, writeFailure(err, "❌ 新增失敗，請稍後再試")))
	}

	_ = c.Respond(&tele.CallbackResponse{Text: "新增成功！"})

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

	filed := filedReceipt(receipt.Trip, analysis.Currency, result)
	if filed == nil {
		return show(c, card, msg)
	}
	h.filed.Put(telegramUserID, receipt.ID, filed)
	return show(c, card, msg, filedKeyboard(receipt.ID, filed))
}

// filedReceipt is nil when TREK named no expense, which leaves nothing for the buttons to act on.
func filedReceipt(trip domain.Trip, currency domain.Currency, result expense.ReceiptResult) *FiledReceipt {
	if len(result.ExpenseIDs) != len(result.Filed) {
		return nil
	}
	filed := &FiledReceipt{Trip: trip}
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
		_, err := c.Bot().Edit(card, card.Text, keyboard)
		return err

	case "keep":
		filed := h.filed.Get(userID, id)
		if filed == nil {
			return expired()
		}
		_ = c.Respond(&tele.CallbackResponse{Text: "已保留"})
		if card == nil {
			return nil
		}
		_, err := c.Bot().Edit(card, card.Text, filedKeyboard(id, filed))
		return err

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
		if err := h.expenseService.DeleteExpense(ctx, filed.Trip, exp.ID); err != nil {
			slog.Error("Failed to undo a filed receipt line", "error", err, "expense_id", exp.ID)
			kept = append(kept, exp)
		}
	}

	if len(kept) == 0 {
		_ = c.Respond(&tele.CallbackResponse{Text: "已撤銷"})
		return show(c, card, withNote(card, fmt.Sprintf("↩️ 已撤銷，刪除了 %d 筆", len(filed.Expenses))))
	}

	// What could not be deleted stays undoable from the same card.
	remaining := &FiledReceipt{Trip: filed.Trip, Expenses: kept, FiledAt: filed.FiledAt}
	h.filed.Restore(c.Sender().ID, id, remaining)

	var sb strings.Builder
	fmt.Fprintf(&sb, "❌ 有 %d 筆沒刪掉，可以再按一次撤銷：", len(kept))
	for _, exp := range kept {
		fmt.Fprintf(&sb, "\n• %s %s", exp.Name, format.Money(exp.Currency, exp.PriceDecimal()))
	}
	_ = c.Respond(&tele.CallbackResponse{Text: "撤銷失敗"})
	return show(c, card, withNote(card, sb.String()), filedKeyboard(id, remaining))
}

func splitReceiptMessage(trip domain.Trip, analysis *domain.ReceiptAnalysis, result expense.ReceiptResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "✅ 已拆開新增 %d 項消費\n%s\n\n", len(result.Filed), tripLine(trip))
	for i, item := range result.Filed {
		fmt.Fprintf(&sb, "%d. %s %s %s\n",
			i+1, format.CategoryEmoji(item.Category), item.Name, format.Money(analysis.Currency, decimal.NewFromInt(item.Price)))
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

func receiptCommand(analysis *domain.ReceiptAnalysis) *domain.ReceiptAnalysis {
	command := *analysis
	command.Items = slices.Clone(analysis.Items)
	for i, item := range analysis.Items {
		command.Items[i].Name = format.ReceiptName(item)
		command.Items[i].NameZH = ""
	}
	return &command
}

func (h *Handler) setTimezone(userID int64, loc *time.Location) {
	h.userService.SetTimezone(userID, loc)
}

func (h *Handler) handleTimezone(c tele.Context) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// With no trip the zone is the default one, which is still worth showing.
	current, _ := h.tripService.Current(ctx, c.Sender().ID)
	loc := h.userService.Timezone(c.Sender().ID, current)
	name := loc.String()
	offset := tzOffsetString(loc)
	source := "依旅程"
	if _, picked := h.userService.PickedTimezone(c.Sender().ID); picked {
		source = "你設定的，重啟後會改回依旅程"
	}

	payload := strings.TrimSpace(c.Message().Payload)
	if payload != "" {
		newLoc, err := parseTimezone(payload)
		if err != nil {
			return c.Send("❌ 無法辨識的時區名稱。支援例如：Asia/Taipei, Asia/Tokyo 或直接使用 /tz 點擊按鈕選擇")
		}
		h.setTimezone(c.Sender().ID, newLoc)
		return c.Send(fmt.Sprintf("✅ 已將時區設定為：%s (%s)", newLoc.String(), tzOffsetString(newLoc)))
	}

	keyboard := &tele.ReplyMarkup{}
	keyboard.Inline(
		keyboard.Row(
			keyboard.Data("🇹🇼 台灣 (UTC+8)", "tz", "Asia/Taipei"),
			keyboard.Data("🇯🇵 日本 (UTC+9)", "tz", "Asia/Tokyo"),
		),
		keyboard.Row(keyboard.Data("🧳 跟著旅程", "tz", tzFollowTrip)),
	)

	return c.Send(fmt.Sprintf("🕒 目前統計時區：%s (%s)，%s\n\n請選擇統計時區：", name, offset, source), keyboard)
}

func (h *Handler) handleTimezoneCallback(c tele.Context, data string) error {
	parts := strings.Split(data, "|")
	if len(parts) < 2 {
		return c.Respond(&tele.CallbackResponse{Text: "無效的選擇"})
	}
	tzName := parts[1]
	if tzName == tzFollowTrip {
		h.userService.ClearTimezone(c.Sender().ID)
		_ = c.Respond(&tele.CallbackResponse{Text: "已改為跟著旅程"})
		return c.Send("✅ 時區改為跟著旅程：日圓的旅程用日本時間，其他用台灣時間")
	}
	newLoc, err := parseTimezone(tzName)
	if err != nil {
		return c.Respond(&tele.CallbackResponse{Text: "無法辨識的時區"})
	}
	h.setTimezone(c.Sender().ID, newLoc)
	if err := c.Respond(&tele.CallbackResponse{Text: "已更新時區為 " + newLoc.String()}); err != nil {
		slog.Warn("Failed to respond callback", "error", err)
	}
	return c.Send(fmt.Sprintf("✅ 已將時區更新為：%s (%s)", newLoc.String(), tzOffsetString(newLoc)))
}

// tzFollowTrip is the /tz choice that drops a pick so the trip decides.
const tzFollowTrip = "trip"

func parseTimezone(input string) (*time.Location, error) {
	cleaned := strings.TrimSpace(input)
	switch strings.ToLower(cleaned) {
	case "taipei", "taiwan", "asia/taipei", "utc+8", "+8", "gmt+8":
		return time.LoadLocation("Asia/Taipei")
	case "tokyo", "japan", "asia/tokyo", "utc+9", "+9", "gmt+9":
		return time.LoadLocation("Asia/Tokyo")
	default:
		return time.LoadLocation(cleaned)
	}
}

func tzOffsetString(loc *time.Location) string {
	_, offset := time.Now().In(loc).Zone()
	hours := offset / 3600
	mins := (offset % 3600) / 60
	if mins != 0 {
		return fmt.Sprintf("UTC%+d:%02d", hours, mins)
	}
	return fmt.Sprintf("UTC%+d", hours)
}
