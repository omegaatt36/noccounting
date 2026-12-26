package bot

import (
	"sync"
	"testing"
	"time"

	"github.com/omegaatt36/noccounting/domain"
)

func pendingFor(summary string) *PendingReceipt {
	return &PendingReceipt{Analysis: &domain.ReceiptAnalysis{Summary: summary}}
}

func TestPendingReceipts_KeepsEachReceiptUnderItsOwnID(t *testing.T) {
	store := NewPendingReceipts()
	lunch, _ := store.Add(7, pendingFor("lunch"))
	dinner, _ := store.Add(7, pendingFor("dinner"))

	if lunch == dinner {
		t.Fatalf("both receipts got id %q", lunch)
	}
	if got := store.Take(7, lunch); got == nil || got.Analysis.Summary != "lunch" {
		t.Fatalf("Take(lunch) = %+v, want the lunch receipt", got)
	}
	if got := store.Take(8, dinner); got != nil {
		t.Errorf("another person took %+v", got)
	}
	if got := store.Count(7); got != 1 {
		t.Errorf("Count() = %d, want the dinner receipt left", got)
	}
}

func TestPendingReceipts_TakeHandsAReceiptToOnlyOneCaller(t *testing.T) {
	store := NewPendingReceipts()
	id, _ := store.Add(7, pendingFor("lunch"))

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		winner int
	)
	for range 20 {
		wg.Go(func() {
			if store.Take(7, id) != nil {
				mu.Lock()
				winner++
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	if winner != 1 {
		t.Fatalf("%d callers took the receipt, want exactly 1", winner)
	}
}

func TestPendingReceipts_RefusesPastTheLimit(t *testing.T) {
	store := NewPendingReceipts()
	for range maxPendingReceipts {
		if _, ok := store.Add(7, pendingFor("x")); !ok {
			t.Fatal("refused a receipt under the limit")
		}
	}

	if _, ok := store.Add(7, pendingFor("x")); ok {
		t.Error("kept a receipt past the limit")
	}
	if _, ok := store.Add(8, pendingFor("x")); !ok {
		t.Error("one person's receipts counted against another's")
	}
}

func TestPendingReceipts_RefusesPhotosPastTheMemoryLimit(t *testing.T) {
	store := NewPendingReceipts()
	withImage := func(size int) *PendingReceipt {
		receipt := pendingFor("x")
		receipt.Image = make([]byte, size)
		return receipt
	}
	first, ok := store.Add(7, withImage(maxPendingImageBytes))
	if !ok {
		t.Fatal("refused a photo that just fits")
	}

	if _, ok := store.Add(8, withImage(1)); ok {
		t.Error("kept a photo past the limit, which everyone shares")
	}
	if _, ok := store.Add(8, pendingFor("typed")); !ok {
		t.Error("refused a typed expense, which holds no photo")
	}
	store.Take(7, first)
	if _, ok := store.Add(8, withImage(1)); !ok {
		t.Error("refused a photo after the large one was filed")
	}
}

func TestPendingReceipts_LetsGoOfAPersonWhoNeverComesBack(t *testing.T) {
	store := NewPendingReceipts()
	clock := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return clock }
	store.Add(7, pendingFor("lunch"))

	clock = clock.Add(pendingReceiptTTL + time.Minute)
	store.Add(8, pendingFor("dinner"))

	if _, held := store.byUser[7]; held {
		t.Error("the expired receipt is still held after someone else sent one")
	}
}

func TestPendingReceipts_ForgetsExpiredReceipts(t *testing.T) {
	store := NewPendingReceipts()
	clock := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return clock }
	id, _ := store.Add(7, pendingFor("lunch"))

	clock = clock.Add(pendingReceiptTTL + time.Second)

	if got := store.Take(7, id); got != nil {
		t.Errorf("took an expired receipt: %+v", got)
	}
	if ok := store.Update(7, id, func(*PendingReceipt) {}); ok {
		t.Error("updated an expired receipt")
	}
}
