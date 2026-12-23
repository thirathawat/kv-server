# Contribute to kv-server

Bug reports, suggestions, and pull requests are welcome. Before you start a
large change, [open an issue][issues] to discuss it.

## Set up the project

1.  Install the following tools on Linux or macOS:

    *   [Go](https://go.dev/doc/install), at the version in [`go.mod`](go.mod)
        or later.
    *   [golangci-lint][golangci-lint], at the version in
        [`ci.yml`](.github/workflows/ci.yml).
    *   [Redis][redis] 8.12.0, to compare replies. The tests don't need it.
    *   `make`. On Linux, also install a C compiler, which the race detector in
        `make test` needs.

1.  Clone the repository:

    ```sh
    git clone https://github.com/thirathawat/kv-server.git
    cd kv-server
    ```

## Code layout

The following table describes the packages:

| Package | Responsibility |
| --- | --- |
| `main` | Reads the options, and starts and stops the other parts |
| `internal/server` | Accepts clients, and runs their commands |
| `internal/resp` | Reads requests and encodes replies in the [Redis protocol][protocol] |
| `internal/store` | Holds the keys, and removes the expired ones |
| `internal/journal` | Saves changes to disk, and reads them after a restart |

The `resp` and `journal` packages don't depend on the others. The `store` package
saves each change with `journal` before it makes the change in memory. One lock
protects the keys, so changes have the same order in memory and on disk.

## Make a change

1.  Add a test that fails without your change. For a command that Redis also has,
    compare the reply with a Redis server.
1.  Make the change. Use only the standard library.
1.  If the behavior, a command, or an option changes, update the
    [README](README.md).
1.  Run the same checks as CI:

    ```sh
    make test
    make lint
    make vuln
    ```

1.  Open a pull request that explains what changes and why.

If you change how `internal/journal` writes files, the server must still read the
files of earlier versions.

[golangci-lint]: https://golangci-lint.run/docs/welcome/install/
[issues]: https://github.com/thirathawat/kv-server/issues
[protocol]: https://redis.io/docs/latest/develop/reference/protocol-spec/
[redis]: https://redis.io/docs/latest/operate/oss_and_stack/install/
