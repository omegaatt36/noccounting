package user_test

import (
	"testing"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/user"
)

var (
	alice = domain.User{TelegramID: 12345, BackendUserID: "8", Nickname: "Alice"}
	bob   = domain.User{TelegramID: 67890, BackendUserID: "9", Nickname: "Bob"}
)

type fakeUserRepo []domain.User

func (r fakeUserRepo) GetUser(req domain.GetUserRequest) (*domain.User, error) {
	for _, u := range r {
		if req.TelegramID != nil && *req.TelegramID == u.TelegramID {
			return &u, nil
		}
	}
	return nil, domain.ErrUserNotFound
}

func (r fakeUserRepo) GetUsers() ([]domain.User, error) { return r, nil }

func TestService_IsAuthorized(t *testing.T) {
	repo := fakeUserRepo{alice}
	svc := user.NewService(repo)
	if !svc.IsAuthorized(12345) {
		t.Error("Alice should be authorized")
	}
	if svc.IsAuthorized(99999) {
		t.Error("unknown user should not be authorized")
	}
}

func TestService_GetUser(t *testing.T) {
	repo := fakeUserRepo{alice}
	svc := user.NewService(repo)
	telegramID := int64(12345)
	u, err := svc.GetUser(domain.GetUserRequest{TelegramID: &telegramID})
	if err != nil {
		t.Fatalf("GetUser() error = %v", err)
	}
	if u.Nickname != "Alice" {
		t.Errorf("Nickname = %q, want %q", u.Nickname, "Alice")
	}
}

func TestService_GetAllUsers(t *testing.T) {
	repo := fakeUserRepo{alice, bob}
	svc := user.NewService(repo)
	users, err := svc.GetAllUsers()
	if err != nil {
		t.Fatalf("GetAllUsers() error = %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("expected 2 users, got %d", len(users))
	}
}

func TestService_TimezoneFollowsTheTripUntilOneIsPicked(t *testing.T) {
	svc := user.NewService(nil)
	tokyoTrip := domain.Trip{Currency: domain.CurrencyJPY}
	taipeiTrip := domain.Trip{Currency: domain.CurrencyTWD}

	if got := svc.Timezone(7, tokyoTrip).String(); got != "Asia/Tokyo" {
		t.Errorf("a yen trip is in %s, want Asia/Tokyo", got)
	}
	if got := svc.Timezone(7, taipeiTrip).String(); got != "Asia/Taipei" {
		t.Errorf("a TWD trip is in %s, want Asia/Taipei", got)
	}
	if got := svc.Timezone(7, domain.Trip{}).String(); got != user.DefaultTimezone().String() {
		t.Errorf("no trip is in %s, want the default", got)
	}

	svc.SetTimezone(7, user.DefaultTimezone())
	if got := svc.Timezone(7, tokyoTrip).String(); got != "Asia/Taipei" {
		t.Errorf("after picking Taipei a yen trip is in %s, want the pick", got)
	}

	svc.ClearTimezone(7)
	if got := svc.Timezone(7, tokyoTrip).String(); got != "Asia/Tokyo" {
		t.Errorf("after clearing the pick a yen trip is in %s, want Asia/Tokyo", got)
	}
}
