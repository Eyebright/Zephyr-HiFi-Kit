package oauthcallback

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestListenerCapturesCode(t *testing.T) {
	l, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the provider redirecting the user's browser.
	go func() {
		resp, err := http.Get(l.RedirectURL() + "?code=abc123&state=xyz")
		if err != nil {
			t.Errorf("callback request: %v", err)
			return
		}
		resp.Body.Close()
	}()
	res, err := l.Wait(context.Background(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if res.Code != "abc123" {
		t.Errorf("code = %q, want abc123", res.Code)
	}
	if res.State != "xyz" {
		t.Errorf("state = %q, want xyz", res.State)
	}
}

func TestListenerCapturesError(t *testing.T) {
	l, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		resp, err := http.Get(l.RedirectURL() + "?error=access_denied")
		if err != nil {
			t.Errorf("callback request: %v", err)
			return
		}
		resp.Body.Close()
	}()
	res, err := l.Wait(context.Background(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if res.Code != "" {
		t.Errorf("code = %q, want empty", res.Code)
	}
	if res.Error != "access_denied" {
		t.Errorf("error = %q, want access_denied", res.Error)
	}
}

func TestListenerTimeout(t *testing.T) {
	l, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	_, err = l.Wait(context.Background(), 50*time.Millisecond)
	if err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestListenerContextCancel(t *testing.T) {
	l, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	_, err = l.Wait(ctx, 10*time.Second)
	if err == nil {
		t.Fatal("expected context cancellation")
	}
}

func TestRedirectURLFormat(t *testing.T) {
	l, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	defer l.shutdown()
	want := fmt.Sprintf("http://localhost:%d/callback", CallbackPort)
	if got := l.RedirectURL(); got != want {
		t.Errorf("RedirectURL() = %q, want %q", got, want)
	}
}
