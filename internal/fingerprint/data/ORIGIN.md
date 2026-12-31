# Fingerprint reference artifacts

From Ikaleio/lm-detector, MIT copyright xqy2006. Artifacts pin upstream data
downloaded for local inference, not an online scoring API. Original project:
https://github.com/Ikaleio/lm-detector

Upstream commit: a48cfa06d1561d32262a6a0e180337ae79051682
Bank built at: 2026-12-30T05:56:00.421Z
Models: 90; includes gpt-6.3-astra as its own reference identity.

shared_detector.bin SHA-256: 8e451f3bc4b613892b132ce8dfdff5656d198fc3b1dd89de3c6964ab72e3496f
model_metadata.json SHA-256: 117cd53ccc3ef2df3bfbdb726cad44f91d5c3ca3cf4a906c83c42099b34bed40

The detector bytes are copied unchanged from upstream data/shared_detector.bin.
Metadata is projected from the matching data/unified_bank.json, retaining model
order, labels, family and response counts. No local evaluation or account
responses are enrolled into the reference bank.

The 21 parity cases include three public gpt-6.3-astra answers from
unified_reference.jsonl. Expected scores were regenerated with the pinned
shared/shared-detector.ts and its Wasm reranker. Tests compare the Go
implementation with those results. These are implementation parity checks.
The three rerank*.go files adapt sdk/go from the same MIT-licensed commit.
