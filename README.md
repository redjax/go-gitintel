# GitIntel

GitIntel runs security and code-analysis tools against a Git repository with one command. Give it a URL and it clones the repository into a local workspace cache, finds or downloads the tool you asked for, and runs it against the checkout. Tools include [`scc`](https://github.com/boyter/scc), [`gitleaks`](https://github.com/gitleaks/gitleaks), [`git-sizer`](https://github.com/github/git-sizer), [`osv-scanner`](https://github.com/google/osv-scanner), [`trivy`](https://github.com/aquasecurity/trivy), and more. Run `gitintel tools list` to see all available tools.

## Overview

- Run a subcommand for one tool, such as `gitintel gitleaks <repository>`.
- GitIntel clones the repository into a workspace cache, or refreshes the cached copy.
  - Local changes, untracked files, and ignored files in the cache are discarded before every run.
- It resolves the tool from its configured path, a managed copy in the tools directory, or one on your `PATH`.
  - When `tools.auto_install` is enabled, a missing tool is downloaded from its GitHub release.
- It runs the tool inside the checkout and prints the tool's output on `stdout`.
  - GitIntel's own log messages go to `stderr`.
- It records a manifest of the run, which you can inspect with `gitintel runs`.

## Supported platforms

| Platform | Supported | Notes                                         |
| -------- | --------- | --------------------------------------------- |
| Linux    | Yes       | Native platform                               |
| macOS    | Maybe     | Generally compatible with Linux CLI utilities |
| Windows  | Untested  |                                               |

## Installation

> [!NOTE]
> You can use the [`install-gitintel.sh` script](./scripts/install/install-gitintel.sh) to download and install the latest release.
>
> ```shell
> ## Download and install to ~/.local/bin/gitintel
> curl -fsSL https://ingit.dev/redjax/go-gitintel/raw/branch/main/scripts/install/install-gitintel.sh | bash
>
> ## Download latest even if GitIntel is installed with --force
> curl -fsSL https://ingit.dev/redjax/go-gitintel/raw/branch/main/scripts/install/install-gitintel.sh | bash -s -- --force
>
> ## Download and install to a custom directory, i.e. /usr/local/bin
> curl -fsSL https://ingit.dev/redjax/go-gitintel/raw/branch/main/scripts/install/install-gitintel.sh | sudo bash -s -- --dir /usr/local/bin
>
> ## Download a specific version of GitIntel, i.e. v0.1.2
> curl -fsSL https://ingit.dev/redjax/go-gitintel/raw/branch/main/scripts/install/install-gitintel.sh | bash -s -- --version v0.1.2
> ```

Download the archive for your platform from the [releases page](https://ingit.dev/redjax/go-gitintel/releases) (`.tar.gz` for Linux and macOS, `.zip` for Windows), verify it against the checksums file, and put the `gitintel` binary on your `PATH`.

```shell
tar -xzf gitintel_<version>_linux_amd64.tar.gz
sudo mv gitintel /usr/local/bin/
gitintel -h
```

To build from source, install Go and run:

```shell
go build -o gitintel ./cmd/gitintel
```

## Commands

To see a list of commands, run `gitintel --help`. Each subcommand also has its own `--help` menu, i.e. `gitintel tools --help`.

### Global flags

| Flag                  | Description                                                     |
| --------------------- | --------------------------------------------------------------- |
| `--config <file>`     | Configuration file (otherwise search the current directory)     |
| `--log.level <level>` | Log level: `debug`, `info`, `warn`, or `error` (default `info`) |
| `-h`, `--help`        | Show help for GitIntel or any command                           |

## Quick start

Scan a repository:

```shell
gitintel scc https://github.com/example/project.git
gitintel gitleaks https://github.com/example/project.git
gitintel osv-scanner https://github.com/example/project.git
gitintel trivy https://github.com/example/project.git
```

Scan a branch or tag instead of the default branch:

```shell
gitintel trivy https://github.com/example/project.git --ref refs/heads/dev
```

Write a report file, for example for CI:

```shell
gitintel trivy https://github.com/example/project.git --format sarif --output reports/trivy.sarif
gitintel osv-scanner https://github.com/example/project.git --format json --output reports/osv.json
```

## Reports and exit codes

- Findings from `gitleaks`, `osv-scanner`, and `trivy` make the command exit with an error by default, so you can use them as CI gates.
  - Use `--fail-on-findings=false` to turn that off.
- `--output <file>` writes the report to a file instead of `stdout`.
- `osv-scanner` sends package names and versions to [osv.dev](https://osv.dev) to look up vulnerabilities.
- `trivy` ignores the scanned repository's own Trivy config, ignore, and secret files by default, so a repository can't hide its own findings.
  - Use `--use-repo-config` to allow them, or `--trivy-config`, `--trivy-ignorefile`, and `--trivy-secret-config` to supply your own.

## Configuration

GitIntel needs no configuration to start. When you want to change defaults, settings are read in this order, and later sources override earlier ones:

- Built-in defaults
- An optional config file: `--config <file>`, or otherwise one in the working directory (`gitintel.yml`, `gitintel.yaml`, `.gitintel.yml`, or `.gitintel.yaml`)
  - Use the [`example.gitintel.yml` file](./config/example.gitintel.yml) as a reference.
- Environment variables named `GITINTEL_<SECTION>__<OPTION>`
  - For example, to set the logging level to `warn`: `GITINTEL_LOG__LEVEL=warn`
  - To point at a specific scc binary: `GITINTEL_TOOLS__SCC__PATH=/usr/local/bin/scc`
- Command-line flags, which override the environment and the config file

Run `gitintel config` to print the effective configuration after all of these are applied.

## Releases

Versions follow [semantic versioning](https://semver.org). Automated releases are tagged `vX.Y.Z`. Manual builds are tagged `vX.Y.Z-<commit-hash>`. See the [releases page](https://ingit.dev/redjax/go-gitintel/releases).
