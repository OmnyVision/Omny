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
