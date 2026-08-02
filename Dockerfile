# ---- build stage ----
FROM golang:1.26-alpine AS build
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /url-shortener .

# ---- runtime stage ----
FROM alpine:3.20
RUN apk add --no-cache ca-certificates && \
    adduser -D -u 1000 appuser
WORKDIR /app

COPY --from=build /url-shortener ./url-shortener
COPY --from=build /app/storage/schema.sql ./storage/schema.sql

USER appuser
EXPOSE 8080
ENTRYPOINT ["./url-shortener"]
