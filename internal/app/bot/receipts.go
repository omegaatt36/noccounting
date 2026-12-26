package bot

import (
	"crypto/rand"
	"encoding/hex"
	"maps"
	"slices"
	"sync"
	"time"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
)

const (
	// pendingReceiptTTL lets a day's receipts be sent as they come and filed in the evening.
	pendingReceiptTTL = 24 * time.Hour
	// maxPendingReceipts is one Telegram album, the most photos a person sends at once.
	maxPendingReceipts = 10
	// maxPendingImageBytes bounds the photos everyone's waiting receipts hold in
	// memory. Photos sent as such are a few hundred KB each; only files, of up to
	// 20 MB, get near it.
	maxPendingImageBytes = 100 << 20
)

// PendingReceipt is a read receipt waiting for its sender to choose how to file it.
type PendingReceipt struct {
	ID   string
	Trip domain.Trip
	// CanMove is set when there is another trip to file it under, and FitsTrip
	// names one whose days hold the receipt's day when Trip's do not.
	CanMove  bool
	FitsTrip string
	// TripCurrency is set for a typed line that named no currency, whose amount
	// is in the trip's whichever trip that is.
	TripCurrency bool

	Analysis *domain.ReceiptAnalysis
	Image    []byte
	// ReceiptURL is Image once uploaded, kept from a filing that failed after it.
	ReceiptURL string
	// Tried is set once a filing failed, which may still have gone through.
	Tried bool
	// Day is the day the receipt is filed under, chosen when it was read.
	Day time.Time
	// DayChosen is set once the sender typed the day, so the card stops
	// explaining how the day was picked.
	DayChosen bool
	ReadAt    time.Time
	// Duplicate says what the receipt may already have been filed or sent as,
	// empty when nothing looks like it.
	Duplicate string
	// Card is the message showing the receipt, nil until it is shown, so a
	// tap on another card's 全部整筆記 can turn it into what was filed.
	Card *tele.Message
	// Unread is why the photo could not be read, nil when it was. Its amount is
	// typed by hand, in the trip's currency.
	Unread error
	// Rereading is set while the photo is read again, so a second tap does not.
	Rereading bool
}

// PendingReceipts keeps each read receipt under an id of its own, which its
// buttons carry. Photos sent together are read at the same time and each one
// finishes on its own, so one slot per person let the last to finish replace
// the others, and a button under the first photo filed the last.
type PendingReceipts struct {
	mu     sync.Mutex
	byUser map[int64]map[string]*PendingReceipt
	now    func() time.Time
}

func NewPendingReceipts() *PendingReceipts {
	return &PendingReceipts{byUser: make(map[int64]map[string]*PendingReceipt), now: time.Now}
}

// Add files the receipt under a new id and returns it, or reports false when
// the person already has maxPendingReceipts waiting, or when its photo does not
// fit in maxPendingImageBytes.
func (p *PendingReceipts) Add(userID int64, receipt *PendingReceipt) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	held := p.imageBytesLocked()
	pending := p.liveLocked(userID)
	if len(pending) >= maxPendingReceipts {
		return "", false
	}
	if len(receipt.Image) > 0 && held+len(receipt.Image) > maxPendingImageBytes {
		return "", false
	}
	if pending == nil {
		pending = make(map[string]*PendingReceipt)
		p.byUser[userID] = pending
	}

	receipt.ID = newReceiptID()
	receipt.ReadAt = p.now()
	pending[receipt.ID] = receipt
	return receipt.ID, true
}

// Update runs change on the receipt under the lock, so two taps do not change or
// read it at once; change must not call back into the store. It reports false
// for a receipt that is gone.
func (p *PendingReceipts) Update(userID int64, id string, change func(*PendingReceipt)) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	receipt, ok := p.liveLocked(userID)[id]
	if !ok {
		return false
	}
	change(receipt)
	return true
}

// Take removes the receipt and returns it: of two taps on its buttons only the first gets it, so it is filed once.
func (p *PendingReceipts) Take(userID int64, id string) *PendingReceipt {
	p.mu.Lock()
	defer p.mu.Unlock()

	pending := p.liveLocked(userID)
	receipt, ok := pending[id]
	if !ok {
		return nil
	}
	delete(pending, id)
	return receipt
}

// Restore puts back a receipt whose filing failed, under the id its buttons
// carry, with a full wait ahead of it.
func (p *PendingReceipts) Restore(userID int64, receipt *PendingReceipt) {
	p.mu.Lock()
	defer p.mu.Unlock()

	pending := p.liveLocked(userID)
	if pending == nil {
		pending = make(map[string]*PendingReceipt)
		p.byUser[userID] = pending
	}
	receipt.ReadAt = p.now()
	pending[receipt.ID] = receipt
}

// IDs lists the person's waiting receipts.
func (p *PendingReceipts) IDs(userID int64) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	ids := make([]string, 0, len(p.liveLocked(userID)))
	for id := range p.liveLocked(userID) {
		ids = append(ids, id)
	}
	return ids
}

// TakeBatch removes and returns, oldest first, every waiting receipt of the
// person that can be filed whole without a look: it has a total and nothing
// warned that it may be a duplicate. left counts the receipts that stay.
func (p *PendingReceipts) TakeBatch(userID int64) (taken []*PendingReceipt, left int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	pending := p.liveLocked(userID)
	for id, receipt := range pending {
		if receipt.Analysis.Total == 0 || receipt.Duplicate != "" {
			left++
			continue
		}
		taken = append(taken, receipt)
		delete(pending, id)
	}
	slices.SortFunc(taken, func(a, b *PendingReceipt) int { return a.ReadAt.Compare(b.ReadAt) })
	return taken, left
}

// Clear drops every receipt the person has waiting and returns them.
func (p *PendingReceipts) Clear(userID int64) []*PendingReceipt {
	p.mu.Lock()
	defer p.mu.Unlock()

	dropped := slices.Collect(maps.Values(p.liveLocked(userID)))
	delete(p.byUser, userID)
	return dropped
}

func (p *PendingReceipts) Count(userID int64) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.liveLocked(userID))
}

// Similar reports whether another of the person's waiting receipts, not the one
// under exceptID, is for total in currency on day: the same photo sent twice.
func (p *PendingReceipts) Similar(userID int64, exceptID string, day time.Time, currency domain.Currency, total uint64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, receipt := range p.liveLocked(userID) {
		if id != exceptID && receipt.Day.Equal(day) &&
			receipt.Analysis.Currency == currency && receipt.Analysis.Total == total {
			return true
		}
	}
	return false
}

// imageBytesLocked is what everyone's waiting photos take. Going through
// everyone drops the expired ones too, also of a person who never comes back.
func (p *PendingReceipts) imageBytesLocked() int {
	var held int
	for userID := range p.byUser {
		for _, receipt := range p.liveLocked(userID) {
			held += len(receipt.Image)
		}
	}
	return held
}

// liveLocked drops the person's expired receipts and returns the rest.
func (p *PendingReceipts) liveLocked(userID int64) map[string]*PendingReceipt {
	pending := p.byUser[userID]
	for id, receipt := range pending {
		if p.now().Sub(receipt.ReadAt) > pendingReceiptTTL {
			delete(pending, id)
		}
	}
	if len(pending) == 0 {
		delete(p.byUser, userID)
		return nil
	}
	return pending
}

// newReceiptID is short because it travels in callback data, which Telegram caps at 64 bytes.
func newReceiptID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
