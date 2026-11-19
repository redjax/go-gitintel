# GitIntel

Install and wrap tools to analyze a Git repository. Provide a URL and the tool will clone the repository and run tools like `scc`, `trivy`, `kics`, & more.

GitIntel detects the platform it's running on, installs tools using a predefined method (download release binary from Github, install with Shell command, use an installer like `mise` or `brew`, etc), and orchestrates running those tools against the cloned repository.

## Supported Platforms

| Platform | Supported | Notes                                         |
| -------- | --------- | --------------------------------------------- |
| Linux    | yes       | Native platform                               |
| Mac      | maybe     | Generally compatible with Linux CLI utilities |
| Windows  | ?         | Last consideration, I might make an effort    |
