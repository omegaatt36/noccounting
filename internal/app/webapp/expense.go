package webapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/app/format"
	"github.com/omegaatt36/noccounting/internal/app/webapp/components"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/service/trip"
	"github.com/omegaatt36/noccounting/internal/util/idempotency"
)

type resultData struct {
	Success     bool
	Title       string
	Description string
}

type errExpenseFields string

func (e errExpenseFields) Error() string { return string(e) }

type expenseFields struct {
	name         string
	price        uint64
	currency     domain.Currency
	exchangeRate decimal.Decimal
	category     domain.Category
	method       domain.PaymentMethod
	participants []string
	// shoppedAt is zero when the form names no day.
	shoppedAt time.Time
	// receiptToken names a scanned receipt's photo, which is uploaded when the
	// expense is saved.
	receiptToken string
	receiptItems []domain.ReceiptItem
	// split files a scanned receipt as one expense per line, as the bot's 拆開記 does.
	split bool
	// assign files a scanned receipt as one expense split line by line, each
	// line for the people the form gave it (逐項分攤).
	assign bool
}

type receiptItemWire struct {
	Name     string          `json:"name"`
	NameZH   string          `json:"name_zh,omitempty"`
	Price    int64           `json:"price"`
	Category domain.Category `json:"category,omitempty"`
	// Participants are who the line is for under 逐項分攤; absent is everyone
	// the expense is shared by.
	Participants []string `json:"participants,omitempty"`
}

func parseExpenseFields(r *http.Request, base domain.Currency) (expenseFields, error) {
	var fields expenseFields

	fields.name = strings.TrimSpace(r.PostFormValue("name"))
	if fields.name == "" {
		return fields, errExpenseFields("請輸入消費名稱")
	}

	priceDec, err := decimal.NewFromString(strings.TrimSpace(r.PostFormValue("price")))
	if err != nil || !priceDec.IsPositive() {
		return fields, errExpenseFields("請輸入有效金額")
	}
	priceUint := priceDec.Round(0)
	if !priceUint.IsPositive() || !priceUint.BigInt().IsUint64() {
		return fields, errExpenseFields("請輸入有效金額")
	}
	fields.price = priceUint.BigInt().Uint64()

	fields.currency, err = domain.ParseCurrency(r.PostFormValue("currency"))
	if err != nil {
		return fields, errExpenseFields("請選擇幣別")
	}

	// Only a foreign expense carries a rate; the form still posts the one it last
	// showed when the currency is switched back to the trip's own.
	if fields.currency != base {
		if raw := r.PostFormValue("exchange_rate"); raw != "" {
			fields.exchangeRate, err = decimal.NewFromString(raw)
			if err != nil {
				return fields, errExpenseFields("匯率格式錯誤")
			}
		}
	}

	fields.category, err = domain.ParseCategory(r.PostFormValue("category"))
	if err != nil {
		return fields, errExpenseFields("請選擇分類")
	}

	fields.method, err = domain.ParsePaymentMethod(r.PostFormValue("method"))
	if err != nil {
		return fields, errExpenseFields("請選擇付款方式")
	}

	if raw := r.PostFormValue("shopped_at"); raw != "" {
		fields.shoppedAt, err = time.Parse(time.DateOnly, raw)
		if err != nil {
			return fields, errExpenseFields("日期格式錯誤")
		}
	}

	fields.participants = participantsOf(r)
	fields.split = r.PostFormValue("split") == "1"
	fields.assign = !fields.split && r.PostFormValue("assign") == "1"
	fields.receiptToken = strings.TrimSpace(r.PostFormValue("receipt_token"))
	if rawItems := strings.TrimSpace(r.PostFormValue("receipt_items")); rawItems != "" {
		var wire []receiptItemWire
		if err := json.Unmarshal([]byte(rawItems), &wire); err == nil {
			for _, item := range wire {
				line := domain.ReceiptItem{
					Name:     item.Name,
					NameZH:   item.NameZH,
					Price:    item.Price,
					Category: item.Category,
				}
				if fields.assign {
					line.ParticipantIDs = lineParticipants(item.Participants)
				}
				fields.receiptItems = append(fields.receiptItems, line)
			}
		}
	}
	return fields, nil
}

