# Changelog

## v0.1.0-beta.1 — BETA, devnet only

> **BETA — devnet only.** v0.1.0-beta.1 runs against a Lightchain devnet. Testnet and mainnet need protocol changes that are not deployed yet (the `api-inference` capability, worker pricing and request terms in SessionManager, and the disputer's hosted reference). Do not stake on testnet or mainnet with this release.

### What it is

The first pre-release of the Lightchain API worker: the Lightchain worker (`lightchain-worker`) with an OpenAI-compatible inference backend, so a host without a GPU can serve inference jobs from OpenRouter, Together, Groq or its own vLLM server with **the operator's own API key**. It registers on chain with stake like any other worker, claims jobs through sortition, streams the answer to the consumer and settles the result on chain. Ollama (GPU) workers work as before.

It was verified end to end on a devnet with a real API key. It is not ready for testnet or mainnet.

### Included

Everything on the `beta` branch since `main` (29 commits, 2026-10-30 to 2026-11-27):

- **API backend.** Serve jobs from an OpenAI-compatible API with the operator's own key (`INFERENCE_BACKEND=openai`, `INFERENCE_API_URL`, `INFERENCE_API_KEY`, `INFERENCE_API_MODELS`).
- **Protocol compatibility.** Pinned provider routes (`model@provider[:quantization]`), the `api-inference` WorkerRegistry capability declared at startup and in the heartbeat, per-model worker prices (`WORKER_PRICES`, `SessionManager.setWorkerPrice`) checked against the on-chain floor (`minWorkerPrice`), and the generation options a pinned provider does not take left out of the request, as the disputer does.
- **Exact sortition capacity, job-shaped preflight, safer startup.** `preflight` sends one test completion per model with the job's options and warns about every unpinned model.
- **Claim lifecycle.** Declines requests that named this worker when it is full or can never serve them (`declineSession`, `SORTITION_DECLINE_WHEN_FULL`), releases claims the consumer never adopts after `SORTITION_ADOPT_TIMEOUT_BLOCKS` (`releaseClaim`), also after a restart, with bounded retries, and gives up a release only when the contract reverts.
- **Declined request terms.** A request whose named worker declined it is no longer dropped for good: requests that named another worker are left to the contract's `eligibleNow`, which accounts for declines, so any worker can still claim a declined one.
- **Gateway heartbeat** reports the real backend status (the API's model listing, or Ollama) and uptime, instead of a constant "ready" and 0.
- **Says why a session request is never claimed** (logged).
- **`top-up`** restores stake to the on-chain minimum after a slash, so a slashed worker becomes eligible again.
- **Graceful drain.** On shutdown, in-flight jobs finish within one `SHUTDOWN_TIMEOUT` budget; the stream is flushed on stop, and a stalled stream is given up in time for the teardown.
- **Z.ai GLM:** thinking is turned off when `OLLAMA_THINK=false`.
- **CLI:** refuses stray arguments (`register --help` prints usage instead of registering); `add-models` skips models already added; `preflight` accepts Ollama's `:latest` tag and checks the beacon's chain; `release` logs a cycle that finds nothing releasable.
- **New in this release commit:** `lightchain-worker version` prints the release (`v0.1.0-beta.1`), stamped by `make release VERSION=…`; the installer (`install.sh`) now downloads from this repository's releases instead of the GPU worker's; the docs carry the BETA/devnet-only status, the 50,000 LCAI testnet minimum stake, and a warning about stale testnet contract addresses in the GPU-worker guide.

### Requirements

- **Go 1.26** to build from source, inside a Go workspace with [lightchain-shared-pkg](https://github.com/lightchain-protocol/lightchain-shared-pkg) at its `devnet` branch (this release was built and tested against `4562fd7`). Prebuilt binaries need nothing else.
- **A Lightchain devnet**: the orchestrator [lightchain-protocol](https://github.com/lightchain-protocol/lightchain-protocol), branch `devnet-beta`, brought up with `make devnet-full` (chain id 48221). Contract addresses come from its `.poc-data/.env.contracts`; start from `api-worker.env.example`.
- **50,000 LCAI** devnet stake (the devnet's `MIN_WORKER_STAKE`) plus gas, from one of the devnet's pre-funded accounts.
- **An OpenAI-compatible API key**, kept local in a `chmod 600` env file. It never goes on chain.

### Known limitations and risks

- **Devnet only.** Testnet (chain 8200) and mainnet do not have the `api-inference` capability, `SessionManager.setWorkerPrice` / `minWorkerPrice`, `requestSessionWithTerms`, or a disputer with the hosted reference. Do not stake on them with this release.
- **Verification is by re-execution only.** Nothing on chain proves which model answered. The disputer re-runs sampled jobs on its own hosted reference route and compares the answers.
- **15% of the minimum stake is slashed per lost dispute.** A worker that serves other weights, another provider or quantization, or other generation options (`max_tokens`, think level, temperature) than the disputer's reference can lose disputes even when honest. Three offenses suspend the worker.
- **Prompts leave the worker for the provider.** Consumers that must keep a prompt on the worker exclude `api-inference` in their request terms. Your provider's terms, data policy and pricing apply.
- **Pin every model** to the disputer's reference route (`@provider[:quantization]`); an unpinned model lets the router pick any provider. Avoid `:free` variants: they are rate-limited and fail jobs.
- You pay the provider per token and earn per job; set `WORKER_PRICES` with that in mind.

### Install

Pre-releases are never GitHub's `latest`, so name the tag:

```bash
curl -fsSL https://github.com/lightchain-protocol/api-worker/releases/download/v0.1.0-beta.1/install.sh | sudo LIGHTCHAIN_WORKER_VERSION=v0.1.0-beta.1 sh
lightchain-worker version   # lightchain-worker v0.1.0-beta.1 (go…, <os>/<arch>)
```

### Checksums

The release carries `checksums.txt` (SHA-256 of every binary and `install.sh`, read by the installer) and `SHA256SUMS` (the same, plus `checksums.txt`). Verify with `sha256sum -c SHA256SUMS` (or `shasum -a 256 -c SHA256SUMS` on macOS).
