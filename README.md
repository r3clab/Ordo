<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/brand/folio-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/brand/folio-light.svg">
    <img src="assets/brand/folio-light.svg" alt="Ordo" width="360">
  </picture>
</h1>

Ordo runs reproducible evaluations across SSH-accessible Linux workers.
Submit jobs as JSONL, run them in rootless Podman, and collect results in local directories.
CPUs and GPUs are allocated exclusively among Ordo jobs.
Running containers survive server restarts and SSH disconnects.

## Worker setup

Workers need Linux, rootless Podman, cgroup v2, and a systemd user manager with lingering enabled.
The server must reach them over SSH without prompts, with local Unix-socket forwarding allowed (`AllowStreamLocalForwarding local` or `yes`).
No manual Ordo installation is needed on workers: the server caches a matching executable under `${XDG_CACHE_HOME:-$HOME/.cache}/ordo/helpers` and starts a disposable worker helper.
This cache must allow writing and executing files.
One SSH session owns the helper; concurrent operations use HTTP through private, owner-only Unix sockets on the same SSH connection, so `MaxSessions 1` is sufficient.
The helper exits when its connection closes; detached containers and worker state remain available for reconciliation after reconnecting.
Packaged builds include Linux amd64 and arm64 helpers.
Native Linux source builds can deploy themselves (build with `CGO_ENABLED=0`); cross-architecture workers require the packaged helpers.
See [worker preparation](https://github.com/r3clab/Ordo/wiki/Getting-started#1-prepare-workers) for setup commands.

## Configuration

Install Ordo on the server host with Nix and flakes enabled:

```sh
nix profile add github:r3clab/Ordo
```

Save a config to `~/.config/ordo/server.json`, replacing the example values:

```json
{
  "workers": [
    {"host": "cpu1", "cpus": "0,1,64,65", "memory_mib": 4096}
  ]
}
```

`host` is an SSH host or alias.
`cpus` lists the logical CPU IDs jobs may use, and each counts as one core; list one SMT sibling per physical core to keep jobs off shared physical cores.
`memory_mib` is the worker's total job memory budget.

Start `ordo server` and run CLI commands on the same host.
See [configuration options](https://github.com/r3clab/Ordo/wiki/Configuration-and-jobs#server-configuration) for GPUs, tags, services, and custom paths.

## Jobs

Save this example as `job.json`.
It assumes `data/input.txt` exists and `/srv/eval#images.tools` provides a shell entrypoint, `wc`, and `sha256sum`:

```json
{
  "out": "results/word-count",
  "inputs": {"dataset": "data"},
  "steps": [
    {
      "name": "count",
      "image": "/srv/eval#images.tools",
      "resources": {"cores": 1, "memory_mib": 256},
      "timeout_seconds": 60,
      "args": ["-c", "wc -w < /inputs/dataset/input.txt > /outputs/count.txt"]
    },
    {
      "name": "checksum",
      "image": "/srv/eval#images.tools",
      "resources": {"cores": 1, "memory_mib": 256},
      "timeout_seconds": 60,
      "args": ["-c", "cd /outputs && sha256sum count.txt > count.sha256"]
    }
  ]
}
```

- `out` names the result directory on the server host and identifies the job.
- `inputs` maps server-host directories to read-only mounts under `/inputs`.
- `steps` runs containers in order, sharing `/outputs` between steps.
- `image` accepts a [nix2container](https://github.com/nlewo/nix2container) installable or a registry image as `docker://NAME[:TAG][@sha256:DIGEST]`.
  A tag is pinned to the digest it names when the job is submitted, so retries run the same image; each step's `image_origin` records both.
- `resources` requests cores (CPUs from the worker's `cpus`), memory in MiB, and an optional GPU count.
- `args` supplies arguments to the image's entrypoint, which an optional `entrypoint` replaces; `workdir` replaces its working directory with one that already exists, such as `/outputs`.
- `network` is `"none"` unless a step gives `"egress"`, for an open network, or `{"allow": ["pypi.org"]}`, for these hosts and their subdomains alone.
  An allowlist leaves the container without a network and points the proxy variables at an HTTP proxy that Ordo runs on the worker, as a unit of its user manager, so a program that ignores `HTTPS_PROXY` reaches nothing.
  The proxy connects only to public addresses, so no allowed name leads to the worker itself or to its private network.
- `services` gives services of the server config loopback ports in the container: with `{"model": 8317}` the step reaches `model` at `127.0.0.1:8317`, whatever its network.
  Ports run from 1024 to 65535, and 3128 is the proxy's.

For a single step, put its fields at the top level instead of using `steps`.
Relative paths start where you run `ordo submit`.

Convert the example to JSONL and submit:

```sh
jq -c . job.json > jobs.jsonl
ordo submit --file jobs.jsonl --wait
```

Each line is a job.
`--tag TAG`, which repeats, adds to each step's own `tags`, so whoever submits the jobs picks the workers they may run on.
`--wait` reports final results, still following the accepted jobs when other lines are refused.
Its exit status tells callers which outcome they got, and when several apply the highest wins:

| Status | Meaning |
| --- | --- |
| 0 | Every line was accepted, and with `--wait` every job succeeded |
| 1 | With `--wait`, a job did not succeed |
| 2 | A line was refused, or the command was misused |
| 3 | The server did not answer |

Results appear in `out`, with job history in `.ordo/job.json`.
Each step's output is in `.ordo/STEP.stdout` and `.ordo/STEP.stderr`, from its last attempt, where `STEP` is its name or its position from 1.
The server forgets finished jobs after 30 days.
A job without `out` delivers nothing and no job can wait on it; its logs stay on the server until it is forgotten.
Task failures still deliver collected outputs, while cancelled and skipped jobs deliver nothing.
A nonempty `out` with no unfinished job counts as done, even after a task failure.
Use a new output path to rerun a finished job.

Inputs under another unfinished job's output directory make the job wait for it.
Failure or cancellation skips dependent jobs.
Symbolic links in an `out` were made by its job, so an input read through them must stay inside that `out`, and no `out` may lie inside another.
Containers dump no core, since a crash dump through the host's `core_pattern` can outlast a task's timeout.
Set `disable_aslr` on a step whose runtime, such as some sanitizers, fails under address space randomization; the host and other containers keep it.
See [job options](https://github.com/r3clab/Ordo/wiki/Configuration-and-jobs#job-options) for retries, dependencies, environment variables, and secrets.
Submission fails if no worker matching the job's tags is configured with the requested resources.
Run `ordo schema` for the full job format.

### One-off runs

`ordo run` runs one image as a job without `out`, streams its output to the terminal while it runs, and exits with the container's status:

```sh
ordo run docker://registry.example/eval:v1 sh -c 'cat /src/*.diff'
ordo run --job '{"resources":{"cores":4,"memory_mib":8192},"tags":["gpu"]}' /srv/eval#images.tools -c nproc
```

`--job` takes any other job fields, except `out`, `steps`, `image` and `args`; resources default to 1 core and 1024 MiB.
A retry streams its new attempt after a line on stderr.
An interrupt cancels the job and exits 130.
`ordo run` leaves the statuses below 125 to the container and exits 125 when it fails itself: misused, refused, unanswered, or when the job ends without a status of its own, being cancelled, skipped, blocked, timed out, or out of retries for worker failures.

### Sandbox

`ordo sandbox` runs `podman run` on this machine, in the foreground, with the network and services of a step, and needs no server:

```sh
ordo sandbox --job '{"network":{"allow":["pypi.org"]},"services":{"model":8317}}' --service model=127.0.0.1:8317 -- --rm -it registry.example/eval:v1 bash
```

`--job` takes `network` and `services` as a job does, and `--service` gives a service the address the server config would.
The arguments after `--` go to `podman run`, whose terminal this stays.
It exits with the status `podman run` exits with, or 125 when it failed itself.

## Monitor and control

Open the [web UI](http://127.0.0.1:7331) to view workers, jobs, and collected logs.
For remote access, use [SSH forwarding](https://github.com/r3clab/Ordo/wiki/Command-map#web-ui), or set `"host": "0.0.0.0"` in `server.json` to serve it on every interface at the server's hostname or IP address.
The web UI has no login, so anyone who reaches that port can read logs and stop or cancel jobs.

```sh
ordo queue list
ordo queue get --out results/word-count
ordo queue stop --out results/word-count
ordo queue cancel --out results/word-count
```

`stop` ends the running step and keeps its outputs.
`cancel` abandons the job without delivering outputs.
A cancel finishes once the job's worker answers; to give up on a worker that will not come back, cancel its jobs, remove it from `server.json`, and reload, which ends them as cancelled and leaves their containers on it.
See the [command reference](https://github.com/r3clab/Ordo/wiki/Command-map) for selectors and recovery behavior.

## Acknowledgements

Ordo draws ideas from [Nomad](https://github.com/hashicorp/nomad), its [Podman driver](https://github.com/hashicorp/nomad-driver-podman), and [HyperQueue](https://github.com/It4innovations/hyperqueue).
