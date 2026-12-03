FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -buildvcs=false -ldflags "-X main.version=${VERSION}" -o /out/tablero ./cmd/tablero

# git (and ssh for push) at runtime: the server commits to the content clone.
FROM alpine:3.22
RUN apk add --no-cache git openssh-client ca-certificates \
 && git config --system --add safe.directory '*'
COPY --from=build /out/tablero /usr/local/bin/tablero
ENV TABLERO_CONTENT_DIR=/content TABLERO_DATA_DIR=/data
EXPOSE 8080
ENTRYPOINT ["tablero"]
