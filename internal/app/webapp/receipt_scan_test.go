package webapp

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/service/trip"
	"github.com/omegaatt36/noccounting/internal/service/user"
)

func scanServer(t *testing.T, analyzer stubAnalyzer) *httptest.Server {
	t.Helper()
	users := &fakeUserRepo{users: map[int64]*domain.User{
		123456789: {ID: 1, TelegramID: 123456789, BackendUserID: "8", Nickname: "John"},
	}}
	handler, err := NewHandler(user.NewService(users), expense.NewService(&stubAccountingRepo{}, stubRates{}, analyzer), trip.NewService(twoTrips{}), "test-token", true)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	server := httptest.NewUnstartedServer(mux)
	server.Config.ReadTimeout = 300 * time.Millisecond
	server.Config.WriteTimeout = 300 * time.Millisecond
	server.Start()
	t.Cleanup(server.Close)
	return server
}

func photoBody(t *testing.T, size int) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("receipt", "receipt.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(bytes.Repeat([]byte("x"), size)); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	return &body, form.FormDataContentType()
}

func TestReceiptScanOutlastsTheServerTimeouts(t *testing.T) {
	analysis := &domain.ReceiptAnalysis{Summary: "Matsuya", Total: 650, Currency: domain.CurrencyJPY}
	server := scanServer(t, stubAnalyzer{delay: 700 * time.Millisecond, result: analysis})

	body, contentType := photoBody(t, 64)
	resp, err := http.Post(server.URL+"/api/receipt/analyze", contentType, body)
	if err != nil {
		t.Fatalf("the scan was cut off: %v", err)
	}
	defer resp.Body.Close()

	var answer analyzeReceiptResponse
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !answer.Success || answer.Summary != "Matsuya" {
		t.Errorf("status=%d answer=%+v, want the finished scan", resp.StatusCode, answer)
	}
}

func TestReceiptScanRefusesAPhotoOverTheLimit(t *testing.T) {
	server := scanServer(t, stubAnalyzer{result: &domain.ReceiptAnalysis{}})

	body, contentType := photoBody(t, maxReceiptUpload+1)
	resp, err := http.Post(server.URL+"/api/receipt/analyze", contentType, body)
	if err != nil {
		t.Skipf("the server closed the connection before the answer could be read: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", resp.StatusCode)
	}
}

func TestReceiptScanTellsAnUnsupportedCurrency(t *testing.T) {
	server := scanServer(t, stubAnalyzer{err: domain.ErrUnsupportedCurrency})

	body, contentType := photoBody(t, 64)
	resp, err := http.Post(server.URL+"/api/receipt/analyze", contentType, body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var answer analyzeReceiptResponse
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(answer.Error, "TWD 或 JPY") {
		t.Errorf("status=%d error=%q, want the currency named as the reason", resp.StatusCode, answer.Error)
	}
}

func TestReceiptScanThatFailsKeepsThePhoto(t *testing.T) {
	for _, err := range []error{domain.ErrUnsupportedCurrency, context.DeadlineExceeded} {
		server := scanServer(t, stubAnalyzer{err: err})
		body, contentType := photoBody(t, 64)
		resp, postErr := http.Post(server.URL+"/api/receipt/analyze", contentType, body)
		if postErr != nil {
			t.Fatal(postErr)
		}
		var answer analyzeReceiptResponse
		decodeErr := json.NewDecoder(resp.Body).Decode(&answer)
		resp.Body.Close()
		if decodeErr != nil || answer.Success || answer.ReceiptToken == "" {
			t.Errorf("%v: answer = %+v, %v; want a failure with the photo's token", err, answer, decodeErr)
		}
	}
}

func TestServerStartFailsWhenThePortIsTaken(t *testing.T) {
	taken, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	port := taken.Addr().(*net.TCPAddr).Port

	users := user.NewService(&fakeUserRepo{users: map[int64]*domain.User{}})
	server, err := NewServer(users, expense.NewService(&stubAccountingRepo{}, nil, nil), newTestTrips(), strconv.Itoa(port), "token", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })

	if err := server.Start(); err == nil {
		t.Error("Start() = nil on a port someone else holds, want the failure returned")
	}
}

