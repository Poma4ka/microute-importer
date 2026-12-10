FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH TARGETVARIANT
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
# TARGETVARIANT is "v7" for linux/arm/v7; GOARM is ignored for other architectures.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags="-s -w" -o /microute-importer .

FROM gcr.io/distroless/static-debian13:latest
COPY --from=build /microute-importer /microute-importer
ENTRYPOINT ["/microute-importer"]
