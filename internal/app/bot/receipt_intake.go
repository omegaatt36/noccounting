package bot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
)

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
	receipt.Duplicate = h.duplicateNote(c.Sender().ID, "", current, receipt.Day, *analysis)
	// The count above is checked before the photo is read; photos of one album
	// pass it together, so the store has the last word.
	if _, ok := h.receipts.Add(c.Sender().ID, receipt); !ok {
		return show(c, status, fmt.Sprintf("⚠️ 已有 %d 張收據待確認，這張沒有記下，請先處理後再傳", maxPendingReceipts))
	}

	msg, keyboard := h.renderReceiptMessage(receipt)
	return show(c, status, msg, keyboard)
}
