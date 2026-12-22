package webapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
)

// handleReceiptImage shows an expense's receipt, fetched from TREK with the
// bot's session, so the Mini App needs no TREK login to display it.
func (h *Handler) handleReceiptImage(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAuth(w, r); !ok {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		http.Error(w, "missing expense id", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	selected, err := h.tripFor(ctx, r)
	if err != nil {
		http.Error(w, "trip not found", http.StatusNotFound)
		return
	}
	image, err := h.expenseService.ReceiptImage(ctx, selected, id)
	if err != nil {
		slog.Warn("Failed to read a receipt image", "error", err, "id", id)
		http.Error(w, "receipt not found", http.StatusNotFound)
		return
	}

	// Only a picture is served: a receipt TREK holds as some other file stays in TREK.
	contentType := receiptContentType(image)
	if !strings.HasPrefix(contentType, "image/") {
		http.Error(w, "receipt is not an image", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(image)
}

type attachReceiptResponse struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// handleAttachReceipt adds a photo to an expense that is already filed, without
// reading it: the expense's fields stay as they are.
func (h *Handler) handleAttachReceipt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fail := func(status int, message string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(attachReceiptResponse{Error: message})
	}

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
	if _, ok := h.requireAuth(w, r); !ok {
		return
	}

	id := strings.TrimSpace(r.FormValue("id"))
	if id == "" {
		fail(http.StatusBadRequest, "缺少消費 id")
		return
	}
	file, _, err := r.FormFile("receipt")
	if err != nil {
		fail(http.StatusBadRequest, "缺少收據圖片")
		return
	}
	defer file.Close()
	image, err := io.ReadAll(file)
	if err != nil || len(image) == 0 {
		fail(http.StatusBadRequest, "讀取收據圖片失敗")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	selected, err := h.tripFor(ctx, r)
	if err != nil {
		fail(http.StatusNotFound, "找不到這趟旅行")
		return
	}
	if err := h.expenseService.AttachReceipt(ctx, selected, id, image); err != nil {
		slog.Error("Failed to attach a receipt", "error", err, "id", id)
		fail(http.StatusInternalServerError, "附上收據失敗，請稍後再試")
		return
	}
	_ = json.NewEncoder(w).Encode(attachReceiptResponse{Success: true})
}

// heifBrands are the ISO-BMFF brands of HEIC and HEIF photos, as an iPhone saves them.
var heifBrands = []string{"heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1"}

// receiptContentType is http.DetectContentType, which does not know HEIC: an
// iPhone photo uploaded as it is would be refused as not a picture, though the
// Telegram app on an iPhone can show it.
func receiptContentType(image []byte) string {
	if len(image) >= 12 && string(image[4:8]) == "ftyp" && slices.Contains(heifBrands, string(image[8:12])) {
		return "image/heic"
	}
	return http.DetectContentType(image)
}
