# Build context: the parent Omny/ directory.
#   docker build -f omny-webservice/Dockerfile -t omny-webservice .
FROM golang:1.26 AS build
WORKDIR /src
COPY omny-webservice/ ./omny-webservice/
COPY omny-pkg/ ./omny-pkg/
WORKDIR /src/omny-webservice
RUN CGO_ENABLED=0 go build -o /omny-webservice ./cmd/omny-webservice

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /omny-webservice /omny-webservice
ENTRYPOINT ["/omny-webservice"]
