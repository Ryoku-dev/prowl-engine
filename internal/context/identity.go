package context

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func sourceID(path string, start int, content string) string {
	payload := filepath.ToSlash(path) + ":" + itoa(start)
	sum := sha256.Sum256([]byte(content))
	return "source:" + base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + hex.EncodeToString(sum[:])
}

func compactSynopsis(text string) string {
	text = strings.TrimSpace(text)
	if len(text) <= 384 {
		return text
	}
	end := 380
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + " ..."
}

func (service *Service) finishPacket(request Request, packet *Packet) {
	if service.Store != nil {
		packet.Generation, _ = service.Store.GetMeta("reference_generation")
	}
	request.ResponseBytes = 0
	request.ResponseTokens = 0
	data, _ := json.Marshal(struct {
		Schema     string
		Generation string
		Request    Request
		Items      []Item
	}{packet.SchemaVersion, packet.Generation, request, packet.Items})
	sum := sha256.Sum256(data)
	packet.PacketID = hex.EncodeToString(sum[:16])
}

// Pinned borrows the caller's already-acquired generation guard for a batch.
func (service *Service) Pinned() *Service {
	copy := *service
	copy.ReadGuard = nil
	return &copy
}
