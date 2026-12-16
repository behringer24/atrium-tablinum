# Security policy

## Reporting a vulnerability

Please report a suspected vulnerability privately, not in a public issue or pull request.

Use GitHub's private reporting: open the **Security** tab of the repository
([behringer24/atrium-tablinum](https://github.com/behringer24/atrium-tablinum)) and choose **Report a vulnerability**,
or go straight to <https://github.com/behringer24/atrium-tablinum/security/advisories/new>.

Please include the version (`server_info`), what you did, what you expected and what happened. Do not include real
customer data. Test only against your own installation.

## What to expect

- We confirm the receipt of a report within five working days.
- We assess it, tell you whether we consider it a vulnerability, and agree on a date for the disclosure with you.
- A fix ships as a patch release; the [changelog](CHANGELOG.md) names it, and for a vulnerability of some weight a security
  advisory is published together with it.
- We credit you in the advisory if you wish.

## Supported versions

Security fixes go into the newest release line (the line `server_info` reports) and, where it is practical, the one before it.
Run the newest patch release of your line.

## Cryptography

- Atrium keeps no private keys, certificates or signed tokens of its own. The access and refresh tokens it issues are random values; only their SHA-256 hash is stored. Signatures that protect links and result cursors are HMAC-SHA256 with random 32-byte keys that exist only in memory; signed web hooks use HMAC-SHA256 with the secret you configure. Randomness comes from the operating system. No MD5, SHA-1 or RSA is used in the server.
- Hashes and keys of these sizes are not weakened in a practical way by quantum computers. What is exposed to a future quantum computer is the public-key cryptography of the connections: the key exchange and the certificates of TLS, and the signatures of the login provider's ID tokens. Atrium does not terminate TLS itself; the proxy or tunnel in front of it does, see [Transport security and post-quantum readiness](docs/deployment.md#transport-security-and-post-quantum-readiness).
- The server is built with a Go version whose TLS client offers the hybrid key exchange X25519MLKEM768 on outgoing connections (login provider, embedding and notification targets); whether it is used depends on the other side.
- The database and its backups hold everything in plain form. Protect them with disk and backup encryption at the host, with symmetric ciphers of at least 256 bits.

## For operators

- [docs/incident.md](docs/incident.md) is the runbook for an incident in a running instance (a compromised account, leaked
  tokens, harmful content, a suspected breach of the server).
- [docs/deployment.md](docs/deployment.md) describes the hardened setup, including the separate database accounts and the transport security.
- Manufacturers of products with digital elements have reporting duties under the EU Cyber Resilience Act; operators who
  integrate Atrium into such a product should report to us any vulnerability they find in it.
