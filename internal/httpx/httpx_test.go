package httpx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func noSleep() (opt Option, slept *[]time.Duration) {
	var durations []time.Duration
	return WithSleep(func(d time.Duration) { durations = append(durations, d) }), &durations
}

func TestGetJSONSuccess(t *testing.T) {
	var gotAuth, gotAccept, gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.Write([]byte(`{"value": 42}`))
	}))
	defer srv.Close()

	c := New(srv.URL+"/", map[string]string{"Authorization": "Bearer test"})
	var out struct {
		Value int `json:"value"`
	}
	q := url.Values{"limit": {"31"}}
	if err := c.GetJSON(context.Background(), "/v1/things", q, &out); err != nil {
		t.Fatal(err)
	}
	if out.Value != 42 {
		t.Errorf("value = %d", out.Value)
	}
	if gotAuth != "Bearer test" || gotAccept != "application/json" {
		t.Errorf("headers = %q, %q", gotAuth, gotAccept)
	}
	if gotPath != "/v1/things" || gotQuery != "limit=31" {
		t.Errorf("url = %s?%s", gotPath, gotQuery)
	}
}

func TestGetJSONRetriesThrottleThenSucceeds(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	sleepOpt, slept := noSleep()
	c := New(srv.URL, nil, sleepOpt)
	var out struct{}
	if err := c.GetJSON(context.Background(), "/", nil, &out); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Errorf("attempts = %d, want 2", attempts)
	}
	if len(*slept) != 1 || (*slept)[0] < 3*time.Second {
		t.Errorf("Retry-After not honoured: slept %v", *slept)
	}
}

func TestGetJSONRetriesServerErrorsThenGivesUp(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		http.Error(w, "upstream exploded", http.StatusBadGateway)
	}))
	defer srv.Close()

	sleepOpt, _ := noSleep()
	c := New(srv.URL, nil, sleepOpt)
	var out struct{}
	err := c.GetJSON(context.Background(), "/", nil, &out)
	if err == nil {
		t.Fatal("want error")
	}
	if attempts != maxAttempts {
		t.Errorf("attempts = %d, want %d", attempts, maxAttempts)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadGateway {
		t.Errorf("err = %v", err)
	}
}

func TestGetJSONAuthErrorFailsFast(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		http.Error(w, `{"error": "invalid x-api-key"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()

	sleepOpt, _ := noSleep()
	c := New(srv.URL, nil, sleepOpt)
	var out struct{}
	err := c.GetJSON(context.Background(), "/", nil, &out)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v", err)
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1 (auth errors must not retry)", attempts)
	}
}

func TestGetJSONDecodeErrorNotRetried(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.Write([]byte(`not json`))
	}))
	defer srv.Close()

	sleepOpt, _ := noSleep()
	c := New(srv.URL, nil, sleepOpt)
	var out struct{}
	if err := c.GetJSON(context.Background(), "/", nil, &out); err == nil {
		t.Fatal("want decode error")
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1", attempts)
	}
}

func TestGetJSONContextCancelled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "slow", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := New(srv.URL, nil)
	var out struct{}
	err := c.GetJSON(ctx, "/", nil, &out)
	if err == nil {
		t.Fatal("want error from cancelled context")
	}
}
