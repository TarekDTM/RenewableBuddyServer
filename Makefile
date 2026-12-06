-include prod.envrc


# ==================================================================================== #
# HELPERS
# ==================================================================================== #
.PHONY: help
help:
	@echo 'Usage:'
	@sed -n 's/^##//p' ${MAKEFILE_LIST} | column -t -s ':' |  sed -e 's/^/ /'

.PHONY: confirm
confirm:
	@echo -n 'Are you sure? [y/N] ' && read ans && [ $${ans:-N} = y ]



# ==================================================================================== #
# DEVELOPMENT
# ==================================================================================== #


## test: run the unit tests
.PHONY: test
test:
	go test ./...

## run/api: run the cmd/api application
.PHONY: run/api
run/api:
	@go run ./cmd/api -db-dsn=${RENEWABLE_BUDDY_DB_DSN} -smtp-username=${SMTP_USER_NAME} -smtp-password=${SMTP_PASSWORD}  -cors-trusted-origins=${TRUSTED_CORS_ORIGINS}

## db/psql: connect to the database using psql
.PHONY: db/psql
db/psql:
	psql ${RENEWABLE_BUDDY_DB_DSN}

## db/migrations/new name=$1: create a new database migration
.PHONY: db/migrations/new
db/migrations/new:
	@echo 'Creating migration files for ${name}...'
	migrate create -seq -ext=.sql -dir=./migrations ${name}
	
## db/migrations/up: apply all up database migrations
.PHONY: db/migrations/up
db/migrations/up: confirm
	@echo 'Running up migrations...'
	migrate -path ./migrations -database ${RENEWABLE_BUDDY_DB_DSN} up

## db/migrations/down: revert the last database migration
.PHONY: db/migrations/down
db/migrations/down: confirm
	@echo 'Running down migrations...'
	migrate -path ./migrations -database ${RENEWABLE_BUDDY_DB_DSN} down	
## db/migrations/force version=$1: mark the database as being at a migration version (after fixing a failed migration by hand)
.PHONY: db/migrations/force
db/migrations/force: confirm
	@echo 'Forcing migration version ${version}...'
	migrate -path ./migrations -database ${RENEWABLE_BUDDY_DB_DSN} force ${version}

## docker/up: start the local stack (TimescaleDB, migrations, Mailpit, API)
.PHONY: docker/up
docker/up:
	docker compose up --build -d

## docker/down: stop the local stack (add -v by hand to wipe the database)
.PHONY: docker/down
docker/down:
	docker compose down

## admin email=$1: give an existing account admin rights in the Docker database (admin dashboard, tariffs, documents, metrics)
.PHONY: admin
admin:
	@test -n "$(email)" || (echo 'usage: make admin email=you@example.com' && exit 1)
	docker compose exec -T db psql -U renewablebuddy -d renewablebuddy -v email="$(email)" < scripts/grant-admin.sql

## admin/local email=$1: the same against RENEWABLE_BUDDY_DB_DSN (needs psql)
.PHONY: admin/local
admin/local:
	@test -n "$(email)" || (echo 'usage: make admin/local email=you@example.com' && exit 1)
	psql ${RENEWABLE_BUDDY_DB_DSN} -v email="$(email)" -f scripts/grant-admin.sql

## sim: run every device-simulator scenario against the local stack (sim scenario=name to run one)
.PHONY: sim
sim:
	go run ./cmd/simulator -scenario $(or $(scenario),all)

## sim/list: list the device-simulator scenarios
.PHONY: sim/list
sim/list:
	go run ./cmd/simulator -list

# ==================================================================================== #
# QUALITY CONTROL
# ==================================================================================== #

## audit: tidy dependencies and format, vet and test all code
.PHONY: audit
audit: vendor
	@echo 'Formatting code...'
	go fmt ./...
	@echo 'Vetting code...'
	go vet ./...
	staticcheck ./...
	@echo 'Running tests...'
	go test -race -vet=off ./...

.PHONY: vendor
vendor:
	@echo 'Tidying and verifying module dependencies...'
	go mod tidy
	go mod verify
	@echo 'Vendoring dependencies...'
	go mod vendor



# ==================================================================================== #
# BUILD
# ==================================================================================== #

current_time = $(shell date --iso-8601=seconds)
git_description = $(shell git describe --always --dirty --tags --long)
linker_flags = '-s -X main.buildTime=${current_time} -X main.version=${git_description}'
## build/api: build the cmd/api application
.PHONY: build/api
build/api:
	@echo 'Building cmd/api...'
	go build  -ldflags=${linker_flags} -o=./bin/api ./cmd/api
	GOOS=linux GOARCH=amd64 go build -ldflags=${linker_flags} -o=./bin/linux_amd64/api ./cmd/api
