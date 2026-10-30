# Lightchain API workers

Run a Lightchain worker without a GPU. An API worker serves inference jobs from an OpenAI-compatible API (OpenRouter, Together, Groq, or your own vLLM server) using **your own API key**, kept in your local env. You register it on-chain with stake like any other worker. It claims jobs through sortition, streams the answer to the consumer and settles the result on-chain.

This is the Lightchain worker ([lightchain-protocol/lightchain-worker](https://github.com/lightchain-protocol/lightchain-worker)) plus the API backend. Ollama workers keep working exactly as before. Operator-set prices (`setPrice` per model, with a consumer `maxFee`) are the next step and need a contracts upgrade. Until then, every worker earns the on-chain fee for the model.

## Quick start

You need Go 1.26, git, and testnet LCAI for the stake (5,000 LCAI plus about 60 for gas).

```bash
git clone https://github.com/lightnessonchain/api-workers.git worker
git clone --branch testnet https://github.com/lightchain-protocol/lightchain-shared-pkg.git pkg
go work init ./worker ./pkg
cd worker && go build -o lightchain-worker ./cmd/cli

cp api-worker.env.example .env        # fill in INFERENCE_API_KEY and a keystore password
chmod 600 .env
set -a; . ./.env; set +a
./lightchain-worker preflight         # the API serves your models and the key works
./lightchain-worker init              # creates keys, stakes, registers your models
./lightchain-worker run
```

### Which models

`SUPPORTED_MODELS` lists on-chain model names. `INFERENCE_API_MODELS` maps each one to the provider's id for **the same open model at the same size**. The disputer re-runs a sample of jobs and compares the answers, and a substituted model loses disputes and stake. On testnet these four models have the same weights on OpenRouter:

| On-chain name | OpenRouter id |
|---|---|
| `gpt-oss:20b` | `openai/gpt-oss-20b` |
| `gpt-oss:120b` | `openai/gpt-oss-120b` |
| `qwen3-vl:8b` | `qwen/qwen3-vl-8b-instruct` |
| `gemma4:26b` | `google/gemma-4-26b-a4b-it` |

Avoid `:free` variants: they are rate-limited and fail jobs under load. You pay your provider for every job, so compare its per-token price with the model's on-chain fee. Your provider's terms govern how you use your key.

Full details and the systemd setup: [docs/install.md](docs/install.md#serve-from-an-api-key-instead-of-a-gpu).

## Configuration

| Variable | Meaning |
|---|---|
| `INFERENCE_BACKEND` | `openai` for an API worker, `ollama` (default) for a GPU worker |
| `INFERENCE_API_URL` | API base URL, default `https://openrouter.ai/api/v1` |
| `INFERENCE_API_KEY` | Your key, sent as a bearer token. Leave it empty for a local server that needs none |
| `INFERENCE_API_MODELS` | `name=provider-id;name2=provider-id2`. Names not listed are sent unchanged |
| `MODEL_OPTIONS` | Per-model `num_predict`, `temperature`, `think`. Reasoning models need room to think, e.g. `gpt-oss:20b:num_predict=4096,think=low` |

Every request uses temperature 0 and a fixed seed. `OLLAMA_TIMEOUT` and `OLLAMA_NUM_PREDICT` (sent as `max_tokens`) apply to API workers too.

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
