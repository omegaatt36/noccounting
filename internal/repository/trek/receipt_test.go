package trek_test

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/repository/trek"
)

func withReceipts(item map[string]any, receipts ...map[string]any) map[string]any {
	list := make([]any, 0, len(receipts))
	for _, receipt := range receipts {
		list = append(list, receipt)
	}
	item["receipts"] = list
	return item
}

func TestReceiptImage_DownloadsTheExpensesReceipt(t *testing.T) {
	stub := newCreateStub(t)
	stub.listing = listingOf(t, withReceipts(ramenItem(), map[string]any{"id": 5, "url": "/api/trips/3/files/5/download"}))
	stub.download = "jpeg-bytes"
	repo := stub.repo(t, domain.CurrencyTWD, nil)

	got, err := repo.repo.ReceiptImage(context.Background(), repo.trip, strconv.Itoa(createItemID))
	if err != nil {
		t.Fatalf("ReceiptImage() error = %v", err)
	}
	if string(got) != "jpeg-bytes" {
		t.Errorf("ReceiptImage() = %q, want the file TREK serves", got)
	}
}

func TestReceiptImage_FollowsOnlyThisTripsFiles(t *testing.T) {
	for _, url := range []string{"https://evil.example/receipt.jpg", "/api/trips/4/files/5/download", "/api/trips/3/files/../../admin/download", ""} {
		t.Run(url, func(t *testing.T) {
			stub := newCreateStub(t)
			stub.listing = listingOf(t, withReceipts(ramenItem(), map[string]any{"id": 5, "url": url}))
			repo := stub.repo(t, domain.CurrencyTWD, nil)

			_, err := repo.repo.ReceiptImage(context.Background(), repo.trip, strconv.Itoa(createItemID))
			if err == nil {
				t.Fatal("ReceiptImage() = nil error, want a refusal")
			}
			if url == "" && !errors.Is(err, trek.ErrNoReceipt) {
				t.Errorf("ReceiptImage() error = %v, want ErrNoReceipt", err)
			}
			for _, call := range stub.callsSeen() {
				if call.path != "/api/trips/3/budget" && call.path != "/api/auth/login" {
					t.Errorf("fetched %s %s for a receipt outside the trip", call.method, call.path)
				}
			}
		})
	}
}

func TestAttachReceipt_KeepsTheReceiptsTheExpenseHas(t *testing.T) {
	stub := newCreateStub(t)
	stub.listing = listingOf(t, withReceipts(ramenItem(), map[string]any{"id": 5, "url": "/api/trips/3/files/5/download"}))
	repo := stub.repo(t, domain.CurrencyTWD, nil)

	if err := repo.repo.AttachReceipt(context.Background(), repo.trip, strconv.Itoa(createItemID), "9"); err != nil {
		t.Fatalf("AttachReceipt() error = %v", err)
	}

	var put *createCall
	calls := stub.callsSeen()
	for i := range calls {
		if calls[i].method == "PUT" {
			put = &calls[i]
		}
	}
	if put == nil || put.path != "/api/trips/3/budget/"+strconv.Itoa(createItemID) {
		t.Fatalf("calls = %+v, want a PUT on the expense", calls)
	}
	if put.body != `{"receipt_file_ids":[5,9]}` {
		t.Errorf("body = %s, want the old receipt kept beside the new one", put.body)
	}
}

func TestTrashFile_LeavesAPhotoAnExpenseStillLinks(t *testing.T) {
	for _, tt := range []struct {
		name   string
		linked int
		want   bool
	}{{"nothing links it", 6, true}, {"an expense links it", 5, false}} {
		t.Run(tt.name, func(t *testing.T) {
			stub := newCreateStub(t)
			stub.listing = listingOf(t, withReceipts(ramenItem(), map[string]any{"id": tt.linked, "url": "/api/trips/3/files/x/download"}))
			repo := stub.repo(t, domain.CurrencyTWD, nil)

			trashed, err := repo.repo.TrashFile(context.Background(), repo.trip, "5")
			if err != nil {
				t.Fatalf("TrashFile() error = %v", err)
			}
			deleted := false
			for _, call := range stub.callsSeen() {
				deleted = deleted || (call.method == http.MethodDelete && call.path == "/api/trips/3/files/5")
			}
			if trashed != tt.want || deleted != tt.want {
				t.Errorf("trashed = %v and asked TREK = %v, want %v", trashed, deleted, tt.want)
			}
		})
	}
}
