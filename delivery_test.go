package souhidf

import (
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type packetRecorder struct {
	source
	sent []packet.Packet
}

func (r *packetRecorder) WritePacket(pk packet.Packet) error {
	r.sent = append(r.sent, pk)
	return nil
}

func TestWorldSnapshotOrdersHeldTerrain(t *testing.T) {
	move := &packet.MovePlayer{EntityRuntimeID: 1, Mode: packet.MoveModeTeleport}
	publisher := &packet.NetworkChunkPublisherUpdate{}
	oldSwitch := &packet.ChangeDimension{Dimension: 1}
	oldColumn := &packet.LevelChunk{Dimension: 1}
	switchBack := &packet.ChangeDimension{Dimension: 0}
	column := &packet.LevelChunk{}
	section := &packet.SubChunk{}
	change := &packet.Unknown{PacketID: idChangeWorld}
	ready := readyPacket(2)
	for _, tc := range []struct {
		name                  string
		native, replies, want []packet.Packet
	}{
		{"same dimension", []packet.Packet{move, publisher, column, section},
			[]packet.Packet{change, ready}, []packet.Packet{change, move, publisher, column, section, ready}},
		{"two switches", []packet.Packet{oldSwitch, oldColumn, switchBack, move, publisher, column},
			[]packet.Packet{change}, []packet.Packet{oldSwitch, oldColumn, change, switchBack, move, publisher, column}},
		{"two teleports in one dimension", []packet.Packet{move, publisher, column, section, move, publisher, column},
			[]packet.Packet{change}, []packet.Packet{move, publisher, column, section, change, move, publisher, column}},
		{"same dimension after a switch", []packet.Packet{oldSwitch, move, oldColumn, move, publisher},
			[]packet.Packet{change}, []packet.Packet{oldSwitch, move, oldColumn, change, move, publisher}},
		{"ordinary teleport", []packet.Packet{move, column}, nil, []packet.Packet{move, column}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &packetRecorder{}
			c := &connection{source: recorder, deliveries: make(chan delivery, 1)}
			for _, pk := range tc.native {
				if err := c.WritePacket(pk); err != nil {
					t.Fatal(err)
				}
			}
			if len(recorder.sent) != 0 || !c.waiting.Load() {
				t.Fatal("terrain escaped before the owner snapshot")
			}
			c.deliveries <- delivery{replies: tc.replies}
			if err := c.WritePacket(&packet.SubChunk{Position: boundary}); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(recorder.sent, tc.want) || c.waiting.Load() || len(c.held) != 0 {
				t.Fatalf("unexpected packet sequence or pending transfer: %v", recorder.sent)
			}
		})
	}
}
