# Protected ingress interface v0.1: a software simulation

Date: 2026-11-04.

Quick five-process demo: `./scripts/network-demo.sh runs/ingress-demo normal software`. Use a new output directory; the script stops its own child nodes on exit.

If the host clock moves behind the preceding record, admission is rejected rather than inventing an adjusted arrival time. An admission/seal persistence error stops further signing until restart and journal validation. This does not detect rollback to an otherwise valid old file.

This extension connects a prospective protected component to the existing protocol: **record the local order of admitted ciphertexts, seal the complete round list, and verify those records at other nodes.** Enable it with `--ingress software`; the default baseline is unchanged.

It is not a TEE or TNIC implementation. It tests messages, state transitions and verification interfaces, not protection against a malicious host or a fair-ordering theorem.

## Where it fits

| Protocol steps | Change |
| --- | --- |
| 1–2: sign, hybrid-encrypt, submit to several nodes | Unchanged; admission operates on ciphertexts |
| 3: validate and promise | After public validity and capacity checks, attach a local sequence, time and previous-record hash; sign with a separate simulation key and persist before returning |
| 4: propagate ciphertexts and promises | Include and verify the admission record, bound to the ciphertext, member, round and context |
| 5: submit a complete list | Seal all locally admitted records; bind their count and chain head, and verify the complete chain against the submitted list |
| 6: register and order the round | Keep the existing rule; **timestamps do not determine a cross-node order in this version** |
| 7–10: lock, threshold-decrypt, verify authorization, process | Unchanged, including quorum and decryption thresholds |

Retransmission returns the original record. A sealed round cannot admit additional records. A final list may be encoded in ciphertext-ID order while the admission chain is reconstructed in sequence order; these are different orderings.

## What a record means

`Sequence` starts at one for each node and round. `ReceivedUnixNano` is the local host time recorded at the software adapter's admission boundary, not a wallet submission time or a NIC packet timestamp. `Previous` is the hash of the preceding signed record, or empty for the first record. The signature also binds the context, member, round, ciphertext ID and simulation mode.

A round seal binds the record count and chain head, including an empty-round case. A separate simulation key distinguishes these records from ordinary node signatures; it is still held by software on the host. A valid signature does not establish a trustworthy clock.

## Threat boundary

Verification can reject modifications made without the simulation signing key: changed fields, cross-context reuse, and an incomplete list presented against the original seal. The normal protected-sealing path builds its list from all admitted records rather than an AI omission selection.

A malicious host controlling the same process and private key can bypass the simulator, rewrite and re-sign records, or restore old files. This version provides no hardware isolation, remote attestation, trusted physical clock, authenticated NIC-to-TEE handoff or rollback resistance. Pre-adapter delay or dropping, network interruption and host shutdown remain possible.

Authentic local observations need not agree across nodes. This version adds no median ordering, first-come-first-served guarantee, completion deadline or measured performance improvement.

The CLI still collects individual promises. Registration already proceeds without the client uploading the collected certificate. Removing individual client replies and replacing them with a queryable common-registration proof is not implemented here.

## Five validation targets

1. Reject changed time, ciphertext ID, member, round or network context.
2. Reject missing first, middle or last records and duplicate records against the original seal; accept a valid empty seal.
3. Preserve the original record on retransmission and normal journal restart; this does not test malicious rollback resistance.
4. Reject admission after sealing; do not let ordinary omission choices alter the protected sealing path into a valid incomplete list.
5. Preserve registration, lock, threshold release and processing checks, and preserve baseline operation when the extension is disabled.

Actual test results must be reported separately. Passing these checks is not evidence of hardware security.

## Run locally

Build in the original checkout and choose a fresh output directory:

```bash
cd /Users/tangliam/Projects/pinocchio-market
./scripts/go.sh build -o bin/pinocchio ./cmd/pinocchio
bin/pinocchio network init -dir runs/ingress-software-01 -ingress software
```

Start one node in each of five terminals, replacing `node0.json` with `node1.json` through `node4.json`:

```bash
bin/pinocchio network node -config runs/ingress-software-01/node0.json
```

In another terminal:

```bash
bin/pinocchio network ready -dir runs/ingress-software-01 -timeout 60s
bin/pinocchio network open -dir runs/ingress-software-01
bin/pinocchio network submit -dir runs/ingress-software-01 -owner alice -quantity 1 -nonce 0 -out runs/ingress-software-01/alice-receipt.json
bin/pinocchio network wait -dir runs/ingress-software-01 -processed 1 -timeout 120s
bin/pinocchio network audit -dir runs/ingress-software-01 -out runs/ingress-software-01/audit.json -timeout 120s
```

Inspect the receipt, each node's `app/admission.json` and final registration lists. Stop nodes with Ctrl-C. Run directories contain private keys and threshold shares and are not public artifacts.

Omit `-ingress software` for the baseline. See [the live protocol guide](LIVE_PROTOCOL.md) for further process operations.
