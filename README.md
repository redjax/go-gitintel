# GitIntel

GitIntel analyzes a Git repository with one command. Give it a URL and it clones the repo, installs any missing analysis tools, and runs them against the checkout. Tools include [`scc`](https://github.com/boyter/scc), [`gitleaks`](https://github.com/gitleaks/gitleaks), [`osv-scanner`](https://github.com/google/osv-scanner), and more.

## How it works

1. GitIntel clones the target repository into a workspace directory.
2. It detects your platform (OS and architecture).
3. For each tool, it uses a predefined install method for that platform: a release binary from GitHub, a shell command, or an installer such as `mise` or `brew`. Tools you already have aren't reinstalled.
4. It then runs the tools against the clone and collects their output.

## Supported platforms

| Platform | Supported | Notes                                         |
| -------- | --------- | --------------------------------------------- |
| Linux    | Yes       | Native platform                               |
| macOS    | Maybe     | Generally compatible with Linux CLI utilities |
| Windows  | Untested  |                                               |

## Installation

Download the archive for your platform from the [releases page](../../releases) (`.tar.gz` for Linux and macOS, `.zip` for Windows), verify it against the checksums file, and put the `gitintel` binary on your `PATH`.

```shell
tar -xzf gitintel_<version>_linux_amd64.tar.gz
sudo mv gitintel /usr/local/bin/
gitintel --version
```

To build from source, run `go build -o gitintel ./cmd/gitintel`. This requires Go and the module path to match your layout.

## Quick start

> Replace these commands with the real ones from `gitintel -h`.

Analyze a repository:

```shell
gitintel run https://github.com/example/project.git
```

Run only selected tools:

```shell
gitintel run https://github.com/example/project.git --tools scc,trivy
```

See what GitIntel can do:

```shell
gitintel -h
gitintel <command> -h
```

Every command and subcommand documents its own flags in `-h`, so this README doesn't repeat them.

## Configuration

GitIntel needs no configuration to start. When you want to change defaults, settings are read in this order, and later sources override earlier ones:

- Built-in defaults
- An optional config file in the working directory: `gitintel.yml`, `gitintel.yaml`, `.gitintel.yml`, or `.gitintel.yaml`
  - Use the [`example.gitintel.yml` file](./config/example.gitintel.yml) as a reference.
- Environment variables prefixed with `GITINTEL_<section>__<option-name>`
  - Check the [`example.gitintel.yml` file](./config/example.gitintel.yml)
  - For each section (i.e. `workspace:`, `log:`, etc), name your environment variables like: `GITINTEL_SECTION__VAR_NAME=`
  - For example, to set the app's logging level to `WARN`:
    - `GITINTEL_LOG__LEVEL=warn`
- Command-line flags
  - Run each command with `-h` to see available options.
  - These CLI flags override the environment and `gitintel.yml` config file.

## Releases

Versions follow [semantic versioning](https://semver.org). Automated releases are tagged `vX.Y.Z`. Manual builds are tagged `vX.Y.Z-<commit-hash>`.
