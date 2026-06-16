.PHONY: build dev up down logs test-server

# Build production images (SPA + Go server) — no host toolchain needed
build:
	docker compose build

# Start production stack (nginx + fs-server)
up:
	docker compose up -d

# Start with live logs
up-fg:
	docker compose up

# Stop all services
down:
	docker compose down

# Hot-reloading dev loop (shadow-cljs watch + Go server)
dev:
	docker compose --profile dev up

# Tail logs
logs:
	docker compose logs -f

# Smoke-test the Go server endpoints against a scratch dir
test-server:
	docker compose run --rm fs-server sh -c '\
	  mkdir -p /tmp/tgraph/pages && \
	  echo "# Test" > /tmp/tgraph/pages/test.md && \
	  GRAPH_ROOT=/tmp/tgraph fs-server &  \
	  sleep 1 && \
	  curl -sf http://localhost:7701/_fs/open-dir | python3 -c "import sys,json; d=json.load(sys.stdin); print(\"open-dir ok:\", len(d[\"files\"]), \"files\")" && \
	  curl -sf "http://localhost:7701/_fs/stat?path=pages/test.md" | python3 -c "import sys,json; d=json.load(sys.stdin); print(\"stat ok:\", d)" && \
	  echo "traversal blocked:" && \
	  curl -s "http://localhost:7701/_fs/read?path=../etc/passwd" | grep -c "rejected" && \
	  echo "ALL TESTS PASSED"'
