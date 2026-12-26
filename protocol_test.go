package souhidf

import (
	"encoding/binary"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// The full wire frames mirror the PM fixtures in SouhiPNX's PacketCodecRegistryTest.
const (
	vector123 = "0000803f0000004000004040"
	vector456 = "000080400000a0400000c040"
)

func TestSouhiPacketIDsAreAvailable(t *testing.T) {
	client, server := packet.NewClientPool(), packet.NewServerPool()
	for id := uint32(0x1f8); id <= 0x1ff; id++ {
		if _, exists := client[id]; exists {
			t.Errorf("Souhi packet ID %#x is already registered in the client pool", id)
		}
		if _, exists := server[id]; exists {
			t.Errorf("Souhi packet ID %#x is already registered in the server pool", id)
		}
	}
}

func TestDecodeSouhiActions(t *testing.T) {
	tests := []struct {
		name  string
		frame string
		want  action
	}{
		{"hotbar", "fa03ac02010003", action{kind: 0, slot: 3}},
		{"attack", "fa03ac020101100300", action{kind: 1, target: 16, slot: 3}},
		{"interact entity", "fa03ac020102100300" + vector123, action{
			kind: 2, target: 16, slot: 3, click: mgl32.Vec3{1, 2, 3},
		}},
		{"use main hand", "fa03ac0201030300" + vector123 + vector456, action{
			kind: 3, slot: 3, click: mgl32.Vec3{4, 5, 6},
		}},
		{"use offhand", "fa03ac0201030301" + vector123 + vector456, action{
			kind: 3, slot: 3, hand: 1, click: mgl32.Vec3{4, 5, 6},
		}},
		{"interact block", "fa03ac020104030005100004" + vector123 + vector456 + "01", action{
			kind: 4, slot: 3, block: cube.Pos{-3, 8, 0}, face: 2, click: mgl32.Vec3{1, 2, 3}, prediction: 1,
		}},
		{"release item", "fa03ac020105030000" + vector123, action{kind: 5, slot: 3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pk := fixturePacket(t, tt.frame)
			decoded, err := decode(pk)
			got, ok := decoded.(action)
			want := tt.want
			want.id, want.epoch = 300, 1
			if err != nil || !ok {
				t.Fatalf("decode = %T, %v; want action", decoded, err)
			}
			if got != want {
				t.Errorf("decode = %+v; want %+v", got, want)
			}
			checkMalformedFrameEnds(t, pk)
		})
	}
}

func TestDecodeSouhiSynchronization(t *testing.T) {
	t.Run("teleport", func(t *testing.T) {
		pk := fixturePacket(t, "f903"+strings.Repeat("00", 20)+"01")
		got, err := decode(pk)
		want := teleport{onGround: true}
		if err != nil || got != want {
			t.Fatalf("decode = %+v, %v; want %+v", got, err, want)
		}
		checkMalformedFrameEnds(t, pk)

		// Coordinates and rotation are little-endian floats in the same frame.
		got, err = decode(fixturePacket(t, "f903"+vector123+"000080400000a04000"))
		want = teleport{position: mgl32.Vec3{1, 2, 3}, yaw: 4, pitch: 5}
		if err != nil || got != want {
			t.Fatalf("decode = %+v, %v; want %+v", got, err, want)
		}
	})

	t.Run("world ready", func(t *testing.T) {
		pk := fixturePacket(t, "fc030100")
		got, err := decode(pk)
		want := worldReady{epoch: 1}
		if err != nil || got != want {
			t.Fatalf("decode = %+v, %v; want %+v", got, err, want)
		}
		checkMalformedFrameEnds(t, pk)

		got, err = decode(fixturePacket(t, "fc030101"))
		want.acknowledged = true
		if err != nil || got != want {
			t.Fatalf("decode = %+v, %v; want %+v", got, err, want)
		}
	})

	t.Run("resync state", func(t *testing.T) {
		pk := fixturePacket(t, "fe0305000000")
		got := decodeResyncFixture(t, pk)
		if got.flags != 5 || got.epoch != 0 || len(got.blocks) != 0 || len(got.chunks) != 0 {
			t.Errorf("unexpected resync: %+v", got)
		}
		checkMalformedFrameEnds(t, pk)
	})

	t.Run("resync positions", func(t *testing.T) {
		pk := fixturePacket(t, "fe0318070101100401030a")
		got := decodeResyncFixture(t, pk)
		if got.flags != 24 || got.epoch != 7 || !slices.Equal(got.blocks, []cube.Pos{{-1, 8, 2}}) ||
			!slices.Equal(got.chunks, []world.ChunkPos{{-2, 5}}) {
			t.Errorf("unexpected resync: %+v", got)
		}
		checkMalformedFrameEnds(t, pk)
	})

	t.Run("resync at both limits", func(t *testing.T) {
		pk := fixturePacket(t, "fe03180010"+strings.Repeat("000000", 16)+"04"+strings.Repeat("0000", 4))
		got := decodeResyncFixture(t, pk)
		if got.flags != 24 || len(got.blocks) != 16 || len(got.chunks) != 4 {
			t.Errorf("unexpected resync: %+v", got)
		}
	})
}

func TestDecodeRejectsInvalidSouhiPayloads(t *testing.T) {
	tests := []struct {
		name  string
		frame string
	}{
		{"unknown action", "fa03ac020106"},
		{"non-finite click", "fa03ac0201021003000000807f0000004000004040"},
		{"non-finite teleport position", "f9030000c07f" + strings.Repeat("00", 16) + "01"},
		{"zero resync flags", "fe0300000000"},
		{"unknown resync flag", "fe0320000000"},
		{"blocks missing for flag", "fe0308000000"},
		{"chunks missing for flag", "fe0310000000"},
		{"blocks without flag", "fe0301000100000000"},
		{"chunks without flag", "fe03010000010000"},
		{"too many blocks", "fe03080011" + strings.Repeat("000000", 17) + "00"},
		{"too many chunks", "fe0310000005" + strings.Repeat("0000", 5)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if decoded, err := decode(fixturePacket(t, tt.frame)); err == nil {
				t.Errorf("decode accepted invalid frame: %+v", decoded)
			}
		})
	}
}

