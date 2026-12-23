package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultTelemostBaseURL   = "https://telemost.yandex.ru"
	defaultTelemostClientVer = "3.45.0"
	defaultTelemostUA        = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"
)

var (
	ErrTelemostVersionOld = errors.New("telemost: client version rejected (TelemostVersionIsTooOld)")
	ErrTelemostNoTURN     = errors.New("telemost: no TURN server found in conference ice_servers")
)

// TelemostProvider реализует получение TURN-креденшелов через инфраструктуру Яндекс Телемост
// (turn.webrtc.yandex.net). Поддерживает ссылки вида https://telemost.yandex.ru/j/<id> и опциональную cookie Session_id.
type TelemostProvider struct {
	baseURL    string
	links      []string
	sessionID  string
	httpClient *http.Client

	mu       sync.Mutex
	idx      int
	cache    map[string]*Credentials
}

// NewTelemostProvider создает новый провайдер Яндекс Телемост.
func NewTelemostProvider(links []string, sessionID string) *TelemostProvider {
	cleaned := make([]string, 0, len(links))
	for _, l := range links {
		if id := CleanTelemostRoomID(l); id != "" {
			cleaned = append(cleaned, id)
		}
	}

	return &TelemostProvider{
		baseURL:   defaultTelemostBaseURL,
		links:     cleaned,
		sessionID: strings.TrimSpace(sessionID),
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
		},
		cache: make(map[string]*Credentials),
	}
}

// CleanTelemostRoomID извлекает идентификатор конференции из ссылки https://telemost.yandex.ru/j/<id> или чистого ID.
func CleanTelemostRoomID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if idx := strings.Index(raw, "/j/"); idx != -1 {
		raw = raw[idx+3:]
	}
	if idx := strings.IndexAny(raw, "/?#"); idx != -1 {
		raw = raw[:idx]
	}
	return strings.TrimSpace(raw)
}

func (p *TelemostProvider) Kind() ProviderKind {
	return ProviderTelemost
}

func (p *TelemostProvider) DisplayName() string {
	return "Яндекс Телемост (WebRTC TURN)"
}

func (p *TelemostProvider) Capabilities() Capabilities {
	return Capabilities{
		SupportsUDP:    true,
		SupportsTCP:    true,
		AnonymousJoin:  true,
		MayRequireAuth: true,
		MayShowCaptcha: false,
	}
}

func (p *TelemostProvider) nextRoom() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.links) == 0 {
		return "", fmt.Errorf("telemost: %w", ErrInvalidRoomLink)
	}
	room := p.links[p.idx%len(p.links)]
	p.idx = (p.idx + 1) % len(p.links)
	return room, nil
}

func (p *TelemostProvider) FetchCredentials(ctx context.Context) (*Credentials, error) {
	roomID, err := p.nextRoom()
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	if cached, ok := p.cache[roomID]; ok && !cached.IsExpired() {
		p.mu.Unlock()
		return cached, nil
	}
	p.mu.Unlock()

	creds, err := p.fetchFromConference(ctx, roomID)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	p.cache[roomID] = creds
	p.mu.Unlock()
	return creds, nil
}

type telemostIceServer struct {
	URLs       []string `json:"urls"`
	URL        string   `json:"url"`
	Username   string   `json:"username"`
	Credential string   `json:"credential"`
}

type telemostConferenceResp struct {
	Error      string              `json:"error"`
	Message    string              `json:"message"`
	ICEServers []telemostIceServer `json:"ice_servers"`
	RTCConfig  *struct {
		ICEServers []telemostIceServer `json:"iceServers"`
	} `json:"rtc_configuration"`
	PeerConnection *struct {
		ICEServers []telemostIceServer `json:"ice_servers"`
	} `json:"peer_connection"`
}

func (p *TelemostProvider) fetchFromConference(ctx context.Context, roomID string) (*Credentials, error) {
	endpoint := fmt.Sprintf("%s/api/v2/conferences/%s/connection", strings.TrimRight(p.baseURL, "/"), neturl.PathEscape(roomID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("telemost: build request: %w", err)
	}

	req.Header.Set("User-Agent", defaultTelemostUA)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Client-Instance-Id", "netturn-web-"+roomID)
	req.Header.Set("X-Telemost-Client-Version", defaultTelemostClientVer)
	if p.sessionID != "" {
		req.Header.Set("Cookie", "Session_id="+p.sessionID)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("telemost: http get: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, fmt.Errorf("telemost: read body: %w", err)
	}

	var parsed telemostConferenceResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("telemost: parse json (status %d): %w", resp.StatusCode, err)
	}

	if parsed.Error == "TelemostVersionIsTooOld" {
		return nil, ErrTelemostVersionOld
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("telemost: api error %d (%s: %s)", resp.StatusCode, parsed.Error, parsed.Message)
	}

	servers := parsed.ICEServers
	if len(servers) == 0 && parsed.RTCConfig != nil {
		servers = parsed.RTCConfig.ICEServers
	}
	if len(servers) == 0 && parsed.PeerConnection != nil {
		servers = parsed.PeerConnection.ICEServers
	}

	creds, err := extractTurnFromICE(servers, roomID)
	if err != nil {
		return nil, err
	}
	return creds, nil
}

func extractTurnFromICE(servers []telemostIceServer, roomID string) (*Credentials, error) {
	for _, srv := range servers {
		if srv.Username == "" || srv.Credential == "" {
			continue
		}
		urls := srv.URLs
		if len(urls) == 0 && srv.URL != "" {
			urls = []string{srv.URL}
		}
		for _, rawURL := range urls {
			lower := strings.ToLower(strings.TrimSpace(rawURL))
			if !strings.HasPrefix(lower, "turn:") && !strings.HasPrefix(lower, "turns:") {
				continue
			}
			cleanAddr := strings.Split(rawURL, "?")[0]
			cleanAddr = strings.TrimPrefix(strings.TrimPrefix(cleanAddr, "turns:"), "turn:")
			if cleanAddr == "" {
				continue
			}
			return &Credentials{
				Provider:   ProviderTelemost,
				ServerAddr: cleanAddr,
				Username:   srv.Username,
				Password:   srv.Credential,
				RoomID:     roomID,
				ExpiresAt:  time.Now().Add(10 * time.Minute),
			}, nil
		}
	}
	return nil, ErrTelemostNoTURN
}

func (p *TelemostProvider) HealthCheck(ctx context.Context) HealthStatus {
	start := time.Now()
	creds, err := p.FetchCredentials(ctx)
	status := HealthStatus{
		Provider:  ProviderTelemost,
		Latency:   time.Since(start),
		CheckedAt: time.Now(),
	}
	if err != nil {
		status.Healthy = false
		status.Error = err.Error()
		return status
	}
	status.Healthy = true
	status.RelayAddr = creds.ServerAddr
	return status
}
