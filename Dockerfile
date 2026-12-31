FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -trimpath -o /out/ek-ra8p1-emulator ./cmd/ek-ra8p1-emulator

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg curl && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/ek-ra8p1-emulator /usr/local/bin/
USER 65532:65532
EXPOSE 8781
ENTRYPOINT ["ek-ra8p1-emulator", "--host", "0.0.0.0"]
