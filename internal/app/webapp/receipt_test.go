package webapp

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/omegaatt36/noccounting/domain"
)

// pngHeader is enough of a PNG for http.DetectContentType to call it one.
var pngHeader = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

func TestHandleReceiptImage_ServesTheReceiptAsAPicture(t *testing.T) {
	handler, _ := devHandler(t, &stubAccountingRepo{receipts: map[string][]byte{"12": pngHeader}}, twoTrips{})

	w := get(t, handler.handleReceiptImage, "/api/expense/receipt?id=12&trip_id=3")

	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), pngHeader) {
		t.Errorf("got %d %q %q, want the PNG", w.Code, w.Header().Get("Content-Type"), w.Body.Bytes())
	}
}

func TestHandleReceiptImage_ServesAnIPhonePhotoAsHEIC(t *testing.T) {
	heic := []byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic")
	handler, _ := devHandler(t, &stubAccountingRepo{receipts: map[string][]byte{"12": heic}}, twoTrips{})

	w := get(t, handler.handleReceiptImage, "/api/expense/receipt?id=12&trip_id=3")

	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/heic" {
		t.Errorf("got %d %q, want the photo served as image/heic", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestHandleReceiptImage_AnythingButAPictureIsNotServed(t *testing.T) {
	handler, _ := devHandler(t, &stubAccountingRepo{receipts: map[string][]byte{"12": []byte("<html><script>alert(1)</script>")}}, twoTrips{})

	for _, target := range []string{"/api/expense/receipt?id=12&trip_id=3", "/api/expense/receipt?id=99&trip_id=3"} {
		if w := get(t, handler.handleReceiptImage, target); w.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, w.Code)
		}
	}
}

func TestHandleAttachReceipt_UploadsAndLinksThePhoto(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler, _ := devHandler(t, repo, twoTrips{})

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("id", "12")
	_ = form.WriteField("trip_id", "3")
	part, _ := form.CreateFormFile("receipt", "receipt.jpg")
	_, _ = part.Write(pngHeader)
	_ = form.Close()
	req := httptest.NewRequest("POST", "/api/expense/receipt", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()

	handler.handleAttachReceipt(w, req)

	var answer attachReceiptResponse
	_ = json.NewDecoder(w.Body).Decode(&answer)
	if w.Code != http.StatusOK || !answer.Success {
		t.Fatalf("got %d %+v, want success", w.Code, answer)
	}
	if repo.uploads != 1 || !slices.Equal(repo.attached, []string{"12:file-id"}) {
		t.Errorf("uploads %d, attached %v; want the photo uploaded once and linked to 12", repo.uploads, repo.attached)
	}
}

func TestHandleExpenseList_MarksRowsThatHaveAReceipt(t *testing.T) {
	repo := &stubAccountingRepo{expenses: []domain.Expense{
		{ID: "1", Name: "松屋", Price: 650, Currency: domain.CurrencyTWD, Category: domain.CategoryFood, Method: domain.PaymentMethodCash, ReceiptURL: "/api/trips/3/files/5/download"},
	}}
	handler, _ := devHandler(t, repo, twoTrips{})

	body := get(t, handler.handleExpenseList, "/partial/expenses?trip_id=3").Body.String()

	if !strings.Contains(body, "有收據照片") || !strings.Contains(body, `&#34;has_receipt&#34;:true`) {
		t.Errorf("the list does not mark the receipt:\n%s", body)
	}
}
