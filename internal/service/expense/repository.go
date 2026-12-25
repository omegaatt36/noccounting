package expense

import (
	"context"
	"time"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
)

type ExpenseFilter struct {
	DateFrom *time.Time
	DateTo   *time.Time
	PaidByID *string
	Method   *domain.PaymentMethod
	Limit    *int
}

//nolint:interfacebloat // Older than the limit; what each caller needs of it is for a change of its own.
type AccountingRepo interface {
	CreateExpense(ctx context.Context, trip domain.Trip, expense *domain.Expense) error
	QueryExpenses(ctx context.Context, trip domain.Trip) ([]domain.Expense, error)
	QueryExpensesWithFilter(ctx context.Context, trip domain.Trip, filter ExpenseFilter) ([]domain.Expense, error)
	UpdateExpense(ctx context.Context, trip domain.Trip, expense *domain.Expense) error
	DeleteExpense(ctx context.Context, trip domain.Trip, id string) error
	Settlement(ctx context.Context, trip domain.Trip) (*domain.Settlement, error)
	RecordTransfer(ctx context.Context, trip domain.Trip, transfer domain.Transfer, day time.Time) error
	Members(ctx context.Context, trip domain.Trip) ([]domain.Member, error)
	UploadFile(ctx context.Context, trip domain.Trip, filePath string) (string, error)
	// TrashFile moves an uploaded file to the trip's trash and says whether it
	// did: a file an expense still links stays where it is.
	TrashFile(ctx context.Context, trip domain.Trip, fileID string) (bool, error)
	// ReceiptImage is the bytes of the expense's first receipt.
	ReceiptImage(ctx context.Context, trip domain.Trip, id string) ([]byte, error)
	// AttachReceipt links an uploaded file to an expense, keeping the receipts it has.
	AttachReceipt(ctx context.Context, trip domain.Trip, id, fileID string) error
}

type ExchangeRateFetcher interface {
	GetRate(ctx context.Context, source, target domain.Currency) (decimal.Decimal, error)
}

type ReceiptAnalyzer interface {
	Analyze(ctx context.Context, imageData []byte) (*domain.ReceiptAnalysis, error)
}
