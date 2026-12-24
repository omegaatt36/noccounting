package bot

import (
	"fmt"
	"strings"
	"unicode"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
)

// quickExpense is a typed one-line expense such as "拉麵 1200".
type quickExpense struct {
	Name   string
	Amount uint64
	// Currency is empty when the line names none, which means the trip's own.
	Currency domain.Currency
}

// currencyMarks are the ways a typed amount names its currency, checked longest first
// so "NT$" is not read as "$".
var currencyMarks = []struct {
	mark     string
	currency domain.Currency
}{
	{"NT$", domain.CurrencyTWD},
	{"NTD", domain.CurrencyTWD},
	{"TWD", domain.CurrencyTWD},
	{"JPY", domain.CurrencyJPY},
	{"YEN", domain.CurrencyJPY},
	{"¥", domain.CurrencyJPY},
	{"￥", domain.CurrencyJPY},
	{"円", domain.CurrencyJPY},
	{"元", domain.CurrencyTWD},
}

// parseQuickExpense reads a name and an amount from one line, in either order.
// When more than one word is a number the last one is the amount, so "7-11 85"
// is 85 at 7-11. A line with no name or no amount is not an expense.
func parseQuickExpense(line string) (quickExpense, bool) {
	words := strings.Fields(line)
	amountAt := -1
	var (
		amount   uint64
		currency domain.Currency
	)
	for i, word := range words {
		value, cur, ok := parseAmountWord(word)
		if ok {
			amountAt, amount, currency = i, value, cur
		}
	}
	if amountAt < 0 {
		return quickExpense{}, false
	}
	// A currency written as its own word next to the amount, as in "3000 yen", belongs to it.
	used := map[int]bool{amountAt: true}
	for _, i := range []int{amountAt + 1, amountAt - 1} {
		if currency != "" || i < 0 || i >= len(words) {
			continue
		}
		if cur, ok := currencyWord(words[i]); ok {
			currency, used[i] = cur, true
		}
	}
	var nameWords []string
	for i, word := range words {
		if !used[i] {
			nameWords = append(nameWords, word)
		}
	}
	name := strings.Join(nameWords, " ")
	if name == "" {
		return quickExpense{}, false
	}
	return quickExpense{Name: name, Amount: amount, Currency: currency}, true
}

func currencyWord(word string) (domain.Currency, bool) {
	upper := strings.ToUpper(word)
	for _, m := range currencyMarks {
		if upper == m.mark {
			return m.currency, true
		}
	}
	return "", false
}

func parseAmountWord(word string) (uint64, domain.Currency, bool) {
	var currency domain.Currency
	rest := word
	for _, m := range currencyMarks {
		upper := strings.ToUpper(rest)
		switch {
		case strings.HasPrefix(upper, m.mark):
			rest, currency = rest[len(m.mark):], m.currency
		case strings.HasSuffix(upper, m.mark):
			rest, currency = rest[:len(rest)-len(m.mark)], m.currency
		default:
			continue
		}
		break
	}
	rest = strings.TrimPrefix(rest, "$")
	if rest == "" || !unicode.IsDigit(rune(rest[0])) {
		return 0, "", false
	}
	amount, ok := parseAmount(rest)
	return amount, currency, ok
}

// handleQuickExpense turns a typed line into the same card a receipt photo gets,
// so it is checked and filed with the same buttons. Only private chats count:
// in a group every message with a number in it would become a card.
func (h *Handler) handleQuickExpense(c tele.Context, line string) error {
	msg := c.Message()
	if msg == nil || strings.HasPrefix(line, "/") {
		return nil
	}
	if msg.Chat != nil && msg.Chat.Type != tele.ChatPrivate {
		return nil
	}
	return h.showQuickExpense(c, line)
}

// showQuickExpense puts up the card for a line meant as an expense.
func (h *Handler) showQuickExpense(c tele.Context, line string) error {
	quick, ok := parseQuickExpense(line)
	if !ok {
		return c.Send("💡 想記一筆的話，傳「名稱 金額」就好，例如「拉麵 1200」")
	}

	current, ok := h.currentTrip(c)
	if !ok {
		return nil
	}
	currency := quick.Currency
	if currency == "" {
		currency = current.Currency
	}
	if !currency.IsValid() {
		currency = domain.CurrencyTWD
	}

	receipt := &PendingReceipt{
		Trip:         current,
		TripCurrency: quick.Currency == "",
		Analysis: &domain.ReceiptAnalysis{
			Summary:  quick.Name,
			Currency: currency,
			Total:    quick.Amount,
			// The same fallback a receipt gets when its category cannot be read; the card can change it.
			Category:      domain.CategoryFood,
			PaymentMethod: domain.PaymentMethodCash,
		},
		Day:       h.userService.Today(c.Sender().ID, current),
		DayChosen: true,
	}
	receipt.Duplicate = h.duplicateNote(c.Sender().ID, "", current, receipt.Day, *receipt.Analysis)
	id, ok := h.receipts.Add(c.Sender().ID, receipt)
	if !ok {
		return c.Send(fmt.Sprintf("⚠️ 已有 %d 筆待確認，請先記好或取消幾筆再傳\n/cancel 會全部取消", maxPendingReceipts))
	}
	return h.showReceiptCard(c, nil, id)
}