func (h *Handler) paidByFor(r *http.Request, caller int64) (string, string) {
	var fallback string
	if h.devMode {
		if users, err := h.userService.GetAllUsers(); err == nil && len(users) > 0 {
			fallback = users[0].BackendUserID
		}
	} else {
		u, err := h.userService.GetUser(domain.GetUserRequest{TelegramID: &caller})
		if err != nil {
			return "", "使用者不存在"
		}
		fallback = u.BackendUserID
	}

	paidByStr := r.PostFormValue("paid_by")
	if paidByStr == "" {
		return fallback, ""
	}

	paidByTelegramID, err := strconv.ParseInt(paidByStr, 10, 64)
	if err != nil {
		if h.devMode {
			return fallback, ""
		}
		return "", "付款人 ID 格式錯誤"
	}
	u, err := h.userService.GetUser(domain.GetUserRequest{TelegramID: &paidByTelegramID})
	if err != nil {
		if h.devMode {
			return fallback, ""
		}
		if errors.Is(err, domain.ErrUserNotFound) {
			return "", "付款人不存在"
		}
		return "", "伺服器錯誤"
	}
	return u.BackendUserID, ""
}

func (h *Handler) openExpenseRequest(w http.ResponseWriter, r *http.Request, title string) (caller int64, selected domain.Trip, ok bool) {
	fail := func(message string) {
		h.renderResult(w, r, resultData{Title: title, Description: message})
	}

	if err := r.ParseForm(); err != nil {
		fail("無法解析表單")
		return 0, domain.Trip{}, false
	}

	caller, err := h.callerID(r)
	switch {
	case err == nil:
	case errors.Is(err, errMissingInitData):
		fail("無法取得使用者資訊")
		return 0, domain.Trip{}, false
	case errors.Is(err, errInvalidInitData):
		fail("驗證失敗")
		return 0, domain.Trip{}, false
	default:
		fail("未授權的使用者")
		return 0, domain.Trip{}, false
	}

	selected, err = h.tripFor(r.Context(), r)
	if err != nil {
		if errors.Is(err, trip.ErrNoTrip) || errors.Is(err, trip.ErrTripNotFound) {
			fail("找不到這趟旅行，請重新整理後再試")
		} else {
			slog.ErrorContext(r.Context(), "Failed to resolve the trip", "error", err)
			fail("讀取旅行失敗，請稍後再試")
		}
		return 0, domain.Trip{}, false
	}
	return caller, selected, true
}