func TestEncodeSouhiPackets(t *testing.T) {
	tests := []struct {
		name  string
		pk    *packet.Unknown
		frame string
	}{
		{"permissions", permissionsPacket("u", nil), "f80301750100"},
		{"permission grants", permissionsPacket("u", []string{"a.b", "c.d"}), "f8030175010203612e6203632e64"},
		{"change world", changeWorldPacket(1, "w", 0, mgl32.Vec3{}, 0, 0), "fb0301017700" + strings.Repeat("00", 20)},
		{"world ready", readyPacket(1), "fc030101"},
		{"position", positionPacket(1, mgl32.Vec3{}), "fd0301" + strings.Repeat("00", 12)},
		{"action results", resultPacket(1, 0, 0), "ff0301010000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.pk == nil {
				t.Fatal("encoder returned no packet")
			}
			frame := binary.AppendUvarint(nil, uint64(tt.pk.PacketID))
			frame = append(frame, tt.pk.Payload...)
			if got := hex.EncodeToString(frame); got != tt.frame {
				t.Errorf("encoded frame = %s; want %s", got, tt.frame)
			}
		})
	}
}

func fixturePacket(t *testing.T, frame string) *packet.Unknown {
	t.Helper()
	wire, err := hex.DecodeString(frame)
	if err != nil {
		t.Fatal(err)
	}
	id, n := binary.Uvarint(wire)
	if n != 2 {
		t.Fatalf("fixture header consumed %d bytes; want 2", n)
	}
	return &packet.Unknown{PacketID: uint32(id), Payload: wire[n:]}
}

func decodeResyncFixture(t *testing.T, pk *packet.Unknown) resync {
	t.Helper()
	decoded, err := decode(pk)
	got, ok := decoded.(resync)
	if err != nil || !ok {
		t.Fatalf("decode = %T, %v; want resync", decoded, err)
	}
	return got
}

func checkMalformedFrameEnds(t *testing.T, pk *packet.Unknown) {
	t.Helper()
	for size := range pk.Payload {
		truncated := &packet.Unknown{PacketID: pk.PacketID, Payload: pk.Payload[:size]}
		if decoded, err := decode(truncated); err == nil {
			t.Errorf("decode accepted %d of %d payload bytes: %+v", size, len(pk.Payload), decoded)
		}
	}

	extra := &packet.Unknown{PacketID: pk.PacketID, Payload: append(slices.Clone(pk.Payload), 0)}
	if decoded, err := decode(extra); err == nil {
		t.Errorf("decode accepted an extra byte: %+v", decoded)
	}
}
