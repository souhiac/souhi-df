package souhidf

import (
	"errors"
	"math"

	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Dragonfly queues native packets on a single session writer. It has no public
// raw enqueue method. An empty sub-chunk batch outside every world marks the
// end of a transaction in that FIFO. It reads no terrain and is consumed here,
// before encoding. The reader reserves this one position for local use.
var boundary = protocol.SubChunkPos{0, math.MinInt32, 0}

type delivery struct {
	replies    []packet.Packet
	correction bool
	yaw, pitch float32
}

func (c *connection) enqueue(tx *world.Tx, d delivery) error {
	if len(d.replies) == 0 && !c.waiting.Load() {
		return nil
	}
	select {
	case c.deliveries <- d:
		c.state.session.ViewSubChunks(world.SubChunkPos(boundary), nil, tx)
		return nil
	default:
		return errors.New("Souhi session writer fell behind")
	}
}

// WritePacket runs on Dragonfly's session writer, never on a world owner.
// A world switch always emits a change of dimension or self teleport before
// publishing its first columns. Keep that short sequence until the next owner
// snapshot distinguishes a teleport from a switch between same-dimension worlds.
func (c *connection) WritePacket(pk packet.Packet) error {
	if batch, ok := pk.(*packet.SubChunk); ok && batch.Position == boundary && len(batch.SubChunkEntries) == 0 {
		select {
		case d := <-c.deliveries:
			return c.flush(d)
		default:
			_ = c.Close()
			return errors.New("unexpected Souhi queue boundary")
		}
	}
	if len(c.held) == 0 && !startsTransfer(pk) {
		return c.source.WritePacket(pk)
	}
	if len(c.held) >= 256 {
		_ = c.Close()
		return errors.New("too many packets pending a Dragonfly world snapshot")
	}
	c.held = append(c.held, pk)
	c.waiting.Store(true)
	return nil
}

func startsTransfer(pk packet.Packet) bool {
	switch v := pk.(type) {
	case *packet.ChangeDimension:
		return true
	case *packet.MovePlayer:
		return v.EntityRuntimeID == 1 && v.Mode == packet.MoveModeTeleport
	}
	return false
}

func (c *connection) flush(d delivery) error {
	split := 0
	for _, pk := range d.replies {
		if pk.ID() == idChangeWorld {
			split = transferStart(c.held)
			if err := c.writeHeld(c.held[:split], d); err != nil {
				return err
			}
			if err := c.source.WritePacket(pk); err != nil {
				return err
			}
			break
		}
	}
	if err := c.writeHeld(c.held[split:], d); err != nil {
		return err
	}
	clear(c.held)
	c.held = c.held[:0]
	c.waiting.Store(false)
	for _, pk := range d.replies {
		if pk.ID() != idChangeWorld {
			if err := c.source.WritePacket(pk); err != nil {
				return err
			}
		}
	}
	return nil
}

// Dragonfly sends ChangeDimension followed by a self teleport, or just the
// teleport for a switch within one dimension. Keep the pair together, but
// flush terrain preceding another teleport before the proxy purges its view.
func transferStart(held []packet.Packet) int {
	start := 0
	terrain := false
	for i, pk := range held {
		switch pk.(type) {
		case *packet.LevelChunk, *packet.SubChunk, *packet.NetworkChunkPublisherUpdate:
			terrain = true
		case *packet.ChangeDimension:
			start, terrain = i, false
		case *packet.MovePlayer:
			if terrain && startsTransfer(pk) {
				start, terrain = i, false
			}
		}
	}
	return start
}

func (c *connection) writeHeld(held []packet.Packet, d delivery) error {
	for _, pk := range held {
		if move, ok := pk.(*packet.MovePlayer); ok && d.correction && startsTransfer(move) {
			corrected := *move
			corrected.Yaw, corrected.HeadYaw, corrected.Pitch = d.yaw, d.yaw, d.pitch
			pk = &corrected
		}
		if err := c.source.WritePacket(pk); err != nil {
			return err
		}
	}
	return nil
}
