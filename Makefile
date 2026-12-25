.PHONY: help run test vet fmt build docker-up docker-build docker-down hash-password

help:
	@echo "make run            本地运行（按需设置 ADMIN_PASSWORD 等环境变量）"
	@echo "make test           go test ./..."
	@echo "make vet            go vet ./..."
	@echo "make fmt            gofmt -l ."
	@echo "make build          构建 bin/site"
	@echo "make docker-up      拉取发布镜像并启动容器（端口 8080:8080）"
	@echo "make docker-build   本地源码构建镜像并启动容器"
	@echo "make docker-down    停止容器"
	@echo "make hash-password  生成管理员密码哈希"

run:
	go run ./cmd/site

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l .

build:
	go build -o bin/site ./cmd/site

docker-up:
	docker compose up -d

docker-build:
	docker compose -f compose.build.yaml up -d --build

docker-down:
	docker compose down

hash-password:
	go run ./cmd/site hash-password
