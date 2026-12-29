VERSION ?=  $(shell git describe --tags --match='v*' --dirty='.dirty')
REGISTRY ?= ""
REPO ?= $(REGISTRY)/bcs
TAG ?= $(VERSION)

.PHONY: push
push:
	docker build -t $(REPO)/bcs-bk-apisix-gateway:$(TAG) . --push

.PHONY: test
test:
	luajit tests/bkbcs_auth_test.lua plugins
	luajit tests/bkbcs_auth_test.lua ../bcs-gateway-discovery/plugins/apisix
