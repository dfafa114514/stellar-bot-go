FROM golang:1.27.5 AS build

WORKDIR /src
COPY . .
ENV CGO_ENABLED=0 GOOS=linux GOARCH=amd64
RUN go build -trimpath -ldflags "-s -w" -o /out/stellar ./cmd/stellar

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=build /out/stellar /app/stellar
EXPOSE 8080
ENTRYPOINT ["/app/stellar"]
CMD ["--server"]
