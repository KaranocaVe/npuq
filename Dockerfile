FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0

ARG TARGETARCH
LABEL org.opencontainers.image.source="https://github.com/KaranocaVe/npuq"
COPY --chmod=0755 dist/npuq-linux-${TARGETARCH} /usr/local/bin/npuq

ENTRYPOINT ["/usr/local/bin/npuq"]
CMD ["--help"]
