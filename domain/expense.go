//go:generate go-enum --marshal --names --values

package domain

import (
	"time"

	"github.com/shopspring/decimal"
)

// ENUM(food, transport, shopping, activities, accommodation, sightseeing, groceries, flights, fuel, parking, fees, health, tips, other)
type Category string

// ENUM(cash, credit_card, ic_card, e_pay)
type PaymentMethod string

// ENUM(TWD, JPY)
type Currency string

type Expense struct {
	ID           string
	Name         string
	Price        uint64 // smallest currency unit, no decimals
	Currency     Currency
	ExchangeRate decimal.Decimal // Base-currency units per one unit of Currency
	Category     Category
	Method       PaymentMethod
	PaidByID     string // empty means no payer
	// Payments are what each person paid of an expense more than one person paid
	// for, adding up to Price, PaidByID being the first of them. They are empty
	// for any other expense, and can only be changed in the backend.
	Payments []Payment
	// ParticipantIDs share the expense equally. A new expense without any is
	// shared by everyone on the trip. A stored one without any counts toward the
	// totals only and is settled between nobody, and an edit without any leaves
	// who shares it as stored.
	ParticipantIDs []string
	// SplitLocked marks an expense several people owe amounts of their own on.
	// Only its name, category, method and day can change, since noccounting
	// cannot work those amounts out again.
	SplitLocked bool
	ShoppedAt   time.Time
	// ReceiptURL is a storage file ID on write and an authenticated download path on read.
	ReceiptURL   string
	ReceiptItems []ReceiptItem
}

// Payment is what one person paid of an expense, in the expense's currency and
// whole units like its price. It is negative for whoever got a refund.
type Payment struct {
	UserID string
	Amount decimal.Decimal
}

// SeveralPayers marks an expense whose amount, currency and payer cannot be
// changed here, since that would need a new amount for each of the payers.
func (e *Expense) SeveralPayers() bool {
	return len(e.Payments) > 1
}

// PaidBy is who paid how much of the price. An expense nobody paid has the whole
// price under an empty id.
func (e *Expense) PaidBy() []Payment {
	if e.SeveralPayers() {
		return e.Payments
	}
	return []Payment{{UserID: e.PaidByID, Amount: e.PriceDecimal()}}
}

func (e *Expense) PriceDecimal() decimal.Decimal {
	return decimal.NewFromUint64(e.Price)
}

func (e *Expense) TotalInBase(base Currency) decimal.Decimal {
	return e.InBase(e.PriceDecimal(), base)
}

// InBase converts a part of the expense's price. A missing exchange rate leaves
// the amount at face value.
func (e *Expense) InBase(amount decimal.Decimal, base Currency) decimal.Decimal {
	if e.Currency != base && !e.ExchangeRate.IsZero() {
		return amount.Mul(e.ExchangeRate)
	}
	return amount
}

type Settlement struct {
	Currency  Currency
	Balances  []Balance
	Transfers []Transfer
	// Expenses and payments omitted because their exchange rates were unavailable.
	Unconverted int
}

// A positive balance is owed to the person; a negative balance is their debt.
type Balance struct {
	UserID string
	Name   string
	Amount decimal.Decimal
}

type Transfer struct {
	FromID   string
	FromName string
	ToID     string
	ToName   string
	Amount   decimal.Decimal
}

// Rate is units of To per unit of From.
type RateQuote struct {
	From Currency
	To   Currency
	Rate decimal.Decimal
}
