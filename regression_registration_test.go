package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRegressionExpiredCookieDoesNotPreventRegistration(t *testing.T) {
	app, _ := testApp(t)
	req := httptest.NewRequest(http.MethodPost, "/api/register", nil)
	req.AddCookie(&http.Cookie{Name: "player_key", Value: "invalid-old-key"})
	recorder := httptest.NewRecorder()
	app.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("unrecognized cookie blocks new identity with HTTP %d; login view has no logout control", recorder.Code)
	}
}
