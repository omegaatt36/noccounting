package format

import (
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
)

func CategoryEmoji(c domain.Category) string {
	switch c {
	case domain.CategoryFood:
		return "🍜"
	case domain.CategoryTransport:
		return "🚃"
	case domain.CategoryShopping:
		return "🛍️"
	case domain.CategoryActivities:
		return "🎯"
	case domain.CategoryAccommodation:
		return "🏠"
	case domain.CategorySightseeing:
		return "🗼"
	case domain.CategoryGroceries:
		return "🛒"
	case domain.CategoryFlights:
		return "✈️"
	case domain.CategoryFuel:
		return "⛽"
	case domain.CategoryParking:
		return "🅿️"
	case domain.CategoryFees:
		return "🎟️"
	case domain.CategoryHealth:
		return "💊"
	case domain.CategoryTips:
		return "💴"
	case domain.CategoryOther:
		return "📎"
	default:
		return "❓"
	}
}

func CategoryLabel(c domain.Category) string {
	switch c {
	case domain.CategoryFood:
		return "餐飲"
	case domain.CategoryTransport:
		return "交通"
	case domain.CategoryShopping:
		return "購物"
	case domain.CategoryActivities:
		return "娛樂"
	case domain.CategoryAccommodation:
		return "住宿"
	case domain.CategorySightseeing:
		return "景點"
	case domain.CategoryGroceries:
		return "超市"
	case domain.CategoryFlights:
		return "機票"
	case domain.CategoryFuel:
		return "油資"
	case domain.CategoryParking:
		return "停車"
	case domain.CategoryFees:
		return "票券手續費"
	case domain.CategoryHealth:
		return "醫療"
	case domain.CategoryTips:
		return "小費"
	case domain.CategoryOther:
		return "其他"
	default:
		return string(c)
	}
}

func Category(c domain.Category) string {
	return CategoryEmoji(c) + " " + CategoryLabel(c)
}

func PaymentEmoji(p domain.PaymentMethod) string {
	switch p {
	case domain.PaymentMethodCash:
		return "💵"
	case domain.PaymentMethodCreditCard:
		return "💳"
	case domain.PaymentMethodIcCard:
		return "🎫"
	case domain.PaymentMethodEPay:
		return "📱"
	default:
		return "❔"
	}
}

func PaymentLabel(p domain.PaymentMethod) string {
	switch p {
	case domain.PaymentMethodCash:
		return "現金"
	case domain.PaymentMethodCreditCard:
		return "信用卡"
	case domain.PaymentMethodIcCard:
		return "IC卡"
	case domain.PaymentMethodEPay:
		return "電子支付"
	default:
		return string(p)
	}
}

func CurrencySymbol(c domain.Currency) string {
	switch c {
	case domain.CurrencyTWD:
		return "NT$"
	case domain.CurrencyJPY:
		return "¥"
	default:
		return string(c) + " "
	}
}

func Money(c domain.Currency, amount decimal.Decimal) string {
	rounded := amount.Round(0)
	sign := ""
	if rounded.IsNegative() {
		sign = "-"
		rounded = rounded.Abs()
	}

	digits := rounded.String()
	var grouped strings.Builder
	for i, digit := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(digit)
	}
	return sign + CurrencySymbol(c) + grouped.String()
}

func Trip(t domain.Trip) string {
	if !t.HasDates() {
		return t.Title
	}
	return fmt.Sprintf("%s %s–%s", t.Title, t.StartDate.Format("01/02"), t.EndDate.Format("01/02"))
}

func ReceiptName(r domain.ReceiptItem) string {
	if r.NameZH != "" {
		return r.Name + "（" + r.NameZH + "）"
	}
	return r.Name
}

// ReceiptDayNote says why a receipt is filed under day when that is not the day
// printed on it, so a misread day does not pass unnoticed; empty when it is.
func ReceiptDayNote(analysis *domain.ReceiptAnalysis, day time.Time) string {
	switch {
	case analysis.Date.IsZero():
		return "讀不到收據日期，記成今天"
	case !analysis.Date.Equal(day):
		return fmt.Sprintf("收據上的 %s 不像這趟旅行的日期，記成今天", analysis.Date.Format("2006/01/02"))
	}
	return ""
}

// DuplicateNote warns that a receipt looks filed already: as one expense called
// name, or split into several lines of which name is the first.
func DuplicateNote(name string, lines int) string {
	if lines > 1 {
		return fmt.Sprintf("⚠️ 這天已經有一張一樣合計的收據，拆成 %d 筆（第一筆「%s」），可能重複了", lines, name)
	}
	return fmt.Sprintf("⚠️ 這天已經有一筆一樣金額的「%s」，可能重複了", name)
}
