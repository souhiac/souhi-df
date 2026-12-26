package souhidf

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// These are private Bedrock IDs on the authenticated proxy connection. They
// must never be installed in gophertunnel's global client or server pool.
const (
	idPermissions uint32 = 0x1f8 + iota
	idTeleport
	idAction
	idChangeWorld
	idWorldReady
	idPosition
	idResync
	idResults
)

const (
	hotbar uint32 = iota
	attack
	interact
	use
	useOnBlock
	release
)

const (
	applied byte = iota
	rejected
	stale
	processed
)

const (
	inventory byte = 1 << iota
	attributes
	playerState
	blocks
	chunks
	allFlags = inventory | attributes | playerState | blocks | chunks
)

type action struct {
	id, epoch, target uint64
	kind, slot        uint32
	hand              byte
	block             cube.Pos
	face              int32
	click             mgl32.Vec3
	releaseType       uint32
	prediction        byte
}

type teleport struct {
	position   mgl32.Vec3
	yaw, pitch float32
	onGround   bool
}

type worldReady struct {
	epoch        uint64
	acknowledged bool
}

type resync struct {
	flags  byte
	epoch  uint64
	blocks []cube.Pos
	chunks []world.ChunkPos
}

// gophertunnel's reader reports invalid or truncated fields with a panic.
// Confine this behaviour to the decoder and reject partial messages.
func decode(pk *packet.Unknown) (value any, err error) {
	defer func() {
		if v := recover(); v != nil {
			value, err = nil, fmt.Errorf("decode Souhi packet %#x: %v", pk.ID(), v)
		}
	}()
	data := bytes.NewReader(pk.Payload)
	r := reader{protocol.NewReader(exactReader{data}, 0, true)}
	switch pk.ID() {
	case idTeleport:
		t := teleport{position: r.vector()}
		r.Float32(&t.yaw)
		r.Float32(&t.pitch)
		t.onGround = r.boolean()
		if !finite(t.yaw) || !finite(t.pitch) {
			return nil, errors.New("invalid Souhi teleport rotation")
		}
		value = t
	case idAction:
		value = r.action()
	case idWorldReady:
		value = worldReady{epoch: r.identifier(), acknowledged: r.boolean()}
	case idResync:
		value = r.resync()
	default:
		return nil, fmt.Errorf("unexpected serverbound Souhi packet %#x", pk.ID())
	}
	if data.Len() != 0 {
		return nil, fmt.Errorf("Souhi packet %#x has %d trailing bytes", pk.ID(), data.Len())
	}
	return value, nil
}

// Older gophertunnel readers use one Read for a fixed-width field. A short
// final read must fail on both supported protocol versions.
type exactReader struct{ *bytes.Reader }

func (r exactReader) Read(b []byte) (int, error) {
	return io.ReadFull(r.Reader, b)
}

type reader struct{ *protocol.Reader }

func (r reader) identifier() uint64 {
	var id uint64
	r.Varuint64(&id)
	if id > math.MaxInt64 {
		r.InvalidValue(id, "identifier", "exceeds a signed Java long")
	}
	return id
}

func (r reader) byte() byte {
	var v byte
	r.Uint8(&v)
	return v
}

func (r reader) boolean() bool {
	v := r.byte()
	if v > 1 {
		r.InvalidValue(v, "boolean", "expected 0 or 1")
	}
	return v == 1
}

func (r reader) blockPos() cube.Pos {
	var x, y, z int32
	r.Varint32(&x)
	r.Varint32(&y)
	r.Varint32(&z)
	return cube.Pos{int(x), int(y), int(z)}
}

func finite(f float32) bool {
	return f >= -math.MaxFloat32 && f <= math.MaxFloat32
}

func (r reader) vector() mgl32.Vec3 {
	var v mgl32.Vec3
	r.Vec3(&v)
	if !finite(v[0]) || !finite(v[1]) || !finite(v[2]) {
		r.InvalidValue(v, "vector", "expected finite coordinates")
	}
	return v
}