func (h *Handler) handleCreateExpense(w http.ResponseWriter, r *http.Request) {
	const failed = "新增失敗"
	fail := func(message string) { h.renderResult(w, r, resultData{Title: failed, Description: message}) }

	caller, selected, ok := h.openExpenseRequest(w, r, failed)
	if !ok {
		return
	}

	paidBy, message := h.paidByFor(r, caller)
	if message != "" {
		fail(message)
		return
	}

	fields, err := parseExpenseFields(r, selected.Currency)
	if err != nil {
		fail(err.Error())
		return
	}
	// A split the lines cannot make is refused before anything is uploaded,
	// so the receipt photo is not left in the trip's files linked to nothing.
	if fields.split && len(fields.receiptItems) > 0 {
		lines := &domain.ReceiptAnalysis{Total: fields.price, Items: fields.receiptItems}
		if lines.ItemsExceedTotal() {
			fail("品項加總比合計多，可能有折扣沒算進去，請改成整筆記")
			return
		}
	}
	// A line-by-line split is made to add up to the total here, tax and
	// discounts spread over the lines, so each person's share covers them.
	var spread int64
	if fields.assign {
		if len(fields.receiptItems) == 0 {
			fail("沒有可以逐項分攤的品項，請改成整筆記")
			return
		}
		lines, gap, err := expense.AssignedLines(fields.receiptItems, fields.price)
		switch {
		case errors.Is(err, domain.ErrReceiptItemsExceedTotal):
			fail("品項加總比合計多太多，可能有價格讀錯，請檢查合計或改成整筆記")
			return
		case err != nil:
			fail("沒有可以逐項分攤的品項，請改成整筆記")
			return
		}
		fields.receiptItems, spread = lines, gap
		fields.participants = withLineParticipants(fields.participants, lines)
	}
	if fields.shoppedAt.IsZero() {
		now := h.nowFor(r, caller, selected)
		fields.shoppedAt = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	}

	// The same form sent again, because its answer was lost, files nothing new.
	requestID := strings.TrimSpace(r.PostFormValue("request_id"))
	if len(requestID) > maxRequestIDLen {
		fail("無法解析表單")
		return
	}
	prev, first := h.submissions.begin(requestID)
	if !first {
		if !prev.done {
			fail("上一次送出還在處理中，請稍後到明細確認")
			return
		}
		prev.result.Description += "（先前已記錄，重複送出已略過）"
		h.renderResult(w, r, prev.result)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	// submissions forgets a request id when the process restarts; TREK keeps the
	// key, so a form re-sent after a restart still files nothing twice.
	ctx = idempotency.WithKey(ctx, requestID)
	if prev.failed {
		ctx = idempotency.WithRetry(ctx)
	}

	expense := &domain.Expense{
		Name:           fields.name,
		Price:          fields.price,
		Currency:       fields.currency,
		ExchangeRate:   fields.exchangeRate,
		Category:       fields.category,
		Method:         fields.method,
		PaidByID:       paidBy,
		ParticipantIDs: fields.participants,
		ShoppedAt:      fields.shoppedAt,
		ReceiptItems:   fields.receiptItems,
	}
	receiptNote := h.attachReceipt(ctx, selected, fields.receiptToken, expense)

	if fields.split && len(fields.receiptItems) > 0 {
		result, ok := h.createSplit(ctx, selected, fields, expense, receiptNote)
		if !ok {
			h.submissions.abandon(requestID)
			fail(result.Description)
			return
		}
		h.receipts.discard(fields.receiptToken)
		if requestID != "" {
			h.submissions.finish(requestID, result)
		}
		h.renderResult(w, r, result)
		return
	}

	if err := h.expenseService.CreateExpense(ctx, selected, expense); err != nil {
		h.submissions.abandon(requestID)
		slog.ErrorContext(ctx, "Failed to create expense", "error", err)
		if errors.Is(err, domain.ErrNotOnTrip) {
			fail("付款人或分攤的人不在這趟旅行裡")
			return
		}
		fail("新增失敗，請稍後再試")
		return
	}
	h.receipts.discard(fields.receiptToken)

	description := amountSummary(selected.Currency, expense)
	if fields.assign {
		description += assignedNote(fields.currency, fields.receiptItems, spread)
	}
	result := resultData{
		Success:     true,
		Title:       fmt.Sprintf("%s %s", format.CategoryEmoji(fields.category), fields.name),
		Description: description + receiptNote,
	}
	if requestID != "" {
		h.submissions.finish(requestID, result)
	}
	h.renderResult(w, r, result)
}

const maxRequestIDLen = 64

// withLineParticipants adds everyone a 逐項分攤 line names to the people the
// expense is shared by, so TREK lists each of them on it.
func withLineParticipants(participants []string, lines []domain.ReceiptItem) []string {
	out := slices.Clone(participants)
	for _, line := range lines {
		for _, id := range line.ParticipantIDs {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// assignedNote says how a 逐項分攤 receipt was filed: how many lines went to
// particular people, and what tax or discount was spread over the lines.
func assignedNote(currency domain.Currency, lines []domain.ReceiptItem, spread int64) string {
	assigned := 0
	for _, line := range lines {
		if len(line.ParticipantIDs) > 0 {
			assigned++
		}
	}
	note := fmt.Sprintf("，逐項分攤 %d 項（%d 項指定給人）", len(lines), assigned)
	switch {
	case spread > 0:
		note += fmt.Sprintf("，稅金等 %s 已按比例攤進各項", format.Money(currency, decimal.NewFromInt(spread)))
	case spread < 0:
		note += fmt.Sprintf("，折扣 %s 已按比例攤進各項", format.Money(currency, decimal.NewFromInt(-spread)))
	}
	return note
}

// createSplit files the scanned receipt one line per expense through the same
// service the bot uses, so both split the same way (a remainder line for tax
// and fees, a refusal when the lines add up to more than the total). The
// result is false only when no line was filed.
func (h *Handler) createSplit(ctx context.Context, trip domain.Trip, fields expenseFields, whole *domain.Expense, receiptNote string) (resultData, bool) {
	analysis := &domain.ReceiptAnalysis{
		Summary:       fields.name,
		Currency:      fields.currency,
		Total:         fields.price,
		Category:      fields.category,
		PaymentMethod: fields.method,
		Items:         fields.receiptItems,
	}
	filed, err := h.expenseService.CreateFromAnalysis(ctx, trip, expense.ReceiptRequest{
		Analysis:       analysis,
		PaidByID:       whole.PaidByID,
		ShoppedAt:      fields.shoppedAt,
		SplitItems:     true,
		ReceiptURL:     whole.ReceiptURL,
		ParticipantIDs: fields.participants,
		ExchangeRate:   fields.exchangeRate,
	})
	switch {
	case errors.Is(err, domain.ErrReceiptItemsExceedTotal):
		return resultData{Description: "品項加總比合計多，可能有折扣沒算進去，請改成整筆記"}, false
	case errors.Is(err, domain.ErrNotOnTrip):
		return resultData{Description: "付款人或分攤的人不在這趟旅行裡"}, false
	case err != nil:
		slog.ErrorContext(ctx, "Failed to file a split receipt", "error", err)
		return resultData{Description: "新增失敗，請稍後再試"}, false
	}

	// The answer is a toast, so it names the count, not every line; 明細 lists them.
	description := fmt.Sprintf("共 %s，記成 %d 筆", format.Money(fields.currency, decimal.NewFromUint64(fields.price)), len(filed.Filed))
	if filed.Spread > 0 {
		description += fmt.Sprintf("，稅金等 %s 已攤進各項", format.Money(fields.currency, decimal.NewFromInt(filed.Spread)))
	}
	if len(filed.Failed) > 0 {
		description += fmt.Sprintf("，%d 項沒有記到，請手動補記", len(filed.Failed))
	}
	return resultData{
		Success:     true,
		Title:       "📋 " + fields.name,
		Description: description + receiptNote,
	}, true
}

func (h *Handler) attachReceipt(ctx context.Context, trip domain.Trip, token string, expense *domain.Expense) string {
	if token == "" {
		return ""
	}

	image, fileID, found := h.receipts.get(token, trip.ID)
	if !found {
		return "\n⚠️ 收據圖片已過期，沒有附上"
	}
	if fileID == "" {
		var err error
		if fileID, err = h.expenseService.UploadReceiptImage(ctx, trip, image); err != nil {
			slog.WarnContext(ctx, "Failed to upload the receipt image; saving the expense without it", "error", err)
			return "\n⚠️ 收據圖片上傳失敗，沒有附上"
		}
		h.receipts.setFile(token, trip.ID, fileID)
	}
	expense.ReceiptURL = fileID
	return ""
}

// handleUpdateExpense starts from the stored expense, so what the form has no field for (a receipt and its lines) is kept.
func (h *Handler) handleUpdateExpense(w http.ResponseWriter, r *http.Request) {
	const failed = "儲存失敗"
	fail := func(message string) { h.renderResult(w, r, resultData{Title: failed, Description: message}) }

	caller, selected, ok := h.openExpenseRequest(w, r, failed)
	if !ok {
		return
	}

	fields, err := parseExpenseFields(r, selected.Currency)
	if err != nil {
		fail(err.Error())
		return
	}

	paidBy := ""
	if r.PostFormValue("paid_by") != "" {
		var message string
		if paidBy, message = h.paidByFor(r, caller); message != "" {
			fail(message)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	expense, err := h.expenseService.GetExpense(ctx, selected, r.PostFormValue("expense_id"))
	if err != nil {
		if errors.Is(err, domain.ErrExpenseNotFound) {
			fail("找不到這筆消費，可能已經被刪除")
			return
		}
		slog.ErrorContext(ctx, "Failed to read the expense to update", "error", err)
		fail("讀取消費失敗，請稍後再試")
		return
	}

	expense.Name = fields.name
	expense.Price = fields.price
	expense.Currency = fields.currency
	expense.Category = fields.category
	expense.Method = fields.method
	// The form does not post the rate and the people of a locked split, which
	// then stay as stored; anything posted is for the backend to compare.
	if !expense.SplitLocked || !fields.exchangeRate.IsZero() {
		expense.ExchangeRate = fields.exchangeRate
	}
	// Nor are there people to post for an expense nobody shares.
	if len(fields.participants) > 0 {
		expense.ParticipantIDs = fields.participants
	}
	if paidBy != "" {
		expense.PaidByID = paidBy
	}
	if !fields.shoppedAt.IsZero() {
		expense.ShoppedAt = fields.shoppedAt
	}

	if err := h.expenseService.UpdateExpense(ctx, selected, expense); err != nil {
		slog.ErrorContext(ctx, "Failed to update expense", "error", err)
		switch {
		case errors.Is(err, domain.ErrNotOnTrip):
			fail("付款人或分攤的人不在這趟旅行裡")
		case errors.Is(err, domain.ErrUnsupportedSplit):
			fail("這筆是每個人各自的金額，金額、付款人和分攤請到 TREK 修改")
		case errors.Is(err, domain.ErrSeveralPayers):
			fail("這筆是多人一起付的，金額、幣別和付款人請到 TREK 修改")
		default:
			fail("儲存失敗，請稍後再試")
		}
		return
	}

	h.renderResult(w, r, resultData{
		Success:     true,
		Title:       "已更新 " + fields.name,
		Description: amountSummary(selected.Currency, expense),
	})
}

func amountSummary(base domain.Currency, e *domain.Expense) string {
	summary := format.Money(e.Currency, e.PriceDecimal())
	if e.Currency != base && !e.ExchangeRate.IsZero() {
		summary += fmt.Sprintf("（≈ %s）", format.Money(base, e.TotalInBase(base)))
	}
	return summary
}

func (h *Handler) handleDeleteExpense(w http.ResponseWriter, r *http.Request) {
	_, ok := h.requireAuth(w, r)
	if !ok {
		return
	}

	expenseID := r.URL.Query().Get("id")
	if expenseID == "" {
		expenseID = r.FormValue("id")
	}
	if expenseID == "" {
		http.Error(w, "missing expense id", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	selected, err := h.tripFor(ctx, r)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to resolve trip for expense deletion", "error", err)
		http.Error(w, "trip not found", http.StatusNotFound)
		return
	}

	if err := h.expenseService.DeleteExpense(ctx, selected, expenseID); err != nil {
		slog.ErrorContext(ctx, "Failed to delete expense", "error", err, "id", expenseID)
		http.Error(w, "failed to delete expense", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type analyzeReceiptResponse struct {
	Success  bool                 `json:"success"`
	Summary  string               `json:"summary,omitempty"`
	Currency domain.Currency      `json:"currency,omitempty"`
	Total    uint64               `json:"total,omitempty"`
	Category domain.Category      `json:"category,omitempty"`
	Method   domain.PaymentMethod `json:"method,omitempty"`
	// ShoppedAt is the plausible day printed on the receipt, YYYY-MM-DD, or empty.
	ShoppedAt string `json:"shopped_at,omitempty"`
	// ReceiptDay is the day as printed, plausible or not: another trip may make it right.
	ReceiptDay string `json:"receipt_day,omitempty"`
	// DayNote says why the form is at today instead of the receipt's own day.
	DayNote      string            `json:"day_note,omitempty"`
	ReceiptToken string            `json:"receipt_token,omitempty"`
	ReceiptItems []receiptItemWire `json:"receipt_items,omitempty"`
	Error        string            `json:"error,omitempty"`
}

const (
	maxReceiptUpload       = 12 << 20
	receiptReadTimeout     = 60 * time.Second
	receiptAnalysisTimeout = 180 * time.Second
)

// extendDeadlines gives a request that carries a photo the time the server-wide
// timeouts would cut off: to upload it on a slow connection, and then work to act on it.
func extendDeadlines(w http.ResponseWriter, work time.Duration) {
	rc := http.NewResponseController(w)
	now := time.Now()
	for _, set := range []struct {
		apply func(time.Time) error
		at    time.Time
	}{
		{rc.SetReadDeadline, now.Add(receiptReadTimeout)},
		{rc.SetWriteDeadline, now.Add(receiptReadTimeout + work + 15*time.Second)},
	} {
		if err := set.apply(set.at); err != nil && !errors.Is(err, http.ErrNotSupported) {
			slog.Warn("Failed to extend a deadline for a receipt photo", "error", err)
		}
	}
}

func (h *Handler) handleAnalyzeReceipt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fail := func(status int, message string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(analyzeReceiptResponse{Success: false, Error: message})
	}

	extendDeadlines(w, receiptAnalysisTimeout)

	// init_data travels in the form with the photo, so the form is read before the caller is known; the size limit bounds that.
	r.Body = http.MaxBytesReader(w, r.Body, maxReceiptUpload)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		if errors.As(err, new(*http.MaxBytesError)) {
			fail(http.StatusRequestEntityTooLarge, "收據圖片太大")
			return
		}
		fail(http.StatusBadRequest, "無法讀取上傳檔案")
		return
	}

	caller, ok := h.requireAuth(w, r)
	if !ok {
		return
	}

	if !h.expenseService.HasReceiptAnalyzer() {
		fail(http.StatusBadRequest, "收據分析功能尚未啟用")
		return
	}

	file, _, err := r.FormFile("receipt")
	if err != nil {
		fail(http.StatusBadRequest, "缺少收據圖片")
		return
	}
	defer file.Close()

	imgBytes, err := io.ReadAll(file)
	if err != nil || len(imgBytes) == 0 {
		fail(http.StatusBadRequest, "讀取收據圖片失敗")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), receiptAnalysisTimeout)
	defer cancel()

	analysis, err := h.expenseService.AnalyzeReceipt(ctx, imgBytes)
	if err != nil {
		slog.ErrorContext(ctx, "Receipt analysis failed in webapp", "error", err)
		// The photo stays under a token, so an expense typed by hand can still carry it.
		answer, status := analyzeReceiptResponse{Error: "收據辨識失敗"}, http.StatusInternalServerError
		if errors.Is(err, domain.ErrUnsupportedCurrency) {
			answer.Error, status = "收據的幣別不是 TWD 或 JPY，請換算後手動輸入", http.StatusUnprocessableEntity
		}
		answer.ReceiptToken = h.receipts.put(imgBytes)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(answer)
		return
	}

	// The form shows the day, so a misread one is the user's to correct; only a
	// day that cannot be right is withheld, leaving the form at today. Without
	// the trip its dates cannot be checked, and the undated-trip bounds apply.
	selected, err := h.tripFor(ctx, r)
	if err != nil {
		slog.WarnContext(ctx, "Failed to resolve the trip of a scanned receipt; checking its day without it", "error", err)
		selected = domain.Trip{}
	}
	shoppedAt, dayNote := h.scannedDay(r, caller, selected, analysis)

	var wireItems []receiptItemWire
	for _, item := range analysis.Items {
		wireItems = append(wireItems, receiptItemWire{
			Name:     format.ReceiptName(item),
			Price:    item.Price,
			Category: item.Category,
		})
	}

	_ = json.NewEncoder(w).Encode(analyzeReceiptResponse{
		Success:      true,
		Summary:      analysis.Summary,
		Currency:     analysis.Currency,
		Total:        analysis.Total,
		Category:     analysis.Category,
		Method:       analysis.PaymentMethod,
		ShoppedAt:    shoppedAt,
		ReceiptDay:   dateOnly(analysis.Date),
		DayNote:      dayNote,
		ReceiptToken: h.receipts.put(imgBytes),
		ReceiptItems: wireItems,
	})
}

// scannedDay is the day to file a scanned receipt under on the trip, empty when
// the form should stay at today, and the note that says why it does.
func (h *Handler) scannedDay(r *http.Request, caller int64, selected domain.Trip, analysis *domain.ReceiptAnalysis) (shoppedAt, note string) {
	now := h.nowFor(r, caller, selected)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	day := expense.ReceiptDay(analysis, selected, today)
	if day.Equal(analysis.Date) {
		shoppedAt = dateOnly(day)
	}
	return shoppedAt, format.ReceiptDayNote(analysis, day)
}

func dateOnly(day time.Time) string {
	if day.IsZero() {
		return ""
	}
	return day.Format(time.DateOnly)
}

// handleReceiptDay answers which day a receipt already scanned goes under on the
// trip the form was switched to; printed is the receipt's own, empty when unread.
func (h *Handler) handleReceiptDay(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireAuth(w, r)
	if !ok {
		return
	}
	var printed time.Time
	if raw := r.FormValue("printed"); raw != "" {
		var err error
		if printed, err = time.Parse(time.DateOnly, raw); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid day")
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	selected, err := h.tripFor(ctx, r)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to resolve the trip of a scanned receipt", "error", err)
		writeJSONError(w, http.StatusNotFound, "trip not found")
		return
	}
	shoppedAt, note := h.scannedDay(r, caller, selected, &domain.ReceiptAnalysis{Date: printed})
	writeJSON(w, http.StatusOK, map[string]string{"shopped_at": shoppedAt, "day_note": note})
}

// handleFindDuplicate answers whether the receipt in the form looks filed
// already, as the bot's card warns; the form asks again when its day or total changes.
func (h *Handler) handleFindDuplicate(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAuth(w, r); !ok {
		return
	}
	day, dayErr := time.Parse(time.DateOnly, r.FormValue("day"))
	total, totalErr := strconv.ParseUint(r.FormValue("total"), 10, 64)
	currency, currencyErr := domain.ParseCurrency(r.FormValue("currency"))
	if err := errors.Join(dayErr, totalErr, currencyErr); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid receipt")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	selected, err := h.tripFor(ctx, r)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to resolve the trip to look for a duplicate", "error", err)
		writeJSONError(w, http.StatusNotFound, "trip not found")
		return
	}
	found, err := h.expenseService.FindDuplicate(ctx, selected, day, currency, total)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to look for an earlier filing of the receipt", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to look for a duplicate")
		return
	}
	note := ""
	if found != nil {
		note = format.DuplicateNote(found.Name, found.Lines)
	}
	writeJSON(w, http.StatusOK, map[string]string{"note": note})
}

// lineParticipants are the people one 逐項分攤 line names, blanks dropped; nil
// when it names nobody, which shares the line with everyone on the expense.
func lineParticipants(ids []string) []string {
	var out []string
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func participantsOf(r *http.Request) []string {
	var participants []string
	for _, id := range r.Form["participants"] {
		if id = strings.TrimSpace(id); id != "" {
			participants = append(participants, id)
		}
	}
	return participants
}

func (h *Handler) renderResult(w http.ResponseWriter, r *http.Request, data resultData) {
	if err := components.Result(data.Success, data.Title, data.Description).Render(r.Context(), w); err != nil {
		slog.ErrorContext(r.Context(), "Failed to render result", "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}
