# syntax=docker/dockerfile:1

# Core API FamilySpace: статический бинарник и distroless-рантайм без shell.
FROM golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d AS build

WORKDIR /src

COPY go.mod ./
RUN go mod download && go mod verify

COPY . .

# Версия и коммит попадают в ответ /v1/info.
ARG VERSION=dev
ARG COMMIT=unknown

RUN CGO_ENABLED=0 GOFLAGS=-mod=readonly \
	go build -trimpath -buildvcs=false \
	-ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
	-o /out/core ./cmd/core

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

COPY --from=build /out/core /usr/local/bin/core

# Внутренний порт сервиса: наружу выходит только через gateway.
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/core"]
CMD ["serve"]
