# Security policy

## Supported versions

Security fixes apply to the latest version only.

## Report a vulnerability

Don't open a public issue for a security vulnerability. Instead,
[report it privately on GitHub][report]. In the report, include the following
information:

*   The version that you use.
*   The steps to reproduce the problem.
*   What an attacker can do.

If the server has a password, a client that doesn't know it must not be able to
read or change data, or to stop the server. Report any way to do so.

The server doesn't encrypt connections, limit its memory, or slow down password
guesses, as described in [Limitations](README.md#limitations). Reports about the
lack of these features aren't treated as vulnerabilities.

[report]: https://github.com/thirathawat/kv-server/security/advisories/new
