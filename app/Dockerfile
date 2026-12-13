# syntax=docker/dockerfile:1
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./

# VERSION labels every metric; FAULT_RATE lets us build a deliberately bad
# release (e.g. 0.3 = 30% of API calls return 500) to prove the canary catches it.
ARG VERSION=dev
ARG FAULT_RATE=0
RUN go test ./... && \
    CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w -X main.version=${VERSION} -X main.defaultFaultRate=${FAULT_RATE}" \
      -o /out/orders-api .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/orders-api /orders-api
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/orders-api"]
