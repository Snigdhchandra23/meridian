# Core tests need nothing. pgstore tests need Postgres with pgvector; `make test-pg`
# starts a throwaway container, runs them, and leaves it running (`make pg-down` removes it).

PG_NAME ?= meridian-pgtest
PG_PORT ?= 54329
PG_DSN  ?= postgres://postgres:test@localhost:$(PG_PORT)/meridian_test

.PHONY: test test-js test-pg test-all e2e pg-up pg-down

test: test-js
	go vet ./... && go test -count=1 ./...

# Pure JavaScript logic of the viewer (layout and edit model) and a syntax check of the page script.
test-js:
	node --check viewer/web/app.js
	node --test viewer/jstest/*.test.js

# Optional: drives the real viewer in headless Chrome. Needs Node and Chrome; first run installs puppeteer-core.
e2e:
	sh viewer/e2e/run.sh

pg-up:
	@docker inspect $(PG_NAME) >/dev/null 2>&1 || docker run -d --name $(PG_NAME) \
		-e POSTGRES_PASSWORD=test -e POSTGRES_DB=meridian_test -p $(PG_PORT):5432 pgvector/pgvector:pg16 >/dev/null
	@docker start $(PG_NAME) >/dev/null
	@until docker exec $(PG_NAME) psql -U postgres -d meridian_test -qtAc 'select 1' >/dev/null 2>&1; do sleep 1; done
	@docker exec $(PG_NAME) psql -U postgres -d meridian_test -qc 'create extension if not exists vector'

pg-down:
	-docker rm -f $(PG_NAME)

test-pg: pg-up
	cd pgstore && go vet ./... && MERIDIAN_PG_DSN='$(PG_DSN)' go test -count=1 ./...

test-all: test test-pg
