# GitIntel <!-- omit in toc -->

GitIntel runs security and code-analysis tools against a Git repository with one command. Give it a URL and it clones the repository into a local workspace cache, finds or downloads the tool you asked for, and runs it against the checkout. Tools include [`scc`](https://github.com/boyter/scc), [`gitleaks`](https://github.com/gitleaks/gitleaks), [`git-sizer`](https://github.com/github/git-sizer), [`osv-scanner`](https://github.com/google/osv-scanner), [`trivy`](https://github.com/aquasecurity/trivy), and more. Run `gitintel tools list` to see all available tools.

## Table of Contents <!-- omit in toc -->

- [Overview](#overview)
- [Supported platforms](#supported-platforms)
- [Installation](#installation)
  - [Updating](#updating)
- [Commands](#commands)
  - [Global flags](#global-flags)
- [Quick start](#quick-start)
- [Reports and exit codes](#reports-and-exit-codes)
- [Configuration](#configuration)
- [Releases](#releases)
- [Tools](#tools)
  - [scc](#scc)
  - [gitleaks](#gitleaks)
  - [git-sizer](#git-sizer)
  - [opengrep](#opengrep)
  - [osv-scanner](#osv-scanner)
  - [trivy](#trivy)
  - [sbom](#sbom)
  - [recon](#recon)
- [Managing tools, repositories, and runs](#managing-tools-repositories-and-runs)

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

### Updating

To update GitIntel, re-run the [installation script](#installation), or use the self-updater:

```shell
## Check for newer versions
gitintel self update --check

## Update to a newer version
gitintel self update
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

## Tools

Every tool runs against a cached clone of the repository you give it, and each run is recorded so you can review it later with `gitintel runs`. Replace `<repository>` with any URL that `git clone` accepts (`https://github.com/username/repo`, `git@gitlab.com:username/repo`, etc). Tools are downloaded on first use when `tools.auto_install` is `true`, or you can install one yourself with `gitintel tools install <name>`. To see a list of tools available to GitIntel, run `gitintel tools list`.

### scc

[scc](https://github.com/boyter/scc) is a fast code counter. It reports lines of code, comments, and blanks per language, along with complexity and [COCOMO estimates](https://www.datacamp.com/tutorial/cocomo-model).

```shell
gitintel scc <repository>
gitintel count <repository>  # alias
```

### gitleaks

[Gitleaks](https://github.com/gitleaks/gitleaks) finds hardcoded secrets such as passwords, API keys, and tokens in a repository and its history. The command exits with an error when it finds something, which suits CI.

```shell
gitintel gitleaks <repository>
gitintel secrets <repository> --fail-on-findings=false
```

### git-sizer

[git-sizer](https://github.com/github/git-sizer) measures the size and structure of a repository, such as commits, trees, blobs, and references. It flags the metrics that tend to cause problems for Git users.

```shell
gitintel git-sizer <repository>
gitintel sizer <repository>  # alias
```

### opengrep

[Opengrep](https://github.com/opengrep/opengrep) is an open-source static analysis (SAST) engine, forked from Semgrep CE, that finds security issues in source code and is compatible with Semgrep rules. GitIntel does not bundle any rules due to licensing, so you must provide a rule source and check its license. See `gitintel opengrep -h` for instructions.

```shell
gitintel opengrep <repository> --rules ./my-rules
gitintel opengrep <repository> --rules p/default --format sarif -o report.sarif
```

### osv-scanner

[OSV-Scanner](https://github.com/google/osv-scanner) matches a project's dependencies against the [OSV](https://osv.dev) database of known vulnerabilities.

```shell
gitintel osv-scanner <repository>
gitintel osv <repository>  # alias
```

### trivy

[Trivy](https://github.com/aquasecurity/trivy) is an "all-in-one" scanner that checks for misconfigurations, vulnerabilities, and leaked secrets in a Git repository or Docker container. By default gitintel runs the `vuln`, `secret`, and `misconfig` scanners, and it exits with an error when anything is found (use `--fail-on-findings=false` to turn that off). Trivy configuration files inside the scanned repository are ignored unless you pass `--use-repo-config`.

```shell
gitintel trivy <repository>
gitintel trivy <repository> --severity HIGH,CRITICAL --ignore-unfixed
gitintel trivy <repository> --scanners vuln,secret --format sarif --output trivy.sarif
```

### sbom

Generates a software bill of materials (SBOM), an inventory of the packages and dependencies in a repository, with [Syft](https://github.com/anchore/syft). It reads lockfiles and manifests in the checkout, so it works for [any language Syft supports](https://oss.anchore.com/docs/capabilities/all-packages/). The output is printed to stdout unless you set `--output`, and the default format is CycloneDX (`cyclonedx`, `spdx`, and `syft-json` are available).

```shell
gitintel sbom <repository>
gitintel sbom <repository> --format spdx --output sbom.spdx.json
```

### recon

Clones or refreshes a repository once, then runs a group of tools against that single checkout. Choose tools with `--group` (`info`: scc, git-sizer; `security`: gitleaks, osv-scanner, trivy), 1 or more tools in a comma-separated list with `--tools [trivy | gitleaks,scc,trivy]`, or `--all`. If you pass `--fail-fast`, a tool failing will faill the whole scan and exit immediately.

```shell
gitintel recon <repository> --group security
gitintel recon <repository> --tools scc,trivy
gitintel recon <repository> --all --format json --output-dir reports
```

## Managing tools, repositories, and runs

```shell
gitintel tools list                   # which tools are installed
gitintel tools install git-sizer      # download a tool
gitintel clone <repository>           # clone or refresh a cached repository
gitintel workspace list               # list cached repositories
gitintel runs list --limit 5          # recent scan runs
gitintel runs show <run-id>           # one run's full record
```

Run `gitintel <command> --help` for every option of a command to see its usage menu.
