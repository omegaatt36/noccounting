package user

import (
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/omegaatt36/noccounting/domain"
)

type Service struct {
	userRepo  UserRepo
	tzMu      sync.RWMutex
	timezones map[int64]*time.Location
}

func NewService(userRepo UserRepo) *Service {
	return &Service{
		userRepo:  userRepo,
		timezones: make(map[int64]*time.Location),
	}
}

func (s *Service) GetUser(request domain.GetUserRequest) (*domain.User, error) {
	return s.userRepo.GetUser(request)
}

func (s *Service) GetAllUsers() ([]domain.User, error) {
	return s.userRepo.GetUsers()
}

func (s *Service) IsAuthorized(telegramUserID int64) bool {
	user, err := s.userRepo.GetUser(domain.GetUserRequest{
		TelegramID: &telegramUserID,
	})
	if err != nil {
		return false
	}

	return user != nil
}

// Timezone is the zone the person picked with /tz, and otherwise the trip's.
// A pick lives in memory only, so after a restart the trip decides again
// rather than every day falling back to Taipei.
func (s *Service) Timezone(telegramUserID int64, trip domain.Trip) *time.Location {
	if loc, ok := s.PickedTimezone(telegramUserID); ok {
		return loc
	}
	return TripTimezone(trip)
}

// PickedTimezone is the zone set with /tz, if any.
func (s *Service) PickedTimezone(telegramUserID int64) (*time.Location, bool) {
	s.tzMu.RLock()
	defer s.tzMu.RUnlock()
	loc := s.timezones[telegramUserID]
	return loc, loc != nil
}

// Today is the user's calendar day as a UTC date, so it compares with the dates expenses are filed under.
func (s *Service) Today(telegramUserID int64, trip domain.Trip) time.Time {
	local := time.Now().In(s.Timezone(telegramUserID, trip))
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

func (s *Service) SetTimezone(telegramUserID int64, loc *time.Location) {
	if loc == nil {
		return
	}
	s.tzMu.Lock()
	s.timezones[telegramUserID] = loc
	s.tzMu.Unlock()
}

// ClearTimezone drops the /tz pick, so the trip decides the zone again.
func (s *Service) ClearTimezone(telegramUserID int64) {
	s.tzMu.Lock()
	delete(s.timezones, telegramUserID)
	s.tzMu.Unlock()
}

// TripTimezone reads the zone from the trip's currency, the one thing a TREK
// trip says about where it is. A trip without one gets DefaultTimezone.
func TripTimezone(trip domain.Trip) *time.Location {
	if trip.Currency == domain.CurrencyJPY {
		if loc, err := time.LoadLocation("Asia/Tokyo"); err == nil {
			return loc
		}
	}
	return DefaultTimezone()
}

func DefaultTimezone() *time.Location {
	loc, err := time.LoadLocation("Asia/Taipei")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}
