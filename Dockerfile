# Stage 1: Build the patched SPA from local source — no host toolchain needed.
FROM clojure:temurin-11-tools-deps-1.11.1.1208-bullseye-slim AS builder

ARG DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
    curl ca-certificates apt-transport-https gpg \
    build-essential libcairo2-dev libpango1.0-dev libjpeg-dev libgif-dev librsvg2-dev

# Install Node.js 18 + Yarn
RUN curl -sL https://deb.nodesource.com/setup_18.x | bash - && \
    curl -sS https://dl.yarnpkg.com/debian/pubkey.gpg | gpg --dearmor | \
    tee /etc/apt/trusted.gpg.d/yarn.gpg && \
    echo "deb https://dl.yarnpkg.com/debian/ stable main" | \
    tee /etc/apt/sources.list.d/yarn.list && \
    apt-get update && apt-get install -y nodejs yarn

WORKDIR /data

# Cache JS deps (invalidated only when package.json / yarn.lock change)
COPY package.json yarn.lock ./
COPY tldraw tldraw/
COPY packages packages/
RUN mkdir -p src/main/frontend && \
    yarn config set network-timeout 240000 -g && yarn install --frozen-lockfile

# Pre-fetch Clojure/Maven deps (invalidated only when deps.edn / shadow-cljs.edn change)
COPY deps.edn shadow-cljs.edn ./
COPY deps deps/
RUN clojure -P -M:cljs

# Copy patched source and build
COPY . .

# Build static assets (CSS, fonts, index.html) then compile CLJS.
# Override :release asset-path from the CDN to /static/js for self-hosted use.
RUN yarn gulp:build && \
    clojure -M:cljs release app \
      --config-merge '{:release {:asset-path "/static/js"}}'

# Stage 2: nginx serves the SPA and proxies /_fs/* to the Go file server.
FROM nginx:1.24.0-alpine3.17
COPY --from=builder /data/static /usr/share/nginx/html
COPY nginx/nginx.conf /etc/nginx/conf.d/default.conf
USER nginx