func (r reader) action() action {
	a := action{id: r.identifier(), epoch: r.identifier()}
	r.Varuint32(&a.kind)
	switch a.kind {
	case hotbar:
		a.slot = uint32(r.byte())
		return a
	case attack, interact:
		r.Varuint64(&a.target)
		a.slot = uint32(r.byte())
	case use, useOnBlock, release:
		r.Varuint32(&a.slot)
	default:
		r.InvalidValue(a.kind, "action", "unknown action type")
	}
	a.hand = r.byte()
	if a.hand > 1 {
		r.InvalidValue(a.hand, "hand", "unknown hand")
	}
	switch a.kind {
	case interact:
		a.click = r.vector()
	case use:
		r.vector() // Player position is authoritative on Dragonfly.
		a.click = r.vector()
	case useOnBlock:
		a.block = r.blockPos()
		r.Varint32(&a.face)
		a.click = r.vector()
		r.vector()
		a.prediction = r.byte()
		if a.prediction > 1 {
			r.InvalidValue(a.prediction, "prediction", "unknown block use prediction")
		}
	case release:
		r.Varuint32(&a.releaseType)
		r.vector()
	}
	return a
}

func (r reader) resync() resync {
	req := resync{flags: r.byte(), epoch: r.identifier()}
	if req.flags == 0 || req.flags&^allFlags != 0 {
		r.InvalidValue(req.flags, "flags", "invalid resync flags")
	}
	var n uint32
	r.Varuint32(&n)
	if n > 16 || (n != 0) != (req.flags&blocks != 0) {
		r.InvalidValue(n, "blocks", "invalid resync block count")
	}
	for range n {
		req.blocks = append(req.blocks, r.blockPos())
	}
	r.Varuint32(&n)
	if n > 4 || (n != 0) != (req.flags&chunks != 0) {
		r.InvalidValue(n, "chunks", "invalid resync chunk count")
	}
	for range n {
		var pos world.ChunkPos
		r.Varint32(&pos[0])
		r.Varint32(&pos[1])
		req.chunks = append(req.chunks, pos)
	}
	return req
}

func encode(id uint32, write func(*protocol.Writer)) *packet.Unknown {
	var b bytes.Buffer
	write(protocol.NewWriter(&b, 0))
	return &packet.Unknown{PacketID: id, Payload: b.Bytes()}
}

func permissionsPacket(uuid string, grants []string) *packet.Unknown {
	return encode(idPermissions, func(w *protocol.Writer) {
		w.String(&uuid)
		update, count := byte(1), uint32(len(grants))
		w.Uint8(&update)
		w.Varuint32(&count)
		for i := range grants {
			w.String(&grants[i])
		}
	})
}

func changeWorldPacket(epoch uint64, name string, dimension int32, position mgl32.Vec3, yaw, pitch float32) *packet.Unknown {
	return encode(idChangeWorld, func(w *protocol.Writer) {
		w.Varuint64(&epoch)
		w.String(&name)
		w.Varint32(&dimension)
		w.Vec3(&position)
		w.Float32(&yaw)
		w.Float32(&pitch)
	})
}

func readyPacket(epoch uint64) *packet.Unknown {
	return encode(idWorldReady, func(w *protocol.Writer) {
		w.Varuint64(&epoch)
		acknowledged := true
		w.Bool(&acknowledged)
	})
}

func positionPacket(epoch uint64, pos mgl32.Vec3) *packet.Unknown {
	return encode(idPosition, func(w *protocol.Writer) {
		w.Varuint64(&epoch)
		w.Vec3(&pos)
	})
}

func resultPacket(id, epoch uint64, status byte) *packet.Unknown {
	return encode(idResults, func(w *protocol.Writer) {
		count := uint32(1)
		w.Varuint32(&count)
		w.Varuint64(&id)
		w.Varuint64(&epoch)
		w.Uint8(&status)
	})
}
