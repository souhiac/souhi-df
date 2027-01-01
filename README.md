# Souhi-DF

[![Build](https://github.com/souhiac/souhi-df/actions/workflows/build.yml/badge.svg)](https://github.com/souhiac/souhi-df/actions/workflows/build.yml)

Souhi-DF connects [Dragonfly](https://github.com/df-mc/dragonfly) players to the Souhi
plugin on WaterdogPE. It runs inside the Go server and is attached to the authenticated
[Transport-DF](https://github.com/souhiac/transport-df) listener. No Dragonfly fork or
separate plugin loader is required.

## PvP attack timing

With Souhi v0.0.58, configure optional CPS normalization on the proxy under
`combat.cps-normalization` or in the panel under **Souhi settings > Combat**.
It defaults to off. The proxy uses hurt animations to estimate a 10-tick window.
Dragonfly retains control of damage and knockback. No listener or protocol change is required.

## Running a server

1. Build the [Transport-DF launcher](https://github.com/souhiac/transport-df#build-and-tests)
   for the Bedrock protocol your proxy forwards. Each binary handles exactly one protocol.
2. Install Souhi and [Transport-WD](https://github.com/souhiac/transport-wd) on WaterdogPE.
   Keep Xbox authentication enabled. The backend requires a forwarded XUID.
3. Copy the launcher's `transport.example.toml` to `transport.toml`. Set `enable-souhi = true`
   and provide the shared key through the environment variable named by `secret-env`.
   Restrict the backend TCP listener to the proxy. Use Zlib for mixed networks.
4. Configure required resource packs on WaterdogPE. Start the server and verify spawn,
   hotbar changes, inventory and a world switch on a separate test world.

## Embedding in a Dragonfly server

Import `github.com/souhiac/souhi-df` as `souhidf` and
`github.com/souhiac/transport-df/transport` as `transport`. Given a Dragonfly
`server.Config` and a configured `transport.Config`, use one bridge per listener.

```go
var bridge souhidf.Bridge
conf.Listeners = []func(server.Config) (server.Listener, error){
    bridge.Wrap(transport.ListenerFunc(listenerConfig)),
}
srv := conf.New()
srv.Listen()
for p := range srv.Accept() {
    if !bridge.Attach(p) {
        p.Disconnect("Souhi connection unavailable.")
    }
}
```

Call `Attach` once per new player from the server's accept loop. The default grant
list is empty. A host that resolves permissions may pass the grant names to
`bridge.Attach(p, grants...)`. Use an authenticated Transport listener exclusively.
The bridge associates each player with the connection accepted by that listener.

## Behaviour and limits

- The bridge implements the eight Souhi packet IDs `0x1f8` through `0x1ff`, scoped
  to Transport sessions. Native Bedrock packets remain in Dragonfly's pipeline.
- Hotbar selection, attacks, entity interactions, main-hand use, block use and
  release are dispatched on the owning world transaction. `APPLIED` confirms a
  slot change. `PROCESSED` confirms dispatch and leaves final effects to the game.
  Unsupported offhand actions cause a rejection and inventory refresh.
- The bridge publishes position changes and detects switches between distinct
  worlds, including worlds in the same dimension. A new world requires a matching
  ready exchange within 20 seconds. Inventory and actor state precede confirmation.
- Block and sub-chunk recovery only reads watched terrain. Dragonfly owns the
  player's ground state and native movement handling.

## Development

Use the Go version specified in [go.mod](go.mod). The module declares the oldest
tested Dragonfly and gophertunnel pair so a host can select either supported API
through Go's minimum version selection. The launcher defaults to the newer pair.

| Bedrock | Protocol | Dragonfly | gophertunnel | Module file |
| --- | ---: | --- | --- | --- |
| 1.26.60 | 2225 | `0f9a3a573626` | `1.63.0` | [go.mod](go.mod) |
| 1.26.70 | 2259 | `0c07324ab0b8` | `1.64.0` | [compat/2259.mod](compat/2259.mod) |

```sh
go test -race -mod=readonly ./...
go vet ./...
go test -race -mod=readonly -modfile=compat/2259.mod ./...
go vet -modfile=compat/2259.mod ./...
```

Protocol fixtures are shared with the PocketMine and PowerNukkitX companions.
[Transport-DF's integration test](https://github.com/souhiac/transport-df/blob/main/transport/souhi_test.go)
starts Dragonfly and exercises the full server-side session with a local Transport peer.
The tests do not certify a signed-in retail client through WaterdogPE.
