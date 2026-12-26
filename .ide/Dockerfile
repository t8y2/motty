FROM golang:1.26.12 AS go
FROM cnbcool/default-dev-env:latest

# Keep the CNB SSH/WebIDE setup. A non-login SSH command also needs go and gofmt.
COPY --from=go /usr/local/go /usr/local/go
RUN ln -sf /usr/local/go/bin/go /usr/local/bin/go \
    && ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt \
    && apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        build-essential ca-certificates curl git openssh-client openssh-server \
        python3 mosh pkg-config libgtk-3-dev libgl1 libgl1-mesa-dri \
        fonts-dejavu-core fonts-noto-cjk \
    && rm -rf /var/lib/apt/lists/* \
    && go version && command -v gofmt && mosh --version