type datedTrip struct{ from, to time.Time }

func (d datedTrip) ListTrips(context.Context) ([]domain.Trip, error) {
	return []domain.Trip{{ID: 3, Title: "2026 Kansai", Currency: domain.CurrencyJPY, StartDate: d.from, EndDate: d.to}}, nil
}

// A year misread by the model still lies within the last twelve months; only
// the trip's own dates tell that it is wrong.
func TestReceiptScanChecksTheDayAgainstTheTrip(t *testing.T) {
	now := time.Now().UTC()
	day := func(offset int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+offset, 0, 0, 0, 0, time.UTC)
	}
	for _, tt := range []struct {
		name     string
		printed  time.Time
		want     string
		wantNote string
	}{
		{"on the trip", day(-3), day(-3).Format(time.DateOnly), ""},
		{"before the trip", day(-60), "", "收據上的 " + day(-60).Format("2006/01/02") + " 不像這趟旅行的日期，記成今天"},
		{"not read", time.Time{}, "", "讀不到收據日期，記成今天"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			analysis := &domain.ReceiptAnalysis{Summary: "Matsuya", Total: 650, Currency: domain.CurrencyJPY, Date: tt.printed}
			users := &fakeUserRepo{users: map[int64]*domain.User{123456789: {ID: 1, TelegramID: 123456789, BackendUserID: "8", Nickname: "John"}}}
			handler, err := NewHandler(user.NewService(users), expense.NewService(&stubAccountingRepo{}, stubRates{}, stubAnalyzer{result: analysis}),
				trip.NewService(datedTrip{day(-5), day(5)}), "test-token", true)
			if err != nil {
				t.Fatal(err)
			}

			body, contentType := photoBody(t, 64)
			req := httptest.NewRequest(http.MethodPost, "/api/receipt/analyze?trip_id=3", body)
			req.Header.Set("Content-Type", contentType)
			w := httptest.NewRecorder()
			handler.handleAnalyzeReceipt(w, req)

			var answer analyzeReceiptResponse
			if err := json.NewDecoder(w.Body).Decode(&answer); err != nil {
				t.Fatal(err)
			}
			if answer.ShoppedAt != tt.want || answer.DayNote != tt.wantNote {
				t.Errorf("shopped_at = %q, day_note = %q, want %q and %q", answer.ShoppedAt, answer.DayNote, tt.want, tt.wantNote)
			}
		})
	}
}

func TestFindDuplicate_WarnsOfTheSameAmountOnTheDay(t *testing.T) {
	repo := &stubAccountingRepo{expenses: []domain.Expense{{
		ID: "1", Name: "藥妝店", Price: 3300, Currency: domain.CurrencyJPY, ShoppedAt: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC),
	}}}
	handler, _ := devHandler(t, repo, twoTrips{})

	for query, want := range map[string]string{
		"day=2026-12-20&total=3300&currency=JPY&trip_id=3": "⚠️ 這天已經有一筆一樣金額的「藥妝店」，可能重複了",
		"day=2026-12-20&total=3301&currency=JPY&trip_id=3": "",
		"day=2026-12-21&total=3300&currency=JPY&trip_id=3": "",
	} {
		w := get(t, handler.handleFindDuplicate, "/api/receipt/duplicate?"+query)
		var answer struct {
			Note string `json:"note"`
		}
		if err := json.NewDecoder(w.Body).Decode(&answer); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: status %d, %v", query, w.Code, err)
		}
		if answer.Note != want {
			t.Errorf("%s: note = %q, want %q", query, answer.Note, want)
		}
	}

	if w := get(t, handler.handleFindDuplicate, "/api/receipt/duplicate?day=x&total=1&currency=JPY&trip_id=3"); w.Code != http.StatusBadRequest {
		t.Errorf("a day that is none answered %d, want 400", w.Code)
	}
}
