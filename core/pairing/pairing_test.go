package pairing

import (
	"testing"

	"github.com/Vokiry/NetTurn/core/relay"
)

func TestPairingRoundTrip(t *testing.T) {
	dev, err := NewAuthorizedDevice("My Pixel")
	if err != nil {
		t.Fatalf("NewAuthorizedDevice failed: %v", err)
	}
	if dev.ID == "" || dev.Secret == "" || dev.KeyID == "" {
		t.Fatalf("expected non-empty device credentials: %+v", dev)
	}

	invite := &InvitePayload{
		Version:  CurrentVersion,
		HostName: "Home-PC",
		DeviceID: dev.ID,
		Secret:   dev.Secret,
		Providers: []relay.ProviderConfig{
			{Kind: relay.ProviderVKCalls, Enabled: true, Priority: 1, Links: []string{"https://vk.com/call/join/test"}},
			{Kind: relay.ProviderTelemost, Enabled: true, Priority: 2, Links: []string{"https://telemost.yandex.ru/j/12345"}},
		},
	}

	uri, err := invite.EncodeURI()
	if err != nil {
		t.Fatalf("EncodeURI failed: %v", err)
	}

	decoded, err := DecodeURI(uri)
	if err != nil {
		t.Fatalf("DecodeURI failed: %v", err)
	}

	if decoded.HostName != invite.HostName || decoded.DeviceID != invite.DeviceID || decoded.Secret != invite.Secret {
		t.Fatalf("decoded mismatch: got %+v, want %+v", decoded, invite)
	}
	if len(decoded.Providers) != 2 || decoded.Providers[1].Kind != relay.ProviderTelemost {
		t.Fatalf("providers mismatch: %+v", decoded.Providers)
	}
}

func TestDecodeInvalidURI(t *testing.T) {
	if _, err := DecodeURI("http://example.com"); err == nil {
		t.Fatal("expected error for non-netturn URI")
	}
}
