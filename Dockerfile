ARG ARTIFACT_STAGE=build
FROM golang:1.27.5-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/magnet-harvester ./cmd/magnet-harvester

FROM scratch AS prebuilt
ARG TARGETARCH
COPY bin/magnet-harvester-linux-${TARGETARCH} /out/magnet-harvester

FROM ${ARTIFACT_STAGE} AS artifact
FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=artifact --chmod=755 /out/magnet-harvester /app/magnet-harvester
COPY --chown=65532:65532 config.example.yml /app/config.yml
COPY --chown=65532:65532 deploy/empty/ /app/data/
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/app/magnet-harvester"]
CMD ["run"]
