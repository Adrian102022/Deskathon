FROM golang:1.25-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/expedia-engine ./cmd/expedia-engine

FROM alpine:3.21
RUN apk add --no-cache ca-certificates && adduser -D -H -u 10001 expedia
USER expedia
WORKDIR /app
COPY --from=builder /out/expedia-engine /app/expedia-engine

EXPOSE 8080
ENTRYPOINT ["/app/expedia-engine"]
