# Stage 1: Compile the Go server
FROM golang:1.22-alpine AS builder
WORKDIR /src
COPY go.mod .
COPY server.go .
RUN go build -ldflags="-s -w" -o fs-server .

# Stage 2: Minimal runtime image
FROM alpine:3.19
RUN apk add --no-cache ca-certificates && \
    addgroup -S fsuser && adduser -S -G fsuser fsuser && \
    mkdir -p /graph && chown fsuser /graph
COPY --from=builder /src/fs-server /usr/local/bin/fs-server
EXPOSE 7701
USER fsuser
ENTRYPOINT ["fs-server"]
