FROM registry.access.redhat.com/ubi9/ubi-minimal

ARG RELEASE_TAG
ARG TARGETARCH
LABEL org.opencontainers.image.source="https://github.com/alexeiev/qumulo-cli" \
      org.opencontainers.image.version="${RELEASE_TAG}" \
      org.opencontainers.image.licenses="GPL-3.0-only" \
      org.opencontainers.image.url="https://github.com/alexeiev/qumulo-cli/releases/tag/${RELEASE_TAG}"

COPY dist/LICENSE /usr/share/licenses/qumulo-cli/LICENSE
ADD --chown=0:0 dist/qumulo-cli-${RELEASE_TAG}-linux-${TARGETARCH}.tar.gz /usr/local/bin/

ENV HOME=/tmp
WORKDIR /tmp
USER 1001:0
ENTRYPOINT ["/usr/local/bin/qumulo-cli"]
CMD ["--help"]
