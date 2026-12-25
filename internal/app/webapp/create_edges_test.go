package webapp

import (
	"errors"
	"strings"
	"testing"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/service/trip"
	"github.com/omegaatt36/noccounting/internal/service/user"
)

func TestHandleCreateExpense_IsPaidByWhoTheFormNames(t *testing.T) {
	repo := &stubAccountingRepo{}
	users := &fakeUserRepo{users: map[int64]*domain.User{
		1: {ID: 1, TelegramID: 1, BackendUserID: "8", Nickname: "John"},
		2: {ID: 2, TelegramID: 2, BackendUserID: "3", Nickname: "Jane"},
	}}
	handler, err := NewHandler(user.NewService(users), expense.NewService(repo, stubRates{}, nil), trip.NewService(twoTrips{}), "test-token", true)
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}

	for paidBy, want := range map[string]string{"1": "8", "2": "3"} {
		repo.created = nil
		body := post(t, handler.handleCreateExpense, "/api/expense", expenseForm(map[string]string{"paid_by": paidBy})).Body.String()

		if len(repo.created) != 1 || repo.created[0].PaidByID != want {
			t.Errorf("paid_by=%s filed %+v, want one expense paid by %s:\n%s", paidBy, repo.created, want, body)
		}
	}
}

func TestHandleCreateExpense_AssignSaysADiscountWasSpread(t *testing.T) {
	repo := &stubAccountingRepo{members: []domain.Member{{ID: "8"}, {ID: "3"}}}
	handler, _ := devHandler(t, repo, twoTrips{})
	form := expenseForm(map[string]string{
		"name": "藥妝", "price": "900", "assign": "1",
		"receipt_items": `[{"name":"A","price":600,"participants":["8"]},{"name":"B","price":400}]`,
	})

	body := post(t, handler.handleCreateExpense, "/api/expense", form).Body.String()

	if !strings.Contains(body, "逐項分攤 2 項（1 項指定給人），折扣 NT$100 已按比例攤進各項") {
		t.Errorf("answer does not say the discount was spread:\n%s", body)
	}
}

func TestHandleCreateExpense_ASplitSentTwiceIsFiledOnce(t *testing.T) {
	repo := &stubAccountingRepo{}
	handler, _ := devHandler(t, repo, twoTrips{})
	form := expenseForm(map[string]string{
		"name": "超商", "price": "300", "split": "1", "request_id": "req-1",
		"receipt_items": `[{"name":"おにぎり","price":100},{"name":"お茶","price":200}]`,
	})

	first := post(t, handler.handleCreateExpense, "/api/expense", form).Body.String()
	second := post(t, handler.handleCreateExpense, "/api/expense", form).Body.String()

	if len(repo.created) != 2 {
		t.Fatalf("filed %d expenses, want the two lines once:\n%s", len(repo.created), second)
	}
	if strings.Contains(first, "先前已記錄") || !strings.Contains(second, "先前已記錄") {
		t.Errorf("answers were:\n%s\n%s\nwant only the second to say it was filed before", first, second)
	}
}

func TestHandleCreateExpense_ASplitThatFailedCanBeSentAgain(t *testing.T) {
	repo := &stubAccountingRepo{createErr: errors.New("TREK is down")}
	handler, _ := devHandler(t, repo, twoTrips{})
	form := expenseForm(map[string]string{
		"name": "超商", "price": "300", "split": "1", "request_id": "req-1",
		"receipt_items": `[{"name":"おにぎり","price":100},{"name":"お茶","price":200}]`,
	})

	if body := post(t, handler.handleCreateExpense, "/api/expense", form).Body.String(); !strings.Contains(body, "新增失敗") {
		t.Fatalf("the failure was not reported:\n%s", body)
	}
	repo.createErr = nil
	post(t, handler.handleCreateExpense, "/api/expense", form)

	if len(repo.created) != 2 {
		t.Errorf("filed %d expenses after TREK came back, want the two lines", len(repo.created))
	}
}
