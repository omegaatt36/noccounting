package main

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/omegaatt36/noccounting/internal/repository/trek"
)

func TestReachTREK(t *testing.T) {
	const (
		loggedIn  = `{"token":"t","user":{"id":7}}`
		oneTrip   = `{"trips":[{"id":1,"title":"Tokyo","currency":"JPY"}]}`
		wrongPass = `{"error":"Invalid email or password"}`
	)
	for _, tt := range []struct {
		name      string
		status    int
		login     string
		wantError bool
	}{
		{name: "the proxy blocks everyone while its filter starts", status: http.StatusForbidden, login: "Forbidden"},
		{name: "the proxy has no route to TREK yet", status: http.StatusNotFound, login: "404 page not found"},
		{name: "TREK is still starting", status: http.StatusBadGateway},
		{name: "the password is wrong", status: http.StatusUnauthorized, login: wrongPass, wantError: true},
		{name: "the account asks for a second factor", status: http.StatusOK, login: `{"mfa_required":true}`, wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var up atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				status, body := http.StatusOK, oneTrip
				switch {
				case !up.Load():
					status, body = tt.status, tt.login
				case r.URL.Path == "/api/auth/login":
					body = loggedIn
				case r.Header.Get("Authorization") != "Bearer t":
					status, body = http.StatusUnauthorized, ""
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(server.Close)
			client := trek.NewClientWithBaseURL(trek.Config{Email: "bot@example.com", Password: "p"}, server.URL)

			err := reachTREK(t.Context(), client)
			if tt.wantError {
				if err == nil {
					t.Error("started with an account TREK refuses")
				}
				return
			}
			if err != nil {
				t.Fatalf("did not start: %v", err)
			}

			up.Store(true)
			trips, err := client.ListTrips(t.Context())
			if err != nil || len(trips) != 1 {
				t.Errorf("once TREK answers: trips = %v, err = %v, want the one trip", trips, err)
			}
		})
	}
}
