FROM golang:1.22 AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /out/k8s-privileged-monitor ./cmd/agent

FROM scratch
COPY --from=build /out/k8s-privileged-monitor /k8s-privileged-monitor
ENTRYPOINT ["/k8s-privileged-monitor"]
