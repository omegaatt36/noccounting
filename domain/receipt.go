package domain

import "time"

type ReceiptItem struct {
	Name     string
	NameZH   string // Traditional Chinese translation (empty if already Chinese)
	Price    int64
	Category Category
	// ParticipantIDs are who this line is for, on an expense split line by line
	// (A's lotion, B's eye drops). Nil means everyone the expense is shared by.
	ParticipantIDs []string
}

type ReceiptAnalysis struct {
	Summary       string
	Items         []ReceiptItem
	Currency      Currency
	Total         uint64
	Category      Category
	PaymentMethod PaymentMethod
	// Date is the purchase day printed on the receipt, at UTC midnight like an
	// expense's day; zero when none could be read.
	Date time.Time
}

// ItemsTotal is what the priced lines add up to. A line at zero or below, such
// as a discount the model listed anyway, is left out, as a split leaves it out.
func (a *ReceiptAnalysis) ItemsTotal() uint64 {
	var sum uint64
	for _, item := range a.Items {
		if item.Price > 0 {
			sum += uint64(item.Price)
		}
	}
	return sum
}

// ItemsExceedTotal reports lines that add up to more than was paid, as when the
// model lists prices before a discount or lists the total itself as a line:
// filing them one by one would record more than the receipt.
func (a *ReceiptAnalysis) ItemsExceedTotal() bool {
	return a.ItemsTotal() > a.Total
}
