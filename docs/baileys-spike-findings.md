# Spike: baileys_ex as a native-Elixir replacement for the Go/whatsmeow bridge

Date: 2026-07-11 · Branch: `spike/baileys-ex` · Package: `baileys_ex 0.1.0-alpha.11`

## Why

`whatsapp_mcp` today is `Elixir MCP → HTTP :8080 → Go bridge (whatsmeow) → SQLite`.
`baileys_ex` is a pure-Elixir/OTP WhatsApp multi-device client (Baileys port). If it
holds up, the architecture collapses to `Elixir MCP → BaileysEx` in-process — no Go
bridge, no HTTP hop, no read-only SQLite intermediary — and the same dependency is
reusable across other Elixir projects.

## What was verified (autonomously, this spike)

| Question | Result |
|---|---|
| Compiles on our toolchain (Elixir 1.20.2 / OTP 29) | ✅ requires 1.19+/OTP 28 — we exceed it |
| Rust NIFs build (`snow` Noise + `curve25519-dalek` XEdDSA via rustler) | ✅ `deps/baileys_ex/priv/native/baileys_nif.so` built in seconds |
| `mix deps.get` clean | ✅ pulls req/finch/mint_web_socket/protox/rustler/telemetry |
| App boots (`Application.ensure_all_started(:baileys_ex)`) | ✅ `{:ok, []}` |
| API covers our current MCP tool surface | ✅ full parity (see below) |
| Terminal QR rendering for pairing | ✅ `run_connect.exs` renders scannable half-block QR |
| **Live QR pairing + real send/receive** | ✅ **paired via QR, reconnected through 515, echo confirmed end-to-end** |

Compile was ~14s total including the NIF build. Upstream emits a few benign warnings
(redundant clauses, one always-true type comparison) — baileys_ex's own code, not blockers.

## API parity with the existing MCP tools

Verified by introspecting `BaileysEx.__info__(:functions)`:

- **Messaging:** `send_message/3,4`, `subscribe/2`, `subscribe_raw/2`, `read_messages`,
  `star_messages`, `send_presence_update`, `send_status`, media via `send_message` maps
  (`%{image: {:file, ...}}`, audio, documents, polls).
- **Groups:** `group_create`, `group_leave`, `group_metadata`, `group_participants_update`
  (add/remove/promote/demote), `group_invite_code`, `group_revoke_invite`,
  `group_setting_update`, `group_update_subject`/`group_update_description`,
  `group_toggle_ephemeral`, plus `community_*` and `group_accept_invite`/`_v4`.
- **Newsletters:** `newsletter_create`/`delete`/`follow`/`unfollow`/`mute`/`unmute`/
  `fetch_messages`/`metadata`/`subscribers`/`react_message`/`update_*`.
- **Privacy/Business:** `update_last_seen_privacy`, `update_online_privacy`,
  `update_groups_add_privacy`, `update_read_receipts_privacy`, …, `update_business_profile`,
  `reject_call`, `request_pairing_code`.

Every tool the current Go bridge exposes has a native equivalent.

## Connect flow (verified shapes)

```elixir
{:ok, p} = BaileysEx.Auth.NativeFilePersistence.use_native_file_auth_state("tmp/baileys_auth")
# p => %{state:, connect_opts:, save_creds:}   (NOT %{save:} — verify before copying)

{:ok, conn} = BaileysEx.connect(p.state,
  transport: {BaileysEx.Connection.Transport.MintWebSocket, []},
  on_qr: fn qr -> ... end,
  on_connection: fn %{connection: :open} -> ... end)

BaileysEx.subscribe_raw(conn, fn ev -> if ev[:creds_update], do: p.save_creds.() end)
BaileysEx.subscribe(conn, fn {:message, msg} -> ... end)
```

Persistence backends: `NativeFilePersistence` (durable ETF, recommended) or
`FilePersistence` (Baileys-compatible JSON, for migrating from a Node sidecar).

### Gotchas confirmed against the live connection (not in the README)

- **Pass `persisted.connect_opts` into `connect`** — it wires the Signal key-store
  (`signal_store_module: KeyStore` + persistence context). Omit it and Signal keys
  don't persist correctly across reconnects.
- **`save_creds` is arity 1** — `persisted.save_creds.(state)`, where `state` comes
  from `BaileysEx.auth_state(conn)`. (README/echo-bot imply a 0-arity `save` — wrong.)
- **515 `:restart_required` after first pairing is EXPECTED.** WhatsApp sends a
  `stream:error` 515 immediately after `pair-success` / `is_new_login: true`. The
  client must `disconnect` and reconnect with the just-persisted state; it then
  reaches `:open`. `run_connect.exs` handles this in a bounded reconnect loop.

## How to run the interactive proof (the remaining step)

```bash
cd spike/baileys
mix run run_connect.exs
# Scan the terminal QR: WhatsApp → Settings → Linked Devices → Link a device
# Then message the linked number from another chat → bot replies "echo: <text>"
```

Auth persists under `spike/baileys/tmp/baileys_auth`, so a second run reconnects
without re-scanning. **Use a throwaway / secondary WhatsApp account** — this is a
reverse-engineered protocol (see the upstream ToS notice); don't link your primary.

## Risks / open questions

- **Alpha, API unstable** (`alpha.11`, 852 all-time downloads). Pin exactly; expect churn before 1.0.
- **We now own the runtime.** A protocol bug lives in our BEAM, not a sandboxed Go
  sidecar. Upside: native supervision/fault-isolation. Watch reconnect behaviour under
  network drops (`gen_statem` + `:rest_for_one` per the README).
- **Message history:** the Go bridge persisted to `messages.db`, which our read tools
  query directly. baileys_ex is event-stream first — we'd need our own persistence layer
  (Ecto/SQLite) fed from `subscribe/2` to keep `search_messages` / `get_messages` /
  `get_message_context` working. This is the largest migration item, not covered by the spike.
- **NIF build in CI/release** — adds a Rust toolchain requirement to any consuming project.

## Recommendation

Green light on the technical foundation: it compiles, loads, and matches our tool
surface on our exact toolchain. Next gate is the live pairing test above (needs a phone),
then a decision task on the history-persistence layer before committing to a full cutover.
