package bot

import (
	"strings"
	"testing"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
)

func TestSplitReceiptMessage_SaysWhatWasSpread(t *testing.T) {
	trip := domain.Trip{ID: 1, Title: "Kansai", Currency: domain.CurrencyTWD}
	analysis := &domain.ReceiptAnalysis{Currency: domain.CurrencyJPY, PaymentMethod: domain.PaymentMethodCash}
	result := expense.ReceiptResult{
		Filed:  []domain.ReceiptItem{{Name: "唐揚げ", Price: 660}, {Name: "ビール", Price: 440}},
		Spread: 100,
	}

	msg := splitReceiptMessage(trip, analysis, result)

	if !strings.Contains(msg, "品項外的 ¥100（稅金、服務費）已依金額攤進各項") {
		t.Errorf("message does not say the tax was spread:\n%s", msg)
	}
	if spreadless := splitReceiptMessage(trip, analysis, expense.ReceiptResult{Filed: result.Filed}); strings.Contains(spreadless, "攤進") {
		t.Errorf("message mentions a spread when there was none:\n%s", spreadless)
	}
}
