# Build the Go service and embed the frontend and prompts into the binary.
FROM golang:1.23-alpine AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY frontend/ frontend/
COPY backend/app/prompts/ backend/app/prompts/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/tencycles-of-fate . \
    && mkdir -p /out/game_data

# Small, non-root runtime image. Keep game data in a separately mountable directory.
FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app
COPY --from=build --chown=65532:65532 /out/tencycles-of-fate /app/tencycles-of-fate
COPY --from=build --chown=65532:65532 /out/game_data /app/game_data

ENV HOST=0.0.0.0 \
    PORT=8000 \
    GAME_DATABASE=/app/game_data/game.db

VOLUME ["/app/game_data"]
EXPOSE 8000
ENTRYPOINT ["/app/tencycles-of-fate"]
