package pairing

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Vokiry/NetTurn/core/crypto"
	"github.com/Vokiry/NetTurn/core/relay"
)

const (
	URIPrefix      = "netturn://v1/"
	CurrentVersion = 1
)

var (
	ErrInvalidURI     = errors.New("pairing: invalid netturn URI format")
	ErrUnsupportedVer = errors.New("pairing: unsupported invite version")
	ErrEmptySecret    = errors.New("pairing: device secret is empty")
)

// AuthorizedDevice представляет привязанное клиентское устройство с индивидуальным ключом.
type AuthorizedDevice struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Secret    string    `json:"secret"`
	KeyID     string    `json:"key_id"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen,omitempty"`
	Revoked   bool      `json:"revoked"`
}

// NewAuthorizedDevice генерирует новую пару учётных данных для клиентского устройства.
func NewAuthorizedDevice(name string) (*AuthorizedDevice, error) {
	if strings.TrimSpace(name) == "" {
		name = "Phone"
	}
	id, err := randomHex(8)
	if err != nil {
		return nil, fmt.Errorf("pairing: generate id: %w", err)
	}
	secret, err := randomBase64(24)
	if err != nil {
		return nil, fmt.Errorf("pairing: generate secret: %w", err)
	}

	return &AuthorizedDevice{
		ID:        "dev_" + id,
		Name:      strings.TrimSpace(name),
		Secret:    secret,
		KeyID:     crypto.KeyID(secret),
		CreatedAt: time.Now().UTC(),
		Revoked:   false,
	}, nil
}

// InvitePayload полезная нагрузка QR-кода / ссылки netturn://v1/... для Zero-VPS подключения.
type InvitePayload struct {
	Version    int                    `json:"v"`
	HostName   string                 `json:"host"`
	DeviceID   string                 `json:"dev_id"`
	Secret     string                 `json:"secret"`
	Providers  []relay.ProviderConfig `json:"providers"`
	DirectPeer string                 `json:"direct_peer,omitempty"`
}

// EncodeURI сериализует приглашение в компактную ссылку netturn://v1/<base64url>.
func (p *InvitePayload) EncodeURI() (string, error) {
	if p.Secret == "" {
		return "", ErrEmptySecret
	}
	if p.Version == 0 {
		p.Version = CurrentVersion
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("pairing: marshal invite: %w", err)
	}
	return URIPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeURI разбирает ссылку netturn://v1/... обратно в InvitePayload.
func DecodeURI(uri string) (*InvitePayload, error) {
	uri = strings.TrimSpace(uri)
	if !strings.HasPrefix(uri, URIPrefix) {
		return nil, ErrInvalidURI
	}
	encoded := strings.TrimPrefix(uri, URIPrefix)
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURI, err)
	}
	var payload InvitePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURI, err)
	}
	if payload.Version != CurrentVersion {
		return nil, fmt.Errorf("%w: %d", ErrUnsupportedVer, payload.Version)
	}
	if payload.Secret == "" {
		return nil, ErrEmptySecret
	}
	return &payload, nil
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func randomBase64(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
