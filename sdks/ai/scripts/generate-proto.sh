#!/usr/bin/env bash
set -euo pipefail

# Run from sdks/ai. The canonical input path is deliberately preserved in
# both outputs so generated descriptors and gRPC metadata remain stable.
protoc -I . \
  --go_out=. \
  --go_opt=paths=source_relative \
  --go-grpc_out=. \
  --go-grpc_opt=paths=source_relative \
  proto/ai_sdk.proto

protoc -I . \
  --go_out=../../Modules/AI_Module \
  --go_opt=paths=source_relative \
  --go_opt='Mproto/ai_sdk.proto=pride-ai-module/proto;aiv1' \
  --go-grpc_out=../../Modules/AI_Module \
  --go-grpc_opt=paths=source_relative \
  --go-grpc_opt='Mproto/ai_sdk.proto=pride-ai-module/proto;aiv1' \
  proto/ai_sdk.proto
