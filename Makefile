# Praxis 控制面构建入口。
# proto 目标复跑 gRPC/protobuf 代码生成，产物落 api/proto/（AGENTS.md 约定）。

.PHONY: proto proto-tools proto-check registry-portability-check test test-integration build

# 工具链版本锁定（与 CI 一致）：
#   protoc              33.x
#   protoc-gen-go       v1.36.x  (google.golang.org/protobuf)
#   protoc-gen-go-grpc  v1.6.x   (google.golang.org/grpc/cmd/protoc-gen-go-grpc)
PROTOC_GEN_GO_VERSION := v1.36.11
PROTOC_GEN_GO_GRPC_VERSION := v1.6.2

# proto-tools 安装锁定版本的 Go 插件到 $(go env GOPATH)/bin。
proto-tools:
	go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)
	go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION)

# proto 生成 Go stub。产物与 .proto 同目录（go_package 指向 api/proto）。
# 可复跑：删除生成物后重跑结果一致。
proto:
	protoc \
		--proto_path=api/proto \
		--go_out=. \
		--go_opt=module=Agent-RPA \
		--go-grpc_out=. \
		--go-grpc_opt=module=Agent-RPA \
		api/proto/browsernode.proto

# proto-check 校验全部 .proto 可编译（cognition.proto 为手写 Go 镜像，
# 不走 proto 生成目标，只做编译校验）。
proto-check:
	bash scripts/proto-check.sh

# registry-portability-check 静态断言存储层可移植（skill-package-schema 6.4）：
# SQL 无 SQLite 专有特性；驱动 import 仅限 Registry 参考实现。
registry-portability-check:
	bash scripts/registry-portability-check.sh

test:
	go test ./...

test-integration:
	go test -tags=integration ./test/...

build:
	go build ./...
