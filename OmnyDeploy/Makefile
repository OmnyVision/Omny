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

.PHONY: build-logs-release verify-logs-transfer
build-logs-release:
	bash verify/logs-release.sh
verify-logs-transfer:
	python3 verify/logs_stage4.py

.PHONY: verify-logs-direct
verify-logs-direct:
	python3 verify/logs_stage5.py

.PHONY: verify-logs-snapshot
verify-logs-snapshot:
	python3 verify/logs_snapshot.py

.PHONY: verify-logs-ownership
verify-logs-ownership:
	python3 verify/logs_ownership.py

.PHONY: verify-logs-versions
verify-logs-versions:
	python3 verify/test_logs_proxy_ack.py
	python3 verify/logs_versions.py
