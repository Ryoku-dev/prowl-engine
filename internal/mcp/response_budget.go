package mcp

import (
	"encoding/json"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	contextpacket "github.com/neur0map/prowl/internal/context"
)

func packetMCPResult(packet contextpacket.Packet) *sdk.CallToolResult {
	result := packetResourceLinks(packet)
	result.StructuredContent = contextpacket.CanonicalProjection(packet)
	return result
}

func boundedCorePacket(packet contextpacket.Packet, bytes, tokens int) (*sdk.CallToolResult, contextpacket.Packet, error) {
	if bytes == 0 && tokens == 0 {
		bytes = 8192
	}
	_, err := contextpacket.EncodeBounded(&packet, contextpacket.ResponseBudget{Bytes: bytes, Tokens: tokens}, func(value contextpacket.Packet) ([]byte, error) { return json.Marshal(packetMCPResult(value)) })
	if err != nil {
		return nil, contextpacket.Packet{}, err
	}
	return packetMCPResult(packet), contextpacket.CanonicalProjection(packet), nil
}

func structuredMCPResult(value any) *sdk.CallToolResult {
	// Include the compatibility text projection and structured data in the
	// same measured body so clients cannot accidentally double the budget.
	// Resource-aware clients consume structuredContent; other clients see TOON.
	result := toonFallback(value)
	if result == nil {
		result = &sdk.CallToolResult{}
	}
	result.StructuredContent = value
	return result
}
