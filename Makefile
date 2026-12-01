# Ocenka platform — единая точка входа для разработки и CI.
#
# Реализация задач — кросс-платформенный Go-раннер `scripts/tasks`
# (на Windows его можно вызывать через .\scripts\tasks.ps1).
# `make <target>` работает в Linux/macOS/CI и в Git Bash с установленным make.

SHELL := /bin/bash
ROOT  := $(patsubst %/,%,$(dir $(abspath $(lastword $(MAKEFILE_LIST)))))
GO    := go
TASKS := $(GO) run ./scripts/tasks

.DEFAULT_GOAL := help

.PHONY: help bootstrap up up-infra down status logs migrate seed-demo buckets legacy-export legacy-import ui-check market-scale stand-preflight stand-accept lint test \
        test-integration test-e2e smoke backup restore-test market-generate \
        market-benchmark market-replay-test verify-openapi clean-cache

help:
	@$(TASKS) help

bootstrap:
	@$(TASKS) bootstrap

up:
	@$(TASKS) up

up-infra:
	@$(TASKS) up-infra

down:
	@$(TASKS) down

status:
	@$(TASKS) status

logs:
	@$(TASKS) logs

migrate:
	@$(TASKS) migrate

seed-demo:
	@$(TASKS) seed-demo

buckets:
	@$(TASKS) buckets

monitoring-up:
	@docker compose -f compose.yaml -f compose.monitoring.yaml up -d prometheus grafana

monitoring-down:
	@docker compose -f compose.yaml -f compose.monitoring.yaml stop prometheus grafana

preflight:
	@bash scripts/stand-preflight.sh

benchmark-1m:
	@bash scripts/stand-preflight.sh --profile local --run

stand-preflight:
	@bash scripts/stand-preflight.sh

stand-accept:
	@bash scripts/stand-preflight.sh --scale $(SCALE) --run

market-scale:
	@bash scripts/market-scale-test.sh --scale $(SCALE) --seed $(SEED)

ui-check:
	@$(TASKS) ui-check

legacy-export:
	@$(TASKS) legacy-export

legacy-import:
	@$(TASKS) legacy-import -tenant $(TENANT) $(if $(DRY_RUN),-dry-run,)

lint:
	@$(TASKS) lint

test:
	@$(TASKS) test

test-integration:
	@$(TASKS) test-integration

test-e2e:
	@$(TASKS) test-e2e

smoke:
	@$(TASKS) smoke

backup:
	@$(TASKS) backup

restore-test:
	@$(TASKS) restore-test

# Параметры: SCALE, SEED, CONCURRENCY, FORMAT. Большие прогоны — только явно.
market-generate:
	@$(TASKS) market-generate -scale $(or $(SCALE),100000) -seed $(or $(SEED),42) -concurrency $(or $(CONCURRENCY),4) -format $(or $(FORMAT),csv)

market-benchmark:
	@$(TASKS) market-benchmark -scale $(or $(SCALE),100000) -queries $(or $(QUERIES),200)

market-replay-test:
	@$(TASKS) market-replay-test

verify-openapi:
	@$(TASKS) verify-openapi

clean-cache:
	@$(TASKS) clean-cache
