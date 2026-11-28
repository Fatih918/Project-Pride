# Open Capability Contract v1 Conformance Fixtures

These fixtures and tests accompany POCS-0001 and the versioned schema documents.

## Layout

- `positive/descriptor-v2.json`: structurally valid Descriptor 2.0.0 and Platform Metadata 2.0.0 example.
- `positive/request.schema.json` and `positive/response.schema.json`: package-local input/output schemas using only the initial supported vocabulary.
- `negative/*.json`: one intentionally invalid case per file.
- `conformance_test.go`: structural and semantic declaration/schema conformance tests.
- `dependency_evaluation_test.go`: dependency graph evaluation conformance tests.

## Important test boundary

The positive descriptor uses deterministic placeholder digest/signature values. It is a **structural schema fixture only**. It is not a cryptographically valid Marketplace release and MUST NOT be used for installation or signature-verification tests.

The JSON Schema documents validate structural shape and bounded string/array sizes. They do not replace semantic validators for:
- canonical capability identifier grammar and reserved namespace ownership;
- strict SemVer parsing and version-requirement matching;
- path normalization and verified-package containment;
- duplicate capability IDs and duplicate JSON object keys;
- supported JSON Schema vocabulary, cycle detection, and resource budgets;
- signature and artifact digest verification;
- Registry namespace ownership and Marketplace attestation.

A conformance runner MUST classify each negative fixture by the semantic or schema rule it violates. It MUST NOT accept a fixture merely because the structural JSON Schema cannot express a rule.

## Expected negative cases

| Fixture | Expected rejection |
|---|---|
| `descriptor-wrong-schema-version.json` | Descriptor schema version mismatch |
| `capability-id-uppercase.json` | Non-canonical capability identifier |
| `capability-schema-reference-traversal.json` | Package-relative schema path traversal |
| `capability-unsupported-invocation-mode.json` | Unsupported invocation mode |
| `schema-unsupported-pattern-keyword.json` | Unsupported JSON Schema keyword |
| `duplicate-capability-id.json` | Duplicate capability identifier within one declaration set |
| `invalid-contract-version.json` | Non-SemVer capability contract version |
| `duplicate-json-keys.json` | Duplicate JSON object key; reject before schema validation |
| `capability-unknown-property.json` | Unknown property in strict capability declaration |

## Dependency evaluation conformance

The dependency evaluation tests verify:
- SemVer requirement matching and preservation of multiple compatible provider candidates;
- required and optional missing-dependency statuses;
- deterministic results independent of input node ordering;
- required-dependency cycle diagnostics;
- exclusion of optional-only cycles from cycle detection.

These tests exercise the SDK-neutral declaration graph evaluator. The discovery integration, pagination, lifecycle visibility, and graph-size limits are covered by the discovery package tests.

The normative application boundary and result semantics are specified in [Plugin Capability Dependency Evaluation Contract](../../docs/Plugin%20Capability%20Dependency%20Evaluation%20Contract.md).

## Determinism

Fixture bytes are normative test inputs. A conformance runner MUST NOT rewrite, normalize, or reserialize a fixture before tests that concern duplicate keys, exact bytes, signatures, or digests.

## Automated runner

Run the conformance suite from the Plugin Module:

```sh
go test ./conformance/open-capability/v1
```

The runner compiles the published descriptor, platform metadata, standalone declaration, request, and response schemas; validates the positive descriptor and its capability declarations; checks declaration-set uniqueness; and requires every negative fixture to be rejected by the corresponding structural or semantic validator.

The runner is a test-only conformance harness. It does not verify the positive fixture's placeholder signature or digest, install the fixture, resolve dependencies, invoke capabilities, or grant permissions. A successful conformance run is not Marketplace trust evidence.
