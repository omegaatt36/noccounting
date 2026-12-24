package bot

import (
	"sync"
	"time"

	"github.com/omegaatt36/noccounting/domain"
)

// filedReceiptTTL is how long a filed receipt's card can still edit or undo it.
// Past it the buttons answer that the receipt is gone, and /edit still works.
const filedReceiptTTL = time.Hour

// FiledReceipt is what one receipt card was filed as.
type FiledReceipt struct {
	Trip domain.Trip
	// Expenses carry the IDs TREK gave them, with the name and amount the card showed.
	Expenses []domain.Expense
	// PhotoID is the receipt photo's file on the trip, empty when there is none.
	PhotoID string
	FiledAt time.Time
}

// FiledReceipts keeps filed receipts under the id their card had while pending,
// so the card's edit and undo buttons reach the expenses it created.
type FiledReceipts struct {
	mu     sync.Mutex
	byUser map[int64]map[string]*FiledReceipt
	// undone remembers when a receipt was taken for undo, so a later tap on
	// its card can say it is already undone instead of that it expired.
	undone map[int64]map[string]time.Time
	now    func() time.Time
}

func NewFiledReceipts() *FiledReceipts {
	return &FiledReceipts{
		byUser: make(map[int64]map[string]*FiledReceipt),
		undone: make(map[int64]map[string]time.Time),
		now:    time.Now,
	}
}

func (f *FiledReceipts) Put(userID int64, id string, receipt *FiledReceipt) {
	f.mu.Lock()
	defer f.mu.Unlock()

	filed := f.liveLocked(userID)
	if filed == nil {
		filed = make(map[string]*FiledReceipt)
		f.byUser[userID] = filed
	}
	receipt.FiledAt = f.now()
	filed[id] = receipt
}

// Get returns the filed receipt, or nil once it has expired or been undone.
func (f *FiledReceipts) Get(userID int64, id string) *FiledReceipt {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.liveLocked(userID)[id]
}

// Take removes and returns the filed receipt, so two taps on undo delete it once.
func (f *FiledReceipts) Take(userID int64, id string) *FiledReceipt {
	f.mu.Lock()
	defer f.mu.Unlock()

	filed := f.liveLocked(userID)
	receipt := filed[id]
	delete(filed, id)
	if receipt != nil {
		undone := f.undoneLocked(userID)
		if undone == nil {
			undone = make(map[string]time.Time)
			f.undone[userID] = undone
		}
		undone[id] = f.now()
	}
	return receipt
}

// Undone reports a receipt taken for undo within the last filedReceiptTTL.
func (f *FiledReceipts) Undone(userID int64, id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.undoneLocked(userID)[id]
	return ok
}

func (f *FiledReceipts) undoneLocked(userID int64) map[string]time.Time {
	undone := f.undone[userID]
	cutoff := f.now().Add(-filedReceiptTTL)
	for id, at := range undone {
		if at.Before(cutoff) {
			delete(undone, id)
		}
	}
	if len(undone) == 0 {
		delete(f.undone, userID)
		return nil
	}
	return undone
}

// Restore puts back a receipt whose undo failed, keeping its original filing time.
func (f *FiledReceipts) Restore(userID int64, id string, receipt *FiledReceipt) {
	f.mu.Lock()
	defer f.mu.Unlock()

	filed := f.liveLocked(userID)
	if filed == nil {
		filed = make(map[string]*FiledReceipt)
		f.byUser[userID] = filed
	}
	filed[id] = receipt
	delete(f.undoneLocked(userID), id)
}

func (f *FiledReceipts) liveLocked(userID int64) map[string]*FiledReceipt {
	filed := f.byUser[userID]
	cutoff := f.now().Add(-filedReceiptTTL)
	for id, receipt := range filed {
		if receipt.FiledAt.Before(cutoff) {
			delete(filed, id)
		}
	}
	if len(filed) == 0 {
		delete(f.byUser, userID)
		return nil
	}
	return filed
}
