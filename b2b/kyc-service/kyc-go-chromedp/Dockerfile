# KYC service image: the API (cmd/server) and the worker (cmd/worker) in one
# image. The worker drives CDC's portal with Chromium, so the runtime is Debian
# with the distro Chromium (multi-arch: the Oracle VM is arm64).
#
#   kyc-api     entrypoint /usr/local/bin/server   (no browser, :8088)
#   kyc-worker  entrypoint /usr/local/bin/worker   (Chromium; run with --init so
#               Chrome child processes are reaped)
#
# Two operator tools ride along (docker exec into kyc-worker): cdc-walk, one
# read-only walk of the test accounts (the first check after a deploy), and
# cdcmap-release, which releases a reviewed CDC map change (AI_AGENT_OPERATIONS.md).
# The exact release: 1.27.5 fixes the net/http, crypto and mime holes govulncheck names before it (2026-12-25).
FROM golang:1.27.5-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/server ./cmd/server && \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/worker ./cmd/worker && \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/cdc-walk ./cmd/cdc-walk && \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/cdcmap-release ./cmd/cdcmap-release && \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/state-backfill ./cmd/state-backfill && \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/custody-repair ./cmd/custody-repair &&     CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/draft-probe ./cmd/draft-probe && \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/ops-hold ./cmd/ops-hold

FROM debian:bookworm-slim
RUN apt-get update && apt-get upgrade -y && apt-get install -y --no-install-recommends \
        chromium fonts-liberation ca-certificates tzdata && \
    rm -rf /var/lib/apt/lists/* && \
    useradd -m -u 10001 app
COPY --from=build /out/server /usr/local/bin/server
COPY --from=build /out/worker /usr/local/bin/worker
# state-backfill: the canonical state for applications made before 0027 (Gate 6 cutover,
# DEPLOY_SINGAPORE.md); never contacts CDC, never writes cdc_truth.
# custody-repair: the one-time repair of #518, a preview unless -write; never contacts CDC.
# draft-probe: off unless KYC_CDC_DRAFT_PROBE=on; -mode restore puts back a draft the
# weekly probe left on 2009, -mode weekly-status / weekly-resume read and clear its
# pause with no CDC contact (Phase B2, steps/draft_probe_weekly.go).
# ops-hold: the team's tool for submissions held for pyPSX (list, show, replay, release, the
# breaker; internal/opshold, docs/OPS_HOLD.md); runs no migration, never contacts CDC itself.
COPY --from=build /out/cdc-walk /out/cdcmap-release /out/state-backfill /out/custody-repair /out/draft-probe /out/ops-hold /usr/local/bin/
# Chromium's own sandbox needs user namespaces Docker's seccomp profile blocks;
# the container is the isolation boundary.
ENV CHROME_PATH=/usr/bin/chromium \
    KYC_CHROME_NO_SANDBOX=true \
    KYC_ADDR=:8088 \
    TZ=Asia/Karachi
USER app
EXPOSE 8088
ENTRYPOINT ["/usr/local/bin/server"]
