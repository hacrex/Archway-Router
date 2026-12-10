FROM golang:1.24 AS build
ARG VERSION=dev
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/archway ./cmd/archway \
 && mkdir -p /out/state

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/archway /archway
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
