FROM golang:1.23 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/necro ./cmd/necro \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/graveyard ./graveyard

FROM gcr.io/distroless/static:nonroot AS gateway
COPY --from=build /out/necro /necro
USER nonroot
EXPOSE 8080
ENTRYPOINT ["/necro"]
CMD ["serve"]

FROM gcr.io/distroless/static:nonroot AS graveyard
COPY --from=build /out/graveyard /graveyard
USER nonroot
EXPOSE 8001 8002 8003 8004
ENTRYPOINT ["/graveyard"]
