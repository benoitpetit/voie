# VOIE-managed local gateways

VOIE can run selected local gateway processes as user-owned background daemons.
They survive the command that started them and can be reused by VOIE or other
local tools. The lifecycle manager records protected state and bounded logs
under the user state directory; it only stops processes whose identity it can
verify. It does not use systemd.

## OpenCode2API

VOIE owns one OpenCode2API instance on loopback:

- API: `127.0.0.1:8090`
- WebUI: `127.0.0.1:8091`
- VOIE config and OAuth state: `~/.config/voie/gateways/opencode2api/opencode-zen.json`

By default, VOIE discovers the installed binary and source config in
`~/.config/b0p/gateway/opencode2api` (source file `opencode-zen.json`). Override
them with `VOIE_OPENCODE2API_BIN` and `VOIE_OPENCODE2API_CONFIG`. On first use,
VOIE copies the source config, changes only the VOIE listeners and local API
key, and protects the copy with directory mode `0700` and file mode `0600`.
Subsequent starts reuse that copy so WebUI edits and OAuth state are preserved.
The B0P config and its existing `127.0.0.1:46211` process are not modified or
stopped.

`OPENCODE_ZEN_KEY` (default `voie-local`) is only the local gateway bearer key.
`voie connect opencode-go` saves that local key; it does not configure an
OpenCode Go account. The key is sent to the loopback API, never upstream.

OpenCode Zen and Go use this same gateway. Go models are advertised only when
the gateway reports both Go models and credentials. Configure a Go API key or
complete Go OAuth in VOIE's WebUI at `http://127.0.0.1:8091`. This OAuth state
is separate from B0P's.

## Lifecycle commands

```bash
voie gateway list
voie gateway opencode2api start
voie gateway opencode2api status
voie gateway opencode2api stop
```

Connecting either OpenCode provider starts or reuses the same daemon. Other
gateways appear only when their specs opt into persistent management; dashboard
onboarding and services with their own lifecycle remain transient.

When `VOIE_OPENCODE_GATEWAY_URL` is set, VOIE uses that endpoint and does not
start its own OpenCode2API daemon. Manage that gateway and its setup UI using
its own installation's instructions.
