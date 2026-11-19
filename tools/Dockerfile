# syntax=docker/dockerfile:1

# Сборка небольших служебных команд FamilySpace (storage-init, smoke).
FROM golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download && go mod verify

COPY . .

ARG COMMAND=storage-init
RUN CGO_ENABLED=0 GOFLAGS=-mod=readonly \
	go build -trimpath -buildvcs=false -o /out/command ./cmd/${COMMAND}

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

COPY --from=build /out/command /usr/local/bin/command

ENTRYPOINT ["/usr/local/bin/command"]
