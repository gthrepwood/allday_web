ARG VERSION=0.0.0
ARG COMMIT=unknown
ARG BUILD_DATE=1970-01-01T00:00:00Z

FROM golang:1.27 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /bin/allday_web .

FROM gcr.io/distroless/static:nonroot
ARG VERSION
ARG COMMIT
ARG BUILD_DATE
WORKDIR /
COPY --from=builder /bin/allday_web /bin/allday_web
COPY --from=builder /src/templates /templates
EXPOSE 8081
ENTRYPOINT ["/bin/allday_web"]
LABEL org.opencontainers.image.version="${VERSION}"
LABEL org.opencontainers.image.revision="${COMMIT}"
LABEL org.opencontainers.image.created="${BUILD_DATE}"
