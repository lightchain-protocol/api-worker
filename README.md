# Lightchain API workers

Run a Lightchain worker without a GPU. An API worker serves inference jobs from an OpenAI-compatible API (OpenRouter, Together, Groq, or your own vLLM server) using **your own API key**, kept in your local env. You register it on-chain with stake like any other worker. It claims jobs through sortition, streams the answer to the consumer and settles the result on-chain.

This is the Lightchain worker ([lightchain-protocol/lightchain-worker](https://github.com/lightchain-protocol/lightchain-worker)) plus the API backend. Ollama workers keep working exactly as before. API workers run on **devnet only** for now.

## Quick start (local devnet)

You need Go 1.26, git, Foundry, and the orchestrator ([lightchain-protocol/lightchain-protocol](https://github.com/lightchain-protocol/lightchain-protocol), branch `devnet-beta`) with a devnet up (`make devnet-full`). The devnet deploy sets the minimum stake to 50,000 LCAI (`MIN_WORKER_STAKE`); fund the worker from one of the devnet's pre-funded accounts.

```bash
# in the orchestrator checkout, with worker/ on this repository's beta branch
cd worker && go build -o lightchain-worker ./cmd/cli

cp api-worker.env.example .env        # contract addresses from ../.poc-data/.env.contracts, your key, a keystore password
chmod 600 .env
set -a; . ./.env; set +a
./lightchain-worker preflight         # the API serves your models, the key works, every model is pinned
./lightchain-worker init              # creates keys, stakes, registers your models
./lightchain-worker run
```

## How the protocol sees an API worker

- **On chain it declares `api-inference`.** The worker sets this WorkerRegistry capability at startup when `INFERENCE_BACKEND=openai`, next to `self-contained` (and `search` when configured). It is also in the heartbeat's capability list.
- **Consumers can opt out.** A prompt sent to an API worker leaves the worker for the provider. A consumer that must keep it on the worker requests with `SessionManager.requestSessionWithTerms` and puts `api-inference` in `excludedCaps`; no API worker can claim that session.
- **The disputer audits it against the hosted reference.** For a worker with `api-inference`, the disputer re-runs sampled jobs on the same hosted route (`DISPUTER_API_MODELS`) instead of its local Ollama, so an honest worker is compared with the weights it actually served from, not with a different build of the model. It also samples these workers at a higher rate.
- **Verification is still by re-execution.** Nothing on chain proves which model answered. A worker that serves a different model than it registered drifts from the reference and loses disputes, with 15% of the minimum stake slashed per lost dispute.

## Which models, and pinning

`SUPPORTED_MODELS` lists on-chain model names. `INFERENCE_API_MODELS` gives each one a route: `name=provider-model[@provider[:quantization]]`.

On OpenRouter one model id is served by several providers, at different quantizations and on different engines, and OpenRouter moves requests between them. A pinned route goes to exactly one provider, never falls back to another, only to providers that honour every request parameter (the seed among them), and only to providers that do not keep prompts (`data_collection: deny`). Pin every model to the route the disputer uses as its reference: `preflight` warns about each unpinned model, and the worker logs it at startup.

| On-chain name | OpenRouter model |
|---|---|
| `gpt-oss:20b` | `openai/gpt-oss-20b` |
| `gpt-oss:120b` | `openai/gpt-oss-120b` |
| `qwen3-vl:8b` | `qwen/qwen3-vl-8b-instruct` |
| `gemma4:26b` | `google/gemma-4-26b-a4b-it` |

Avoid `:free` variants: they are rate-limited and fail jobs under load, and a failed job costs reputation and stake. Your provider's terms govern how you use your key.

## Pricing

By default a worker earns the model's on-chain fee. `WORKER_PRICES` sets your own per-job price per model, in wei; the worker declares it with `SessionManager.setWorkerPrice` at startup.

- A consumer's request carries a fee cap (`maxFee`). A plain `requestSession` is capped at the model's fee, so a worker priced above it can only claim requests that allow more.
- The price is locked when the session is claimed: changing your price later does not change what an open session pays, and neither does a governance fee change.
- You pay your provider per token and earn per job (80% of the fee after the dispute window). Price long-answer models with that in mind.

Full details and the systemd setup: [docs/install.md](docs/install.md#serve-from-an-api-key-instead-of-a-gpu).

## Configuration

| Variable | Meaning |
|---|---|
| `INFERENCE_BACKEND` | `openai` for an API worker, `ollama` (default) for a GPU worker |
| `INFERENCE_API_URL` | API base URL, default `https://openrouter.ai/api/v1` |
| `INFERENCE_API_KEY` | Your key, sent as a bearer token. Leave it empty for a local server that needs none |
| `INFERENCE_API_MODELS` | `name=route;name2=route2`, a route being `provider-model[@provider[:quantization]]`. Names not listed are sent unchanged and unpinned |
| `WORKER_PRICES` | `name=wei;name2=wei2`. Your per-job price per model; `0` returns a model to its on-chain fee; unlisted models are left as they are on chain |
| `MODEL_OPTIONS` | Per-model `num_predict`, `temperature`, `think`. Reasoning models need room to think, e.g. `gpt-oss:20b:num_predict=4096,think=low` |

Every request uses temperature 0 and a fixed seed. `OLLAMA_TIMEOUT` and `OLLAMA_NUM_PREDICT` (sent as `max_tokens`) apply to API workers too, and on OpenRouter `think=false` turns reasoning off. The heartbeat checks the API instead of a local Ollama.

---

## Run a worker

Follow the install guide: **[docs/install.md](docs/install.md)**. It goes from a bare host to a serving testnet worker. A copy for the docs site (<https://docs.lightchain.ai>, under worker-and-model / run-a-worker) is pending; until it is published, `docs/install.md` is the reference.

In short:

```bash
curl -fsSL https://github.com/lightchain-protocol/lightchain-worker/releases/latest/download/install.sh | sudo sh
lightchain-worker init     # key, register with stake, models, preflight (env from the guide)
lightchain-worker run      # serve; the guide wraps it in a systemd unit
```

## Binaries

| Path | Binary | Role |
|---|---|---|
| `cmd/cli` | `lightchain-worker` | Operator CLI: `init`, `run`, `preflight`, `register`, `add-models`, `status`, `drain`, `balance`, `withdraw`, `deregister`, ... (`lightchain-worker help`) |
| `cmd/sidecar` | `worker` | The worker service alone. It is the Docker image's entrypoint and the same code as `lightchain-worker run` |

Both read their configuration from environment variables.

## Build and test

The worker imports `github.com/lightchain/pkg` through a Go workspace, so build inside the orchestrator checkout (its `go.work` joins `worker/` and `pkg/`), or write a `go.work` the way the `Dockerfile` does.

```bash
go test ./...
make test-install   # installer against a file:// release: good checksum installs, tampered one does not
```

## Releases

`make release` writes `dist/`: one CLI binary per platform (`lightchain-worker-{linux,darwin}-{amd64,arm64}`), `install.sh`, and a `checksums.txt` (SHA-256) covering them all. Attach every file in `dist/` to a GitHub release. The installer downloads from `…/releases/latest/download/` (or `…/releases/download/<tag>/` with `LIGHTCHAIN_WORKER_VERSION`), so a release must carry all of them.
