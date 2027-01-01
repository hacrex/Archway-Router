ARG GO_IMAGE=golang:1.24.13
ARG RUNTIME_IMAGE=gcr.io/distroless/static-debian12:nonroot
FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY . .
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/archway ./cmd/archway \
 && mkdir -p /out/state /out/licenses/go/vendor \
 && cp LICENSE /out/licenses/Archway-LICENSE \
 && cp "$(go env GOROOT)/LICENSE" "$(go env GOROOT)/PATENTS" /out/licenses/go/ \
 && for m in crypto net sys text; do mkdir -p "/out/licenses/go/vendor/$m"; cp "$(go env GOROOT)/src/vendor/golang.org/x/$m/LICENSE" "$(go env GOROOT)/src/vendor/golang.org/x/$m/PATENTS" "/out/licenses/go/vendor/$m/"; done

FROM ${RUNTIME_IMAGE}
COPY --from=build /out/archway /archway
COPY --from=build /out/licenses/ /licenses/
# Writable state dir (client keys, request log) owned by the nonroot user.
COPY --from=build --chown=nonroot:nonroot /out/state /state
VOLUME /state
EXPOSE 8787
# In your config.json set: "listen": "0.0.0.0:8787" and "data_dir": "/state".
# Publish the port to loopback only, or put TLS in front:
#   docker run -p 127.0.0.1:8787:8787 --env-file .env \
#     -v $PWD/config.json:/config.json:ro -v archway-state:/state archway
ENTRYPOINT ["/archway"]
CMD ["serve", "-config", "/config.json"]
