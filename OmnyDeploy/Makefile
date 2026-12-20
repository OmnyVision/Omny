.PHONY: up down logs ps clean

up:
	docker compose up -d

down:
	docker compose down

logs:
	docker compose logs -f

ps:
	docker compose ps

clean:
	docker compose down -v

.PHONY: verify-smoke verify-recovery
verify-smoke verify-recovery:
	bash verify/run.sh $(patsubst verify-%,%,$@)

.PHONY: build-logs-release verify-unit
build-logs-release:
	bash verify/logs-release.sh

verify-unit:
	python3 -m unittest discover -s verify/tests

LOG_SCENARIOS := read ingest adapter transfer direct snapshot ownership autonomy
LOG_TARGETS := $(addprefix verify-logs-,$(LOG_SCENARIOS))

.PHONY: $(LOG_TARGETS) verify-logs-versions
$(LOG_TARGETS): verify-logs-%:
	python3 -m verify.scenarios.logs.$*

verify-logs-versions:
	python3 -m unittest verify.tests.test_logs_proxy_ack
	python3 -m verify.scenarios.logs.versions

.PHONY: verify-restore-isolation
verify-restore-isolation:
	python3 -m verify.scenarios.restore_isolation
