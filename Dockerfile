# The relay only. Set ROOM_IDS to the room ids from "room mint".
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /room ./cmd/room

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /room /room
# Empty on purpose: the relay will not start until real ids are given, so it is
# never open to everyone by accident.
ENV ROOM_IDS=""
EXPOSE 8080
ENTRYPOINT ["/room", "relay", "--addr", "0.0.0.0:8080"]
