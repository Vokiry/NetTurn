package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type stubProvider struct {
	kind ProviderKind
	addr string
	err  error
}

func (s *stubProvider) Kind() ProviderKind          { return s.kind }
func (s *stubProvider) DisplayName() string         { return string(s.kind) }
func (s *stubProvider) Capabilities() Capabilities  { return Capabilities{SupportsUDP: true} }
func (s *stubProvider) HealthCheck(ctx context.Context) HealthStatus {
	return HealthStatus{Provider: s.kind, Healthy: s.err == nil, RelayAddr: s.addr, CheckedAt: time.Now()}
}
func (s *stubProvider) FetchCredentials(ctx context.Context) (*Credentials, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &Credentials{
		Provider:   s.kind,
		ServerAddr: s.addr,
		Username:   "u",
		Password:   "p",
		ExpiresAt:  time.Now().Add(5 * time.Minute),
	}, nil
}

func TestManagerFailover(t *testing.T) {
	mgr := NewManager()
	mgr.Register(&stubProvider{kind: ProviderVKCalls, err: errors.New("captcha blocked")}, 1)
	mgr.Register(&stubProvider{kind: ProviderTelemost, addr: "turn.webrtc.yandex.net:3478"}, 2)

	creds, err := mgr.FetchCredentials(context.Background())
	if err != nil {
		t.Fatalf("expected failover success, got error: %v", err)
	}
	if creds.Provider != ProviderTelemost {
		t.Fatalf("expected ProviderTelemost, got %s", creds.Provider)
	}
	if creds.ServerAddr != "turn.webrtc.yandex.net:3478" {
		t.Fatalf("unexpected server addr: %s", creds.ServerAddr)
	}
	if mgr.ActiveProvider() != ProviderTelemost {
		t.Fatalf("expected active provider %s, got %s", ProviderTelemost, mgr.ActiveProvider())
	}
}

func TestCleanTelemostRoomID(t *testing.T) {
	cases := map[string]string{
		"https://telemost.yandex.ru/j/12345678901234":       "12345678901234",
		"https://telemost.yandex.ru/j/abc-123?utm=test#top": "abc-123",
		"  room999  ":                                       "room999",
		"":                                                  "",
	}
	for in, want := range cases {
		if got := CleanTelemostRoomID(in); got != want {
			t.Errorf("CleanTelemostRoomID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTelemostProviderFetchCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "Session_id=test-cookie" {
			t.Errorf("expected Session_id cookie, got %q", r.Header.Get("Cookie"))
		}
		resp := map[string]any{
			"ice_servers": []map[string]any{
				{
					"urls": []string{"stun:stun.rtc.yandex.net:3478"},
				},
				{
					"urls":       []string{"turn:turn.webrtc.yandex.net:3478?transport=udp"},
					"username":   "ym_user",
					"credential": "ym_pass",
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	p := NewTelemostProvider([]string{"https://telemost.yandex.ru/j/424242"}, "test-cookie")
	p.baseURL = srv.URL

	creds, err := p.FetchCredentials(context.Background())
	if err != nil {
		t.Fatalf("FetchCredentials failed: %v", err)
	}
	if creds.ServerAddr != "turn.webrtc.yandex.net:3478" {
		t.Fatalf("unexpected server addr: %s", creds.ServerAddr)
	}
	if creds.Username != "ym_user" || creds.Password != "ym_pass" {
		t.Fatalf("unexpected credentials: %+v", creds)
	}
}
