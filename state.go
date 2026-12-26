package souhidf

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/session"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/go-gl/mathgl/mgl64"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// One state per connection, only touched in player.Call. The initial world is
// epoch zero, already established by StartGame. A later change of world (even
// within the same dimension) requires a new two-way ready exchange.
type state struct {
	handle            *world.EntityHandle
	session           *session.Session
	world             *world.World
	initial           *packet.Unknown
	epoch, lastAction uint64
	pendingSince      time.Time
	lastPosition      mgl32.Vec3
}

func (s *state) process(tx *world.Tx, p *player.Player, req any, now time.Time) ([]packet.Packet, error) {
	var replies []packet.Packet
	force := s.initial != nil
	if force {
		replies = append(replies, s.initial)
		s.initial = nil
	}
	if w := tx.World(); w != s.world {
		dimension, ok := world.DimensionID(w.Dimension())
		if !ok {
			return nil, fmt.Errorf("unknown Dragonfly dimension in world %q", w.Name())
		}
		s.world, s.pendingSince = w, now
		s.epoch++
		rotation := p.Rotation()
		replies = append(replies, changeWorldPacket(s.epoch, w.Name(), int32(dimension), position(p),
			float32(rotation.Yaw()), float32(rotation.Pitch())))
	} else if !s.pendingSince.IsZero() && now.Sub(s.pendingSince) >= 20*time.Second {
		return nil, errors.New("Souhi world sync timed out")
	}
	switch v := req.(type) {
	case worldReady:
		if v.acknowledged || v.epoch == 0 || v.epoch != s.epoch {
			return replies, nil
		}
		if !s.pendingSince.IsZero() {
			s.refresh(tx, p, resync{flags: inventory | attributes | playerState})
			s.pendingSince = time.Time{}
			force = true
		}
		replies = append(replies, readyPacket(s.epoch))
	case resync:
		if v.epoch == s.epoch {
			s.refresh(tx, p, v)
			force = force || v.flags&playerState != 0
		}
	case teleport:
		if s.pendingSince.IsZero() && !p.Dead() {
			correctPosition(p, v)
			force = true
		}
	case action:
		status := s.dispatch(tx, p, v)
		if status == rejected {
			s.refresh(tx, p, resync{flags: inventory})
		}
		replies = append(replies, resultPacket(v.id, v.epoch, status))
	}
	if s.pendingSince.IsZero() && (req == nil || force) {
		if pos := position(p); force || pos != s.lastPosition {
			s.lastPosition = pos
			replies = append(replies, positionPacket(s.epoch, pos))
		}
	}
	return replies, nil
}

func position(p *player.Player) mgl32.Vec3 {
	pos := p.Position()
	return mgl32.Vec3{float32(pos[0]), float32(pos[1]), float32(pos[2])}
}

func vec64(v mgl32.Vec3) mgl64.Vec3 {
	return mgl64.Vec3{float64(v[0]), float64(v[1]), float64(v[2])}
}

func correctPosition(p *player.Player, t teleport) {
	dest := vec64(t.position)
	// Reject coordinates outside Bedrock's horizontal world limits. Ground
	// state remains Dragonfly's collision result, never a caller assertion.
	if math.Abs(dest.X()) > 30_000_000 || math.Abs(dest.Z()) > 30_000_000 || math.Abs(dest.Y()) > 30_000_000 {
		return
	}
	p.Teleport(dest)
	if p.Position() == dest {
		r := p.Rotation()
		if float32(r.Yaw()) != t.yaw || float32(r.Pitch()) != t.pitch {
			p.Move(mgl64.Vec3{}, float64(t.yaw)-r.Yaw(), float64(t.pitch)-r.Pitch())
		}
	}
}
