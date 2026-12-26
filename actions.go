package souhidf

import (
	"math"

	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/session"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// APPLIED is reserved for an observed slot change. PROCESSED means Dragonfly
// handled the request and its game mode, range and event checks still apply.
func (s *state) dispatch(tx *world.Tx, p *player.Player, a action) byte {
	if a.id <= s.lastAction {
		return rejected
	}
	s.lastAction = a.id
	if a.epoch != s.epoch || !s.pendingSince.IsZero() {
		return stale
	}
	if p.Dead() || !p.GameMode().AllowsInteraction() || a.hand != protocol.HandSlotMainHand {
		// Dragonfly does not implement these operations with the offhand.
		// Never reinterpret one as a main-hand interaction.
		return rejected
	}
	switch a.kind {
	case attack, interact:
		if a.target <= 1 {
			return rejected
		}
	case useOnBlock:
		if a.face < 0 || a.face > 5 || a.block.OutOfBounds(tx.Range()) {
			return rejected
		}
		if _, loaded := tx.BlockLoaded(a.block); !loaded {
			return rejected
		}
	case release:
		if a.releaseType != 0 {
			return rejected
		}
	}
	// A missing hand slot is encoded as a signed byte for entity actions
	// and as an unsigned varint for the other hand actions.
	if ((a.kind == attack || a.kind == interact) && a.slot == math.MaxUint8) ||
		(a.kind >= use && a.slot == math.MaxUint32) {
		a.slot = uint32(p.Data().HeldSlot)
	}
	if a.slot > 8 || p.SetHeldSlot(int(a.slot)) != nil || p.Data().HeldSlot != int(a.slot) {
		return rejected
	}
	switch a.kind {
	case hotbar:
		return applied
	case attack, interact:
		// Only Dragonfly's session has the runtime-ID to entity mapping.
		data := &protocol.UseItemOnEntityTransactionData{
			TargetEntityRuntimeID: a.target, ActionType: protocol.UseItemOnEntityActionAttack,
			HotBarSlot: int32(a.slot), Hand: protocol.HandSlotMainHand,
			Position: position(p), ClickedPosition: a.click,
		}
		if a.kind == interact {
			data.ActionType = protocol.UseItemOnEntityActionInteract
		}
		if err := s.transaction(tx, p, data); err != nil {
			return rejected
		}
	case use, useOnBlock:
		// Keep Dragonfly's predicted swing and authoritative inventory refresh.
		data := &protocol.UseItemTransactionData{
			ActionType:  protocol.UseItemActionClickAir,
			TriggerType: protocol.TriggerTypePlayerInput,
			HotBarSlot:  int32(a.slot), Hand: protocol.HandSlotMainHand,
			Position: position(p), ClickedPosition: a.click, ClientPrediction: a.prediction,
		}
		if a.kind == useOnBlock {
			data.ActionType = protocol.UseItemActionClickBlock
			data.BlockPosition = protocol.BlockPos{int32(a.block.X()), int32(a.block.Y()), int32(a.block.Z())}
			data.BlockFace = a.face
		}
		if err := s.transaction(tx, p, data); err != nil {
			return rejected
		}
	case release:
		p.ReleaseItem()
	default:
		return rejected
	}
	return processed
}

func (s *state) transaction(tx *world.Tx, p *player.Player, data protocol.InventoryTransactionData) error {
	pk := &packet.InventoryTransaction{TransactionData: data}
	return (&session.InventoryTransactionHandler{}).Handle(pk, s.session, tx, p)
}
