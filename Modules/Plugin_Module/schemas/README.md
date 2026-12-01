# Versioned Plugin Schemas

This directory contains structural JSON Schema documents for Plugin artifact, capability, and trusted runtime contracts.

| File | Contract |
|---|---|
| `registry-artifact-descriptor-v2.schema.json` | Registry artifact descriptor 2.0.0 |
| `platform-metadata-v2.schema.json` | Marketplace platform metadata 2.0.0 |
| `capability-declaration.schema.json` | Standalone structural schema for one capability declaration |
| `plugin-bootstrap-configuration.schema.json` | Host-owned Bootstrap configuration PBC-0001 version 1.0.0 |

All schemas target JSON Schema Draft 2020-12 and intentionally use a bounded vocabulary. Semantic constraints that JSON Schema cannot express within the owning contract—such as strict SemVer parsing, canonical identifier grammar, duplicate IDs, path containment, executable identity, and cryptographic verification—remain mandatory in the owning validators.

The platform metadata and descriptor schemas contain equivalent inline capability declaration definitions so each complete document can be validated without external or network schema resolution. The standalone capability declaration schema is provided for SDK/tooling validation and conformance tests.

The Bootstrap configuration schema is a separate host-runtime contract. It binds a trusted Bootstrap launch to one RuntimeIdentity, immutable payload locator and digest, execution-policy reference, attachment generation, and launch operation. It is not Plugin manifest metadata and does not authorize payload execution. See `docs/Plugin Bootstrap Configuration Contract.md`.

These files do not replace the existing schema 1.1.0 descriptor schema. Existing signed descriptor bytes and their validation path remain unchanged.
