# Third-party source and data

- `internal/pluginv1/{plugin.proto,plugin.pb.go,plugin_grpc.pb.go,runtime.go}` copied from Wei-Shaw/sub2api checkout `e390f824ee8e71298316377c88fe0c696aa4b92c`, `backend/pkg/pluginapi/v1`. LGPL-3.0; see root LICENSE. Files retained unchanged except gofmt; Go package imports use the local module.
- `internal/fingerprint/` copied from the user's Magpie Guard checkout `64569ba` in `magpie-codex-guard-terra-20080627`, MIT; `licenses/Magpie-Guard-MIT.txt` preserves attribution. `internal/guard/challenge.go` adapts its random numerical challenge generator.
- Embedded fingerprint artifacts and rerank*.go originate from Ikaleio/lm-detector `a48cfa06d1561d32262a6a0e180337ae79051682`, MIT, copyright xqy2006. See `licenses/lm-detector-MIT.txt` and `internal/fingerprint/data/ORIGIN.md` for exact hashes and provenance.
- `internal/fingerprint/testdata` is used only in offline parity tests; it is not an enrollment store and is not included in the plugin ZIP.
- Local trend storage uses ncruces/go-sqlite3, go-sqlite3-wasm and julianday. See licenses/go-sqlite3-LICENSE.txt, licenses/go-sqlite3-wasm-LICENSE.txt and licenses/julianday-LICENSE.txt. SQLite is in the public domain.
- HashiCorp go-plugin / go-hclog (MPL-2.0), gRPC-Go (Apache-2.0), and protobuf-go (BSD-3-Clause) are used as Go module dependencies. Their exact versions and checksums are recorded in go.mod / go.sum.

This distribution is supplied with complete buildable source under LGPL-3.0; MIT-covered components retain their original terms and notices. No private signing key, server credential, raw production answer or production account export is distributed.
