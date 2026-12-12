# Context strategies: local models vs cloud APIs

ARTEX automatically classifies every LLM profile into one of two regimes. The
classification is pure (no database migration) and is visible in
**System → LLM** as a green `Local · Chunked …K` or blue `Cloud · Full …K`
badge.

## Detection

`agent/context_strategy.go` resolves the regime in this order:

1. `ARTEX_CONTEXT_STRATEGY=local|cloud` — explicit operator override (wins over
   everything).
2. `format == "ollama"` or a base URL on loopback / RFC1918 / link-local /
   `host.docker.internal` / `*.local` → **local**.
3. A configured `context_window_k` of `64` or less → **local** (a small window
   needs the local strategy even on a public API).
4. Otherwise → **cloud**, with the historical 200K default when the window is
   unset.

When `context_window_k` is `0`, local profiles get a conservative fallback
inferred from the model name (`:3b`/`:4b` → 8K, `:7b`/`:8b` → 16K, `:14b`–`:24b`
→ 32K, `:27b`–`:70b` → 64K; unknown → 16K for local endpoints). Cloud profiles
keep 200K. The API of a local server may override this once the operator sets
the window explicitly.

## What changes per regime

| Setting | Local / small VRAM | Cloud / frontier API |
|---|---|---|
| Compaction floor | **4K** — an 8K/16K model compacts before overflowing | 32K (historical) |
| Default window when unset | Inferred from model size (8K–64K) | 200K |
| Worker KV prefix split | **On automatically** for windows ≤64K (`ARTEX_CACHE_PREFIX=0` still overrides) | Off unless `ARTEX_CACHE_PREFIX=1` |
| System prompt / tools | Static prefix kept byte-identical between sibling workers so the GPU reuses VRAM cache | Unchanged |
| Tool outputs | Large outputs are spilled to disk and handed over in bounded pieces with an index; recent turns stay verbatim | Standard spill / full history |

No information is discarded in either regime: oversized outputs remain on disk
under `<data>/spill/` (and `<data>/noa/` when NOA compaction is enabled) with
paths handed to the model for on-demand `Read`/`Grep`.

## Per-profile override (recommended)

Each LLM profile has a **Context mode** field in System → LLM → Edit/New:

- `Auto (detect from endpoint and window)` — default, uses the rules above.
- `Local · Chunked (VRAM-friendly)` — forces the local strategy even on a
  remote API.
- `Cloud · Full history (large API)` — forces full context even on a local
  endpoint.

The choice is saved in `settings` under `llm_profile_context_mode.<profile id>`
(no database migration). Choosing `Auto` removes the key. Precedence:
**per-profile mode → `ARTEX_CONTEXT_STRATEGY` → automatic detection**.

## Relevant settings

- `ARTEX_CONTEXT_STRATEGY` — `auto` (default), `local`, `cloud`.
- `ARTEX_CACHE_PREFIX` — `1` force on, `0` force off, unset = auto by window.
- `ARTEX_CONTEXT_TELEMETRY` — keep on while measuring (`GET /api/llm/context/summary`).

`docs/context-telemetry.md` has the byte/token breakdown that motivated these
defaults: `tool_result` alone was 46.4% of worker input, and the system + tools
prefix was ~76% of turn-1 input.

## LLM API compatibility (from the `md/llm-api.md` reference design)

These rules are ported from the EntraID Threat Intelligence LLM client where
they prevented real local-server failures:

- **Connection test budget.** The ping reserves at most 40% of the profile's
  context window for output (and never more than the profile's own cap), so a
  4K/8K local server no longer rejects the whole test with `400
  exceed_context_size_error`.
- **Model listing.** `POST /api/llm/models` tries the OpenAI-style list and,
  for Ollama, the native `/api/tags`; it returns `suggested` (the first chat
  model, skipping embeddings/rerankers/TTS/image models), per-model
  `model_contexts` when the provider publishes `context_length`,
  `max_model_len`, `inputTokenLimit` or `context_window`, and a `context`
  window read from a local llama.cpp `GET /props` (or a known window for cloud
  models). The profile form fills an empty model and an empty window from it.
- **Base URL normalization.** A pasted endpoint suffix (`/chat/completions`,
  `/responses`, `/api/chat`, `/api/tags`) is stripped, and the bare Gemini host
  is mapped to `/v1beta/openai`.
- **Readable provider errors.** HTML proxy pages are reduced to their `<title>`,
  and llama.cpp's root-level `n_prompt_tokens` / `n_ctx` / `n_predict` are
  appended to the message, in the connection-test log and error.
