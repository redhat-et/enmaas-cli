FROM golang:1.23-alpine AS build

ARG TARGETOS
ARG TARGETARCH

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -o /out/enmaas ./cmd/enmaas

FROM scratch AS final

COPY --from=build /out/enmaas /usr/local/bin/enmaas
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/enmaas"]
