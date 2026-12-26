package bot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/omegaatt36/noccounting/domain"
)

// queuedAnalyzer answers each read with the next result, and keeps the photos it was given.
type queuedAnalyzer struct {
	results []*domain.ReceiptAnalysis
	errs    []error
	photos  [][]byte
}

func (q *queuedAnalyzer) Analyze(_ context.Context, photo []byte) (*domain.ReceiptAnalysis, error) {
	q.photos = append(q.photos, photo)
	n := len(q.photos) - 1
	return q.results[n], q.errs[n]
}

func TestUnreadReceipt_IsReadAgainFromTheSamePhoto(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	analyzer := &queuedAnalyzer{results: []*domain.ReceiptAnalysis{nil, nil, newTestAnalysis()}, errs: []error{errors.New("503"), errors.New("503"), nil}}
	h := newTestHandler(repo, analyzer)
	id, api := readOne(t, h)
	if !strings.Contains(api.lastEdit(), "照片還留著") || !strings.Contains(strings.Join(buttonData(lastMarkup(api)), " "), "reread|"+id) {
		t.Fatalf("card = %q, want the photo kept and a way to read it again", api.lastEdit())
	}

	receiptTap(t, h, api, receiptData("reread", id))
	if !strings.Contains(api.lastEdit(), "照片還留著") {
		t.Fatalf("card = %q after failing again, want the same choice", api.lastEdit())
	}
	receiptTap(t, h, api, receiptData("reread", id))
	if card := api.lastEdit(); !strings.Contains(card, "松屋 午餐") || strings.Contains(card, "無法辨識") {
		t.Fatalf("card = %q, want the receipt read", card)
	}
	if strings.Contains(strings.Join(buttonData(lastMarkup(api)), " "), "reread") {
		t.Error("a receipt that was read still offers to be read again")
	}
	if len(analyzer.photos) != 3 || !bytes.Equal(analyzer.photos[0], analyzer.photos[2]) {
		t.Errorf("read %d photos, want the first one three times", len(analyzer.photos))
	}

	receiptTap(t, h, api, receiptData("single", id))
	if len(repo.createdExpenses) != 1 || repo.createdExpenses[0].ReceiptURL != "file-id" {
		t.Fatalf("filed %+v, want it with its photo", repo.createdExpenses)
	}
}

func TestUnreadReceipt_FilledInByHandKeepsItsPhoto(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	h := newTestHandler(repo, &stubReceiptAnalyzer{err: fmt.Errorf("%w: USD", domain.ErrUnsupportedCurrency)})
	id, api := readOne(t, h)
	if !strings.Contains(api.lastEdit(), "換算成 NT$") || strings.Contains(strings.Join(buttonData(lastMarkup(api)), " "), "reread") {
		t.Fatalf("card = %q, want the amount asked for in the trip's currency and no second read", api.lastEdit())
	}

	receiptTap(t, h, api, receiptData("total", id))
	typeText(t, h, api, "640")
	if strings.Contains(api.lastEdit(), "換算") {
		t.Errorf("card = %q still asks for the total", api.lastEdit())
	}
	receiptTap(t, h, api, receiptData("single", id))
	if len(repo.createdExpenses) != 1 {
		t.Fatalf("filed %d expenses, want 1", len(repo.createdExpenses))
	}
	if filed := repo.createdExpenses[0]; filed.Price != 640 || filed.Currency != domain.CurrencyTWD || filed.ReceiptURL != "file-id" {
		t.Errorf("filed %+v, want NT$640 with the photo", filed)
	}
}

func TestUnreadReceipt_CancelledWhileReadAgainStaysCancelled(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{err: errors.New("503")})
	id, api := readOne(t, h)
	h.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { r.Rereading = true })
	before := len(api.edited)
	receiptTap(t, h, api, receiptData("reread", id))
	if len(api.edited) != before {
		t.Error("a second tap read the photo twice at once")
	}
	h.receipts.Clear(testTelegramUserID)
	receiptTap(t, h, api, receiptData("reread", id))
	if h.receipts.Count(testTelegramUserID) != 0 {
		t.Error("a cancelled receipt came back")
	}
}

type spyBody struct {
	io.Reader
	closed bool
}

func (s *spyBody) Close() error {
	s.closed = true
	return nil
}

func TestHandlePhoto_ClosesTheDownload(t *testing.T) {
	body := &spyBody{Reader: strings.NewReader("image")}
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	if err := h.handlePhoto(newPhotoContext(&spyBotAPI{fileReader: body})); err != nil {
		t.Fatal(err)
	}
	if !body.closed {
		t.Error("the photo's download was left open")
	}
}
