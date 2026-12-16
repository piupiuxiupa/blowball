# PostgreSQL 17 image used by blowball for the pg_textsearch candidate.
#
# Built from the official postgres:17 image plus:
#   - pg_textsearch 1.6.1 (BM25 index access method; requires shared_preload_libraries)
#   - zhparser 2.3 + SCWS 1.2.3 (Chinese full-text parser for pg_textsearch)
#   - citext (shipped by postgresql-17 in the official image)
#
# Build (from repository root):
#   docker build -f deploy/postgres/Dockerfile -t blowball-postgres:pg17-pg-textsearch-1.6.1 .
#
# Version/checksum policy: all external artifacts are pinned below; update this
# file and deploy/postgres/VERSIONS.md together.

ARG PG_IMAGE=postgres:17
FROM ${PG_IMAGE}

ARG PG_TEXTSEARCH_VERSION=1.6.1
ARG ZHPARSER_VERSION=2.3
ARG SCWS_VERSION=1.2.3

# citext is part of postgresql-17 in the official image; fail fast if that changes.
RUN test -f /usr/share/postgresql/${PG_MAJOR}/extension/citext.control

RUN set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends \
        ca-certificates curl unzip bzip2 build-essential postgresql-server-dev-${PG_MAJOR}; \
    rm -rf /var/lib/apt/lists/*

# Install pg_textsearch from the pinned release zip (multiple architectures).
RUN set -eux; \
    arch="$(dpkg --print-architecture)"; \
    case "$arch" in \
        amd64) sha="d94b3efa913381ef62f6ac49ee7d89d672794275a94e817cf0d1bc8bb30c33e0" ;; \
        arm64) sha="8669cb8ef590664dea17b9628f248fa4115093b3c8b784a0fd2c032c492021df" ;; \
        *) echo "unsupported architecture: $arch" >&2; exit 1 ;; \
    esac; \
    curl -fsSL -o /tmp/pg_textsearch.zip \
        "https://github.com/timescale/pg_textsearch/releases/download/v${PG_TEXTSEARCH_VERSION}/pg-textsearch-v${PG_TEXTSEARCH_VERSION}-pg17-${arch}.zip"; \
    echo "${sha}  /tmp/pg_textsearch.zip" | sha256sum --strict --check -; \
    unzip -p /tmp/pg_textsearch.zip '*.deb' > /tmp/pg_textsearch.deb; \
    dpkg -i /tmp/pg_textsearch.deb; \
    rm -f /tmp/pg_textsearch.zip /tmp/pg_textsearch.deb

# Build SCWS and zhparser from pinned source tarballs.
RUN set -eux; \
    curl -fsSL -o /tmp/scws.tar.bz2 \
        "https://www.xunsearch.com/scws/down/scws-${SCWS_VERSION}.tar.bz2"; \
    echo "60d50ac3dc42cff3c0b16cb1cfee47d8cb8c8baa142a58bc62854477b81f1af5  /tmp/scws.tar.bz2" | sha256sum --strict --check -; \
    mkdir -p /tmp/scws; \
    tar -xjf /tmp/scws.tar.bz2 -C /tmp/scws --strip-components=1; \
    cd /tmp/scws; \
    ./configure --prefix=/usr/local; \
    make -j"$(nproc)"; \
    make install; \
    ldconfig; \
    curl -fsSL -o /tmp/zhparser.tar.gz \
        "https://github.com/amutu/zhparser/archive/refs/tags/v${ZHPARSER_VERSION}.tar.gz"; \
    echo "96fe19f1b72c922eab19ecfc305384381562ff840da4d3b77452e21fefe8f0d2  /tmp/zhparser.tar.gz" | sha256sum --strict --check -; \
    mkdir -p /tmp/zhparser; \
    tar -xzf /tmp/zhparser.tar.gz -C /tmp/zhparser --strip-components=1; \
    cd /tmp/zhparser; \
    make PG_CONFIG=/usr/lib/postgresql/${PG_MAJOR}/bin/pg_config; \
    make PG_CONFIG=/usr/lib/postgresql/${PG_MAJOR}/bin/pg_config install; \
    ldconfig; \
    rm -rf /tmp/scws /tmp/zhparser /tmp/scws.tar.bz2 /tmp/zhparser.tar.gz

RUN set -eux; \
    apt-get purge -y --auto-remove unzip bzip2 curl build-essential postgresql-server-dev-${PG_MAJOR}; \
    rm -rf /var/lib/apt/lists/*

# pg_textsearch must be preloaded; appended to the sample used by initdb.
RUN echo "shared_preload_libraries = 'pg_textsearch'" >> /usr/share/postgresql/${PG_MAJOR}/postgresql.conf.sample