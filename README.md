# Lightchain API workers

> **BETA (testnet).** v0.1.0-beta.2 is a pre-release, proven live on Lightchain testnet (chain 8200): a worker registered with the 50,000 LCAI minimum stake, declared `api-inference`, claimed a session that required it and settled jobs on chain. Not covered yet:
>
> - **The disputer does not re-execute api-inference jobs on testnet yet** (its hosted reference is not live there), so API-worker answers are not checked today. Once it is on, a worker whose routes are not pinned to the disputer's reference can lose disputes, at 15% of the minimum stake each. Pin every model now.
> - **Mainnet** does not have the API-worker contracts yet. Do not register an API worker there.
>
> Release notes: [CHANGELOG.md](CHANGELOG.md).

Run a Lightchain worker without a GPU. An API worker serves inference jobs from an OpenAI-compatible API (OpenRouter, Together, Groq, or your own vLLM server) using **your own API key**, kept in your local env. You register it on-chain with stake like any other worker. It claims jobs through sortition, streams the answer to the consumer and settles the result on-chain.

This is the Lightchain worker ([lightchain-protocol/lightchain-worker](https://github.com/lightchain-protocol/lightchain-worker)) plus the API backend. Ollama workers keep working exactly as before. API workers run on **testnet** (see the banner above).

## Quick start (testnet)

You need **50,000 LCAI** of testnet stake (the on-chain minimum) plus about 50 LCAI for gas, and an OpenAI-compatible endpoint: a provider with your key, or your own vLLM or Ollama server (`/v1`).

```bash
curl -fsSL https://github.com/lightchain-protocol/api-worker/releases/download/v0.1.0-beta.2/install.sh | sudo LIGHTCHAIN_WORKER_VERSION=v0.1.0-beta.2 sh
lightchain-worker version             # lightchain-worker v0.1.0-beta.2 (go…, <os>/<arch>) BETA (testnet)

cp api-worker.env.example .env        # testnet addresses are filled in; add your key, a keystore password, your routes
chmod 600 .env
set -a; . ./.env; set +a
lightchain-worker init                # creates keys, stakes, registers your models, runs preflight
lightchain-worker run
```

`preflight` (run by `init`, or on its own) checks that the API serves your models, that the key works, and that every model is pinned. On a fresh start the worker looks for open requests `SORTITION_SESSION_LOOKBACK_BLOCKS` (default 1800, 1 h) behind the head and claims within seconds.

A local devnet (the orchestrator [lightchain-protocol](https://github.com/lightchain-protocol/lightchain-protocol), branch `devnet-beta`, `make devnet-full`, chain 48221) works too: take the contract addresses from its `.poc-data/.env.contracts` instead.

## How the protocol sees an API worker

- **On chain it declares `api-inference`.** The worker sets this WorkerRegistry capability at startup when `INFERENCE_BACKEND=openai`, next to `self-contained` (and `search` when configured). It is also in the heartbeat's capability list.
- **Consumers can opt out.** A prompt sent to an API worker leaves the worker for the provider. A consumer that must keep it on the worker requests with `SessionManager.requestSessionWithTerms` and puts `api-inference` in `excludedCaps`; no API worker can claim that session.
- **The disputer audits it against the hosted reference.** For a worker with `api-inference`, the disputer re-runs sampled jobs on the same hosted route (`DISPUTER_API_MODELS`) instead of its local Ollama, so an honest worker is compared with the weights it actually served from, not with a different build of the model. It also samples these workers at a higher rate. This runs on devnet; on testnet the hosted reference is not live yet, so the disputer does not re-execute api-inference jobs there today.
- **Verification is still by re-execution.** Nothing on chain proves which model answered. A worker that serves a different model than it registered drifts from the reference and loses disputes, with 15% of the minimum stake slashed per lost dispute.

## Which models, and pinning

`SUPPORTED_MODELS` lists on-chain model names. `INFERENCE_API_MODELS` gives each one a route: `name=provider-model[@provider[:quantization]]`.

On OpenRouter one model id is served by several providers, at different quantizations and on different engines, and OpenRouter moves requests between them. A pinned route (`@provider`, optionally `:quantization`) goes to exactly one provider, never falls back to another, only to providers that honour every request parameter (the seed among them), and only to providers that do not keep prompts (`data_collection: deny`). A quantization alone (`model@:fp8`) is not a pin: OpenRouter can still pick any provider serving that precision. Pin every model to the route the disputer uses as its reference: `preflight` warns about each unpinned model, and the worker logs it at startup. `preflight` also sends one test completion per model with your job options, so a pinned provider that rejects one of them fails there, not on every job.

The devnet disputer's reference routes (testnet's are published when the disputer's hosted reference goes live there):

| On-chain name | Route | Provider takes |
|---|---|---|
| `gpt-oss:20b` | `openai/gpt-oss-20b@coreweave:fp4` | seed, `reasoning`, `reasoning_effort` |
| `gpt-oss:120b` | `openai/gpt-oss-120b@coreweave:fp4` | seed, `reasoning`, `reasoning_effort` |
| `qwen3-vl:8b` | `qwen/qwen3-vl-8b-instruct@parasail:bf16` | seed only (the model's one provider) |
| `gemma4:26b` | `google/gemma-4-26b-a4b-it@coreweave:bf16` | seed, `reasoning` |

A pinned provider refuses a request carrying a parameter it does not take, so the worker looks each route's parameters up on OpenRouter's endpoints API and leaves out a think level (`reasoning_effort`) or `OLLAMA_THINK=false` (`reasoning`) the provider does not take. The disputer leaves out the same ones, so the job and its re-run stay the same request. The worker logs what it leaves out at startup, and `preflight` lists it, and fails a route no endpoint serves. Give a think level only to models whose provider takes it: `gpt-oss` here.

Generation options must match too. The disputer re-runs a job with its own `DISPUTER_API_NUM_PREDICT` (default 1024, the worker's `OLLAMA_NUM_PREDICT` default) and `DISPUTER_API_MODEL_OPTIONS`, which takes your `MODEL_OPTIONS` line verbatim. A worker that sends a different `max_tokens`, think level or temperature generates a different answer than the reference, and can lose a dispute although it served the right weights. Keep `OLLAMA_THINK` equal to the disputer's `DISPUTER_API_THINK` (both default to false, which turns reasoning off on OpenRouter for models without a think level).

Avoid `:free` variants: they are rate-limited and fail jobs under load, and a failed job costs reputation and stake. Your provider's terms govern how you use your key.

## Pricing

By default a worker earns the model's on-chain fee. `WORKER_PRICES` sets your own per-job price per model, in wei; the worker declares it with `SessionManager.setWorkerPrice` at startup.

- A consumer's request carries a fee cap (`maxFee`). A plain `requestSession` is capped at the model's fee, so a worker priced above it can only claim requests that allow more.
- Your price is locked when you claim a session: changing it later does not change what an open session pays. A session claimed at the on-chain fee (no price set) follows that fee, so a governance change applies to it as before.
- Prices must be at least the on-chain floor, `SessionManager.minWorkerPrice(model)`: half the model's fee unless governance sets another share (`setMinPriceBps`). The floor keeps a job's dispute bond and protocol shares meaningful. The worker reads it at startup and does not send a price below it; a price a later fee increase leaves below the floor is charged at the floor.
- Prices are capped at 2^96-1 wei, the largest fee a job can escrow.
- You pay your provider per token and earn per job (80% of the fee after the dispute window). Price long-answer models with that in mind.
- Cheaper workers get the first chance at a request. When governance turns price priority on (`priceDelayBlocks`), a worker at the floor can claim from the first block, and one at the cap up to that many blocks later. A worker in between waits in proportion. Within its window the usual stake- and reputation-weighted draw still applies.

## Requests that name a worker

A consumer can name the worker it wants (`RequestTerms.worker`), with an optional fallback after which any worker may claim, in price order. The named worker claims without the draw, if it serves the model and is within the fee cap and its capacity. The worker handles these on its own:

- **It declines when it cannot serve.** While it is at capacity, or when it can never serve a request (its price is above the cap, or the request excludes its capabilities), it turns down a request that named it (`declineSession`). The consumer is re-routed at once: a request without a fallback closes, one with a fallback opens to every worker. Set `SORTITION_DECLINE_WHEN_FULL=false` to keep such requests waiting instead.
- **It gives back claims nobody adopts.** A claim the consumer has not adopted (`provideSessionKey`) holds one of the worker's capacity slots on chain. After `SORTITION_ADOPT_TIMEOUT_BLOCKS` (default 30) the worker releases it (`releaseClaim`), so unused or spam requests cannot block it.
- It skips requests that named another worker and nobody else.

Full details and the systemd setup: [docs/install.md](docs/install.md#serve-from-an-api-key-instead-of-a-gpu).

## Configuration

| Variable | Meaning |
|---|---|
| `INFERENCE_BACKEND` | `openai` for an API worker, `ollama` (default) for a GPU worker |
| `INFERENCE_API_URL` | API base URL, default `https://openrouter.ai/api/v1` |
| `INFERENCE_API_KEY` | Your key, sent as a bearer token. Leave it empty for a local server that needs none |
| `INFERENCE_API_MODELS` | `name=route;name2=route2`, a route being `provider-model[@provider[:quantization]]`. Names not listed are sent unchanged and unpinned |
| `WORKER_PRICES` | `name=wei;name2=wei2`. Your per-job price per model; `0` returns a model to its on-chain fee; unlisted models are left as they are on chain |
| `SORTITION_ADOPT_TIMEOUT_BLOCKS` | Blocks a claim may wait for the consumer to adopt it before the worker releases it. Default `30`; `0` never releases |
| `SORTITION_DECLINE_WHEN_FULL` | `true` (default) declines requests that named this worker while it is full or cannot serve them |
| `SORTITION_SESSION_LOOKBACK_BLOCKS` | How far behind the head a fresh start, and behind the saved cursor a restart, looks for open requests. Default `1800` (1 h at 2 s blocks, the default request expiry); raise it if consumers open longer requests. `0` scans the whole history on a fresh start |
| `MODEL_OPTIONS` | Per-model `num_predict`, `temperature`, `think`. Reasoning models need room to think, e.g. `gpt-oss:20b:num_predict=4096,think=low` |

Every request uses temperature 0 and a fixed seed. `OLLAMA_TIMEOUT` and `OLLAMA_NUM_PREDICT` (sent as `max_tokens`) apply to API workers too, and on OpenRouter `OLLAMA_THINK=false` (the default) turns reasoning off. The Redis heartbeat checks that the API answers (its model list) instead of a local Ollama; that does not prove the key, which `preflight` does.

---

## Run a worker

This section is about the GPU (Ollama) worker, which is released from [lightchain-worker](https://github.com/lightchain-protocol/lightchain-worker). For an API worker use the [testnet quick start](#quick-start-testnet) above; the install guide's [API-key section](docs/install.md#serve-from-an-api-key-instead-of-a-gpu) covers the rest.

Follow the install guide: **[docs/install.md](docs/install.md)**. It goes from a bare host to a serving testnet (GPU) worker. A copy for the docs site (<https://docs.lightchain.ai>, under worker-and-model / run-a-worker) is pending; until it is published, `docs/install.md` is the reference.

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

`make release VERSION=<tag>` writes `dist/`: one CLI binary per platform (`lightchain-worker-{linux,darwin}-{amd64,arm64}`), `install.sh`, and a `checksums.txt` (SHA-256) covering them all. `VERSION` is stamped into the binaries: `lightchain-worker version` prints it (an untagged build prints `dev+<commit>`). Attach every file in `dist/` to a GitHub release. The installer downloads from `…/releases/latest/download/` (or `…/releases/download/<tag>/` with `LIGHTCHAIN_WORKER_VERSION`), so a release must carry all of them. This repository's releases are BETA pre-releases, which GitHub never serves as `latest`, so install one by naming its tag:

```bash
curl -fsSL https://github.com/lightchain-protocol/api-worker/releases/download/v0.1.0-beta.2/install.sh | sudo LIGHTCHAIN_WORKER_VERSION=v0.1.0-beta.2 sh
```
