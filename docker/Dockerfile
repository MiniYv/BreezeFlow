# BreezeFlow daemon image: prebuilt artifacts, no source build, no bundled QQ.
ARG BASE_IMAGE=debian:12-slim
FROM ${BASE_IMAGE}

ARG APT_MIRROR=""
ENV DEBIAN_FRONTEND=noninteractive \
    LANG=C.UTF-8 \
    TZ=UTC

RUN set -eux; \
    if [ -n "$APT_MIRROR" ]; then \
      sed -i "s|deb.debian.org|$APT_MIRROR|g" /etc/apt/sources.list.d/debian.sources 2>/dev/null || true; \
      sed -i "s|deb.debian.org|$APT_MIRROR|g" /etc/apt/sources.list 2>/dev/null || true; \
    fi; \
    apt-get update; \
    apt-get install -y --no-install-recommends \
      ca-certificates tini procps curl gettext-base ffmpeg; \
    rm -rf /var/lib/apt/lists/*

WORKDIR /opt/breezeflow

# build.sh stages the matching release binary under release/bin/obrtd.
COPY release/ /opt/breezeflow/
COPY obrt.json.template /opt/breezeflow/obrt.json.template
RUN test -x /opt/breezeflow/bin/obrtd

COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh

VOLUME ["/opt/breezeflow/data", "/opt/breezeflow/config"]
EXPOSE 3000 3001 9420

HEALTHCHECK --interval=30s --timeout=5s --start-period=25s --retries=3 \
  CMD curl -fsS -m 4 http://127.0.0.1:9420/ >/dev/null || exit 1

ENTRYPOINT ["/usr/bin/tini","--","/usr/local/bin/entrypoint.sh"]
