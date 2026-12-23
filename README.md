# kv-server

[![CI][ci-badge]][ci]
[![License: MIT][license-badge]](LICENSE)

`kv-server` is a small key-value server that keeps its data after a restart. It
works with `redis-cli` and other [Redis][redis] clients, because it implements
the same protocol and some of the same commands. It's written in Go and uses only
the standard library.

Use it for development, or for small services on one machine. For what it leaves
out, see [Limitations](#limitations).

## Before you begin

Install the following tools on Linux or macOS:

*   [Go](https://go.dev/doc/install) 1.27.5 or later.
*   [`redis-cli`][redis-cli], to send commands in the example. The server itself
    doesn't need it.

## Get started

1.  Install the command:

    ```sh
    go install github.com/thirathawat/kv-server@latest
    ```

    Go installs it in `$(go env GOPATH)/bin` unless you set `GOBIN`. Make sure
    that the directory is in your `PATH`.

1.  Start the server:

    ```sh
    kv-server
    ```

    The server listens on `127.0.0.1:6379`, keeps its data in the `kv-data`
    directory of the current directory, and writes its log to standard error.

1.  In another terminal, set a key that expires in 10 minutes, and read it:

    ```sh
    redis-cli SET greeting hello EX 600
    redis-cli GET greeting
    ```

    The output is the following:

    ```none
    OK
    "hello"
    ```

1.  To stop the server, press Control+C in its terminal. It saves the data before
    it exits.

1.  Start the server in the same directory again, and read the key. It's still
    there until it expires.

## Commands

The commands take the same arguments and send the same replies as in Redis, except
for the options that the table leaves out. Names of commands and options aren't
case-sensitive.

| Command | Result |
| --- | --- |
| `GET key` | The value of a key |
| `SET key value [NX \| XX] [EX seconds \| PX milliseconds]` | Sets a value. With `NX`, only if the key is missing. With `XX`, only if it exists |
| `MGET key [key ...]` | The values of several keys |
| `MSET key value [key value ...]` | Sets several values at once |
| `DEL key [key ...]` | Deletes keys, and returns how many existed |
| `EXISTS key [key ...]` | How many of the keys exist |
| `INCR key`, `DECR key` | Adds or subtracts 1, and returns the result |
| `INCRBY key amount`, `DECRBY key amount` | Adds or subtracts an amount, and returns the result |
| `EXPIRE key seconds`, `PEXPIRE key milliseconds` | Makes a key expire |
| `TTL key`, `PTTL key` | The seconds or milliseconds until a key expires |
| `PERSIST key` | Keeps a key from expiring |
| `SCAN cursor [MATCH pattern] [COUNT count]` | Some of the keys, and the cursor for the next call |
| `DBSIZE` | The number of keys. Can include keys that expired a moment ago |
| `PING [message]`, `ECHO message` | The message, to test the connection |
| `AUTH [default] password` | Logs in |
| `HELLO [2 [AUTH default password]]` | Describes the server, and can log in. Without the `SETNAME` option |
| `QUIT` | Closes the connection |

A request with several keys is atomic: other clients see all of its changes or
none, and so does the server after a crash.

## Options

The command accepts the following options:

| Option | Default | Description |
| --- | --- | --- |
| `-listen` | `127.0.0.1:6379` | Address and port for clients |
| `-dir` | `kv-data` | Directory for the data. The server creates it, but not its parent |
| `-sync` | `everysec` | When to flush changes to disk. See [Keep data safe](#keep-data-safe) |

### Set a password

By default, only programs on the same machine can connect, and they don't need a
password. Before you set `-listen` to another address, set a password. Otherwise,
everyone who can reach the address can read and change the data.

To set a password, do the following:

1.  Run the following command, which reads the password and starts the server.
    The password doesn't appear in the terminal or in the shell history.

    ```sh
    read -rs KV_SERVER_PASSWORD && export KV_SERVER_PASSWORD && kv-server
    ```

1.  Enter the password. The command doesn't show a prompt.

1.  In another terminal, log in with the `--askpass` option of `redis-cli`:

    ```sh
    redis-cli --askpass
    ```

The password doesn't encrypt the connection. If clients connect from other
machines, use a private network or an encrypted tunnel.

## Keep data safe

The server writes every change to a file in the data directory before it replies.
If the server process crashes, no change that a client got a reply for is lost.

After a power loss, changes that the operating system hasn't flushed to disk are
gone. The `-sync` option decides when the server flushes them:

| Value | Changes that a power loss can remove | Speed |
| --- | --- | --- |
| `always` | None that a client got a reply for | Each change waits for the disk |
| `everysec` | About the last second | Fast |
| `no` | Those that the operating system hasn't flushed, which can be many seconds | Fast |

When the file has grown by at least 64 MiB, and by at least the size of the last
snapshot, the server writes a snapshot of the data and deletes the older files. It
keeps answering clients meanwhile.

### Recover from problems

*   **The last change is incomplete or damaged.** The server treats it as cut off
    by a crash. It removes the change, logs a warning, and starts.
*   **The files are damaged in another place, or one between others is missing.**
    The server doesn't start, because it can't know which data is right. A power
    loss can also cause this, if the disk wrote later changes before earlier ones.
    The server has no repair tool, so restore the directory from a backup.
*   **All journal files are missing.** The server can't tell this from a new
    directory, so without a snapshot it starts with no keys. If the log says
    `keys=0` when you expect data, check the `-dir` option.
*   **Only the newest of several journal files is missing.** The server can't detect this
    either. It starts without the changes in that file.
*   **The disk is full or fails.** The server replies to the change with an error,
    and then stops. After you fix the disk, start the server again. The rejected
    change might be there after all, so read the key before you repeat a command
    such as `INCR`. If a flush failed, changes since the flush before it might be
    lost.

To back up the data, stop the server and copy the data directory.

## Limitations

*   Keys and values must fit in memory, and the server doesn't limit how much it
    uses.
*   The number of clients can be at most 32 less than the number of files that a
    process can open. To see that number, run `ulimit -Hn`. If the output is
    `unlimited`, as on macOS by default, run `sysctl kern.maxfilesperproc` instead.
    To raise the number, you usually need administrator rights.
*   The server doesn't slow down or log attempts to guess the password, so use a
    long random one.
*   The log has a line for each refused or broken connection. If untrusted clients
    can connect, limit the size of the log, and keep it on another disk than the
    data.
*   The server loads all data before it accepts clients. Control+C has no effect
    until it finishes loading.
*   Connections aren't encrypted, and all clients share one password.
*   Values are strings. There are no lists, hashes, sets, or streams, and no
    transactions, replication, or publish and subscribe.
*   The server speaks only version 2 of the protocol. If your client reports an
    error about the version, set its protocol version to 2.
*   A request can have up to 1,048,576 arguments and 512 MiB of data. Before a
    client logs in, the limits are 10 arguments and 16 KiB.
*   A client that sends many commands without waiting must read the replies
    meanwhile. Otherwise, both sides can wait for each other forever. If your client
    library doesn't do that, keep the requests and the replies of a batch below a
    few hundred kilobytes.
*   The server doesn't run on Windows.

## Contribute

To report a bug or suggest a change, [open an issue][issues]. To work on the code,
see [Contribute to kv-server](CONTRIBUTING.md). To report a vulnerability, follow
the [security policy](SECURITY.md).

`kv-server` is an independent project. It isn't affiliated with Redis Ltd. Redis is
a registered trademark of Redis Ltd.

## License

This project is available under the [MIT License](LICENSE).

[ci]: https://github.com/thirathawat/kv-server/actions/workflows/ci.yml
[ci-badge]: https://github.com/thirathawat/kv-server/actions/workflows/ci.yml/badge.svg?branch=main
[issues]: https://github.com/thirathawat/kv-server/issues
[license-badge]: https://img.shields.io/badge/license-MIT-blue.svg
[redis]: https://redis.io/
[redis-cli]: https://redis.io/docs/latest/develop/tools/cli/
