# goettd: servicio multiempresa (API REST + cola de envío a SUNAT).
# Las migraciones van embebidas y se aplican al arrancar `servir`.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /goettd ./cmd/goettd

FROM alpine:3.20
# ca-certificates: HTTPS a SUNAT. tzdata: fechas de emisión en hora de Lima.
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -u 1000 goett
ENV TZ=America/Lima
COPY --from=build /goettd /usr/local/bin/goettd
USER goett
EXPOSE 8080
ENTRYPOINT ["goettd"]
CMD ["servir", "-addr", ":8080", "-workers", "2"]
