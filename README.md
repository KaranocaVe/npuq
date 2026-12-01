# npuq

A small FIFO job queue for sharing Ascend NPUs on one Linux host. Users and agents submit from their own working directories. Each job runs under its submitter's Linux account and can load its own CANN environment.

## Install

Download the Linux binary and `SHA256SUMS` from the [latest GitHub Release](https://github.com/KaranocaVe/npuq/releases/latest). Choose `arm64` for AArch64 or `amd64` for x86-64. This example installs the ARM64 build for all users.

```sh
gh release download -R KaranocaVe/npuq -p npuq-linux-arm64 -p SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
sudo install -m 0755 npuq-linux-arm64 /usr/local/bin/npuq
npuq --help
```

The [GitHub Packages image](https://github.com/KaranocaVe/npuq/pkgs/container/npuq) contains the same Linux ARM64 and AMD64 binaries. It is convenient for inspecting the CLI. For hardware jobs, run the binary where the Ascend device nodes, driver tools, local Linux accounts and CANN installations are available.

```sh
docker run --rm ghcr.io/karanocave/npuq:latest --help
```

## Start the service

Run these commands on the Ascend host. Reopen the users' sessions after changing group membership.

```sh
sudo groupadd -f npuq
sudo usermod -aG npuq "$(id -un)"
# Add each other account that should submit jobs to the same group.
npuq doctor
sudo npuq serve
```

`serve` runs in the foreground. Launch it under your host's service manager or a dedicated tmux session for persistent use. Configure the manager to stop only the scheduler during a restart, so the independent job supervisors can continue. For systemd this means `KillMode=process`. Keep the socket parent and state directory writable only by the service account. Use `serve --exclude 0` to leave a logical device outside the pool, or `serve --devices 1,2,3` for an allowlist. Run `npuq serve --help` for socket, state-directory and driver-tool options.

For a keepalive that can share a card with jobs, add a rule such as `--background-process 0:1000:/usr/bin/python3.11:/srv/keepalive.py`. The scheduler matches the logical device, Linux UID, resolved executable, and absolute script path as the first argument after the executable. Other NPU processes still block allocation on that card. Repeat the flag for additional rules.

## Submit and monitor

```sh
job=$(npuq submit --cards 1 --time-limit 20m -- ./build/test_custom_op)
npuq queue
npuq watch
npuq status "$job"
npuq wait "$job" --timeout 30m
npuq logs "$job" --tail 100
npuq cancel "$job"
```

- In `watch`, the live screen shows devices, active jobs, and recent results together. Click a recent job for details, **Full history** (`h`) to browse older jobs, **24h usage** (`s`) for the timeline, or **Card stats** (`p`) to inspect the selected NPU. Press Escape or click **Back to live** to return. Keys `1`, `2`, and `3` also open Live, History, and Usage. Click an NPU in the status strip to inspect it. With compatible Ascend driver output, the device table shows AI Core load, HBM use, and temperature. Wide terminals show an inspector and 60-second charts for reservations, queue depth, or the selected card’s AI Core load. Use Tab to switch tables and the wheel or arrow keys to move the selection. Press `?` for the current view's shortcuts.
- **History** lists finished jobs by completion time and reads existing job records. Click a result filter and toggle **Everyone/Mine** (`m`). Press `0` or click **Show all** on an empty result to clear the History filters. History and Usage each remember their own scope. Use **Prev/Next** (`[` and `]`) to page, **Details** (Enter) to inspect a job, and **Find** (`/`) to open any job by ID. **Logs** (`l`) and private command details are available to the job owner and root.
- **Usage** charts finished jobs by result over the past 24 hours (4-hour buckets) or 7 days (24-hour buckets). Click a bar or use the arrow keys for the counts in that bucket. Usage, recent results, and the newest history page refresh every five seconds while open. Press `q` to quit. For mouse input inside tmux, enable `set -g mouse on`.
- In **Usage**, click **By card** (`b`) to compare logical NPUs. The chart shows finished jobs by outcome or scheduled runtime (**Show runtime/Show jobs**, `u`). Click a row or use the wheel or arrow keys to inspect a card. A multi-card job counts once on every assigned card. Runtime includes running jobs and is clipped to the selected window. The runtime percentages measure scheduler-recorded wall time on the assigned cards.
- The queue is global and strictly FIFO. A two-device job at the head waits until both devices are free, including when a later one-device job would fit.
- `submit --request-id` gives API callers a per-account idempotency key. Retrying the same parameters returns the same job ID. Commands with `--json` can be used directly by agents.
- Running time starts when the job launches. `wait --timeout` limits the client's wait. A job command's exit code is propagated by `wait`. Job or wait timeout returns 124, cancellation returns 130.
- The shared queue shows owners, allocations and wait reasons. Job owners and root can read command details and logs or cancel jobs.
- Device reservations are cooperative. Submit other NPU work through the queue to avoid a race between probing and launching. Use foreground commands and keep their children in the job process group.

## CANN and device IDs

Jobs start in the submission directory. By default they source `~/Ascend/cann/set_env.sh` under the submitter's account. Use `--env-script ./cann-env.sh` to choose a CANN installation, virtual environment and custom operator paths, or `--no-env` to let the command initialize everything. The script is read at launch.

```sh
npuq submit --cards 2 --time-limit 20m --env-script ./cann-env.sh -- ./test_op
npuq submit --devices 3,6 --device-mode explicit --time-limit 20m -- ./profile.sh
```

In masked mode npuq sets `ASCEND_RT_VISIBLE_DEVICES` after sourcing the environment. Assigned logical IDs `3,6` become Runtime indices `0,1`. In explicit mode npuq clears the mask and your command selects its devices, as needed by profiling tools. Both modes expose the assigned host logical IDs in `NPUQ_DEVICE_IDS`. The user command configures ranks and communication ports for distributed jobs. [CANN device visibility reference](https://www.hiascend.com/doc_center/source/en/CANNCommunityEdition/910/maintenref/envvar/envref_07_0028.html)

## Shell completion

```sh
# Bash. Add the line to ~/.bashrc to load it each time.
source <(npuq completion bash)

# Zsh. Add ~/.zfunc to fpath before running compinit in ~/.zshrc.
mkdir -p ~/.zfunc
npuq completion zsh > ~/.zfunc/_npuq

# Fish.
mkdir -p ~/.config/fish/completions
npuq completion fish > ~/.config/fish/completions/npuq.fish
```

PowerShell can load the generated script with `npuq completion powershell | Out-String | Invoke-Expression`. Run `npuq completion --help` for details and `npuq help submit` for submission examples.

## Develop

Go 1.25 or newer is required. The Linux build is CGO-free. Smoke tests use a simulated Ascend driver and also exercise the actual daemon, Unix socket, SQLite and supervisor.

```sh
go test ./...
go vet ./...
CGO_ENABLED=0 go build -o dist/npuq ./cmd/npuq
bash scripts/smoke.sh dist/npuq
```

Use [Conventional Commits](https://www.conventionalcommits.org/). The GitHub Actions matrix tests both architectures, verifies static builds and publishes tagged releases. [Release instructions](.github/RELEASING.md)
