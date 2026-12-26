package bot

import (
	"errors"
	"time"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
)

// The records are what the files hold. They spell their fields out rather than
// store the domain types, so that renaming one of those neither loses a waiting
// receipt nor changes the key it is filed under.

type tripRecord struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Currency  string    `json:"currency"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
}

func newTripRecord(t domain.Trip) tripRecord {
	return tripRecord{ID: t.ID, Title: t.Title, Currency: string(t.Currency), StartDate: t.StartDate, EndDate: t.EndDate}
}

func (r tripRecord) trip() domain.Trip {
	return domain.Trip{ID: r.ID, Title: r.Title, Currency: domain.Currency(r.Currency), StartDate: r.StartDate, EndDate: r.EndDate}
}

type itemRecord struct {
	Name           string   `json:"name"`
	NameZH         string   `json:"name_zh"`
	Price          int64    `json:"price"`
	Category       string   `json:"category"`
	ParticipantIDs []string `json:"participant_ids"`
}

type analysisRecord struct {
	Summary       string       `json:"summary"`
	Items         []itemRecord `json:"items"`
	Currency      string       `json:"currency"`
	Total         uint64       `json:"total"`
	Category      string       `json:"category"`
	PaymentMethod string       `json:"payment_method"`
	Date          time.Time    `json:"date"`
}

func newAnalysisRecord(a *domain.ReceiptAnalysis) analysisRecord {
	record := analysisRecord{
		Summary: a.Summary, Currency: string(a.Currency), Total: a.Total,
		Category: string(a.Category), PaymentMethod: string(a.PaymentMethod), Date: a.Date,
	}
	for _, item := range a.Items {
		record.Items = append(record.Items, itemRecord{
			Name: item.Name, NameZH: item.NameZH, Price: item.Price,
			Category: string(item.Category), ParticipantIDs: item.ParticipantIDs,
		})
	}
	return record
}

func (r analysisRecord) analysis() *domain.ReceiptAnalysis {
	analysis := &domain.ReceiptAnalysis{
		Summary: r.Summary, Currency: domain.Currency(r.Currency), Total: r.Total,
		Category: domain.Category(r.Category), PaymentMethod: domain.PaymentMethod(r.PaymentMethod), Date: r.Date,
	}
	for _, item := range r.Items {
		analysis.Items = append(analysis.Items, domain.ReceiptItem{
			Name: item.Name, NameZH: item.NameZH, Price: item.Price,
			Category: domain.Category(item.Category), ParticipantIDs: item.ParticipantIDs,
		})
	}
	return analysis
}

// work is what was being done with a receipt, which a restart cuts short.
type work string

const (
	workNone    work = ""
	workReading work = "reading"
	workFiling  work = "filing"
)

// Why a photo could not be read, as far as its card tells them apart.
const (
	unreadCurrency = "currency"
	unreadOther    = "other"
)

var (
	errUnreadBefore = errors.New("the photo could not be read before the restart")
	errReadCutShort = errors.New("a restart cut reading the photo short")
)

type cardRecord struct {
	ChatID    int64 `json:"chat_id"`
	MessageID int   `json:"message_id"`
}

type pendingRecord struct {
	Version int   `json:"version"`
	UserID  int64 `json:"user_id"`
	// Work is what a restart now would cut short.
	Work         work           `json:"work,omitempty"`
	Trip         tripRecord     `json:"trip"`
	CanMove      bool           `json:"can_move"`
	FitsTrip     string         `json:"fits_trip"`
	TripCurrency bool           `json:"trip_currency"`
	Analysis     analysisRecord `json:"analysis"`
	PhotoBytes   int            `json:"photo_bytes"`
	ReceiptURL   string         `json:"receipt_url"`
	Tried        bool           `json:"tried"`
	Day          time.Time      `json:"day"`
	DayChosen    bool           `json:"day_chosen"`
	ReadAt       time.Time      `json:"read_at"`
	Duplicate    string         `json:"duplicate"`
	Card         *cardRecord    `json:"card"`
	Unread       string         `json:"unread,omitempty"`
}

func newPendingRecord(userID int64, p *PendingReceipt, now work) pendingRecord {
	record := pendingRecord{
		Version: recordVersion, UserID: userID, Work: now,
		Trip: newTripRecord(p.Trip), CanMove: p.CanMove, FitsTrip: p.FitsTrip, TripCurrency: p.TripCurrency,
		Analysis: newAnalysisRecord(p.Analysis), PhotoBytes: p.PhotoBytes, ReceiptURL: p.ReceiptURL,
		Tried: p.Tried, Day: p.Day, DayChosen: p.DayChosen, ReadAt: p.ReadAt, Duplicate: p.Duplicate,
	}
	if p.Card != nil && p.Card.Chat != nil {
		record.Card = &cardRecord{ChatID: p.Card.Chat.ID, MessageID: p.Card.ID}
	}
	switch {
	case p.Unread == nil:
	case errors.Is(p.Unread, domain.ErrUnsupportedCurrency):
		record.Unread = unreadCurrency
	default:
		record.Unread = unreadOther
	}
	return record
}

func (r pendingRecord) receipt(id string) *PendingReceipt {
	receipt := &PendingReceipt{
		ID: id, Trip: r.Trip.trip(), CanMove: r.CanMove, FitsTrip: r.FitsTrip, TripCurrency: r.TripCurrency,
		Analysis: r.Analysis.analysis(), PhotoBytes: r.PhotoBytes, ReceiptURL: r.ReceiptURL,
		Tried: r.Tried, Day: r.Day, DayChosen: r.DayChosen, ReadAt: r.ReadAt, Duplicate: r.Duplicate,
		CutShort: r.Work,
	}
	if r.Card != nil {
		receipt.Card = &tele.Message{ID: r.Card.MessageID, Chat: &tele.Chat{ID: r.Card.ChatID}}
	}
	switch r.Unread {
	case "":
	case unreadCurrency:
		receipt.Unread = domain.ErrUnsupportedCurrency
	default:
		receipt.Unread = errUnreadBefore
	}
	switch r.Work {
	case workNone:
	case workReading:
		receipt.Unread = errReadCutShort
	case workFiling:
		receipt.Tried = true
	}
	return receipt
}

type filedExpenseRecord struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Price    uint64 `json:"price"`
	Currency string `json:"currency"`
}

type filedRecord struct {
	Version  int                  `json:"version"`
	UserID   int64                `json:"user_id"`
	Trip     tripRecord           `json:"trip"`
	Expenses []filedExpenseRecord `json:"expenses"`
	PhotoID  string               `json:"photo_id"`
	FiledAt  time.Time            `json:"filed_at"`
	// UndoneAt is zero until the receipt is undone, and then all that counts.
	UndoneAt time.Time `json:"undone_at"`
}

func newFiledRecord(userID int64, f *FiledReceipt) filedRecord {
	record := filedRecord{Version: recordVersion, UserID: userID, Trip: newTripRecord(f.Trip), PhotoID: f.PhotoID, FiledAt: f.FiledAt}
	for _, e := range f.Expenses {
		record.Expenses = append(record.Expenses, filedExpenseRecord{ID: e.ID, Name: e.Name, Price: e.Price, Currency: string(e.Currency)})
	}
	return record
}

func (r filedRecord) receipt() *FiledReceipt {
	filed := &FiledReceipt{Trip: r.Trip.trip(), PhotoID: r.PhotoID, FiledAt: r.FiledAt}
	for _, e := range r.Expenses {
		filed.Expenses = append(filed.Expenses, domain.Expense{ID: e.ID, Name: e.Name, Price: e.Price, Currency: domain.Currency(e.Currency)})
	}
	return filed
}
