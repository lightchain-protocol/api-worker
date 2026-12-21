# Changelog

## v0.1.0-beta.3 — BETA (testnet)

> **BETA (testnet).** v0.1.0-beta.3 is a pre-release, proven live on Lightchain testnet (chain 8200). The disputer does not re-execute api-inference jobs on testnet yet; once it does, a worker whose routes are not pinned to its reference can lose disputes. Mainnet does not have the API-worker contracts yet.

Supersedes v0.1.0-beta.1, which was built but never published. Its binaries and its default configuration differ from beta.1's, so it carries a new version.

### Proven on testnet

Testnet's JobRegistry, SessionManager and AIConfig now run the devnet contract versions, with the `api-inference` capability registered (bit 3, mask `8` on testnet; devnet uses another bit). On 2026-12-21 the beta.1 binary (darwin-arm64), serving `llama3-8b` from a local OpenAI-compatible endpoint (Ollama `/v1`, `llama3-8b=llama3:8b`):

- `init` registered a worker with the 50,000 LCAI on-chain minimum and added `llama3-8b` (fee 0.02 LCAI, `minPriceBps` 5000);
- declared capability mask `10` (`self-contained` + `api-inference`);
- claimed session 3349, a request that required those capabilities, and completed jobs 4558, 4559 and 4560 on chain, with responses through the testnet worker gateway.

The two problems that run found are fixed here.

### Changed

- **A fresh start claims within seconds.** With no saved sortition cursor, the session watcher used to scan from block 1, put every request testnet had ever seen (about 4,000) in its pending set, and read them one by one; after 10 minutes it had still not reached the open ones and claimed nothing. Discovery now starts `SORTITION_SESSION_LOOKBACK_BLOCKS` behind the head. `0` keeps the full-history scan.
- **`SORTITION_SESSION_LOOKBACK_BLOCKS` defaults to 1800** (was 2000): 1 h at 2 s blocks, the consumer-api's default request expiry. It now also bounds the fresh start above, besides the look-back behind the saved cursor after a restart.
- **`preflight` no longer compares the on-chain minimum stake with a figure compiled into the binary.** Testnet's had gone stale (5,000 LCAI against 50,000 on chain), so every testnet preflight warned about it. The on-chain `AIConfig.getMinWorkerStake()` is the only minimum checked.
- **BETA (testnet) status** in `lightchain-worker version` (`lightchain-worker v0.1.0-beta.3 (go…, <os>/<arch>) BETA (testnet)`) and at the top of `lightchain-worker help`.
- **Docs for testnet.** `api-worker.env.example` targets testnet (chain 8200, the live contract addresses, the worker gateway, `llama3-8b`); the README has a testnet quick start; `docs/install.md` drops the stale-address warning and the old JobRegistry, SessionManager and AIConfig addresses for the live ones, and says how to install the API worker build. "Do not stake on testnet" is gone.

### Testnet contracts

| Contract | Address |
|---|---|
| WorkerRegistry | `0x0000000000000000000000000000000000001002` |
| JobRegistry | `0xD09482621a7D7df81E69fDB8F14961c0BfbaF63D` |
| SessionManager | `0xf60CD9DAABcEF08d0d706128E331f15Edc970bad` |
| AIConfig | `0x0A1C47dDd3d9E0fb2c7460b10aB8984e237a396a` |

RPC `https://rpc.testnet.lightchain.ai`, beacon `https://beacon.testnet.lightchain.ai`, worker gateway `https://worker-gateway.testnet.lightchain.ai`.

### Requirements

- **50,000 LCAI** testnet stake (the on-chain minimum) plus about 50 LCAI for gas.
- **An OpenAI-compatible endpoint**: a provider with your own key (kept in a `chmod 600` env file, never on chain), or your own vLLM or Ollama server.
- To build from source: **Go 1.26** or later, in a Go workspace with [lightchain-shared-pkg](https://github.com/lightchain-protocol/lightchain-shared-pkg) at `4562fd7` (its `devnet` branch). Prebuilt binaries need nothing else.

### Known limitations and risks

- **The disputer does not re-execute api-inference jobs on testnet yet.** Its hosted reference is not live there, so API-worker answers are not checked today. Once it is on, a worker that serves other weights, another provider or quantization, or other generation options (`max_tokens`, think level, temperature) than its reference can lose disputes even when honest: 15% of the minimum stake per lost dispute, suspension after three. **Pin every model** (`@provider[:quantization]`) now; testnet's reference routes are published when the reference goes live.
- **Verification is by re-execution only.** Nothing on chain proves which model answered.
- **Prompts leave the worker for the provider.** Consumers that must keep a prompt on the worker exclude `api-inference` in their request terms. Your provider's terms, data policy and pricing apply.
- **Mainnet** does not have the API-worker contracts. Do not register an API worker there.
- You pay the provider per token and earn per job; set `WORKER_PRICES` with that in mind. Avoid `:free` variants: they are rate-limited and fail jobs.

### Install

Pre-releases are never GitHub's `latest`, so name the tag:

```bash
curl -fsSL https://github.com/lightchain-protocol/api-worker/releases/download/v0.1.0-beta.3/install.sh | sudo LIGHTCHAIN_WORKER_VERSION=v0.1.0-beta.3 sh
lightchain-worker version   # lightchain-worker v0.1.0-beta.3 (go…, <os>/<arch>) BETA (testnet)
```

An operator already running a beta.1 build upgrades in place: the keys, registration and state directories carry over. Drop a `SORTITION_SESSION_LOOKBACK_BLOCKS` set only to work around the slow fresh start.

### Checksums

The release carries `checksums.txt` (SHA-256 of every binary and `install.sh`, read by the installer) and `SHA256SUMS` (the same, plus `checksums.txt`). Verify with `sha256sum -c SHA256SUMS` (or `shasum -a 256 -c SHA256SUMS` on macOS).

## v0.1.0-beta.1 — BETA, devnet only (not published)

Built locally (commit `cdf773a`) but never tagged or published; superseded by v0.1.0-beta.3.

## v0.1.0-beta.2 — not released

Tagged on GitHub but never released; superseded by v0.1.0-beta.3, which has the same code. Kept for the record.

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
