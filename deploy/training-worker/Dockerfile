FROM golang:1.26.9 AS build
WORKDIR /src
COPY worker/go.mod ./worker/
COPY worker/ ./worker/
RUN cd worker && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/training-worker .

FROM docker:27-cli
RUN addgroup -S -g 10001 aimodel && adduser -S -u 10001 -G aimodel aimodel
COPY --from=build /out/training-worker /usr/local/bin/training-worker
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/training-worker"]
