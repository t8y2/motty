# The browser build's packaging image. The relay and the WebAssembly bundle are
# built outside this file (the bundle needs the sibling viva checkout, which is
# not in the build context) and copied in as artifacts:
#
#   ./tools/build-docker.sh            # amd64, the common server target
#   GOARCH=arm64 ./tools/build-docker.sh
#
# Everything the container persists lives in the /data volume: config.db,
# known_hosts and whatever later versions add. Mount it (a named volume or a
# host directory) or the state is lost when the container is replaced.
FROM debian:bookworm-slim

# Install CA certificates so outbound HTTPS requests from the relay (cloud sync,
# AI providers, etc.) can verify TLS server certificates. A numeric user keeps
# the image free of account databases; the data and home directories are owned
# by it so the volume inherits the right ownership.
RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir -p /app/web /data /home/motty \
    && chown 1000:1000 /data /home/motty

COPY docker/motty-relay /app/motty-relay
COPY web/ /app/web/

USER 1000:1000
ENV HOME=/home/motty
ENV SHELL=/bin/sh
VOLUME ["/data"]
EXPOSE 8090

ENTRYPOINT ["/app/motty-relay"]
CMD ["-listen", "0.0.0.0:8090", "-static", "/app/web", "-data", "/data"]
