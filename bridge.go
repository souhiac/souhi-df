// Package souhidf translates Souhi backend messages on authenticated Transport
// connections. Ordinary Bedrock packets stay in Dragonfly's session pipeline.
package souhidf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/df-mc/dragonfly/server"
	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/session"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Bridge connects a Transport listener to the players yielded by Server.Accept.
// Its zero value is ready to use. Do not copy it after first use.
type Bridge struct {
	// Transport allocates one *net.TCPAddr per connection. Key by the address
	// object itself, never a forwarded IP, username or reusable UUID.
	pending sync.Map
}

type source interface {
	session.Conn
	ReadPacketContext(context.Context) (packet.Packet, error)
	Done() <-chan struct{}
}

type listener struct {
	server.Listener
	bridge *Bridge
}

// Wrap decorates transport.ListenerFunc. Only use this with the authenticated
// proxy listener, never a public Bedrock endpoint.
func (b *Bridge) Wrap(open func(server.Config) (server.Listener, error)) func(server.Config) (server.Listener, error) {
	return func(conf server.Config) (server.Listener, error) {
		client, serverPool := packet.NewClientPool(), packet.NewServerPool()
		for id := idPermissions; id <= idResults; id++ {
			if client[id] != nil || serverPool[id] != nil {
				return nil, fmt.Errorf("Souhi packet ID %#x is already registered", id)
			}
		}
		l, err := open(conf)
		if err != nil {
			return nil, err
		}
		return &listener{Listener: l, bridge: b}, nil
	}
}

func (l *listener) Accept() (session.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	transport, ok := conn.(source)
	addr, tcp := conn.RemoteAddr().(*net.TCPAddr)
	if !ok || !tcp || addr == nil {
		_ = conn.Close()
		return nil, errors.New("Souhi requires a Transport connection")
	}
	c := &connection{source: transport, bridge: l.bridge, joined: make(chan *state, 1), deliveries: make(chan delivery, 32)}
	if _, exists := l.bridge.pending.LoadOrStore(addr, c); exists {
		_ = conn.Close()
		return nil, errors.New("Transport reused a pending connection address")
	}
	return c, nil
}

func (l *listener) Disconnect(conn session.Conn, reason string) error {
	c, ok := conn.(*connection)
	if !ok || c.bridge != l.bridge {
		return errors.New("connection does not belong to this Souhi listener")
	}
	l.bridge.pending.CompareAndDelete(c.RemoteAddr(), c)
	return l.Listener.Disconnect(c.source, reason)
}

// Attach binds the freshly spawned player in the Server.Accept loop. Grants
// are resolved by the host, with no Souhi permissions granted by default.
// It returns false for players from other listeners or previous attachments.
func (b *Bridge) Attach(p *player.Player, grants ...string) bool {
	addr, ok := p.Addr().(*net.TCPAddr)
	if !ok {
		return false
	}
	value, ok := b.pending.LoadAndDelete(addr)
	if !ok {
		return false
	}
	c := value.(*connection)
	c.joined <- &state{
		handle:  p.H(),
		session: p.Data().Session,
		world:   p.Tx().World(),
		initial: permissionsPacket(p.UUID().String(), grants),
	}
	return true
}

type connection struct {
	source
	bridge     *Bridge
	joined     chan *state
	state      *state
	nextUpdate time.Time
	deliveries chan delivery
	waiting    atomic.Bool
	held       []packet.Packet // Session writer only.
}

func (c *connection) Close() error {
	c.bridge.pending.CompareAndDelete(c.RemoteAddr(), c)
	return c.source.Close()
}

// ReadPacket is called serially by Dragonfly after the previous packet's
// transaction finishes. Keep actions in that order, including across batches.
// Idle clients still receive position and world updates once per game tick.
func (c *connection) ReadPacket() (packet.Packet, error) {
	if c.state == nil {
		select {
		case c.state = <-c.joined:
		case <-c.Done():
			return nil, io.EOF
		case <-time.After(20 * time.Second):
			return nil, errors.New("Souhi player was not attached after spawn")
		}
	}
	for {
		if now := time.Now(); !now.Before(c.nextUpdate) {
			c.nextUpdate = now.Add(time.Second / 20)
			if err := c.process(nil); err != nil {
				return nil, err
			}
		}
		ctx, cancel := context.WithDeadline(context.Background(), c.nextUpdate)
		pk, err := c.ReadPacketContext(ctx)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if request, ok := pk.(*packet.SubChunkRequest); ok && request.Position == boundary {
			return nil, errors.New("sub-chunk position outside the world")
		}
		internal, ok := pk.(*packet.Unknown)
		if !ok || pk.ID() < idPermissions || pk.ID() > idResults {
			return pk, nil
		}
		req, err := decode(internal)
		if err != nil {
			return nil, err
		}
		if err := c.process(req); err != nil {
			return nil, err
		}
	}
}

func (c *connection) process(req any) error {
	_, err := player.Call(context.Background(), c.state.handle, func(tx *world.Tx, p *player.Player) (struct{}, error) {
		replies, err := c.state.process(tx, p, req, time.Now())
		if err != nil {
			return struct{}{}, err
		}
		d := delivery{replies: replies}
		if _, ok := req.(teleport); ok {
			d.correction = true
			d.yaw, d.pitch = float32(p.Rotation().Yaw()), float32(p.Rotation().Pitch())
		}
		return struct{}{}, c.enqueue(tx, d)
	})
	return err
}
