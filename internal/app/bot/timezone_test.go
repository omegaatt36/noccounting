package bot_test

import (
	"context"
	"strings"
	"testing"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/app/bot"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/service/trip"
	"github.com/omegaatt36/noccounting/internal/service/user"
)

type spyTimezoneContext struct {
	tele.Context
	sender  *tele.User
	message *tele.Message
	cb      *tele.Callback
	sent    []string
}

func (m *spyTimezoneContext) Sender() *tele.User {
	return m.sender
}

func (m *spyTimezoneContext) Message() *tele.Message {
	return m.message
}

func (m *spyTimezoneContext) Callback() *tele.Callback {
	return m.cb
}

func (m *spyTimezoneContext) Send(what any, _ ...any) error {
	if s, ok := what.(string); ok {
		m.sent = append(m.sent, s)
	}
	return nil
}

func (m *spyTimezoneContext) Respond(_ ...*tele.CallbackResponse) error {
	return nil
}

type dummyTripRepo struct{}

func (d *dummyTripRepo) ListTrips(_ context.Context) ([]domain.Trip, error) {
	return []domain.Trip{{ID: 1, Title: "Trip 1", Currency: domain.CurrencyTWD}}, nil
}

func TestHandler_TimezoneCommandAndCallback(t *testing.T) {
	userRepo := &stubUserRepo{users: []domain.User{{ID: 1, TelegramID: 100, BackendUserID: "1", Nickname: "Alice"}}}
	userService := user.NewService(userRepo)
	tripService := trip.NewService(&dummyTripRepo{})
	expenseService := expense.NewService(nil, nil, nil)

	handler := bot.NewHandler(userService, expenseService, tripService, "")
	b, err := tele.NewBot(tele.Settings{Offline: true})
	if err != nil {
		t.Fatalf("failed to create bot: %v", err)
	}
	handler.RegisterHandlers(b)

	ctx1 := &spyTimezoneContext{
		sender:  &tele.User{ID: 100},
		message: &tele.Message{Text: "/tz Asia/Tokyo", Payload: "Asia/Tokyo"},
	}
	if err := b.Trigger("/tz", ctx1); err != nil {
		t.Fatalf("/tz error: %v", err)
	}
	if len(ctx1.sent) == 0 || !strings.Contains(ctx1.sent[0], "Asia/Tokyo") {
		t.Errorf("expected confirmation of Asia/Tokyo, got %v", ctx1.sent)
	}

	ctx2 := &spyTimezoneContext{
		sender:  &tele.User{ID: 100},
		message: &tele.Message{Text: "/tz tw", Payload: "tw"},
	}
	if err := b.Trigger("/tz", ctx2); err != nil {
		t.Fatalf("/tz error: %v", err)
	}
	if len(ctx2.sent) == 0 || !strings.Contains(ctx2.sent[0], "Asia/Taipei") {
		t.Errorf("expected confirmation of Asia/Taipei, got %v", ctx2.sent)
	}

	ctx3 := &spyTimezoneContext{
		sender:  &tele.User{ID: 100},
		message: &tele.Message{Text: "/tz Mars/City", Payload: "Mars/City"},
	}
	if err := b.Trigger("/tz", ctx3); err != nil {
		t.Fatalf("/tz error: %v", err)
	}
	if len(ctx3.sent) == 0 || !strings.Contains(ctx3.sent[0], "無法辨識") {
		t.Errorf("expected error for invalid timezone, got %v", ctx3.sent)
	}

	ctx4 := &spyTimezoneContext{
		sender: &tele.User{ID: 100},
		cb:     &tele.Callback{Data: "tz|Asia/Tokyo"},
	}
	if err := b.Trigger(tele.OnCallback, ctx4); err != nil {
		t.Fatalf("callback error: %v", err)
	}
	if len(ctx4.sent) == 0 || !strings.Contains(ctx4.sent[0], "Asia/Tokyo") {
		t.Errorf("expected callback confirmation of Asia/Tokyo, got %v", ctx4.sent)
	}
}

type stubUserRepo struct {
	users []domain.User
}

func (m *stubUserRepo) GetUser(req domain.GetUserRequest) (*domain.User, error) {
	for _, u := range m.users {
		if req.TelegramID != nil && u.TelegramID == *req.TelegramID {
			return &u, nil
		}
	}
	return nil, domain.ErrUserNotFound
}

func (m *stubUserRepo) GetUsers() ([]domain.User, error) {
	return m.users, nil
}
