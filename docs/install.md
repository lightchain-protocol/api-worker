# Run a LightChain worker on testnet

This guide takes a bare Linux host to a testnet worker that claims and serves inference jobs. You install one binary, write one config file, run `lightchain-worker init`, and start a systemd service. Docker is optional: see [Docker Compose recipe](#docker-compose-recipe) at the end.

A worker claims jobs on-chain through sortition, runs them on your own [Ollama](https://ollama.com), streams tokens to the consumer through the public worker gateway, and settles the result on-chain. It needs no inbound ports, no VPN and no allowlist.

## What you need

- A Linux host (amd64 or arm64) with a GPU, running Ollama. macOS builds exist too, but serving wants a Linux GPU box. No GPU? A small VPS with an API key works too: see [Serve from an API key](#serve-from-an-api-key-instead-of-a-gpu).
- Outbound HTTPS and WSS access.
- Testnet LCAI: **50,000 LCAI** stake (the on-chain minimum, `AIConfig.getMinWorkerStake()`, read on testnet on 2026-12-21) plus a gas buffer of about **50 LCAI**, so about **50,060 LCAI** in all. `init` and `preflight` read the minimum from the chain, so trust their figure if it has changed. Ask the LightChain team or the community channels for testnet LCAI.

## 1. Install the CLI

```bash
curl -fsSL https://github.com/lightchain-protocol/lightchain-worker/releases/latest/download/install.sh | sudo sh
```

The installer picks the build for your OS and CPU, checks its SHA-256 against the release's `checksums.txt`, and installs `/usr/local/bin/lightchain-worker`. It does nothing else: no service, no config, no keys. To pin a release or install elsewhere, pass `LIGHTCHAIN_WORKER_VERSION` or `INSTALL_DIR` after `sudo`, which drops the caller's environment: `… | sudo LIGHTCHAIN_WORKER_VERSION=v1.2.3 sh`.

To check the installer before you run it, download `install.sh` and `checksums.txt` from the same release and compare `sha256sum install.sh` with its line in `checksums.txt`.

`lightchain-worker` is the whole worker: `init` sets it up, `run` serves, and the other commands (`preflight`, `status`, `balance`, `deregister`, ...) manage it. Run `lightchain-worker help` for the list.

## 2. Pull your models into Ollama

On-chain, a model's id is `keccak256` of its name, and the worker passes that same name to Ollama. So each name you serve must be on the testnet's model list, and Ollama must have a model under exactly that name. The live list is at <https://chat-api.testnet.lightchain.ai/api/indexer/models>.

```bash
ollama pull gemma4:e2b
# a list name that is not an Ollama tag needs a local copy under that name:
ollama pull llama3:8b && ollama cp llama3:8b llama3-8b
```

### Serve from an API key instead of a GPU

A worker can send its jobs to an OpenAI-compatible API (OpenRouter, Together, Groq, or your own vLLM server) with your own key, instead of running Ollama. The API backend ships in the API worker's releases, not the GPU worker's, so in step 1 install that build instead (a pre-release, so name its tag):

```bash
curl -fsSL https://github.com/lightchain-protocol/api-worker/releases/download/v0.1.0-beta.2/install.sh | sudo LIGHTCHAIN_WORKER_VERSION=v0.1.0-beta.2 sh
lightchain-worker version   # lightchain-worker v0.1.0-beta.2 (go…, <os>/<arch>) BETA (testnet)
```

Skip the `ollama pull` above, and in step 3 replace the `OLLAMA_URL` line with:

```bash
INFERENCE_BACKEND=openai
INFERENCE_API_URL=https://openrouter.ai/api/v1
INFERENCE_API_KEY=sk-or-v1-...
# on-chain name = route, separated by ";". A route is provider-model[@provider[:quantization]].
# Pin each route (@provider[:quantization]); see below.
INFERENCE_API_MODELS=llama3-8b=meta-llama/llama-3-8b-instruct@<provider>:<quantization>
# a local OpenAI-compatible server (vLLM, or Ollama's /v1) needs no key and no pin:
# INFERENCE_API_URL=http://127.0.0.1:11434/v1
# INFERENCE_API_MODELS=llama3-8b=llama3:8b
# optional: your per-job price per model, in wei (default: the model's on-chain fee,
# 0.02 LCAI for llama3-8b; the floor is half of it)
# WORKER_PRICES=llama3-8b=20000000000000000
```

**BETA (testnet).** The API worker is a pre-release (v0.1.0-beta.2). It is proven live on testnet (chain 8200): a worker registered with 50,000 LCAI, declared `api-inference`, claimed a session that required it and settled jobs on chain, serving `llama3-8b` from an OpenAI-compatible endpoint. Testnet has the `api-inference` capability (bit 3, mask 8; devnet uses another bit, so do not copy masks between networks), worker pricing (`minPriceBps` 5000, half the fee) and request terms. Two things are not covered yet:

- **The disputer does not re-execute api-inference jobs on testnet yet.** Its hosted reference is not live there, so API-worker answers are not checked today. That is not a licence to serve other weights: once the reference is on, an unpinned or substituted route answers differently from it, and the worker can lose disputes (15% of the minimum stake each, suspension after three). Pin every model now, to the route the disputer will use; the testnet reference routes are published when it goes live.
- **Mainnet** does not have these contracts yet. Do not register an API worker there.

- `SUPPORTED_MODELS` still lists the on-chain names. A name missing from `INFERENCE_API_MODELS` is sent to the API unchanged and unpinned.
- **Map each name to the same open model, at the same size.** The disputer re-runs a sample of jobs and compares the answers (on testnet, once its hosted reference is live). A substitute (a bigger model, a distill, a different family) answers differently, and a worker that fails a dispute loses stake. OpenRouter serves the same weights for `gpt-oss:20b` (`openai/gpt-oss-20b`), `gpt-oss:120b` (`openai/gpt-oss-120b`), `qwen3-vl:8b` (`qwen/qwen3-vl-8b-instruct`) and `gemma4:26b` (`google/gemma-4-26b-a4b-it`). Do not use `:free` variants: they are rate-limited and fail jobs under load.
- **Pin each model to the disputer's reference route.** OpenRouter serves one model id from several providers at different quantizations and moves requests between them. A pinned route (`@provider`, optionally `:quantization`) goes to that provider only, with no fallback, only if it honours every parameter including the seed, and only if it does not keep prompts. The disputer re-runs an API worker's jobs on its own reference route, so a job served from other weights can lose a dispute although the worker was honest.
- The worker declares the `api-inference` capability on chain. Consumers whose prompts must stay on the worker exclude it, and the disputer audits it against the hosted reference instead of a local model.
- **Use the disputer's generation options.** It re-runs a job with `DISPUTER_API_NUM_PREDICT` (default 1024) and `DISPUTER_API_MODEL_OPTIONS`, in `MODEL_OPTIONS` syntax. Keep `OLLAMA_NUM_PREDICT`, `MODEL_OPTIONS` and `OLLAMA_THINK` identical to those and to `DISPUTER_API_THINK` (default false): a different `max_tokens`, think level or temperature changes the answer and can lose a dispute.
- Every job is sent with temperature 0 and a fixed seed, like the Ollama path. `OLLAMA_TIMEOUT`, `OLLAMA_NUM_PREDICT` (sent as `max_tokens`) and `MODEL_OPTIONS` apply to the API too; on OpenRouter `OLLAMA_THINK=false` (the default) turns reasoning off. `num_ctx` does not apply, because the provider sets it itself.
- A pinned provider refuses a request with a parameter it does not take. The worker looks the route's parameters up and leaves out a think level or `OLLAMA_THINK=false` its provider does not take (qwen3-vl-8b's takes neither, gemma-4's no think level), and the disputer leaves out the same. The worker logs what it leaves out at startup.
- `preflight` checks that the API serves every mapped model, lists the options each pinned provider does not take (and fails a route no endpoint serves), runs one single-token completion per model to prove the key and the route work, and warns about each unpinned model.
- The key stays on your host, in the `chmod 600` env file. You pay the provider for every job you serve, so check its per-token price against the model's on-chain fee, or set your own with `WORKER_PRICES`, before you register.
- Your provider's terms apply to how you use your key; some restrict reselling their output.

## 3. Write the config file

One environment file holds everything: `init` reads it, and the systemd service reads it too. The command below creates it with a random keystore password. Replace `SUPPORTED_MODELS` with the names you pulled, comma-separated.

```bash
sudo mkdir -p /etc/lightchain/worker /var/lib/lightchain-worker
sudo chmod 700 /etc/lightchain/worker
sudo tee /etc/lightchain/worker/env >/dev/null <<EOF
# chain (testnet)
CHAIN_ID=8200
RPC_URL=https://rpc.testnet.lightchain.ai
BEACON_API_URL=https://beacon.testnet.lightchain.ai
WORKER_REGISTRY_ADDRESS=0x0000000000000000000000000000000000001002
JOB_REGISTRY_ADDRESS=0xD09482621a7D7df81E69fDB8F14961c0BfbaF63D
SESSION_MANAGER_ADDRESS=0xf60CD9DAABcEF08d0d706128E331f15Edc970bad
AI_CONFIG_ADDRESS=0x0A1C47dDd3d9E0fb2c7460b10aB8984e237a396a

# external worker profile: sortition claims, egress through the gateway
SORTITION_ENABLED=true
WORKER_GATEWAY_URL=https://worker-gateway.testnet.lightchain.ai

# identity (init creates both keys)
WORKER_KEYSTORE_PATH=/etc/lightchain/worker/keystore.json
WORKER_KEYSTORE_PASSWORD=$(openssl rand -hex 24)
ENCRYPTION_KEYSTORE_PATH=/etc/lightchain/worker/encryption.key

# models and inference
SUPPORTED_MODELS=llama3-8b
OLLAMA_URL=http://localhost:11434

# how long a whole stop may take, in-flight jobs included (keep it under the unit's TimeoutStopSec)
SHUTDOWN_TIMEOUT=240s

# state that must survive restarts
SESSION_KEY_FILE=/var/lib/lightchain-worker/session-keys.enc
SORTITION_STATE_DIR=/var/lib/lightchain-worker/sortition-state
RELEASE_STATE_PATH=/var/lib/lightchain-worker/release_state.json

LOG_FORMAT=text
EOF
sudo chmod 600 /etc/lightchain/worker/env
```

There is no `REDIS_URL`: the external profile streams results over an authenticated WebSocket to the gateway and sends heartbeats and drain over gateway HTTPS.

The CLI reads its configuration from the environment. This shell function loads the file for each command; define it once per shell:

```bash
lcw() { sudo sh -c 'set -a; . /etc/lightchain/worker/env; exec lightchain-worker "$@"' lcw "$@"; }
```

## 4. Run `init`

```bash
lcw init
```

`init` works through four steps. Each step first checks what is already done, so you can stop at any point and run `lcw init` again.

1. **Worker key.** With no keystore at `WORKER_KEYSTORE_PATH` yet, `init` asks whether to **generate** a new key or **import** one. To import, put the hex private key in a file only root can read, answer `i`, and give the file's path; `init` reads it without printing it, and you can delete the file afterwards. The keystore is written in the standard geth format with mode 0600. `init` prints the worker address, never the key.
2. **Register with stake.** `init` checks the model names against the chain and your balance against the stake before it spends anything. If the address is not funded yet, it tells you how much to send:

   ```
   init: worker 0x7E7D…2838 holds 0 LCAI; registering stakes 50000 LCAI and needs gas on top — send at least 50050 LCAI to it, then re-run `lightchain-worker init`
   ```

   Fund the address and run `lcw init` again. Send a little more than the minimum it names, since registering spends some gas; otherwise preflight later warns that the balance is below the 50 LCAI buffer. It asks you to confirm the stake, then registers the worker. That publishes the encryption key (created now at `ENCRYPTION_KEYSTORE_PATH`), stakes the minimum, and adds your models. Set `WORKER_STAKE` (in wei) only to stake more than the minimum.
3. **Add models.** Any model in `SUPPORTED_MODELS` that the worker does not serve on-chain yet is added. To serve another model later, pull it, append it to `SUPPORTED_MODELS`, and run `lcw init` again.
4. **Preflight.** The read-only go-live check runs last: RPC and chain id, registration, suspension, stake, balance, encryption key against the on-chain key, each model's on-chain state, gateway login, Ollama tags and the beacon API. Each failing line says what to fix. A ready worker ends like this:

   ```
   [PASS] model      llama3-8b whitelisted, enabled, added
   [PASS] gateway    ok
   [PASS] ollama     1 model(s) present at http://localhost:11434
   [PASS] beacon     Prysm/v7.1.2 (linux amd64)
   preflight: 10 passed, 0 warnings, 0 failed
   init       done — start the worker with `lightchain-worker run`
   ```

**Back up `/etc/lightchain/worker/`**: the keystore, the encryption key, and the env file that holds their password. If you lose the encryption key after registering, the worker cannot serve sessions encrypted to it.

For an unattended run, `init --generate` (or `--import-key-file FILE`) answers the key question and `--yes` confirms the stake.

## 5. Run it as a service

```bash
sudo tee /etc/systemd/system/lightchain-worker.service >/dev/null <<'EOF'
[Unit]
Description=LightChain worker (testnet)
After=network-online.target ollama.service
Wants=network-online.target

[Service]
EnvironmentFile=/etc/lightchain/worker/env
ExecStart=/usr/local/bin/lightchain-worker run
Restart=always
RestartSec=5
KillSignal=SIGTERM
TimeoutStopSec=300

[Install]
WantedBy=multi-user.target
EOF
sudo systemctl daemon-reload
sudo systemctl enable --now lightchain-worker
journalctl -u lightchain-worker -f
```

These startup lines confirm the external profile is active:

```
external worker profile: sortition assignment with gateway egress (responses, heartbeat, drain via worker-gateway)
authenticated with worker-gateway
gateway stream connected
worker sidecar running (sortition mode) — waiting for shutdown signal
```

On its first start the worker reads the chain's session history to set its cursors, so claims begin once it has caught up. A claim logs `claimed session request`. From then on the worker serves its jobs on Ollama, streams tokens through the gateway, and submits the result as an on-chain blob.

## Day to day

| Task | Command |
|---|---|
| Check everything | `lcw preflight` |
| Registration and key status | `lcw status` |
| Add a model | `ollama pull NAME`, append it to `SUPPORTED_MODELS`, `lcw init`, `sudo systemctl restart lightchain-worker` |
| Earnings | `lcw balance`; `lcw withdraw` moves them to the worker address |
| Upgrade | re-run the installer, then `sudo systemctl restart lightchain-worker` |
| Stop | `sudo systemctl stop lightchain-worker` drains first: no new sessions or jobs, and in-flight jobs get to finish; the whole stop fits in `SHUTDOWN_TIMEOUT` (the last 10 s are kept for the teardown) |
| Leave | stop the service, then `lcw deregister` returns the stake once no jobs are active |

Fees accrue in JobRegistry, and the worker settles them to its balance after the dispute window. Timeouts and lost disputes slash a share of the minimum stake, and three offenses suspend the worker for a cooldown. Keep the host up and the models loaded, and avoid killing the service mid-job.

## Troubleshooting

Run `lcw preflight` first; each `[FAIL]` line names its fix.

| Symptom | Cause and fix |
|---|---|
| `init: … is not on this network's model list` | The name must match the testnet list exactly, tag included (`llama3-8b`, not `llama3:8b`) |
| `init: cannot open the worker key …` | `WORKER_KEYSTORE_PASSWORD` is not the password the keystore was created with |
| `init: cannot reach the chain RPC` | Check `RPC_URL` and the host's outbound access |
| `[FAIL] ollama … not pulled` | `ollama pull` the name, or `ollama cp` a pulled model to it |
| `[FAIL] gateway … 403 worker not registered` | Registration missing, or the env file points at another keystore |
| Registered but never claims | A model was not added for this worker, the worker is suspended, or the service is still catching up on its first start |

## Docker Compose recipe

The image `registry.lightchain.ai/testnet/worker:latest` carries the same CLI (`/bin/lightchain-worker`) and the worker (`/bin/worker`, its entrypoint). The env file above works unchanged except for `OLLAMA_URL=http://host.docker.internal:11434`. Mount the two directories at the same paths, owned by the image's user (uid 1000):

```yaml
# compose.yaml
services:
  worker:
    image: registry.lightchain.ai/testnet/worker:latest
    restart: unless-stopped
    env_file: /etc/lightchain/worker/env
    volumes:
      - /etc/lightchain/worker:/etc/lightchain/worker
      - /var/lib/lightchain-worker:/var/lib/lightchain-worker
    extra_hosts:
      - host.docker.internal:host-gateway
    stop_grace_period: 5m
```

```bash
sudo chown -R 1000 /etc/lightchain/worker /var/lib/lightchain-worker
sudo docker compose run --rm --entrypoint /bin/lightchain-worker worker init
sudo docker compose up -d
```

`sudo` is needed because the env file is readable by its owner only.

`init` in the container needs an image built from a worker release that has the command.

## Testnet reference

The addresses below are the testnet contracts a worker used live on 2026-12-21. `init` and `preflight` read everything else (minimum stake, model fees, capabilities) from the chain.

| Item | Value |
|---|---|
| Chain ID | `8200` |
| RPC | `https://rpc.testnet.lightchain.ai` |
| Beacon API | `https://beacon.testnet.lightchain.ai` |
| Worker gateway | `https://worker-gateway.testnet.lightchain.ai` |
| WorkerRegistry | `0x0000000000000000000000000000000000001002` |
| JobRegistry | `0xD09482621a7D7df81E69fDB8F14961c0BfbaF63D` |
| SessionManager | `0xf60CD9DAABcEF08d0d706128E331f15Edc970bad` |
| AIConfig | `0x0A1C47dDd3d9E0fb2c7460b10aB8984e237a396a` |
| `api-inference` capability | bit 3 (mask `8`) |
| Minimum stake | 50,000 LCAI |
| Model list | `https://chat-api.testnet.lightchain.ai/api/indexer/models` |
