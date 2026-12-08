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

The remote also holds `recipient`: the key's public half in plaintext, not secret. Each
sync compares it with its own key and refuses on mismatch, so a machine with the wrong
key never pushes. If `recipient` is missing, a machine claims the remote only when no
segment in `ops/` is encrypted to another key and at least one decrypts (or there are
none); a segment it cannot decrypt during pull also stops its push.

### Consequences

* Good: the provider and anyone with bucket access see only ciphertext.
* Bad: losing `age.key` makes the remote unreadable; there is no recovery.
* Bad: key distribution is manual.
* Bad: if a wrong key ever claims the remote, recovery is manual: delete
  `<remote>/recipient`, sync from a machine with the correct key, delete the
  `ops/<machine-id>/` folder that sync names, and sync again. The wrong-key machine then
  needs the correct `age.key` and `muninn reidentify` before its next sync (if it
  already synced: delete its old folder again, then reidentify), else peers wait
  forever for its deleted ops.
* Bad: the local DB stays plaintext, and `rm` leaves content in old encrypted segments
  until `muninn purge` exists.

## Pros and Cons of the Options

### Server-side encryption

* Bad: the provider holds the keys, so it can read the data.

### Plaintext with access control

* Bad: violates the anti-goal of plaintext content in the remote.
