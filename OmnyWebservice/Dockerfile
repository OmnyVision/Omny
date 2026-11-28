# Build context: the parent Omny/ directory.
#   docker build -f OmnyWebservice/Dockerfile -t omny-webservice .
FROM golang:1.26 AS build
WORKDIR /src
COPY OmnyWebservice/ ./OmnyWebservice/
COPY OmnyPkg/ ./OmnyPkg/
WORKDIR /src/OmnyWebservice
RUN CGO_ENABLED=0 go build -o /omny-webservice ./cmd/omny-webservice

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /omny-webservice /omny-webservice
ENTRYPOINT ["/omny-webservice"]
