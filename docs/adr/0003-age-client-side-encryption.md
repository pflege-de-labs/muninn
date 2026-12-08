# Client-side encryption of remote segments with age

* Status: accepted
* Date: 2026-12-08

## Context and Problem Statement

Memories may contain project details. The remote (S3 or a shared folder) is outside the
user's machines, and its provider must not be able to read the content.

## Considered Options

1. age (X25519 identity) encrypting each segment client-side.
2. Rely on server-side encryption of the bucket.
3. Plaintext remote with access control only.

## Decision Outcome

Chosen option 1. Segments are gzip-compressed JSONL encrypted with `filippo.io/age` to
the recipient of `age.key` (config dir, mode 0600). `muninn init` creates the key; the
user copies it to each machine. Object names expose machine ids and sequence numbers,
never content.

### Consequences

* Good: the provider and anyone with bucket access see only ciphertext.
* Bad: losing `age.key` makes the remote unreadable; there is no recovery.
* Bad: key distribution is manual.
* Bad: the local DB stays plaintext, and `rm` leaves content in old encrypted segments
  until `muninn purge` exists.

## Pros and Cons of the Options

### Server-side encryption

* Bad: the provider holds the keys, so it can read the data.

### Plaintext with access control

* Bad: violates the anti-goal of plaintext content in the remote.
