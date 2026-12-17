# Build from the repository root: docker build -f api/Dockerfile .
FROM golang:bookworm AS builder
WORKDIR /build
# The module files change far less often than the source. Copying them first
# keeps the downloaded dependencies in a cached layer across source changes.
COPY api/go.mod api/go.sum ./
RUN go mod download
COPY api/ .
ENV CGO_ENABLED=0 GOOS=linux GOARCH=amd64
RUN go build -ldflags="-s -w" -o xsi . && sh scripts/collect-notices.sh > GO-NOTICES.txt

FROM gcr.io/distroless/static-debian13:nonroot
WORKDIR /home/nonroot
COPY LICENSE COPYRIGHT NOTICE SUPPORTERS.md OPEN-SOURCE-CHARTER.md TRADEMARKS.md DISTRIBUTION.md THIRD-PARTY-NOTICES.md /usr/share/licenses/xsi/
COPY --from=builder /build/GO-NOTICES.txt /usr/share/licenses/xsi/
COPY --from=builder /build/xsi /build/pricing.json .
ENV PATH=/home/nonroot:$PATH
ENTRYPOINT ["xsi"]
