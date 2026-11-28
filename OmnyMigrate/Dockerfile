# Build context: the parent Omny/ directory.
#   docker build -f omny-migrate/Dockerfile -t omny-migrate .
FROM golang:1.26 AS build
WORKDIR /src
COPY omny-pkg/ ./omny-pkg/
COPY omny-migrate/ ./omny-migrate/
WORKDIR /src/omny-migrate
RUN CGO_ENABLED=0 go build -o /omny-migrate ./cmd/omny-migrate

FROM gcr.io/distroless/static-debian12
COPY --from=build /omny-migrate /omny-migrate
ENTRYPOINT ["/omny-migrate"]
