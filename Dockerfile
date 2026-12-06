# Stage 1: build (go.mod requires Go 1.25.1; dependencies are vendored)
FROM golang:1.25 AS build
ARG VERSION=dev
WORKDIR /app
COPY . .
RUN CGO_ENABLED=0 go build -mod=vendor -trimpath -ldflags="-s -X main.version=${VERSION}" -o /server ./cmd/api

# Stage 2: run
FROM gcr.io/distroless/static:nonroot
COPY --from=build /server /server
EXPOSE 4000
USER nonroot:nonroot
# Configure with environment variables (see README), e.g.
# RENEWABLE_BUDDY_DB_DSN, SMTP_HOST, TRUSTED_CORS_ORIGINS, FRONTEND_URL.
ENTRYPOINT ["/server"]
