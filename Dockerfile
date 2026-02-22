FROM golang:1.22-alpine AS builder
WORKDIR /app
COPY . .
RUN go mod download
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /out/admin-api ./cmd/admin-api

FROM alpine:3.20
RUN addgroup -S app && adduser -S app -G app
WORKDIR /srv
COPY --from=builder /out/admin-api /srv/admin-api
USER app
EXPOSE 8081
CMD ["/srv/admin-api"]
