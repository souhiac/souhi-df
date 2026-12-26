package souhidf

import (
	"slices"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func (s *state) refresh(tx *world.Tx, p *player.Player, r resync) {
	if r.flags&inventory != 0 {
		// Dragonfly's mismatch handler republishes inventory, UI, armour and
		// offhand using its own item registry and stack network IDs.
		_ = s.transaction(tx, p, &protocol.MismatchTransactionData{})
	}
	if r.flags&attributes != 0 {
		data := p.Data()
		s.session.SendHealth(p.Health(), p.MaxHealth(), p.Absorption())
		s.session.SendSpeed(p.Speed())
		s.session.SendFood(data.Food, data.Saturation, data.Exhaustion)
		s.session.SendExperience(p.ExperienceLevel(), p.ExperienceProgress())
		for _, effect := range data.Effects {
			s.session.SendEffect(effect)
		}
	}
	if r.flags&playerState != 0 {
		s.session.SendGameMode(p)
		s.session.ViewEntityState(p)
	}
	if len(r.blocks) != 0 {
		s.refreshBlocks(tx, p, r.blocks)
	}
	if len(r.chunks) != 0 {
		s.refreshChunks(tx, p, r.chunks)
	}
}

func (s *state) refreshBlocks(tx *world.Tx, p *player.Player, positions []cube.Pos) {
	seen := make(map[cube.Pos]bool, len(positions)*7)
	send := func(pos cube.Pos) {
		if seen[pos] || pos.OutOfBounds(tx.Range()) || pos.Vec3Centre().Sub(p.Position()).LenSqr() > 64*64 {
			return
		}
		seen[pos] = true
		if !slices.Contains(tx.Viewers(pos.Vec3Centre()), world.Viewer(s.session)) {
			return
		}
		b, ok := tx.BlockLoaded(pos)
		if !ok {
			return
		}
		s.session.ViewBlockUpdate(pos, b, 0)
		var extra world.Block = block.Air{}
		if _, liquid := b.(world.Liquid); !liquid {
			if l, ok := tx.Liquid(pos); ok {
				extra = l
			}
		}
		s.session.ViewBlockUpdate(pos, extra, 1)
	}
	for _, pos := range positions {
		send(pos)
		pos.Neighbours(send, tx.Range())
	}
}

func (s *state) refreshChunks(tx *world.Tx, p *player.Player, positions []world.ChunkPos) {
	// Use Dragonfly's own loaded-column subscription and sub-chunk codec.
	// Neither direct region reads nor generating missing terrain are needed.
	r := tx.Range()
	offsets := make([]protocol.SubChunkOffset, (r.Max()>>4)-(r.Min()>>4)+1)
	for i := range offsets {
		offsets[i][1] = int8(i)
	}
	centre := cube.PosFromVec3(p.Position())
	for i, pos := range positions {
		dx, dz := int(pos.X())-(centre.X()>>4), int(pos.Z())-(centre.Z()>>4)
		if dx < -4 || dx > 4 || dz < -4 || dz > 4 || slices.Contains(positions[:i], pos) {
			continue
		}
		origin := cube.Pos{int(pos.X()) << 4, r.Min(), int(pos.Z()) << 4}
		if slices.Contains(tx.Viewers(origin.Vec3Centre()), world.Viewer(s.session)) {
			s.session.ViewSubChunks(world.SubChunkPos{pos.X(), int32(r.Min() >> 4), pos.Z()}, offsets, tx)
		}
	}
}
